# SPDX-License-Identifier: BSD-3-Clause
"""Independent checks for the bounded native producer requests."""
from transport import read_script
from protocol import encoded


def children(nodes, parent):
    owner = nodes[parent]
    result = []
    prev, g = owner['tail'], owner['first']
    while g:
        n = nodes[g]
        assert len(result) < 4096 and n['alive'] and n['parent'] == parent and n['prev'] == prev, 'broken physical edge'
        result.append(g)
        prev, g = g, n['next']
    assert (result[-1] if result else 0) == owner['tail'], 'wrong tail'
    return result


def path_effect(fields, row, old, bindings, nodes, schemas):
    parent = bindings[int(fields[2])]['generation']
    repeat = fields[0] == 'repeat-key'
    out = row['output_generation']
    born = {g for g in nodes.keys() - old.keys() if nodes[g]['alive']}
    if row['rc']:
        assert not out and not born, 'failed creation left a result'
        for g, n in old.items():
            # A rolled back insertion can leave a newly allocated table.
            if row['rc'] == 4 or g != parent:
                assert nodes[g] == n, 'failed creation changed existing data'
            else:
                assert children(old, g) == children(nodes, g), 'missing cleanup'
        return
    created = []
    parts = fields[3].split('/')
    for i, part in enumerate(parts):
        last = i == len(parts)-1
        before = children(old, parent) if parent in old else []
        after = children(nodes, parent)
        assert [g for g in after if g in old] == before, 'lost or reordered sibling'
        if repeat:
            # producer_inputs admits one declared key, first in the list.
            # lyd_insert_node_ordby_schema skips its instance and inserts
            # before the next schema or opaque child, if one exists.
            assert before and old[before[0]].get('key'), 'missing leading key'
            key = before[0]
            assert [g for g in after if nodes[g].get('key')] == [key, out], 'unexpected key instance'
            assert old[key]['schema'] == encoded(part) and nodes[out]['schema_identity'] == old[key]['schema_identity']
            assert nodes[key]['value'] == old[key]['value'], 'changed original key'
            assert after[:2] == [key, out] and len(after) == len(before)+1, 'wrong repeated key placement'
            g = out
        else:
            matches = [g for g in after if nodes[g].get('schema') == encoded(part)]
            assert matches, 'missing path segment'
            g = matches[0]
        n = nodes[g]
        assert schemas[n['schema_identity']]['parent'] == nodes[parent]['schema_identity'], 'wrong compiled parent'
        assert n['nodetype'] == (4 if last else 1) and n['key'] == repeat, 'wrong segment kind'
        if g in born:
            created.append(g)
        else:
            assert not last and g in before, 'existing terminal updated'
        if repeat:
            assert n['value'] == fields[4].encode('utf-8', 'surrogateescape').hex(), 'wrong repeated key'
        parent = g
    assert created and out == created[0] and set(created) == born, 'wrong first creation or extra allocation'


def storage(t):
    """Walk both slot partitions. The free list ends at size, buckets at UINT32_MAX."""
    if not t['present'] or t.get('retired'):
        return
    size, slots, records = t['size'], t['slots'], t['chains']
    assert size == len(slots) == len(t['buckets']) and size > 0 and not size & (size-1)
    end, pos, seen = 0xffffffff, 0, set()
    for b, bucket in enumerate(t['buckets']):
        i, last, start = bucket['first'], end, pos
        while i != end:
            assert 0 <= i < size and i not in seen and pos < len(records), 'invalid bucket edge'
            seen.add(i)
            record, slot = records[pos], slots[i]
            assert (record['slot'], record['bucket'], record['ordinal']) == (i, b, pos-start), 'wrong chain'
            assert slot['hash'] & (size-1) == b and all(slot[k] == record[k] for k in ('node', 'hash')), 'wrong slot'
            last, i, pos = i, slot['next'], pos+1
        assert last == bucket['last'], 'wrong bucket tail'
    assert pos == len(records) == t['used']
    i = t['free']
    for free in t['free_chain']:
        assert i == free and 0 <= i < size and i not in seen, 'invalid free chain'
        seen.add(i)
        assert slots[i]['node'] == slots[i]['hash'] == 0, 'occupied free slot'
        i = slots[i]['next']
    assert i == t['free_terminal'] == size and len(seen) == size, 'incomplete free partition'


