# SPDX-License-Identifier: BSD-3-Clause
"""Existing-parent parsing, metadata targets and native cleanup order."""
import json
from collections import Counter
from drivers import native_run
from identity import completion, validate, requests, request_contract, request_evidence
from producer_contract import (children, storage, rb_order, call, register, insert, remove, resize, add,
                               last, before, after, metadata, select, unlink, retire)
from protocol import COMMANDS, encoded, messages
from transport import replay_rows, split_refusal

ANNOTATED = '{"m:c":{"p":"P","v":[2,4,6],"@v":[{"m:tag":"one"},{"m:tag":"two"},null]}}'
REST = '{"m:r":{"a":"A","v":[2,4,6,8,9]}}'
SURVIVORS = '{"m:r":{"a":"A","v":[2,4,6,8]}}'
UNCHANGED = '{"m:r":{"a":"A","a2":"Q","v":[4,8]}}'
NETCONF = 'urn:ietf:params:xml:ns:netconf:base:1.0'
REPLY_CHILDREN = {'netconf': (), 'netconf-opaque': (), 'netconf-ok': ('ok',), 'netconf-error': ('rpc-error',)}
ERROR_FIELDS = {'error-type': 'application', 'error-tag': 'operation-failed',
                'error-severity': 'error', 'error-info': ''}
# Public JSON, occupied records and destination visits. A missing visit
# count denotes a fresh parse with no existing destination.
EXPECTED = {
    'json': ('{"m:r":{"a":"A","v":[1,2,4,6,6,8,9]}}', 9, 3),
    'xml': ('{"m:r":{"a":"A","a2":"Q","v":[1,2,4,6,6,8,9]}}', 10, 37),
    'rest-json': (REST, 7, 3), 'rest-xml': (REST, 7, 3),
    'netconf': ('{"m:r":{"a":"A","a2":"Q","v":[4,8],"o":"O"}}', 6, 37),
    'netconf-opaque': ('{"m:r":{"a":"A","a2":"Q","v":[4,8],"extra":"x"}}', 5, 37),
    'netconf-ok': (UNCHANGED, 5, 37), 'netconf-error': (UNCHANGED, 5, 37),
    'ordered': ('{"m:c":{"p":"P","v":[4,3,2,1]}}', 6, None),
    'opaque': ('{"m:c":{"p":"P","v":[2,4,8],"u":["A","B"],"w":"W"}}', 5, None),
    'forward': (ANNOTATED, 5, None), 'backward': (ANNOTATED, 5, None),
    'partial': ('{"m:c":{"p":"P","q":"Q","ll":["KpfzBg=="],"z":"Z","@z":{"m:tag":"end"}}}', 3, None),
    'fail-json': (SURVIVORS, 6, 3), 'fail-rest': (SURVIVORS, 6, 3),
    'fail-xml': ('{"m:r":{"a":"A"}}', 1, 3), 'key': (None, 6, 45), 'key-pattern': (None, 5, 45),
}


# The five bootstrap allocations precede every fixture. The helpers below
# expand each native call to both phases, even inside resize and cleanup.
MODES = {'json': 1, 'xml': 2, 'rest-json': 3, 'rest-xml': 4, **dict.fromkeys(REPLY_CHILDREN, 5),
         'fail-json': 1, 'fail-xml': 2, 'fail-rest': 3, 'key': 6, 'key-pattern': 6}


def build(first, *order):
    events = [('table.allocate', 0, 0, 0)]
    for g in order:
        events += add(g, insert() * (2 if g == first else 1))
    return events


def placeholder(g, tail=0):
    return last(g, 6, tail) + last(g+1, g)


def release(g):
    return unlink(g) + retire(g)[:1] + retire(g+1) + retire(g)[1:]


