# SPDX-License-Identifier: BSD-3-Clause
"""Independent contracts for the finite copy requests in cases/copy."""
import json

from identity import copy_contract, request_evidence, requests, table_records
from producer_contract import (add, before, call, children, insert, last, list_key,
                               register, remove, resize, storage, unlink)
from protocol import ANY_NODE_TYPES, encoded, messages, text


PRINT = {
    ('capacity', 22): (10, '{"m:c":{"p":"P","q":"Q","ll":["QQ=="]}}'),
    ('partial', 12): (6, '{"m:c":{"p":"P","q":"Q","ll":["KpfzBg==","QQ=="]}}'),
    ('suffix', 11): (1, '{"m:c":{"p":"P","q":"Q"}}'),
    ('order', 10): (7, '{"m:c":{"v":[4,1]}}'),
    ('keys', 8): (2, '{"m:l":[{"a":"A","b":"B","d":"D","e":"E"}]}'),
    ('keys', 9): (5, '{"m:l":[{"a":"A","b":"B","d":"D","e":"E","q":"Q","z":"Z"}]}'),
    ('parents', 13): (7, '{"m:c":{"l":[{"k":"K","q":"Q"}]}}'),
    ('late', 9): (4, '{"m:c":{"a":"A","z":"Z"}}'),
    ('adopt', 4): (1, '{"m:b":{"c":{"p":"P","q":"Q","r":"R","s":"S"},"u":"U"}}'),
    ('adopt', 10): (1, '{"m:b":"plain"}'),
    ('adopt', 17): (5, '{"m:b":""}'),
    ('adopt', 21): (7, '{"m:b":null}'),
    ('nested', 5): (2, '{"m:b":{"a":{"c":{"p":"P","q":"Q","r":"R","s":"S"}}}}'),
    ('payload', 9): (2, '{"m:a":{"c":{"p":"P","q":"Q","r":"R","s":"S"},"u":"p:x"}}'),
    ('payload', 10): (3, '{"m:a":{"m:c":{"p":"P","q":"Q","r":"R","s":"S"},"u":"p:x"}}'),
    ('payload', 11): (4, '{"m:a":{"m:c":{"p":"P","q":"Q","r":"R","s":"S"},"u":"p:x"}}'),
    ('prefix', 20): (7, '{"m:u":"plain"}'),
    ('prefix', 25): (9, '{"m:u":"p0:x/p1:x/p2:x/p3:x/p4:x/p5:x/p6:x/p7:x/p8:x/p9:x"}'),
}


def event(name, g=0, source=0, rc=0):
    return [(name, g, source, rc)]


def append_root(g, tail=0):
    inner = call('lyd_insert_after_node', g, tail) if tail else []
    return call('lyd_insert_node_last', g, body=inner) + register(g)


def allocate():
    return event('table.allocate')


def final(g, source):
    return event('dup.hash.final', g, source) + append_root(g)


def key_hash(g, key):
    return call('producer.hash', g, key) + register(g)


def add_block(parent, count, *, start=1, indexed=False, binary=False, partial=False, repeated=False):
    """Append a fresh child run. The first leaf-list instance has two records."""
    seq = []
    used, size = 0, 8
    for i in range(start, count+1):
        g = parent+i
        seq += last(g, parent, g-1 if i > 1 else 0)[:-2]
        body = []
        if not indexed and i == 4:
            body += allocate()
        failure = False
        for j in range(1 if i == 4 and not indexed else i, i+1):
            if not indexed and i < 4: break
            records = 1 + int(binary and j == 3 or repeated and j == 1)
            calls = []
            for k in range(records):
                if partial and j == 3 and k == 1:
                    calls += insert(rc=4)
                    failure = True
                    break
                used += 1
                grow = not indexed and used * 4 == size * 3
                calls += insert(resize(used) if grow else [])
                if grow: size *= 2
            body += add(parent+j, calls, 6 if failure else 0)
            if failure: break
        seq += register(g, body, 6 if failure else 0)
    return seq


def inner(g, src, count, **kw):
    return (allocate() + event('dup.table.initialized', g, src) +
            add_block(g, count, indexed=True, **kw) + final(g, src))