def rb_order(n):
    tree = {x['node']: x for x in n['rb']}
    root = n['rb_root']
    assert len(tree) == len(n['rb']) and root in tree and n['rb_stored_root'] in tree, 'missing RB root'
    order, seen, pending = [], set(), [(root, 0, False)]
    while pending:
        g, parent, returning = pending.pop()
        if returning:
            order.append(g)
            continue
        if not g:
            continue
        assert g not in seen and len(seen) < 4096 and g in tree, 'RB membership'
        seen.add(g)
        x = tree[g]
        assert x['owner'] == n['generation'] and x['parent'] == parent and x['color'] in (0, 1)
        pending.extend(((x['right'], g, False), (g, parent, True), (x['left'], g, False)))
    assert len(seen) == len(tree), 'unreachable RB member'
    return order


def call(name, target=0, source=0, body=(), rc=0):
    return [(name+'.before', target, source, 0), *body, (name+'.after', target, source, rc)]


def insert(body=(), rc=0):
    return call('_lyht_insert_with_resize_cb', body=body, rc=rc)


def remove(body=()):
    return call('lyht_remove_with_resize_cb', body=body)


def resize(count, duplicate=False):
    reinserts = insert() * count
    if duplicate:
        reinserts[3] = ('_lyht_insert_with_resize_cb.after', 0, 0, 4)
    return call('lyht_resize', body=reinserts)


def add(g, body=None, rc=0):
    return call('lyd_insert_hash_add', g, body=insert() if body is None else body, rc=rc)


def register(g, body=(), rc=0):
    return call('lyd_insert_hash', g, body=body, rc=rc)


def unlink(g, body=()):
    return call('lyd_unlink_ignore_lyds', g, body=call('lyd_unlink_hash', g, body=body))


def retire(g):
    return [('node.retiring', g, 0, 0), ('node.free', g, 0, 0)]


def last(g, parent, tail=0, body=()):
    inner = [] if not parent else call('lyd_insert_after_node', g, tail) if tail else call('lyd_insert_only_child', g, parent)
    return call('lyd_insert_node_last', g, parent, inner) + register(g, body)


def before(g, sibling, body=(), move=False):
    return call('lyd_insert_before_node', g, sibling) + (metadata(g) if move else []) + register(g, body)


def after(g, sibling, body=()):
    return call('lyd_insert_after_node', g, sibling) + register(g, body)


def metadata(g):
    return call('lyds_move_meta', g)


def select(g, owner):
    return [('producer.rb.select', g, owner, 0)]


def change(g, term):
    return call('producer.value', term) + call('producer.hash', g, term)


def list_key(g):
    return last(g+1, g) + call('producer.hash', g, g+1) + register(g)