def schedule(case):
    grow = insert(resize(6))
    promote = remove() + insert()
    duplicate = insert(rc=4)
    if case == 'key-pattern':
        return [('node.free', 12, 0, 7)]
    if case == 'key':
        return (last(12, 10, 11) + call('producer.hash', 10, 12) +
                register(10, add(10, grow + duplicate, 6), 6))
    if case == 'netconf':
        return last(12, 6, 10, add(12, grow))
    if case == 'netconf-opaque':
        return last(12, 6, 10)
    if case == 'netconf-ok':
        return last(12, 11)
    if case == 'netconf-error':
        return (last(12, 11) + last(13, 12) + last(14, 12, 13) + last(15, 12, 14) +
                last(16, 12, 15) + last(17, 16))
    if case == 'json':
        return (last(8, 6, 7) + after(9, 8) + before(10, 8, build(10, 7, 10, 8, 9), True) +
                after(11, 8, add(11, grow)) + after(12, 9, add(12)) +
                before(13, 10, add(13, insert()+promote), True) + after(14, 11, add(14)))
    if case == 'xml':
        return (before(11, 9, add(11, grow+promote), True) + after(12, 9, add(12)) +
                after(13, 10, add(13)) + before(14, 11, add(14, insert()+promote), True) + after(15, 12, add(15)))
    if case.startswith('rest-'):
        start = last(9, 6, 7) + after(10, 9)
        if case == 'rest-json':
            return (start + after(11, 9, build(9, 7, 9, 11, 10)) + before(12, 9, add(12, grow+promote), True)
                    + after(13, 10, add(13)))
        return (start + after(11, 10, build(9, 7, 9, 10, 11)) + after(12, 9, add(12, grow)) +
                before(13, 9, add(13, insert()+promote), True))
    if case.startswith('fail-'):
        q = 9 if case == 'fail-rest' else 8
        a, b, c, d, e = range(q+1, q+6)
        events = (last(q, 6, 7) + last(a, 6, q) + after(b, a, build(a, 7, q, a, b)) +
                  before(c, a, add(c, grow+promote), True) + after(d, a, add(d)) +
                  before(e, c, add(e, insert()+promote), True))
        events += select(e, e) + metadata(c) + unlink(e, remove()+promote) + retire(e)
        if case == 'fail-xml':
            events += (select(d, c) + unlink(d, remove()) + retire(d) +
                       select(c, c) + metadata(a) + unlink(c, remove()+promote) + retire(c) +
                       select(b, a) + unlink(b, remove()) + retire(b) +
                       select(a, a) + unlink(a, remove(resize(3))+remove()) + retire(a))
        return events + unlink(q, remove()) + retire(q)
    root = last(6, 0)
    if case in ('ordered', 'backward'):
        events = root + last(7, 6) + last(8, 6, 7) + last(9, 6, 8) + last(10, 6, 9, build(8, 7, 8, 9, 10))
        return events + (last(11, 6, 10, add(11, grow)) if case == 'ordered' else [])
    if case == 'forward':
        return (root + placeholder(7) + placeholder(9, 7) + last(11, 6, 9) + last(12, 6, 11) +
                last(13, 6, 12) + last(14, 6, 13, build(12, 11, 12, 13, 14)) + release(7) + release(9))
    if case == 'partial':
        body = build(None, 9, 10) + add(11, insert()+duplicate, 6)
        return (root + placeholder(7) + last(9, 6, 7) + last(10, 6, 9) + last(11, 6, 10) +
                call('lyd_insert_node_last', 12, 6, call('lyd_insert_after_node', 12, 11)) +
                register(12, body, 6) + release(7))
    assert case == 'opaque'
    return (root + last(7, 6) + last(8, 6, 7) + unlink(9) + after(9, 7) + before(10, 7) +
            before(11, 7) + after(12, 11) + before(13, 11, build(13, 10, 13, 11, 12), True))


def call_history(case, trace, hooks):
    expected = schedule(case) if hooks else []
    actual = [(r['event'], r['node_generation'], r['source_generation'], r['rc']) for r in trace]
    assert len(actual) == len(expected), (case, len(actual), len(expected))
    for index, (seen, want) in enumerate(zip(actual, expected)):
        assert seen == want, (case, index, seen, want)


def channels(case, row, phase):
    errors = []
    if case == 'key-pattern':
        errors.append((7, 2, 1, 'Unsatisfied pattern - "B" does not match "A".', {'path': encoded("/m:c/l[k='A']/k")}))
    if case.startswith('fail-') and phase:
        errors.append((7, 1, 1, 'Node "bad" not found as a child of "r" node.', {'path': encoded('/m:r')}))
    if case in ('key', 'partial') and phase:
        errors.append((6, 2, 0, 'Internal error.', {}))
    if case == 'key' and phase == 2:
        errors += [(7, 2, 1, 'Missing the operation node.', {}),
                   (3, 2, 0, 'Cannot free a list key "k", free the list instance instead.', {})]
    assert messages(row['diagnostics']) == [dict(code=c, context_generation=ctx, msg=encoded(m), **extra)
                                            for c, ctx, _, m, extra in errors], (case, row['event'], 'diagnostics')
    assert messages(row['logs']) == [dict(code=c, level=0, line=line, msg=encoded(m), **extra)
                                    for c, _, line, m, extra in errors], (case, row['event'], 'logs')


