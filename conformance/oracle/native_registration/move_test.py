# SPDX-License-Identifier: BSD-3-Clause
# Ported from libyang v5.8.6 src/tree_data.c and src/tree_data_sorted.c (BSD-3-Clause, © CESNET).
"""Move and sorted merge observations for the two native test drivers."""
import json
from pathlib import Path
from drivers import native_run
from identity import completion, table_records, validate
from producer_contract import (children, storage, rb_order, call, register, insert, remove,
                               resize, add, last, before, after, metadata, select, unlink)
from protocol import COMMANDS, encoded
from transport import read_script, replay_rows, split_refusal

# Expected public JSON and schema selections, in script handle space.
EXPECTED = {
    'empty': (['{"m:c":{"p":"P","q":"Q","v":[2,3,4],"z":"Z"}}', '{}'], [23]),
    'schema': (['{"m:c":{"p":"P","q":"Q","ll":["QQ==","Qg==","Qw=="],"v":[2,3],"z":"Z"}}'], [12]),
    'relocate': (['{"m:c":{"ll":["QQ==","Qg==","Qw=="]}}',
                  '{"m:c":{"p":"P","q":"Q","ll":["RQ==","Rg==","RA=="],"z":"Z"}}'], [14, 21, 13, 21]),
    'alone': (['{}', '{"m:c":{"v":[1,2]}}'], [11]),
    'single': (['{"m:c":{"p":"P","q":"Q","v":[3]}}', '{"m:c":{"v":[1,2,2,4]}}'], [15, 13, 13]),
    'descendant': (['{}', '{"m:c":{"i":{"a":"A","b":"B","c":"C","d":"D"}}}'], []),
    'cold': (['{"m:c":{"p":"P","q":"Q","v":[1,2,2,4,4]}}'], [21]),
    'retained': (['{"m:c":{"v":[1,2,4],"z":"Z"}}'], [21]),
    'defined': (['{"m:c":{"p":"P","q":"Q","v":[1,2,3,4,5]}}'], [21]),
    'postorder': (['{"m:c":{"v":[1,2,3,3,3,4,5]}}'], [21]),
    'mixed': (['{"m:c":{"p":"P","q":"Q","v":[1,2,3,4],"z":"Z"}}'], [24]),
}


def schedules():
    """Both sides of every primitive, including each resize reinsertion."""
    alloc = [('table.allocate', 0, 0, 0)]
    two = insert() * 2
    grow = insert(resize(6))
    promote = remove() * 2 + insert()
    minimum = grow + remove() + insert()
    first = [('move.nodes1', 21, 12, 0)]
    release = [('move.nodes3', 21, 12, 0), ('move.released', 21, 12, 0)]
    front = 'lyds_merge_nodes2_front'
    return {
        'empty': [unlink(21) + call('lyd_insert_only_child', 21, 1) + register(21)
                  + unlink(22) + after(22, 21) + unlink(23) + after(23, 22)
                  + unlink(25) + after(25, 23, alloc + add(21) + add(22) + add(23, two) + add(25))
                  + unlink(24) + after(24, 25, add(24, grow)) + unlink(26) + after(26, 24, add(26))],
        'schema': [unlink(21) + before(21, 11, alloc + add(21) + add(11) + add(12, two) + add(13))
                   + unlink(22) + before(22, 13, add(22, grow)) + unlink(23) + after(23, 22, add(23))
                   + unlink(25) + before(25, 13, add(25, two)) + unlink(24) + after(24, 25, add(24))],
        'relocate': [unlink(11, remove()) + before(11, 21, add(11, grow)),
                     unlink(12, remove()) + before(12, 21, add(12)),
                     unlink(13, remove(resize(3)) + remove() + insert()) + before(13, 23, add(13)),
                     unlink(13, remove()) + before(13, 14, add(13, insert() + remove() + insert()))],
        'alone': [select(11, 11) + metadata(12) + unlink(11) + last(11, 2),
                  select(12, 12) + unlink(12) + last(12, 1),
                  select(12, 12) + unlink(12) + after(12, 11)],
        'single': [select(13, 13) + metadata(15) + unlink(13, promote) + before(13, 22, move=True),
                   select(15, 15) + metadata(14) + unlink(15, remove() + remove(resize(3)) + insert())
                   + after(15, 22, alloc + add(13, two) + add(22) + add(15) + add(21)),
                   select(22, 13) + unlink(22, remove()) + after(22, 15, add(22))],
        'descendant': [unlink(11) + last(11, 2)],
        'cold': [unlink(12, remove()) + before(12, 11, add(12, insert() + remove() + insert()), True)
                 + first + unlink(21) + before(21, 12, add(21, minimum), True)
                 + unlink(22) + after(22, 11, add(22)) + unlink(23) + after(23, 12, add(23))],
        'retained': [first + unlink(21) + before(21, 12, move=True)
                     + unlink(22) + after(22, 11, alloc + add(21, two) + add(12) + add(11) + add(22))],
        'defined': [[(front+'.before', 11, 0, 0)] + unlink(21) + before(21, 11, add(21, minimum))
                    + [(front+'.after', 21, 0, 0)] + metadata(21)
                    + call('lyds_merge_nodes2_among', 21, body=unlink(22) + after(22, 11, add(22)))
                    + call('lyds_merge_nodes2_back', body=unlink(23) + after(23, 12, add(23)))],
        'postorder': [release + unlink(21) + before(21, 12, move=True)
                      + unlink(23) + after(23, 12, alloc + add(21, two) + add(12) + add(23) + add(11))
                      + unlink(24) + after(24, 11, add(24, grow))
                      + unlink(25) + after(25, 23, add(25)) + unlink(22) + after(22, 25, add(22))],
        'mixed': [unlink(21) + before(21, 12)
                  + unlink(22) + before(22, 12, alloc + add(21) + add(22) + add(12, two) + add(11))
                  + release + unlink(24) + before(24, 12, add(24, minimum), True)
                  + unlink(23) + after(23, 12, add(23)) + unlink(25) + after(25, 11, add(25))],
    }


