# SPDX-License-Identifier: BSD-3-Clause
"""Independent duplication, payload and matched opaque value controls."""
import json
from pathlib import Path
import tempfile

from drivers import native_run
from identity import completion, validate
from producer_contract import children, storage
from protocol import COMMANDS, encoded
from transport import replay_rows, run, split_refusal

# Source generations and destinations are resolved separately in each replay.
# I is the recursive initialization point, H the final inner hash. K is
# insertion-triggered parent hashing. No such event accompanies a key alias.
MARKERS = {'dup.table.initialized': 'I', 'dup.hash.final': 'H',
           'producer.hash.after': 'K', 'any.cleared': 'C', 'any.adopt': 'A',
           'prefix.copy.before': 'P', 'prefix.copy.after': 'Q',
           'prefix.replace.before': 'R', 'prefix.replace.after': 'S'}
SEQUENCES = {
    'capacity': '10IH 12H 14IH 18IH',
    'partial': '8IH',
    'keys': '2K 3KH 7IKH',
    'parents': '3K 6KHH 7KHH 10KH',
    'order': '8IH',
    'late': '',
    'suffix': '',
    'payload': '3CIHPQ 5CIHPQ 7CIHPQ 8C 12C 13C',
    'nested': '3CCIH 4CC 6CC',
    'adopt': '3CA 5C 6C 7C 8C 9C 12C 13C',
    'prefix': '4RS 7PQ 12RS 13RS 17RS 19PQ 23PQ',
}


def sequence(case, rows, hooks):
    by_op = {}
    for r in rows:
        if r['event'] in MARKERS:
            op = r['operation']
            by_op[op] = by_op.get(op, str(op)) + MARKERS[r['event']]
    assert ' '.join(by_op.values()) == (SEQUENCES[case] if hooks else ''), (case, by_op)


def nodes(row):
    return {n['generation']: n for n in row['nodes']}


def bound(row, handle):
    g, = [b['generation'] for b in row['bindings'] if b['handle'] == handle]
    return nodes(row)[g]


def shape(node):
    table = node['table']
    storage(table)
    return (table['size'], table['mode'], table['used']) if table['present'] else ()


def check_transitions(case, rows, hooks):
    sequence(case, rows, hooks)
    done = {r['operation']: r for r in rows if r['event'] in COMMANDS}
    for op, row in done.items():
        rc = 5 if (case == 'partial' and op in (7, 11) or case == 'capacity' and op == 19) else 0
        assert row['rc'] == rc, (case, op, 'wrong outer verdict')
        expected = [6] if case == 'partial' and op in (6, 8) else []
        assert [d['code'] for d in row['diagnostics']] == expected, (case, op, 'wrong diagnostic')
        for n in row['nodes']:
            if 'table' in n:
                storage(n['table'])
    if case == 'capacity':
        for op, handle, expected in ((9, 1, (16, 2, 4)), (10, 10, (16, 1, 4)),
                                      (12, 11, ()), (13, 1, (8, 2, 2)), (14, 12, (8, 1, 2)),
                                      (17, 1, (8, 2, 0)), (18, 13, (8, 1, 0)), (21, 13, (8, 1, 1))):
            assert shape(bound(done[op], handle)) == expected, (case, op, shape(bound(done[op], handle)))
    if case == 'partial':
        assert shape(bound(done[6], 1)) == (8, 1, 3)
        assert shape(bound(done[8], 6)) == (8, 2, 4)
        assert [r['operation'] for r in rows if r['event'] == 'lyd_insert_hash.after' and r['rc'] == 6] == ([6, 8] if hooks else [])
    if case == 'keys':
        assert shape(bound(done[3], 2)) == (8, 2, 4)
        assert shape(bound(done[7], 5)) == (16, 1, 6)
        assert bound(done[4], 2) == bound(done[5], 2)
    if case == 'adopt':
        assert bound(done[3], 1)['first'] and not bound(done[3], 1)['hints']
        assert bound(done[5], 1)['value'] == bound(done[8], 1)['value'] == encoded('plain')
        assert bound(done[12], 3)['hints'] == 17 and bound(done[13], 1)['hints'] == 0
    if case == 'prefix':
        assert all(bound(done[op], 1)['opaque_value'] == encoded('q:y') for op in (4, 5, 6))
        assert not bound(done[12], 1)['prefix_bound'] and bound(done[19], 7)['prefixes'] == []
        copied = bound(done[25], 9)
        assert copied['context_generation'] == 3 and len(copied['prefixes']) == 11
        assert copied['prefixes'] == bound(done[21], 8)['prefixes']
        assert all(done[op]['rc'] == 0 for op in (9, 10, 14, 15))
        assert not any('insert_hash' in r['event'] for r in rows if r['operation'] in (4, 5, 12, 13, 17)), 'replacement registered a child'
    initialized = {}
    for i, row in enumerate(rows):
        marker = MARKERS.get(row['event'])
        if marker is None:
            continue
        op, g, source = row['operation'], row['node_generation'], row['source_generation']
        state, end = nodes(row), nodes(done[op])
        n = state[g]
        assert not row['rc']
        if marker in ('I', 'H'):
            assert n['source'] == source and n['creation_operation'] == op
            orig = nodes(done[op-1])[source]
            assert not n['parent'] and n['prev'] == g and not n['next'], 'premature insertion'
            if marker == 'I':
                assert not n['first'] and not n['tail'] and not n['hash']
                old = shape(orig)
                assert shape(n) == ((old[0], 1, 0) if old else ()), 'wrong inherited capacity'
                if old:
                    t = n['table']
                    assert t['identity'] != orig['table']['identity'] and t['free_chain'] == list(range(t['size']))
                initialized[g] = n['table'].get('identity')
            else:
                assert n['hash'] == orig['hash'] == end[g]['hash'], 'wrong final hash'
                if g in initialized:
                    assert initialized.pop(g) == n['table'].get('identity')
                if case != 'parents':
                    assert children(state, g) == children(end, g) and n['table'] == end[g]['table']
                if n['nodetype'] == 16:
                    key = next(x for x in reversed(rows[:i]) if x['event'] == 'producer.hash.after')
                    assert key['node_generation'] == g and nodes(key)[g]['hash'] == n['hash']
        if marker == 'C':
            if n['alive']:
                assert not n['first'] and not n['tail'] and n['value'] is None, 'incomplete clear'
                if n['creation_operation'] < op:
                    previous = nodes(done[op-1])[g]
                    assert n['hints'] == previous['hints'], 'premature hint update'
                    if previous['first']:
                        assert not state[previous['first']]['alive'], 'old forest still attached'
            if source:
                assert source == state[n['source']]['first'] if n['source'] else source == bound(done[op-1], 1)['first']
        if marker == 'A':
            assert not n['first'] and source == end[g]['first']
            roots = children(end, g)
            for x in roots:
                assert not state[x]['parent'] and dict(state[x], parent=g) == end[x], 'adoption changed the root'
            assert shape(state[source]) == (8, 2, 4)
            assert all(state[x] == end[x] for x in children(end, source))
            assert not any('insert_hash' in r['event'] for r in rows[i+1:] if r['operation'] == op)
    assert not initialized