def opaque_bytes(n, name, value, xml=False, bound=False):
    assert n['opaque_name'] == encoded(name) and n['opaque_value'] == encoded(value)
    assert n['opaque_module'] == encoded('urn:m' if xml else 'm')
    assert n['opaque_prefix'] == (encoded('m') if not xml and name in ('tag', 'input') else None)
    assert n['prefix_format'] == (3 if xml else 4) and n['prefix_bound'] == bound
    assert n.get('prefixes') == ([dict(prefix=None, uri=encoded('urn:m'))] if bound else None)


def reply_bytes(n, name, bound):
    module = encoded('urn:detail' if name == 'detail' else NETCONF)
    value = 'reason' if name == 'detail' else ERROR_FIELDS.get(name, '')
    assert n['opaque_name'] == encoded(name) and n['opaque_module'] == module
    assert n['opaque_value'] == encoded(value if bound else '') and n['opaque_prefix'] is None
    assert n['prefix_format'] == 3 and n['prefix_bound'] == bound
    assert n.get('prefixes') == ([dict(prefix=None, uri=module)] if bound else None)


def reply_tree(case, nodes, root):
    # Discovery order differs between builds. Follow physical edges.
    groups = {'rpc-reply': REPLY_CHILDREN[case], 'rpc-error': ERROR_FIELDS, 'error-info': ('detail',)}
    pending = [(root, 'rpc-reply')]
    while pending:
        g, name = pending.pop()
        reply_bytes(nodes[g], name, name not in ('rpc-reply', 'ok'))
        pending.extend(zip(children(nodes, g), groups.get(name, ()), strict=True))


def storage_history(row, previous):
    current = {}
    owners = {}
    for n in row['nodes']:
        t = n.get('table', {})
        if not t.get('present'):
            continue
        storage(t)
        owners[t['identity']] = t
        if row['allocation_scope'] == 'every-allocation':
            assert t['continuity'] == 'observed'
        if t['continuity'] == 'observed':
            for x in t['chains']:
                key = (t['identity'], x['generation'], x['hash'])
                if key in previous:
                    assert previous[key] == x['occurrence'], 'lost retained occurrence'
                current[key] = x['occurrence']
    event = row['event']
    has_table = event.startswith(('lyht_', '_lyht_', 'lyd_insert_hash_add.')) or event == 'table.allocate'
    if event == 'lyd_insert_hash.after':
        parent = row['nodes'][row['node_generation']-1]['parent']
        has_table = bool(parent and row['nodes'][parent-1].get('table', {}).get('present'))
    assert ('table' in row) == has_table, ('event table', event)
    if has_table:
        t = row['table']
        storage(t)
        if event == 'table.allocate':
            assert not t['used'] and t['identity'] not in owners
        else:
            assert row['nodes'][5]['table'] == t, 'different event storage'
    return current


def registered(case, nodes, root, previous):
    """Check the complete multiset at stable insertion and removal points."""
    table = nodes[root]['table']
    kids = children(nodes, root)
    if MODES.get(case) == 6:
        # The old hash and schema records remain after the new full hash
        # is inserted. The duplicate schema insertion fails.
        old = previous['nodes'][root-1]['table']
        expected = Counter((x['generation'], x['hash']) for x in old['chains'])
        parent = kids[-1]
        if nodes[parent]['hash'] != previous['nodes'][parent-1]['hash']:
            expected[parent, nodes[parent]['hash']] += 1
    else:
        compiled = [g for g in kids if 'schema' in nodes[g]]
        if not table['present']:
            assert len(compiled) < 4
            return
        # The partial build stops on the binary leaf-list schema record.
        if case == 'partial':
            compiled = compiled[:3]
        expected = Counter((g, nodes[g]['hash']) for g in compiled)
        first = next((g for g in compiled if nodes[g]['schema'] == encoded('v')), None)
        if first:
            expected[first, 3096147493] += 1
    assert Counter((x['generation'], x['hash']) for x in table['chains']) == expected, 'wrong registrations'