def key_steps(req, rows, hooks):
    """Bind the physical appends to the parsed instance, including its two registrations."""
    assert [f[0] for f in req[:2]] == ['context', 'parse'] and 3 <= len(req) <= 6
    steps = [int(f[3]) for f in req[2:]]
    assert any(steps == case[:len(steps)] for case in ([0, 2], [0, 1, 2], [0, 1, 3, 2], [0, 1, 4, 2]))
    parsed, = (r for r in rows if r['event'] == 'parse')
    root = parsed['output_generation']
    original = {n['generation']: n for n in parsed['nodes']}
    peers = children(original, root)
    assert len(peers) == 4
    source = peers[-1]
    terms = children(original, source)
    assert [original[g]['key'] for g in terms] == [True, True, False]
    table = original[root]['table']
    storage(table)
    records = {r['hash'] for r in table['chains'] if r['generation'] == source}
    assert table['used'] == 5 and len(records) == 2 and original[source]['hash'] in records
    siblings = {(g, original[g]['hash']) for g in peers[:-1]}
    old = original
    appended = []
    for op, step in enumerate(steps, 3):
        *events, row = [r for r in rows if r['operation'] == op]
        assert row['event'] == 'key-step' and not row['rc'] and not row['logs'] and not row['diagnostics']
        nodes = {n['generation']: n for n in row['nodes']}
        out = row['output_generation']
        assert nodes.keys() - old.keys() == {out} and not old.keys() - nodes.keys()
        assert nodes[source] == dict(original[source], parent=0, prev=source), 'changed detached list'
        assert all(nodes[g] == original[g] for g in terms), 'changed reference terms'
        if not step:
            owner = out
            assert int(req[2][2]) == parsed['output_handle']
            assert nodes[owner]['schema_identity'] == original[source]['schema_identity']
            expected = unlink(source, remove()*2) + call('lyd_insert_after_node', owner, peers[-2])
        else:
            assert int(req[op-1][2]) == int(req[2][1])
            if step == 4:
                assert nodes[out]['opaque_name'] == encoded('u') and nodes[out]['opaque_value'] == encoded('gap')
            else:
                term = original[terms[step-1]]
                assert all(nodes[out][k] == term[k] for k in ('schema_identity', 'key', 'value', 'hash'))
            expected = last(out, owner, appended[-1] if appended else 0)
            appended.append(out)
        assert children(nodes, root) == peers[:-1] + [owner] and children(nodes, owner) == appended
        current = nodes[root]['table']
        storage(current)
        assert current['identity'] == table['identity'] and not nodes[owner]['table']['present']
        registered = {(r['generation'], r['hash']) for r in current['chains']}
        if step == 2 and len(appended) == 2:
            expected += call('producer.hash', owner, out) + register(owner, add(owner, insert()*2))
            assert nodes[owner]['hash'] == original[source]['hash'] != 0 and current['used'] == 5
            assert registered == siblings | {(owner, h) for h in records}, 'wrong completed registrations'
        else:
            assert nodes[owner]['hash'] == 0 and current['used'] == 3
            assert registered == siblings, 'wrong incomplete registrations'
            if step: assert current == old[root]['table'], 'early parent registration'
        actual = [(r['event'], r['node_generation'], r['source_generation'], r['rc']) for r in events]
        assert actual == (expected if hooks else []), ('key-step calls', op, actual)
        old = nodes


def validate_node(g, indexed=False):
    probe = call('lyht_find_next_with_collision_cb', rc=5) if indexed else []
    return call('lyd_validate_duplicates', g, body=probe)