def history(trace, expected, bound):
    assert len(trace) == len(expected), 'missing move callbacks'
    for row, (event, item, anchor, rc) in zip(trace, expected, strict=True):
        assert (row['event'], row['node_generation'], row['source_generation'], row['rc']) == (
            event, bound[item], bound[anchor], rc), (event, item, anchor, row['event'])


def links(nodes):
    return {g: tuple(n.get(k) for k in ('prev', 'next', 'parent', 'first', 'tail')) for g, n in nodes.items()}


def phases(case, prior, trace, final, b):
    old = {n['generation']: n for n in prior['nodes']}
    stable = ('hash', 'value', 'schema_identity', 'context', 'alive')
    invariant = {g: tuple(n.get(k) for k in stable) for g, n in old.items()}
    moving = resizing = None
    for i, row in enumerate(trace + [final]):
        name, g, a = row['event'], row['node_generation'], row['source_generation']
        assert not row['diagnostics'] and not row['logs'] and row['rc'] == 0
        nodes = {n['generation']: n for n in row['nodes']}
        assert {k: tuple(n.get(f) for f in stable) for k, n in nodes.items()} == invariant
        for _, table in table_records(row):
            storage(table)
        if name.startswith(('lyht_', '_lyht_', 'lyd_insert_hash_add.')):
            table = row['table']
            assert table['present'] and any(nodes[b[j]]['table'] == table for j in (1, 2))
            if name == 'lyht_resize.before':
                resizing = {x['occurrence']: (x['generation'], x['hash']) for x in table['chains']}
            if name == 'lyht_resize.after':
                assert resizing and resizing == {x['occurrence']: (x['generation'], x['hash']) for x in table['chains']}
                resizing = None
        if case == 'descendant':
            assert nodes[b[11]]['table'] == old[b[11]]['table'] and nodes[b[11]]['table']['used'] == 4
        if case == 'defined':
            assert row.get('working_rb_root') == (b[22] if 0 < i < len(trace) else None)
        if name == 'move.nodes3':
            leader = b[24 if case == 'mixed' else 21]
            assert rb_order(nodes[leader]) == [b[j] for j in ([24, 23] if case == 'mixed' else [21, 22, 23, 25, 24])]
        if name == 'move.released':
            leader = nodes[b[24 if case == 'mixed' else 21]]
            assert not leader['metadata'] and 'rb' not in leader
        if name == 'lyds_move_meta.before':
            owner, = [n for n in nodes.values() if n['parent'] == nodes[g]['parent']
                      and n.get('schema') == nodes[g].get('schema') and n['metadata']]
            moving = owner
        if name == 'lyds_move_meta.after':
            assert moving and nodes[g]['metadata'] == moving['metadata']
            assert nodes[g].get('rb') == ([dict(e, owner=g) for e in moving['rb']] if 'rb' in moving else None)
            assert moving['generation'] == g or not nodes[moving['generation']]['metadata']
            moving = None
        if trace:
            if name == 'lyd_unlink_ignore_lyds.after':
                assert nodes[g]['prev'] == g and not nodes[g]['next'] and not nodes[g]['parent']
            elif name == 'lyd_insert_before_node.after':
                assert nodes[g]['next'] == a and nodes[a]['prev'] == g and nodes[g]['parent'] == nodes[a]['parent']
            elif name == 'lyd_insert_after_node.after':
                assert nodes[g]['prev'] == a and nodes[a]['next'] == g and nodes[g]['parent'] == nodes[a]['parent']
            elif name == 'lyd_insert_only_child.after':
                assert nodes[a]['first'] == g and nodes[g]['parent'] == a
            else:
                assert links(nodes) == links(old), 'unexpected physical write'
        for j in (1, 2):
            children(nodes, b[j])
        old = nodes
    assert moving is None and resizing is None
    for j in (1, 2):
        run = [g for g in children(old, b[j]) if old[g].get('schema') == encoded('v')]
        if len(run) > 1:
            leader = old[run[0]]
            assert leader['rb_root'] == leader['rb_stored_root'] and rb_order(leader) == run