def phases(case, trace, previous):
    retained = storage_history(previous, {})
    resizing = None
    phase = 0
    links = {}
    xml_values = set()
    if case in REPLY_CHILDREN:
        # The instrumented driver assigns generations at allocation.
        reply_names = ('rpc-reply', *REPLY_CHILDREN[case], *ERROR_FIELDS, 'detail')
    tagged = set()
    rehashed = False
    for r in trace:
        event, g = r['event'], r['node_generation']
        nodes = {n['generation']: n for n in r['nodes']}
        if event == 'producer.rb.select' or event == 'lyd_insert_hash_add.after' and r['rc']:
            phase = 1
        if event in COMMANDS:
            phase = 2
        else:
            assert not r['output_handle'] and not r['output_generation'] and r['bindings'] == previous['bindings']
        channels(case, r, phase)
        retained = storage_history(r, retained)
        if case == 'key-pattern':
            assert r['nodes'][:previous['node_count']] == previous['nodes'] and r['tables'] == previous['tables']
            assert r['node_count'] == previous['node_count'] + (r['allocation_scope'] == 'every-allocation')
            assert all(not n['alive'] for n in r['nodes'][previous['node_count']:])
        if event == 'lyht_resize.before':
            assert resizing is None
            resizing = retained
        elif resizing is not None:
            # Reinsertions temporarily empty the table. Preserve the old
            # occurrence identities through the whole resize.
            assert retained.items() <= resizing.items(), 'changed resize occurrence'
            if event == 'lyht_resize.after':
                assert retained == resizing
                resizing = None
        if case == 'key':
            if event in ('producer.hash.before', 'producer.hash.after'):
                assert children(nodes, 10) == [11, 12]
                assert all(nodes[k]['key'] for k in (11, 12))
                assert [nodes[k]['value'] for k in (11, 12)] == [encoded('A'), encoded('B')]
            if event in ('producer.hash.after', 'parse-op'):
                rehashed = True
            assert nodes[10]['hash'] == (807157149 if rehashed else previous['nodes'][9]['hash'])
        if event == 'lyd_unlink_ignore_lyds.before' and case in ('forward', 'partial'):
            tagged.add(12 if g == 7 else 13)
        for n in nodes.values():
            if 'rb_root' in n:
                rb_order(n)
            if n['creation_operation'] != r['operation'] or not n['alive']:
                continue
            if event not in COMMANDS:
                want = [encoded('lyds_tree')] if 'rb_root' in n else []
                if n['generation'] in tagged:
                    want.append(encoded('tag'))
                assert n['metadata'] == want, 'wrong annotation phase'
            if 'opaque_name' in n:
                assert n['flags'] == 0
                if case == 'opaque' and event not in COMMANDS:
                    # The XML parser links each opaque element before
                    # reading its text and binding its prefix inventory.
                    k = n['generation']
                    name, value = {7: ('u', 'A'), 8: ('w', 'W'), 9: ('u', 'B')}[k]
                    bound = k in xml_values
                    opaque_bytes(n, name, value if bound else '', True, bound)
                if case in REPLY_CHILDREN and event not in COMMANDS:
                    k = n['generation']
                    if case == 'netconf-opaque' and k == 12:
                        opaque_bytes(n, 'extra', '', xml=True)
                    else:
                        reply_bytes(n, reply_names[k-11], k in xml_values)
                if case in ('rest-xml', 'rest-json', 'fail-rest'):
                    opaque_bytes(n, 'input', '', case == 'rest-xml')
                if case in ('partial', 'forward'):
                    if n['generation'] in (8, 10):
                        opaque_bytes(n, 'tag', 'end' if case == 'partial' else 'one' if n['generation'] == 8 else 'two')
                    else:
                        opaque_bytes(n, '@z' if case == 'partial' else '@v', '')
            elif n['nodetype'] != 1:
                assert n['flags'] == 4
        if event in COMMANDS:
            continue
        if case not in MODES:
            assert nodes[6]['flags'] == (5 if not nodes[6]['first'] else 4), 'default transition'
        if not g:
            continue
        n = nodes[g]
        if event == 'lyd_insert_hash.after':
            if case == 'opaque' and g in (7, 8, 9):
                xml_values.add(g)
            if REPLY_CHILDREN.get(case):
                owner = {12: 11, 17: 16}.get(g, 12)
                assert n['parent'] == owner and children(nodes, owner)[-1] == g
                # The next callback sees the completed leaf. error-info,
                # detail and rpc-error finish together before parse-op.
                if g in (13, 14, 15):
                    xml_values.add(g)
            elif case in ('forward', 'partial') and g in (8, 10) and 'opaque_name' in n:
                assert n['parent'] == g-1 and children(nodes, g-1) == [g]
            elif g != 6:
                assert n['parent'] == (10 if case == 'key' and g == 12 else 6)
        if event in ('node.retiring', 'node.free'):
            assert not n['alive']
        else:
            assert n['alive']
        if event.startswith('lyd_unlink_') and event != 'lyd_unlink_ignore_lyds.after':
            # Metadata resolution advances the owner's head before unlink.
            # The removed allocation still has its original neighbours.
            assert (n['parent'], n['prev'], n['next']) == links.get(g, (0, g, 0)), 'wrong linked removal'
        elif event == 'lyd_unlink_ignore_lyds.after':
            assert (n['parent'], n['prev'], n['next']) == (0, g, 0)
        if event in ('lyd_insert_hash.after', 'lyd_unlink_ignore_lyds.after'):
            kids = children(nodes, 6)
            registered(case, nodes, 6, previous)
            links = {i: (6, nodes[i]['prev'], nodes[i]['next']) for i in kids}
            vs = [i for i in kids if nodes[i].get('schema') == encoded('v')]
            owners = [i for i in vs if 'rb_root' in nodes[i]]
            if owners:
                assert owners == vs[:1] and rb_order(nodes[owners[0]]) == vs
                assert nodes[owners[0]]['rb_stored_root'] == nodes[owners[0]]['rb_root']
            if case not in ('forward', 'backward', 'ordered') and len(vs) > 1:
                assert owners
                values = [int(bytes.fromhex(nodes[i]['value'])) for i in vs]
                assert values == sorted(values)
    assert resizing is None


