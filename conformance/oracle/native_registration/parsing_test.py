# SPDX-License-Identifier: BSD-3-Clause
"""Existing-parent parsing, metadata targets and native cleanup order."""
import json
from drivers import native_run
from identity import completion, validate
from producer_contract import children, storage
from protocol import COMMANDS, encoded
from transport import replay_rows, split_refusal

ANNOTATED = '{"m:c":{"p":"P","v":[2,4,6],"@v":[{"m:tag":"one"},{"m:tag":"two"},null]}}'
REST = '{"m:r":{"a":"A","v":[2,4,6,8,9]}}'
SURVIVORS = '{"m:r":{"a":"A","v":[2,4,6,8]}}'
# Public JSON, occupied records and destination visits. A missing visit
# count denotes a fresh parse with no existing destination.
EXPECTED = {
    'json': ('{"m:r":{"a":"A","v":[1,2,4,6,6,8,9]}}', 9, 3),
    'xml': ('{"m:r":{"a":"A","a2":"Q","v":[1,2,4,6,6,8,9]}}', 10, 37),
    'rest-json': (REST, 7, 3), 'rest-xml': (REST, 7, 3),
    'netconf': ('{"m:r":{"a":"A","a2":"Q","v":[4,8],"o":"O"}}', 6, 37),
    'ordered': ('{"m:c":{"p":"P","v":[4,3,2,1]}}', 6, None),
    'opaque': ('{"m:c":{"p":"P","v":[2,4,8],"u":["A","B"],"w":"W"}}', 5, None),
    'forward': (ANNOTATED, 5, None), 'backward': (ANNOTATED, 5, None),
    'partial': ('{"m:c":{"p":"P","q":"Q","ll":["KpfzBg=="],"z":"Z","@z":{"m:tag":"end"}}}', 3, None),
    'fail-json': (SURVIVORS, 6, 3), 'fail-rest': (SURVIVORS, 6, 3),
    'fail-xml': ('{"m:r":{"a":"A"}}', 1, 3), 'key': (None, 6, 44),
}


def schedule(case, trace):
    # Number each I in call order. U still sees the linked generation.
    # X severs it. F also retires the opaque annotation's only child.
    events = {'lyd_insert_hash.after': 'I', 'lyd_unlink_hash.before': 'U',
              'lyd_unlink_ignore_lyds.after': 'X', 'node.free': 'F'}
    calls = [r for r in trace if r['event'] in events]
    insertions = [r for r in calls if events[r['event']] == 'I']
    count = {'ordered': 6, 'opaque': 8, 'forward': 9, 'backward': 5, 'partial': 7,
             'json': 7, 'xml': 5, 'netconf': 1, 'key': 2, 'rest-json': 5, 'rest-xml': 5}.get(case, 6)
    assert len(insertions) == count
    ids = {r['node_generation']: i for i, r in enumerate(insertions, 1)}
    assert len(ids) == count
    want = [('I', i) for i in range(1, count+1)]
    if case == 'opaque':
        # lyd_insert_after first unlinks a detached singleton.
        want[3:3] = [('U', 4), ('X', 4)]
    if case.startswith('fail-'):
        for i in (range(6, 0, -1) if case == 'fail-xml' else (6, 1)):
            want.extend((event, i) for event in 'UXF')
    if case in ('forward', 'partial'):
        for i in ((2, 4) if case == 'forward' else (2,)):
            want.extend([('U', i), ('X', i), ('F', i+1), ('F', i)])
    assert [(events[r['event']], ids[r['node_generation']]) for r in calls] == want
    for row in calls:
        g = row['node_generation']
        n = row['nodes'][g-1]
        event = events[row['event']]
        assert row['rc'] == (6 if event == 'I' and ids[g] == count and case in ('key', 'partial') else 0)
        if event == 'U':
            assert bool(n['parent']) == (case != 'opaque')
        if event == 'X':
            assert not n['parent'] and not n['next'] and n['prev'] == g
        if event == 'F':
            assert not n['alive']
        if event == 'I' and n.get('schema') == encoded('v'):
            nodes = {x['generation']: x for x in row['nodes']}
            vs = [nodes[x] for x in children(nodes, n['parent']) if nodes[x].get('schema') == encoded('v')]
            owners = [x for x in vs if x.get('rb_root')]
            if case in ('forward', 'backward', 'ordered') or len(vs) == 1:
                assert not owners
            else:
                assert owners == vs[:1]
                values = [int(bytes.fromhex(x['value'])) for x in vs]
                assert values == sorted(values)