def release(old, root, detach):
    """Free in native order. Only payload roots require their own unlink."""
    n = old[root]
    result = unlink(root) if detach else []
    result += event('node.retiring', root)
    if n.get('table', {}).get('present'): result += event('table.retire')
    any_node = n.get('nodetype') in ANY_NODE_TYPES
    if 'first' in n:
        for c in children(old, root):
            result += release(old, c, any_node)
    if any_node: result += event('any.cleared', root)
    return result + event('node.free', root)


def schedule(case, op, fields, old, bound, count):
    """Use the preceding bindings and sequential instrumented allocation ordinals."""
    cmd = fields[0]
    g = len(old)+1
    if cmd in ('free', 'free-root'):
        return release(old, bound[int(fields[1])], cmd == 'free')
    if cmd == 'unlink':
        x = bound[int(fields[1])]
        body = remove(resize(3)) + remove() if x == 9 else remove()
        return unlink(x, body)
    if cmd == 'term':
        p = bound[int(fields[2])]
        if case == 'order' and op == 4: return before(g, old[p]['first'], move=True)
        if case in ('capacity', 'suffix', 'partial') and op == 6:
            # Backfill starts at the first child, stopping at the first error.
            return add_block(p, 4, start=4, binary=True, partial=case == 'partial')
        body = []
        if old[p]['table']['present']:
            body = add(g, insert(resize(6))) if op == 7 else add(g)
        return last(g, p, old[p]['tail'], body)
    if cmd == 'opaque' and int(fields[2]):
        return last(g, bound[int(fields[2])])
    if cmd == 'list':
        return list_key(g) + last(g, bound[int(fields[2])])
    if cmd in ('parse', 'parse-xml'):
        if case == 'keys':
            return (add_block(g, 4) + key_hash(g, g+4) + append_root(g) +
                    last(g+5, g, g+4, add(g+5)) + last(g+6, g, g+5, add(g+6, insert(resize(6)))))
        seq = append_root(g)
        if case == 'payload' and op == 2:
            seq += last(g+1, g) + add_block(g+1, 4) + last(g+6, g, g+1)
        if case == 'nested':
            seq += last(g+1, g) + last(g+2, g+1) + add_block(g+2, 4)
        if case == 'admission' and op == 2:
            seq += last(g+1, g) + add_block(g+1, count, repeated=True)
        if case == 'repeated-key' and op == 2:
            seq += list_key(g+1) + last(g+1, g) + last(g+3, g+1, g+2) + key_hash(g+1, g+3)
        if case == 'alias': seq += last(g+1, g)
        return seq
    if cmd == 'prefix-replace':
        dst, src = (bound[int(h)] for h in fields[1:])
        same = op == 5
        return (allocate() + event('prefix.compare', src, dst, 0 if same else 11) +
                ([] if same else call('prefix.replace', dst, src)))
    if cmd not in ('any-text', 'any-copy', 'dup', 'dup-to-context'): return []
    direct = cmd.startswith('any-')
    src = 0 if cmd == 'any-text' or fields[2] == '0' else bound[int(fields[2])]
    if direct or old[src].get('nodetype') in ANY_NODE_TYPES:
        dst = bound[int(fields[1])] if direct else g
        seq = []
        if direct:
            for c in children(old, dst): seq += release(old, c, True)
        first = old[src]['first'] if src else 0
        seq += event('any.cleared', dst, first)
        if case == 'adopt' and op == 3:
            seq += append_root(g) + add_block(g, 4) + append_root(g+5, g) + event('any.adopt', dst, g)
        if first:
            x = g if direct else g+1
            if case == 'nested':
                seq += event('any.cleared', x, old[first]['first'])
                seq += inner(x+1, old[first]['first'], 4) + append_root(x)
            elif case == 'admission':
                seq += inner(x, first, count, repeated=True)
            else:
                seq += inner(x, first, 4) + call('prefix.copy', x+5, old[first]['next']) + append_root(x+5, x)
        return seq if direct else seq + append_root(dst)
    parent = bound[int(fields[3])] if int(fields[3]) else 0
    if case == 'prefix': return call('prefix.copy', g, src) + append_root(g)
    if case == 'late': return before(g, old[parent]['first'])
    if case == 'order':
        if parent: return last(g, parent, old[parent]['tail'])
        return event('dup.table.initialized', g, src) + add_block(g, 2) + final(g, src)
    if case == 'keys':
        if parent: return []
        recursive = fields[4] == '1'
        seq = allocate() + event('dup.table.initialized', g, src) if recursive else []
        seq += add_block(g, 4, indexed=recursive) + key_hash(g, g+4)
        if recursive:
            seq += last(g+5, g, g+4, add(g+5)) + last(g+6, g, g+5, add(g+6))
        return seq + final(g, src)
    if case == 'parents':
        if fields[4] == '0': return []
        ancestor = old[src]['parent']
        seq = list_key(g) + final(g, ancestor)
        if not parent:
            parent = g+2
            seq += final(parent, old[ancestor]['parent'])
        seq += last(g, parent)
        if not old[src]['key']: seq += last(g+(3 if parent == g+2 else 2), g, g+1)
        return seq
    if fields[4] == '0': return final(g, src)
    return inner(g, src, len(children(old, src)), binary=True, partial=case == 'partial')