def setup(script, rows):
    bound = {}
    for r in rows:
        if r['operation'] and r['event'] not in COMMANDS:
            assert not r.get('logs') and not r.get('diagnostics'), 'unexpected setup diagnostic'
    for fields, row in zip(requests(script), (r for r in rows if r['event'] in COMMANDS), strict=True):
        event, g = fields[0], row['output_generation']
        nodes = {n['generation']: n for n in row['nodes']}
        assert event == row['event'] and not row['rc'] and not row['diagnostics'], ('failed setup', event)
        if event == 'context':
            assert row['logs'] == rows[0]['logs']
            assert all(not nodes[v]['context'] for v in bound.values() if v)
        else:
            assert not row['logs'], 'unexpected setup log'
        if event in ('root', 'term', 'list', 'opaque', 'child', 'parse'):
            assert g and nodes[g]['alive'] and nodes[g]['context']
            n = nodes[g]
            if event == 'root':
                assert n['schema'] == encoded(fields[2]) and not n['parent']
                assert n['nodetype'] == (256 if fields[2] == 'r' else 1)
            if event == 'parse':
                # Remote comparison guard. Bind each actual sibling run,
                # including the continuation beyond the indexed target.
                body = json.loads(fields[2])['m:c']
                assert n['schema'] == encoded('c') and not n['parent']
                kids = children(nodes, g)
                if 'p' in body:
                    assert [nodes[k]['value'] for k in kids] == list(map(encoded, body['p']))
                else:
                    for child, entry in zip(kids, body['j'], strict=True):
                        assert nodes[child]['schema'] == encoded('j')
                        assert [nodes[k]['schema'] for k in children(nodes, child)] == list(map(encoded, entry))
            if event in ('term', 'list', 'opaque'):
                assert n['parent'] == bound.get(int(fields[2]), 0)
                if n['parent']:
                    assert g in children(nodes, n['parent'])
                assert n.get('schema', n.get('opaque_name')) == encoded(fields[3])
                if event == 'list':
                    key, = children(nodes, g)
                    assert nodes[key]['key'] and nodes[key]['value'] == encoded(fields[4])
                else:
                    assert n.get('value', n.get('opaque_value')) == encoded(fields[4])
            if event == 'child':
                assert children(nodes, bound[int(fields[2])])[int(fields[3])] == g
        if event == 'free':
            assert not nodes[bound[int(fields[1])]]['alive']
        if event == 'U':
            target = bound[int(fields[1])]
            table = nodes[nodes[target]['parent']]['table']
            storage(table)
            assert table['used'] == 4 and all(x['generation'] != target for x in table['chains'])
            assert any(x['generation'] == nodes[target]['next'] and x['hash'] == 3096147493 for x in table['chains'])
        if event == 'record':
            owner, target = bound[int(fields[1])], bound[int(fields[2])]
            table = nodes[owner]['table']
            storage(table)
            winners = [x['generation'] for x in table['chains'] if x['hash'] == int(fields[3])]
            if nodes[target]['schema'] == encoded('v'):
                assert winners == [nodes[target]['prev'], target]
                assert rb_order(nodes[winners[0]]) == winners
            else:
                assert winners == [target] and nodes[target]['next']
        if event == 'parse-op':
            parent = bound[int(fields[2])]
            kids = children(nodes, parent)
            if 'v' in json.loads(fields[4]):
                assert [nodes[k]['value'] for k in kids] == [encoded(v) for v in ('2','4','8')]
                assert rb_order(nodes[kids[0]]) == kids
            else:
                container, = kids
                item, = children(nodes, container)
                key, = children(nodes, item)
                assert nodes[key]['key'] and nodes[key]['value'] == encoded('A')
        bound = {b['handle']: b['generation'] for b in row['bindings']}