def schedules():
    """Instrumented birth order starts at 6 after the five bootstrap nodes.

    Include the two temporary allocations of the failed path. Never collapse
    anonymous keys, the failed leaf and its container into a null handle.
    """
    allocate = [('table.allocate', 0, 0, 0)]
    two = insert()*2
    grow = insert(resize(6))
    promote = insert()+remove()+insert()
    unregister = remove()*2+insert()
    pq = {2: last(7, 6), 3: last(8, 6, 7)}
    pqz = {3: pq[2], 4: pq[3], 5: last(9, 6, 8)}
    build = allocate+add(7)+add(8)+add(10, two)+add(9)
    keyed = pqz | {6: list_key(10)+before(10, 9, build)}
    reregister = register(10, add(10, grow+insert(rc=4), 6), 6)
    sorted_pair = pq | {4: last(9, 6, 8)}
    return {
        'anchor': pq | {4: before(9, 8), 5: before(10, 8),
            6: before(11, 10, allocate+add(7)+add(9)+add(11, two)+add(10, insert()+grow)),
            7: before(12, 8, add(12))},
        'cleanup': {1: allocate, 2: last(6, 0)+insert(), 3: last(7, 0)+insert(), 4: insert(),
            **{i: last(i+3, 0)+insert() for i in range(5, 10)},
            **{i: remove() for i in range(10, 14)}, 14: remove(resize(3, True))},
        'flags': {3: last(7, 6), 4: allocate+validate_node(6)+validate_node(7)+last(8, 6, 7)},
        'keys': keyed | {7: last(12, 10, 11), 8: last(13, 10, 12),
            9: last(14, 10, 13, allocate+add(11)+add(12)+add(13)+add(14)),
            10: allocate+validate_node(6)+sum((validate_node(i, True) for i in (7, 8, 10, 9, 11, 12, 13, 14)), []),
            11: last(15, 10, 14)},
        'repeat': keyed | {8: last(12, 10, 11)+call('producer.hash', 10, 12)+reregister},
        'repeat-before': keyed | {8: last(12, 10, 11), 9: before(13, 12)+call('producer.hash', 10, 13)+reregister},
        'path': pqz | {6: before(10, 9, allocate+add(7)+add(8)+add(10)+add(9))+
            [('node.free', 11, 0, 7)]+unlink(10, remove())+retire(10),
            8: before(12, 9, add(12))+last(13, 12), 10: last(14, 12, 13)},
        'remove': sorted_pair | {5: before(10, 9, build, True),
            6: before(11, 10, add(11, grow+remove()+insert()), True), 7: last(12, 6, 9),
            8: select(10, 11)+unlink(10, remove()),
            9: select(11, 11)+metadata(9)+unlink(11, remove()+remove(resize(3))+insert())+retire(11),
            11: unlink(7, remove()), 12: unlink(8, remove())+retire(8), 13: unlink(12),
            14: select(9, 9)+unlink(9, remove()*2)},
        'value': sorted_pair | {
            5: before(10, 9, allocate+add(7)+add(8, two)+add(10, two)+add(9, grow), True),
            6: call('producer.value', 7),
            8: call('lyd_unlink_hash', 8, body=remove()*2)+change(8, 8)+register(8, add(8, two)),
            9: select(9, 10)+unlink(9, remove())+change(9, 9)+before(9, 10, add(9, promote), True),
            10: select(9, 9)+metadata(10)+unlink(9, unregister)+change(9, 9)+after(9, 10, add(9))},
        'key-change': {3: list_key(7)+last(7, 6), 4: list_key(9)+after(9, 7),
            5: list_key(11)+last(11, 6, 9),
            6: list_key(13)+last(13, 6, 11, allocate+add(7, two)+add(9)+add(11, two)+add(13, grow)),
            9: select(7, 7)+metadata(9)+unlink(7, unregister)+change(7, 8)+after(7, 9, add(7)),
            10: call('lyd_unlink_hash', 11, body=unregister)+change(11, 12)+register(11, add(11, promote)),
            13: last(15, 0), 14: call('producer.value', 15)},
        'sort': {3: last(8, 6), 4: last(9, 6, 8), 5: last(10, 7), 6: before(11, 10, move=True),
            7: before(12, 11, move=True), 8: last(13, 6, 9),
            9: last(14, 6, 13, allocate+add(8)+add(9)+add(13, two)+add(14)),
            10: last(15, 6, 14, add(15, grow)), 11: last(16, 6, 15, add(16)),
            12: unlink(15, remove())+before(15, 13, add(15, promote), True)+
                unlink(16, remove())+before(16, 15, add(16, promote), True)+after(17, 15, add(17)),
            13: before(18, 16, add(18, promote), True)},
    }


SCHEDULE = schedules()

STATUS = {'path': {6: 7, 9: 4}, 'value': {7: 11}, 'flags': {6: 4, 7: 11}}
VISITS = {'keys': [8], 'repeat': [42], 'repeat-before': [48], 'path': [8, 29, 37, 38]}
ERROR_OPS = {('path', 6), ('path', 9), ('repeat', 8), ('repeat-before', 9)}
PRINT = {
    ('path', 7): '{"m:c":{"p":"P","q":"Q","z":"Z"}}',
    ('path', 11): '{"m:c":{"p":"P","q":"Q","nested":{"n":42,"other":44},"z":"Z"}}',
    ('remove', 15): '{}',
    ('sort', 15): '{"m:c":{"p":"P","q":"Q","v":[0,1,2,3,4,4]}}',
    ('flags', 8): '{"m:c":{"p":"P","marker":"D"}}',
    ('value', 12): '{"m:c":{"p":"X","ll":["Qg=="],"v":[1,3]}}',
    ('key-change', 15): '{"m:c":{"i":[{"k":"B"},{"k":"C"}],"j":[{"k":"C"},{"k":"B"}]}}',
    ('keys', 13): '{"m:c":{"p":"P","q":"Q","i":[{"k":"A","a":"one","b":"two","d":"three","extra":"X"}],"z":"Z"}}',
}