def nodes(row):
    return {n['generation']: n for n in row['nodes']}


def forest(state, roots):
    pending, seen = list(reversed(roots)), set()
    while pending:
        g = pending.pop()
        assert g not in seen and len(seen) < 4096, 'duplicate or excessive ownership'
        seen.add(g)
        yield g
        if 'first' in state[g]:
            pending.extend(reversed(children(state, g)))


def links(state, row):
    roots = []
    tables = set()
    for g, n in state.items():
        if not n['alive']: continue
        if not n['parent']:
            assert not n['next'] and n['prev'] == g, 'non-singleton root'
            roots.append(g)
        if n.get('table', {}).get('present'):
            tables.add(n['table']['identity'])
        if 'schema' not in n or g <= 5: continue
        parent = state.get(n['parent'], {})
        if parent and parent.get('nodetype') not in ANY_NODE_TYPES:
            assert row['schemas'][n['schema_identity']-1]['parent'] == parent['schema_identity']
        elif n['nodetype'] in ANY_NODE_TYPES or n['nodetype'] == 1:
            assert not row['schemas'][n['schema_identity']-1]['parent']
        if n['nodetype'] == 1:
            assert n['flags'] == (4 if n['first'] else 5), 'default propagation'
    assert set(forest(state, roots)) == {g for g, n in state.items() if n['alive']}
    assert tables == {t['identity'] for t in row['tables'] if t['alive']}, 'unowned live storage'


def payload_values(state, root, names, values):
    owned = list(forest(state, [root]))
    assert [text(state[x].get('schema') or state[x]['opaque_name']) for x in owned] == names
    assert [text(state[x].get('value') or state[x].get('opaque_value', ''))
            for x in owned if state[x].get('nodetype') in (4, 8, None)] == values
    return owned


def admission_values(state, root, values):
    owned = payload_values(state, root, ['a', 'c'] + ['ll'] * len(values), values)
    assert [state[x]['nodetype'] for x in owned] == [96, 1] + [8] * len(values)
    assert all(state[x]['context_generation'] == 2 for x in owned)
    assert state[root]['value'] is None and not state[root]['hints']
    assert state[owned[1]]['table']['used'] == len(values)+1


def setup_parse(case, op, fields, state, root, values):
    n = state[root]
    if case == 'admission' and op == 2:
        admission_values(state, root, values)
    elif case == 'repeated-key' and op == 2:
        _, parent, a, b = payload_values(state, root, list('aikk'), ['A', 'B'])
        assert n['nodetype'] == 96 and state[parent]['nodetype'] == 16
        assert state[a]['key'] and state[b]['key'] and state[a]['schema_identity'] == state[b]['schema_identity']
    elif case == 'alias':
        _, x = payload_values(state, root, ['c', 'b'], [])
        assert state[x]['nodetype'] == 32 and state[x]['value'] == encoded('text')
    elif case == 'nested':
        owned = payload_values(state, root, list('bacpqrs'), list('PQRS'))
        assert [state[x]['nodetype'] for x in owned] == [32, 96, 1, 4, 4, 4, 4]
    elif case == 'payload' and op == 2:
        owned = payload_values(state, root, list('acpqrsu'), [*'PQRS', 'p:x'])
        assert state[owned[-1]]['prefixes'] == [dict(prefix=k, uri=encoded('urn:m')) for k in (None, encoded('p'))]
    elif case == 'keys':
        owned = payload_values(state, root, list('labdeqz'), list('ABDEQZ'))
        assert [state[x]['key'] for x in owned] == [False]+[True]*4+[False]*2
    elif case == 'prefix':
        assert n['opaque_name'] == encoded('u') and n['opaque_module'] == encoded('urn:m')
        assert n['opaque_value'] == encoded(fields[2].split('>', 1)[1].split('<', 1)[0])
        if op in (26, 27):
            assert n['prefixes'][-1] == dict(prefix=encoded('p'), uri=encoded('urn:missing'))
    elif case in ('adopt', 'bytes'):
        value = json.loads(fields[2])['m:b']
        assert not n['first'] and n['nodetype'] == 32
        assert (n['value'], n['hints']) == ((None, 64) if value is None else (encoded(value), 17))
    else:
        assert fields[2] == '{"m:a":{}}' and n['nodetype'] == 96 and not n['first'] and n['value'] is None