def verify(binary, plain, request_script, replay):
    from evidence_test import request_substitutions
    work()
    removed = 0
    for case in SEQUENCES:
        name = 'copy/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for role in (True, False):
                rc, rows = replay(name, mode, not role)
                assert rc == 0, (name, mode, role, rc)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (name, mode, role)
                expected = result
                hooks = role and mode == '--events'
                check_transitions(case, rows, hooks)
                if hooks:
                    for i, row in enumerate(rows):
                        if row['event'] not in MARKERS:
                            continue
                        try:
                            sequence(case, rows[:i] + rows[i+1:], True)
                        except AssertionError:
                            removed += 1
                        else:
                            raise AssertionError(('accepted missing hook', name, row['event']))
                peers.append(rows)
            assert request_substitutions(script, *peers)
    refused = request_script('copy/refuse').strip().split('\n\n')
    assert len(refused) == 17
    for script in refused:
        prefix, _ = split_refusal(script)
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for path, role in ((binary, True), (plain, False)):
                def invoke(data):
                    return native_run(path, instrumented=role, options=[mode, '--read-schema'], input=data)
                before, after = invoke(prefix), invoke(script+'\n')
                assert before.returncode == 0 and after.returncode == 4 and before.stdout == after.stdout, script
                rows = replay_rows(before.stdout, role)
                completion(prefix, rows)
                assert all(not r['rc'] for r in rows if r['event'] in COMMANDS)
                result = validate(prefix, rows, events=mode == '--events')
                assert expected is None or result == expected, script
                expected = result
                peers.append(rows)
            assert request_substitutions(prefix, *peers)
    print(json.dumps(dict(copy_cases=len(SEQUENCES), removed=removed, refusals=len(refused), modes=2, builds=2)))


def work():
    """Probe the narrow public admission edge before any destination allocation."""
    from cursor_work_test import ROOT, probe
    base = 'a557da4c638db665044419ea917102e8502475c9'
    path = ':conformance/oracle/native_registration/driver.c'
    before = run(['git', 'show', base+path], cwd=ROOT, check=True, text=True).stdout
    call = 'if(!duplicate_tree(source,destination,local_parent,options,lookup_key,&mapped,&visits))return 0;'
    with tempfile.TemporaryDirectory(dir=ROOT/'.build') as temp:
        for main, source in ((True, before), (False, (ROOT/'driver.c').read_text())):
            assert source.count(call) == 1
            # Reuse G2's link-time malloc counter. The last two trials
            # give the same call exactly enough and one fewer visit.
            source = source.replace(call, """
    const char *start=getenv("COPY_START");
    unsigned start_count=start?(unsigned)strtoul(start,NULL,10):0;
    visits+=start_count;
    size_t initial=allocations;
    int accepted=duplicate_tree(source,destination,local_parent,options,lookup_key,&mapped,&visits);
    if(fprintf(stderr,"%d %u %zu\\n",accepted,visits,allocations-initial)<0)exit(101);
    return 0;""")
            binary = probe(Path(temp), 'main' if main else 'head', source, True)
            for n in (16, 64, 256):
                for reverse in (False, True):
                    values = [str(i % 7) for i in range(n)]
                    if reverse:
                        values.reverse()
                    script = ('context module m {yang-version 1.1;namespace urn:m;prefix m;anydata a;'
                              'container c {leaf-list ll {type uint32;ordered-by user;}}}\n'
                              'parse 1 {"m:a":{"m:c":{"ll":['+','.join(values)+']}}}\ndup 2 1 0 0\n')
                    cost = 2 if main else 4+2*n
                    for start in (0, 4096-cost, 4097-cost):
                        result = run([binary, '--quiet', '--read-schema'], input=script, env={'COPY_START': str(start)})
                        assert result.returncode == 4 and result.stderr == f'{int(start+cost <= 4096)} {start+cost} 0\n'.encode(), (main, n, start, result.stderr)