def check(case, rows, hooks, script):
    completion(script, rows)
    req = requests(script)
    final, = (r for r in rows if r['event'] in ('parse', 'parse-xml', 'parse-op'))
    op = final['operation']
    fields = req[op-1]
    expected, used, visits = EXPECTED[case]
    assert final.get('visits') == visits
    assert final['rc'] == (7 if case.startswith('fail-') or MODES.get(case) == 6 else 0)
    assert [(r['rc'], r.get('json')) for r in rows if r['event'] == 'public.result'] == (
        [(0, encoded(expected))] if expected else [])
    prefix = '\n'.join(' '.join(f) for f in req[:op-1])
    earlier = [r for r in rows if r['operation'] < op]
    setup(prefix, earlier)
    for r in rows:
        if r['operation'] > op:
            assert r['rc'] == 0 and not r.get('logs') and not r.get('diagnostics')
    trace = [r for r in rows if r['operation'] == op]
    call_history(case, trace[:-1], hooks)
    phases(case, trace, earlier[-1])
    nodes = {n['generation']: n for n in final['nodes']}
    root = final['output_generation']
    if case in MODES:
        assert fields[0] == 'parse-op' and int(fields[3]) == MODES[case]
        assert bool(root) == (MODES[case] in (3, 4, 5))
        if case in REPLY_CHILDREN:
            reply_tree(case, nodes, root)
        root, = (b['generation'] for b in earlier[-1]['bindings'] if b['handle'] == int(fields[2]))
        assert final['parse_parent'] == root
        if MODES[case] == 6:
            keys = children(nodes, root)
            values = ['A'] if case == 'key-pattern' else ['A', 'B']
            assert [nodes[k]['value'] for k in keys] == list(map(encoded, values))
            assert all(nodes[k]['key'] for k in keys)
            root = nodes[root]['parent']
    else:
        assert fields[0] == ('parse-xml' if case == 'opaque' else 'parse')
    table = nodes[root]['table']
    assert table['used'] == used
    registered(case, nodes, root, earlier[-1])
    kids = children(nodes, root)
    vs = [g for g in kids if nodes[g].get('schema') == encoded('v')]
    if len(vs) > 1 and case not in ('forward', 'backward', 'ordered'):
        assert rb_order(nodes[vs[0]]) == vs
    for g in kids:
        n = nodes[g]
        want = ([encoded('tag')] if (case in ('forward', 'backward') and g in vs[:2]) or
                (case == 'partial' and g == kids[-1]) else [])
        assert n['metadata'] == ([encoded('lyds_tree')] if 'rb_root' in n else []) + want
    if case == 'partial':
        assert all(x['generation'] != kids[-1] for x in table['chains'])
    if case == 'opaque':
        for g, name, value in zip(kids[4:], 'uuw', 'ABW', strict=True):
            opaque_bytes(nodes[g], name, value, True, True)
    if case == 'netconf-opaque':
        extra, = kids[4:]
        opaque_bytes(nodes[extra], 'extra', 'x', xml=True, bound=True)
        assert not children(nodes, extra)
    if case in ('json', 'xml'):
        read, = (r for r in rows if r['event'] == 'read.schema')
        assert read['queried_parent'] == read['current_parent'] == root and read['winner'] == vs[0]
    for f in req[op:]:
        assert int(f[2] if f[0] == 'child' else f[1]) == int(fields[2] if visits else fields[1])


def rejects(fn, *args):
    try:
        fn(*args)
    except (AssertionError, KeyError, IndexError, ValueError):
        return
    raise AssertionError(('accepted altered parsing evidence', fn.__name__))


def xml_comments(script, rows, final):
    import identity
    # LF frames a physical request. Exercise LF and CRLF on decoded XML
    # against each native snapshot without changing the transport.
    fields = requests(script)[final['operation']-1]
    previous = next(r for r in reversed(rows) if r['operation'] < final['operation'])
    args = (final, {n['generation']: n for n in previous['nodes']},
            {b['handle']: b for b in previous['bindings']},
            {n['generation']: n for n in final['nodes']}, {s['identity']: s for s in final['schemas']})
    for newline in ('\n', '\r\n', '\r'):
        comment = '<!-- <fake:rpc-reply/>' + newline + 'second-line -->'
        xml = fields[4].replace('<ok/>', comment + '<ok/>')
        identity.parse_effect(fields[:4] + [comment + xml], *args)
        assert not identity.xml_content(comment)
        literal = '<!-- bad--body ' + newline + '-->'
        identity.parse_effect(fields[:4] + ['<?pi ' + literal + '?>' + xml], *args)
        cdata = '<![CDATA[' + literal + ']]>'
        assert identity.xml_content('<v>' + cdata + '</v>') == '<v>' + cdata + '</v>'
        for invalid in (literal, '<!--trailing--->', '<!--unfinished', cdata):
            rejects(identity.parse_effect, fields[:4] + [invalid + xml], *args)