def effects(case, fields, previous, row, values):
    cmd, op = fields[0], row['operation']
    old, state = nodes(previous), nodes(row)
    bound = {b['handle']: b['generation'] for b in previous['bindings']}
    out = row['output_generation']
    born = state.keys() - old.keys()
    expected = set()
    dead = set()
    mutable = {}
    links(state, row)
    def allow(g, *keys):
        mutable.setdefault(g, set()).update(keys)
    def change_parent(g):
        allow(g, 'first', 'tail', 'table', 'flags')
        for c in children(old, g): allow(c, 'next', 'prev')

    if cmd in ('free', 'free-root'):
        dead.update(forest(old, [bound[int(fields[1])]]))
    elif cmd == 'prefix-replace':
        allow(bound[int(fields[1])], 'opaque_value', 'hints', 'prefix_format', 'prefix_bound', 'prefixes')
    elif cmd in ('any-text', 'any-copy'):
        g = bound[int(fields[1])]
        allow(g, 'first', 'tail', 'value', 'hints')
        dead.update(forest(old, children(old, g)))
        expected.update(forest(state, children(state, g)))
        if cmd == 'any-text':
            assert not state[g]['hints'] and row['visits'] == 1
            if (case, op) == ('adopt', 3):
                assert fields[2] == '{"m:c":{"p":"P","q":"Q","r":"R","s":"S"},"m:u":"U"}'
                payload_values(state, g, list('bcpqrsu'), [*'PQRS', 'U'])
            else:
                assert not expected and state[g]['value'] == encoded(fields[2]), 'wrong text fallback'
        else:
            src = int(fields[2])
            visits = 1
            if src:
                # The finite profile maps each schema node in its own context.
                visits += sum(1 + int('schema' in old[x]) for x in forest(old, [bound[src]]))
            assert row['visits'] == visits, 'wrong any admission work'
            if case == 'admission': admission_values(state, g, values)
    elif cmd == 'unlink':
        g = bound[int(fields[1])]
        p = old[g]['parent']
        change_parent(p)
        allow(g, 'parent')
        assert children(state, p) == [c for c in children(old, p) if c != g] and not state[g]['parent']
    elif cmd in ('root', 'term', 'list', 'parse', 'parse-xml', 'opaque', 'opaque-invalid-xml'):
        assert out in born and state[out]['alive'], 'missing fresh setup output'
        expected.update(forest(state, [out]))
        parent = bound[int(fields[2])] if cmd in ('term', 'list', 'opaque') and int(fields[2]) else 0
        assert state[out]['parent'] == parent
        if parent:
            change_parent(parent)
            prior = children(old, parent)
            reverse = case == 'order' and op == 4
            assert children(state, parent) == ([out]+prior if reverse else prior+[out])
            if reverse: allow(prior[0], 'metadata', 'rb', 'rb_root', 'rb_stored_root')
        if cmd in ('parse', 'parse-xml'):
            setup_parse(case, op, fields, state, out, values)
        elif cmd == 'list':
            payload_values(state, out, ['l', 'k'], ['K'])
        else:
            assert len(expected) == 1
            if cmd == 'term':
                assert state[out]['schema'] == encoded(fields[3]) and state[out]['value'] == encoded(fields[4])
            if cmd == 'root': assert state[out]['schema'] == encoded(fields[2])
    elif cmd in ('dup', 'dup-to-context'):
        # identity.copy_contract has independently paired every live copy.
        expected = {g for g in born if state[g]['alive']}
        parent = int(fields[3])
        if parent and born:
            p = bound[parent]
            change_parent(p)
            prior = children(old, p)
            added, = [g for g in born if state[g]['parent'] == p]
            assert children(state, p) == ([added]+prior if case == 'late' else prior+[added])
    attempt = 0 if cmd in ('any-copy', 'any-text') else int(fields[1]) if born else 0
    assert all(state[x]['attempt'] == attempt for x in born), 'wrong allocation attempt'
    assert born == expected and all(state[x]['alive'] for x in born), 'wrong birth set'
    assert dead == {x for x in old if old[x]['alive'] and not state[x]['alive']}, 'wrong disposal set'
    for g, n in old.items():
        if g in dead: continue
        excluded = mutable.get(g, set())
        if cmd == 'context': excluded = {'context'}
        assert all(state[g].get(k) == n.get(k) for k in (state[g].keys() | n.keys()) - excluded), (case, op, g, 'survivor changed')
    return dead