def diagnostics(case, op, row, active):
    if row['event'] == 'context':
        assert not row['diagnostics'] and row['logs'] and all(x['level'] == 2 for x in row['logs'])
        return
    diag = []
    if active:
        if case == 'path':
            message = 'Invalid type uint8 value "bad".' if op == 6 else 'Path "nested/n" already exists.'
            diag = [dict(code=7, msg=encoded(message), path=encoded('/m:c/nested/n'))]
        else:
            assert (case, op) in ERROR_OPS
            assert len(row['diagnostics']) == 1, 'missing internal error'
            message = bytes.fromhex(row['diagnostics'][0]['msg'])
            line = b'160' if row['allocation_scope'] == 'every-allocation' else b'159'
            assert message.startswith(b'Internal error (') and message.endswith(b'/src/tree_data_hash.c:'+line+b').')
            diag = [dict(code=6, msg=message.hex())]
    assert row['diagnostics'] == [dict(x, context_generation=2) for x in diag], 'wrong producer diagnostics'
    assert row.get('logs', []) == [dict(x, level=0, line=0) for x in diag], 'wrong producer logs'


def command_effect(case, fields, op, old, bound, row, nodes):
    event = fields[0]
    assert row['rc'] == STATUS.get(case, {}).get(op, 0), 'producer status'
    born = [n for g, n in nodes.items() if g not in old]
    expected = {'root': 1, 'term': 1, 'opaque': 1, 'dup': 1, 'list': 2, 'repeat-key': 1,
                'insert': int(event == 'insert' and int(fields[1]) not in bound),
                'validate': int(case == 'flags')}.get(event, 0)
    if event == 'new-path':
        expected = (2 if row['allocation_scope'] == 'every-allocation' else 0) if op == 6 else (
            0 if row['rc'] else len(fields[3].split('/')) if op == 8 and case == 'path' else 1)
    assert len(born) == expected, 'wrong producer allocation count'
    for n in born:
        source = 0
        if row['allocation_scope'] == 'every-allocation':
            if event == 'insert': source = 5
            if event == 'dup': source = bound[int(fields[2])]
        assert n['source'] == source and n['attempt'] == (0 if event == 'validate' else int(fields[1]))
    out = row['output_generation']
    target = bound[int(fields[1])] if event in ('unlink', 'free', 'change') else 0
    if event in ('root', 'term', 'opaque', 'list', 'repeat-key', 'new-path', 'dup') and out:
        n = nodes[out]
        assert out == born[0]['generation']
        if event == 'root':
            assert not n['parent'] and n['schema'] == encoded(fields[2])
        elif event == 'dup':
            source = old[bound[int(fields[2])]]
            assert n['parent'] == bound.get(int(fields[3]), 0)
            assert all(n[k] == source[k] for k in ('schema_identity', 'value', 'hash'))
        elif event == 'new-path':
            assert born[-1]['value'] == encoded(fields[4]), 'wrong canonical path value'
        elif event == 'opaque':
            assert n['parent'] == bound[int(fields[2])] and n['opaque_value'] == encoded(fields[4])
            assert n['opaque_name'] == encoded(fields[3])
        else:
            assert n['parent'] == bound[int(fields[2])] and n['schema'] == encoded(fields[3])
            if event == 'list':
                assert children(nodes, out) == [born[1]['generation']] and born[1]['key']
                assert born[1]['schema'] == encoded('k')
            assert born[-1]['value'] == encoded(fields[4]), 'wrong constructed value'
    if event == 'child':
        assert out == children(old, bound[int(fields[2])])[int(fields[3])]
    if event == 'validate' and case == 'flags':
        assert born[0]['value'] == encoded('D') and born[0]['schema'] == encoded('marker')
    if event in ('unlink', 'free'):
        assert old[target]['parent'] and nodes[target]['alive'] == (event == 'unlink'), 'wrong removal lifetime'
        p = old[target]['parent']
        assert children(nodes, p) == [g for g in children(old, p) if g != target]
        if event == 'unlink':
            n = nodes[target]
            assert (n['parent'], n['prev'], n['next']) == (0, target, 0)
    for g, n in nodes.items():
        if g <= 5: continue
        if g in old:
            assert n['alive'] == (old[g]['alive'] and not (event == 'free' and g == target)), 'unexpected retirement'
        if not n['alive']: continue
        if g in old and 'value' in n:
            value = encoded(fields[2]) if event == 'change' and g == target else old[g]['value']
            assert n['value'] == value, 'wrong replacement bytes'
        flags = 4 if 'schema' in n else 0
        if case == 'flags' and op >= 4:
            flags = int(g == 8 and op < 6)
        elif case == 'keys' and op >= 10:
            flags = 0
        elif n.get('nodetype') == 1 and not n['first']:
            flags |= 1
        assert n['flags'] == flags, 'wrong producer flags'
        if 'first' in n:
            chain = children(nodes, g)
            assert set(chain) == {x for x, child in nodes.items() if child.get('parent') == g}, 'missing child'
        if 'rb' in n:
            order = rb_order(n)
            assert order[0] == g and n['rb_root'] == n['rb_stored_root']
            x = g
            for member in order:
                assert x == member and nodes[x]['schema_identity'] == n['schema_identity'], 'RB run order'
                x = nodes[x]['next']
            assert not x or nodes[x].get('schema_identity') != n['schema_identity'], 'short RB run'
    owners = {g for g, n in nodes.items() if g > 5 and 'rb' in n}
    wanted = set()
    if case == 'remove' and op >= 5: wanted.add(10 if op == 5 else 11 if op < 9 else 9)
    if case == 'sort' and op >= 6:
        wanted.add(11 if op == 6 else 12)
        if op >= 12: wanted.add(16 if op == 12 else 18)
    if case == 'value' and op >= 5: wanted.add(9 if op == 9 else 10)
    if case == 'key-change' and op >= 4: wanted.add(7 if op < 9 else 9)
    assert owners == wanted, 'missing or misplaced RB metadata'