def controls(case, script, rows, hooks):
    from copy import deepcopy
    final = next(r for r in rows if r['event'].startswith('parse'))
    if case in ('netconf-ok', 'rest-xml'):
        xml_comments(script, rows, final)
    def change(row, **fields):
        altered = list(rows)
        altered[rows.index(row)] = row | fields
        rejects(check, case, altered, hooks, script)
    for r in rows:
        if r['event'] in COMMANDS:
            change(r, rc=0 if r['rc'] else 1)
    if MODES.get(case) != 6:
        for value in (None, '', '00'):
            altered = deepcopy(rows)
            for r in altered:
                if r['event'] in ('print', 'public.result'):
                    r['rc'] = 1
                    if r['event'] == 'public.result' and value is not None:
                        if value: r['json'] = value
                        else: del r['json']
            rejects(check, case, altered, hooks, script)
    if final['diagnostics']:
        change(final, diagnostics=[d | dict(apptag='00') for d in final['diagnostics']])
        change(final, logs=[d | dict(path='00') for d in final['logs']])
    if case in ('json', 'key'):
        for directive in ('# reuse-free 2 self\n', '# reuse-table-next 1\n', '# reuse-next self\n'):
            bad = script + directive if case == 'key' else script.replace('parse-op', directive+'parse-op')
            rejects(validate, bad, rows)
    if case in ('rest-json', 'json'):
        changed = script.replace(' 1 3 {', ' 1 4 {').replace(' 1 1 {', ' 1 2 {')
        echo = request_evidence(requests(changed)[final['operation']-1])
        rejects(validate, changed, [r | dict(request=echo) if r['operation'] == final['operation'] else r for r in rows])
    if case in REPLY_CHILDREN:
        # Stop at parse-op so subsequent print snapshots cannot reject
        # these mutations on behalf of the envelope validator.
        prefix = script.removesuffix('print 1\n')
        def altered_reply(g, **updates):
            nodes = [n | updates if n['generation'] == g else n for n in final['nodes']]
            if updates.get('prefix_bound') is False:
                del nodes[g-1]['prefixes']
            rejects(validate, prefix, rows[:rows.index(final)] + [final | dict(nodes=nodes)])
        rpc = final['nodes'][final['parse_parent']-1]
        if case == 'netconf-opaque':
            altered_reply(rpc['tail'], prefix_bound=False)
            altered_reply(rpc['tail'], prefixes=[])
            nodes = deepcopy(final['nodes'])
            nodes[rpc['tail']-1]['opaque_value'] = encoded('changed')
            change(final, nodes=nodes)
        elif case == 'netconf':
            leaf = final['nodes'][rpc['first']-1]
            altered_reply(rpc['tail'], schema=leaf['schema'], schema_identity=leaf['schema_identity'])
        else:
            altered_reply(final['parse_parent'], flags=0)
            root = final['nodes'][final['output_generation']-1]
            altered_reply(root['first'], opaque_name=encoded('output'))
        if case == 'netconf-error':
            info = next(n for n in final['nodes'] if n.get('opaque_name') == encoded('error-info'))
            altered_reply(info['generation'], first=0, tail=0)
            nodes = deepcopy(final['nodes'])
            nodes[info['first']-1]['opaque_value'] = encoded('changed')
            change(final, nodes=nodes)
    trace = [r for r in rows if r['operation'] == final['operation'] and r is not final]
    if case == 'key-pattern':
        rejects(validate, script, rows[:-1] + [final | dict(diagnostics=[], logs=[])])
        nodes = deepcopy(final['nodes'])
        nodes[10]['value'] = encoded('B')
        rejects(validate, script, rows[:-1] + [final | dict(nodes=nodes)])
        if hooks:
            change(trace[0], rc=0)
    if not hooks:
        rejects(call_history, case, [dict(event='lyd_insert_hash.after', node_generation=6, source_generation=0, rc=0)], False)
        return
    for i, r in enumerate(trace):
        rejects(call_history, case, trace[:i]+trace[i+1:], True)
        if r['event'] in ('producer.hash.before', 'producer.rb.select', 'lyd_insert_hash_add.after'):
            change(r, node_generation=r['node_generation']+1)
    change(trace[0], output_generation=6)
    if case in ('key', 'partial'):
        change(next(r for r in trace if r['rc'] == 6), rc=0)
    if case.startswith('fail-'):
        change(next(r for r in trace if r['diagnostics']), diagnostics=[])
    if case == 'json':
        r = next(r for r in trace if r['event'] == 'lyd_insert_hash.after' and 'table' in r)
        altered = list(rows)
        altered[rows.index(r)] = {k: v for k, v in r.items() if k != 'table'}
        rejects(check, case, altered, hooks, script)
        table = deepcopy(r['table'])
        table['buckets'][table['chains'][0]['bucket']]['first'] = 0xffffffff
        change(r, table=table)
        nodes = deepcopy(final['nodes'])
        edge = nodes[12]['rb'][0]
        edge['left'] = edge['node']
        change(final, nodes=nodes)
        r = next(r for r in trace if r['event'] == 'lyht_resize.after')
        # A coherent change to both views must still preserve the serial
        # from before resize, even across an empty intermediate table.
        index = rows.index(r)
        altered = deepcopy(rows)
        entry = r['table']['chains'][0]['occurrence']
        for item in altered[index:]:
            if item['operation'] != final['operation']:
                break
            for table in (item.get('table', {}), item['nodes'][5]['table']):
                for x in table.get('chains', ()):
                    if x['occurrence'] == entry:
                        x['occurrence'] += 1000
        rejects(check, case, altered, hooks, script)
    if case in ('forward', 'key'):
        event = 'lyd_unlink_ignore_lyds.before' if case == 'forward' else 'producer.hash.after'
        r = next(r for r in trace if r['event'] == event)
        nodes = deepcopy(r['nodes'])
        if case == 'forward':
            nodes[11]['metadata'] = []
        else:
            nodes[9]['hash'] = 0
        change(r, nodes=nodes)
    if case in ('ordered', 'forward', 'rest-xml', 'key', 'fail-xml'):
        g, field, value = {'ordered': (6, 'flags', 4), 'forward': (8, 'opaque_value', encoded('two')),
                           'rest-xml': (8, 'opaque_prefix', ''), 'key': (6, 'table', None),
                           'fail-xml': (13, 'prev', 13)}[case]
        r = next(r for r in trace if len(r['nodes']) >= g and
                 r['event'] == ('lyd_unlink_hash.before' if case == 'fail-xml' else 'lyd_insert_hash.after'))
        nodes = deepcopy(r['nodes'])
        if field == 'table':
            nodes[g-1]['table']['chains'][0]['occurrence'] += 1000
        else:
            nodes[g-1][field] = value
        change(r, nodes=nodes)