def channels(case, op, r, failed):
    if r['event'] == 'context':
        assert not r['diagnostics'] and r['logs']
        assert all(x == dict(level=2, code=-1, line=0, msg=x['msg']) for x in r['logs'])
        return
    if failed:
        assert case == 'partial' and op in (6, 8)
        assert len(r['diagnostics']) == 1 and 'msg' in r['diagnostics'][0]
        d, = r['diagnostics']
        line = '160' if r['allocation_scope'] == 'every-allocation' else '159'
        assert text(d['msg']).endswith('/src/tree_data_hash.c:'+line+').')
        assert messages([d]) == [dict(code=6, context_generation=2, msg=encoded('Internal error.'))]
        assert r['logs'] == [dict(code=6, level=0, line=0, msg=d['msg'])]
    else:
        assert not r['diagnostics'] and not r['logs'], (case, op, 'unexpected error channel')


def copies(fields, old, previous, row, state):
    if fields[0] not in ('dup', 'dup-to-context', 'any-copy') or fields[2] == '0': return {}
    pairs = {}
    bindings = {b['handle']: b for b in previous['bindings']}
    ctx = max(n.get('context_generation', 0) for n in state.values())
    copy_contract(row, fields, state, old, bindings, ctx, {}, False, pairs)
    schemas = {s['identity']: s for s in row['schemas']}
    for g, src in pairs.items():
        n, orig = state[g], old[src]
        assert n['hash'] == orig['hash'] and n.get('key') == orig.get('key')
        assert n['flags'] == (5 if n.get('nodetype') == 1 and not n['first'] else 4)
        assert n.get('value') == orig.get('value') and not n['metadata']
        a, b = n.get('schema_identity', 0), orig.get('schema_identity', 0)
        while a or b:
            assert a and b
            left, right = schemas[a], schemas[b]
            assert all(left[k] == right[k] for k in ('module', 'name', 'nodetype'))
            a, b = left['parent'], right['parent']
    return pairs


def check_storage(r, current, old, state, owner):
    event, g = r['event'], r['node_generation']
    for _, t in table_records(r): storage(t)
    if event == 'dup.table.initialized':
        t = current[g]['table']
        assert r.get('table') == (t if t['present'] else None), 'wrong initialized table'
    if event == 'table.allocate':
        new, = [n['table'] for x, n in state.items() if n.get('table', {}).get('present')
                 and not old.get(x, {}).get('table', {}).get('present')] or [None]
        if new:
            assert r['table']['identity'] == new['identity'] and not r['table']['used']
        else: assert 'table' not in r
    if event == 'lyd_insert_hash.after':
        t = current.get(current[g]['parent'], {}).get('table', {})
        assert r.get('table') == (t if t.get('present') else None)
    if event.startswith(('lyht_', '_lyht_', 'lyd_insert_hash_add.')):
        assert owner and r['table'] == current[owner]['table'] and r['table']['present'], 'wrong helper table'


def history(case, op, block, want):
    actual = [(r['event'], r['node_generation'], r['source_generation'], r['rc'])
              for r in block[:-1] if 'nodes' in r]
    assert actual == want, (case, op, 'primitive history', actual, want)


def deletion_controls(case, script, rows):
    """Remove each callback in turn from its operation, including helper failures."""
    start = 1
    count = 0
    for op, fields in enumerate(requests(script), 1):
        stop = start
        while stop < len(rows) and rows[stop]['operation'] == op: stop += 1
        block = rows[start:stop]
        bound = {b['handle']: b['generation'] for b in rows[start-1]['bindings']}
        want = schedule(case, op, fields, nodes(rows[start-1]), bound, 0)
        history(case, op, block, want)
        for i, r in enumerate(block[:-1]):
            if 'nodes' not in r: continue
            try:
                history(case, op, block[:i]+block[i+1:], want)
            except AssertionError:
                count += 1
            else:
                raise AssertionError((case, op, 'accepted missing callback', r['event']))
        start = stop
    return count