def phases(case, op, old, final, rows):
    from identity import table_records
    values = {g: n['value'] for g, n in old.items() if 'value' in n}
    hashes = {g: n['hash'] for g, n in old.items() if 'hash' in n}
    parents = {g: n['parent'] for g, n in old.items() if n['alive']}
    for g, n in final.items():
        if g not in old and 'value' in n: values[g] = n['value']
        if g not in old and n.get('nodetype') == 16: hashes[g] = 0
    previous_logs, moving, resizing = [], None, None
    active = False
    for r in rows:
        event = r['event']
        for _, table in table_records(r):
            storage(table)
        if 'nodes' not in r:
            if event == 'public.result': assert r['json'] == encoded(PRINT[case, op]), 'printer mismatch'
            continue
        nodes = {n['generation']: n for n in r['nodes']}
        g, src = r['node_generation'], r['source_generation']
        if (case, op) in ERROR_OPS:
            active |= event in ('node.free', 'lyd_insert_hash_add.after', 'new-path', 'repeat-key') and (case != 'path' or event != 'lyd_insert_hash_add.after')
        diagnostics(case, op, r, active)
        logs = r.get('logs', [])
        assert logs[:len(previous_logs)] == previous_logs, 'logger discontinuity'
        previous_logs = logs
        if event.startswith(('lyht_', '_lyht_', 'lyd_insert_hash_add.')):
            assert 'table' in r, 'missing helper table'
            t = r['table']
            assert t['present'] and t['identity'] == (3 if case == 'keys' and (op == 9 or op == 10 and nodes[10]['table'] == t) else 2)
            if case != 'cleanup':
                assert any(n.get('table') == t for n in nodes.values()), 'event table not owned'
            if event == 'lyht_resize.before':
                resizing = {x['occurrence']: (x['generation'], x['hash']) for x in t['chains']}
            if event == 'lyht_resize.after':
                assert resizing and all(resizing.get(x['occurrence']) == (x['generation'], x['hash']) for x in t['chains'])
                resizing = None
        if event == 'producer.value.after': values[g] = final[g]['value']
        if event == 'producer.hash.after': hashes[g] = final[g]['hash']
        if event == 'lyd_unlink_ignore_lyds.after':
            parents[g] = 0
            assert nodes[g]['prev'] == g and not nodes[g]['next']
        if event in ('lyd_insert_before_node.after', 'lyd_insert_after_node.after', 'lyd_insert_only_child.after'):
            parents[g] = src if event.startswith('lyd_insert_only') else nodes[src]['parent']
            if event.startswith('lyd_insert_before'): assert nodes[g]['next'] == src and nodes[src]['prev'] == g
            if event.startswith('lyd_insert_after'): assert nodes[g]['prev'] == src and nodes[src]['next'] == g
        if event == 'producer.rb.select':
            assert nodes[src]['rb'] == old[src]['rb'] and g in rb_order(nodes[src])
        if event == 'lyds_move_meta.before':
            owners = [n for n in nodes.values() if n['generation'] > 5 and 'rb' in n and
                      n['parent'] == nodes[g]['parent'] and n.get('schema') == nodes[g].get('schema')]
            assert len(owners) == 1
            moving, = owners
            if case != 'sort' or op != 12: rb_order(moving)
        if event == 'lyds_move_meta.after':
            assert moving and 'rb' not in nodes[moving['generation']]
            assert nodes[g]['rb'] == [dict(x, owner=g) for x in moving['rb']]
            assert all(nodes[g][k] == moving[k] for k in ('rb_root', 'rb_stored_root'))
            moving = None
        for x, n in nodes.items():
            if x <= 5 or not n['alive']: continue
            if x in values: assert n['value'] == values[x], 'value write out of order'
            if x in hashes: assert n['hash'] == hashes[x], 'hash write out of order'
            if x in parents: assert n['parent'] == parents[x], 'link write out of order'
        if event.startswith(('lyd_unlink_hash.', 'producer.hash.', 'lyd_insert_hash.')):
            for x, n in nodes.items():
                if x > 5 and 'first' in n: children(nodes, x)
    assert not moving and not resizing