def check(case, rows, hooks):
    final, = (r for r in rows if r['event'] in ('parse', 'parse-xml', 'parse-op'))
    public, used, visits = EXPECTED[case]
    assert [r['json'] for r in rows if r['event'] == 'public.result'] == ([encoded(public)] if public else [])
    assert final.get('visits') == visits
    failed = case.startswith('fail-')
    codes = [6, 7, 3] if case == 'key' else [6] if case == 'partial' else [7] if failed else []
    assert final['rc'] == (7 if failed or case == 'key' else 0)
    for channel in ('logs', 'diagnostics'):
        assert [x['code'] for x in final[channel]] == codes
    if failed:
        diagnostic, = final['diagnostics']
        assert diagnostic['path'] == encoded('/m:r')
        assert diagnostic['msg'] == encoded('Node "bad" not found as a child of "r" node.')
    if visits:
        assert bool(final['output_generation']) == (case in ('rest-json', 'rest-xml', 'netconf', 'fail-rest'))
    root, = (b['generation'] for b in final['bindings'] if b['handle'] == 1)
    nodes = {n['generation']: n for n in final['nodes']}
    table = nodes[root]['table']
    storage(table)
    assert table['used'] == used
    kids = [nodes[g] for g in children(nodes, root)]
    tags = [x['value'] for x in kids if encoded('tag') in x['metadata']]
    assert tags == ([encoded('2'), encoded('4')] if case in ('forward', 'backward') else
                    [encoded('Z')] if case == 'partial' else [])
    if case == 'partial':
        assert all(x['generation'] != kids[-1]['generation'] for x in table['chains'])
    if case == 'key':
        keys = children(nodes, kids[-1]['generation'])
        assert [nodes[k]['value'] for k in keys] == [encoded('A'), encoded('B')]
        assert all(nodes[k]['key'] for k in keys)
    if hooks:
        trace = [r for r in rows if r.get('operation') == final['operation']]
        schedule(case, trace)
        for event in ('lyd_insert_hash.after', 'lyd_unlink_hash.before', 'lyd_unlink_ignore_lyds.after', 'node.free'):
            lost = next((i for i, r in enumerate(trace) if r['event'] == event), None)
            if lost is None:
                continue
            try:
                schedule(case, trace[:lost] + trace[lost+1:])
            except (AssertionError, KeyError):
                continue
            raise AssertionError(('accepted missing call', case, event))


def verify(binary, plain, request_script, replay):
    for case in EXPECTED:
        name = 'parsing/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            for unmodified in (False, True):
                rc, rows = replay(name, mode, unmodified)
                assert rc == 0, (case, mode, unmodified, rc)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (case, mode, unmodified)
                expected = result
                check(case, rows, not unmodified and mode == '--events')
    refusals = request_script('parsing/refuse').rstrip('\n').split('\n\n')
    assert len(refusals) == 17
    for script in refusals:
        prefix, _ = split_refusal(script)
        expected = None
        for mode in ('--quiet', '--events'):
            options = [mode] + (['--read-schema'] if 'context ' in prefix else [])
            for driver, role in ((binary, True), (plain, False)):
                before = native_run(driver, instrumented=role, options=options, input=prefix)
                after = native_run(driver, instrumented=role, options=options, input=script + '\n')
                assert (before.returncode, after.returncode) == (0, 4) and before.stdout == after.stdout
                rows = replay_rows(before.stdout, role)
                completion(prefix, rows)
                assert all(r['rc'] == 0 for r in rows if r['event'] in COMMANDS)
                result = validate(prefix, rows, events=mode == '--events')
                assert expected is None or expected == result
                expected = result
    print(json.dumps(dict(parsing_cases=len(EXPECTED), refusals=len(refusals), modes=2, builds=2)))