def phases(case, fields, previous, block, hooks, values):
    row = block[-1]
    op, cmd = row['operation'], fields[0]
    old, state = nodes(previous), nodes(row)
    bound = {b['handle']: b['generation'] for b in previous['bindings']}
    want = schedule(case, op, fields, old, bound, len(values)) if hooks else []
    history(case, op, block, want)
    dead = effects(case, fields, previous, row, values)
    pairs = copies(fields, old, previous, row, state)
    if cmd == 'print':
        handle, output = PRINT[case, op]
        assert fields == ['print', str(handle)] and old[bound[handle]]['alive']
        public, = [r for r in block if r['event'] == 'public.result']
        assert not public['rc'] and public['json'] == encoded(output), 'wrong printed bytes'
    owner = 0
    retired, cleared = set(), {}
    active_tables = {t['identity'] for t in previous['tables'] if t['alive']}
    failed = False
    retiring, key_hashes = [], {}
    for r in block:
        if 'nodes' not in r: continue
        event, g = r['event'], r['node_generation']
        current = nodes(r)
        if event == 'lyd_insert_hash_add.after' and r['rc'] == 6: failed = True
        if not hooks: failed = case == 'partial' and op in (6, 8)
        channels(case, op, r, failed)
        if event in ('lyd_insert_hash.before', 'lyd_unlink_hash.before'):
            owner = current[g]['parent']
        check_storage(r, current, old, state, owner)
        if event == 'node.retiring':
            retired.add(g)
            retiring.append(g)
        if event == 'node.free': assert retiring.pop() == g
        if event == 'table.allocate' and 'table' in r:
            active_tables.add(r['table']['identity'])
        if hooks:
            assert {x for x, n in current.items() if not n['alive'] and old.get(x, {}).get('alive')} == retired
            assert active_tables == {t['identity'] for t in r['tables'] if t['alive']}, 'wrong retirement boundary'
        if event == 'table.retire':
            t = old[retiring[-1]]['table']
            assert r['table'] == t
            active_tables.remove(t['identity'])
        if event == 'any.cleared':
            direct = cmd in ('any-text', 'any-copy') and g == bound[int(fields[1])]
            src = bound[int(fields[2])] if direct and cmd == 'any-copy' and int(fields[2]) else 0
            operand = old.get(src or pairs.get(g), {})
            value = encoded(fields[2]) if direct and cmd == 'any-text' else operand.get('value')
            assert (r['input_generation'], r['source_generation'], r['input_value'], r['input_hints']) == (
                src, operand.get('first', 0), value, operand.get('hints', 0)), 'wrong any input'
            cleared[g] = old.get(g, {}).get('hints', 0)
        if event == 'producer.hash.before':
            assert current[g]['hash'] == key_hashes.get(g, 0) and current[g]['tail'] == r['source_generation']
        if event == 'producer.hash.after':
            key_hashes[g] = current[g]['hash']
            if case == 'repeated-key' and r['source_generation'] != state[g]['tail']:
                assert key_hashes[g] == 1881426204  # single physical key A
            else:
                assert key_hashes[g] == state[g]['hash'] != 0
        if event == 'dup.hash.final':
            c = children(current, g)
            if case == 'parents':
                assert c == ([g+1] if current[g]['nodetype'] == 16 else [])
                assert not current[g]['table']['present']
            else:
                assert c == children(state, g) and current[g]['table'] == state[g]['table']
        if event == 'lyd_unlink_ignore_lyds.after':
            assert current[g]['prev'] == g and not current[g]['parent'] and not current[g]['next']
        if event == 'lyd_insert_after_node.after':
            assert current[g]['prev'] == r['source_generation'] and current[r['source_generation']]['next'] == g
        if event == 'lyd_insert_before_node.after':
            assert current[g]['next'] == r['source_generation'] and current[r['source_generation']]['prev'] == g
        if event == 'lyd_insert_only_child.after':
            assert current[g]['parent'] == r['source_generation'] and current[g]['prev'] == g
        if event == 'lyd_insert_node_last.before': cleared.pop(g, None)
        if event == cmd: cleared.clear()
        for x, n in current.items():
            assert x in state and n['attempt'] == state[x]['attempt']
            if not n['alive'] or n.get('current'): continue
            if x in cleared:
                assert not n['first'] and not n['tail'] and n['value'] is None and n['hints'] == cleared[x]
            if n.get('nodetype') in (4, 8):
                assert n['value'] == (old[x] if x in old else state[x])['value'], 'wrong intermediate terminal'
                assert n['hash'] == (old[x] if x in old else state[x])['hash']
            if x in old and x not in dead and old[x].get('nodetype') in ANY_NODE_TYPES:
                if not (cmd.startswith('any-') and x == bound[int(fields[1])]) and cmd != 'context':
                    assert n == old[x], 'unexpected payload change'
    assert not retiring and (not hooks or retired == dead)