def schedule(case, rows, hooks, events=True):
    from pathlib import Path
    from identity import requests, request_evidence
    script = read_script(Path(__file__).parent / 'cases/producer' / (case+'.calls'))
    req = requests(script)
    assert rows[-1]['operation'] == len(req)
    old = {n['generation']: n for n in rows[0]['nodes']}
    bound, visits, index = {}, [], 1
    for op, fields in enumerate(req, 1):
        block = []
        while index < len(rows) and rows[index]['operation'] == op:
            block.append(rows[index])
            index += 1
        assert block and block[-1]['event'] == fields[0], 'late or missing producer completion'
        row = block[-1]
        assert row['request'] == request_evidence(fields), 'changed producer fixture operands'
        if 'visits' in row: visits.append(row['visits'])
        actual = [(r['event'], r['node_generation'], r['source_generation'], r['rc'])
                  for r in block[:-1] if 'nodes' in r]
        # Both event builds explicitly announce generic table creation.
        observe = hooks or events and case == 'cleanup' and op == 1
        assert actual == (SCHEDULE[case].get(op, []) if observe else []), (case, op, 'producer event sequence', actual)
        nodes = {n['generation']: n for n in row['nodes']}
        command_effect(case, fields, op, old, bound, row, nodes)
        phases(case, op, old, nodes, block if hooks else [r for r in block if 'nodes' not in r])
        if not hooks:
            from identity import table_records
            for _, t in table_records(row): storage(t)
            diagnostics(case, op, row, (case, op) in ERROR_OPS)
        old, bound = nodes, {b['handle']: b['generation'] for b in row['bindings']}
    assert index == len(rows) and visits == VISITS.get(case, []), 'producer visits or extra event'