def check(case, rows, hooks, script, mutants=False):
    assert script == read_script(Path(__file__).parent / 'cases' / 'move' / (case+'.calls'))
    completion(script, rows)
    printed, winners = EXPECTED[case]
    assert [r['json'] for r in rows if r['event'] == 'public.result'] == list(map(encoded, printed))
    bound = {x['handle']: x['generation'] for x in rows[-1]['bindings']}
    bound[0] = 0
    assert [r['winner'] for r in rows if r['event'] == 'read.schema'] == [bound[w] for w in winners]
    plan = iter(schedules()[case])
    removed = 0
    start = 1
    for i, row in enumerate(rows):
        if row['event'] not in COMMANDS:
            continue
        assert row['rc'] == 0
        if row['event'] in ('attach', 'before'):
            trace = rows[start:i]
            expected = next(plan)
            history(trace, expected if hooks else [], bound)
            phases(case, rows[start-1], trace, row, bound)
            if mutants:
                for k in range(len(trace)):
                    try:
                        history(trace[:k]+trace[k+1:], expected, bound)
                    except AssertionError:
                        removed += 1
                    else:
                        raise AssertionError('missing callback accepted')
        start = i+1
    assert next(plan, None) is None
    return removed


def verify(binary, plain, request_script, replay):
    from producer_test import setup
    removed = 0
    for case in EXPECTED:
        script = request_script('move/'+case)
        peer = None
        for mode in ('--quiet', '--events'):
            for unmodified in (False, True):
                rc, rows = replay('move/'+case, mode, unmodified)
                assert rc == 0, (case, mode, unmodified, rc)
                result = validate(script, rows, events=mode == '--events')
                assert peer is None or peer == result
                peer = result
                removed += check(case, rows, not unmodified and mode == '--events', script, True)
    refusals = [(s+'\n', []) for s in request_script('move/refuse').removesuffix('\n').split('\n\n')]
    fixed = request_script('move/defined')
    for line in fixed.split('\n')[:-1]:
        prefix, sep, _ = fixed.partition(line+'\n')
        assert sep
        refusals.append((prefix+line+' \n', ['--fixed-move']))
    refusals.append((fixed+'dump\n', ['--fixed-move']))
    assert len(refusals) == 21
    for script, extra in refusals:
        prefix, _ = split_refusal(script)
        peer = None
        for mode in ('--quiet', '--events'):
            for driver, role in ((binary, True), (plain, False)):
                before = native_run(driver, instrumented=role, options=[mode]+extra, input=prefix.encode())
                after = native_run(driver, instrumented=role, options=[mode]+extra, input=script.encode())
                assert (before.returncode, after.returncode) == (0, 4) and before.stdout == after.stdout
                rows = replay_rows(before.stdout, role)
                completion(prefix, rows)
                setup(prefix, rows)
                result = validate(prefix, rows, events=mode == '--events')
                assert peer is None or peer == result
                peer = result
    print(json.dumps(dict(move_cases=len(EXPECTED), removed=removed, refusals=len(refusals), modes=2, builds=2)))