def check(case, script, rows, hooks, values=()):
    req = requests(script)
    assert rows[-1]['operation'] == len(req)
    start = 1
    for op, fields in enumerate(req, 1):
        stop = start
        while stop < len(rows) and rows[stop]['operation'] == op: stop += 1
        block = rows[start:stop]
        assert block and block[-1]['event'] == fields[0] and block[-1]['request'] == request_evidence(fields)
        rc = 5 if case == 'partial' and op in (7, 11) or case == 'capacity' and op == 19 else 0
        assert block[-1]['rc'] == rc, (case, op, 'wrong outer verdict')
        phases(case, fields, rows[start-1], block, hooks, values)
        start = stop
    assert start == len(rows)


# Each last request has one deliberately established reason for refusal.
REFUSALS = (
    ('duplicate repeated key', 'dup 4 1 0 0'),
    ('map repeated key', 'dup-to-context 4 1 0 1'),
    ('copy repeated key', 'any-copy 2 1'),
    ('same handle', 'any-copy 1 1'),
    ('opaque source', 'any-copy 1 2'),
    ('out of range', 'any-copy 1 4096'),
    ('same allocation', 'any-copy 2 3'),
    ('opaque text target', 'any-text 1 text'),
    ('opaque clear target', 'any-copy 1 0'),
    ('self replacement', 'prefix-replace 1 1'),
    ('different names', 'prefix-replace 1 2'),
    ('different contexts', 'prefix-replace 1 2'),
    ('missing XML bindings', 'prefix-replace 1 2'),
    ('compiled source', 'prefix-replace 1 2'),
    ('nonempty source', 'prefix-replace 1 2'),
    ('attached source', 'prefix-replace 1 3'),
    ('missing mapped schema', 'dup-to-context 7 3 4 0'),
)


def refusal(index, last, prefix, rows, hooks):
    label, command = REFUSALS[index-1]
    assert command == last, label
    case = 'repeated-key' if index <= 3 else 'alias' if index == 7 else 'late' if index == 17 else 'setup'
    check(case, prefix, rows, hooks)
    state = nodes(rows[-1])
    handles = {b['handle']: state[b['generation']] for b in rows[-1]['bindings']}
    a, b = handles[1], handles.get(2)
    assert a['context_generation'] == 2, label
    if index <= 6:
        assert a['nodetype'] == 96 and bool(a['first']) == (index <= 3)
        if index == 3: assert b['nodetype'] == 96 and not b['first']
        if index == 5: assert 'opaque_name' in b
    elif index == 7:
        assert b['generation'] == handles[3]['generation'] == a['first'] and b['nodetype'] == 32
    elif index == 17:
        assert [state[x]['schema'] for x in children(state, handles[4]['generation'])] == [encoded('a'), encoded('z')]
        assert handles[3]['schema'] == encoded('b') and handles[4]['context_generation'] == 3
        assert 'leaf b ' not in requests(prefix)[4][1]
    else:
        assert a['opaque_name'] == encoded('u') and not a['parent'] and not a['first']
        if index in (11, 12, 13, 15, 16):
            assert b['opaque_name'] == encoded('v' if index == 11 else 'u')
            assert b['context_generation'] == (3 if index == 12 else 2)
            if index == 13: assert b['prefix_format'] == 3 and not b['prefix_bound']
            if index in (15, 16): assert b['first'] == handles[3]['generation']
        if index == 14: assert b['nodetype'] == 1