def verify(binary, plain, request_script, replay):
    from evidence_test import request_substitutions
    for case in EXPECTED:
        name = 'parsing/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for unmodified in (False, True):
                rc, rows = replay(name, mode, unmodified)
                assert rc == 0, (case, mode, unmodified, rc)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (case, mode, unmodified)
                expected = result
                hooks = not unmodified and mode == '--events'
                check(case, rows, hooks, script)
                controls(case, script, rows, hooks)
                peers.append(rows)
            request_substitutions(script, *peers)
    for name, count in (('refuse', 17), ('guards', 4)):
        refusals = request_script('parsing/'+name).removesuffix('\n').split('\n\n')
        assert len(refusals) == count
        for script in refusals:
            prefix, _ = split_refusal(script)
            expected = None
            for mode in ('--quiet', '--events'):
                peers = []
                options = [mode] + (['--read-schema'] if any(f[0] in ('context','context-keyless') for f in requests(prefix)) else [])
                for driver, role in ((binary, True), (plain, False)):
                    before = native_run(driver, instrumented=role, options=options, input=prefix.encode('utf-8','surrogateescape'))
                    after = native_run(driver, instrumented=role, options=options, input=(script+'\n').encode('utf-8','surrogateescape'))
                    assert (before.returncode, after.returncode) == (0, 4) and before.stdout == after.stdout
                    rows = replay_rows(before.stdout, role)
                    completion(prefix, rows)
                    setup(prefix, rows)
                    failed = rows[:-1] + [rows[-1] | dict(rc=7)]
                    rejects(setup, prefix, failed)
                    if rows[-1]['event'] == 'parse-op':
                        root = next(r for r in rows if r['event'] == 'root')
                        empty = rows[-1] | dict(nodes=root['nodes'], visits=1)
                        rejects(setup, prefix, [rows[0], root, empty])
                    result = validate(prefix, rows, events=mode == '--events')
                    assert expected is None or expected == result
                    expected = result
                    peers.append(rows)
                request_substitutions(prefix, *peers)
    for fields in ('new 0 0', 'new 8 1', 'new 32768 0', 'term 2 1 p P 1', 'term 2 1 p P 2', 'term 2 1 p P 4'):
        request_contract(fields.split())
    for fields in ('new 8 3', 'new 3 1', 'new 65536 0', 'term 2 1 p P 6', 'term 2 1 p P 8', 'parse-op 2 1 6 nope'):
        rejects(request_contract, fields.split())
    print(json.dumps(dict(parsing_cases=len(EXPECTED), refusals=17, guards=4, modes=2, builds=2)))
