# SPDX-License-Identifier: BSD-3-Clause
"""Public producer requests and the intermediate native call sequence."""
from collections import defaultdict
import json

from drivers import native_run
from identity import completion, validate
from protocol import COMMANDS
from transport import replay_rows, split_refusal


# Keep the call order independent of the two executables. Use the script
# handle of the allocation, including child aliases for internal keys.
STEPS = {
    'lyd_unlink_hash.before': 'U', 'lyd_unlink_ignore_lyds.after': 'X',
    'lyd_insert_before_node.after': 'L', 'lyd_insert_after_node.after': 'L',
    'lyd_insert_only_child.after': 'L', 'lyd_insert_hash.after': 'I',
    'producer.value.before': 'v', 'producer.value.after': 'V',
    'producer.hash.before': 'h', 'producer.hash.after': 'H',
    'producer.rb.select': 'R', 'lyds_move_meta.after': 'M',
    'node.free': 'F', 'lyht_resize.after': 'S',
}

# Lowercase letters mark the state before replacement. Zero denotes an
# internal, unbound allocation. R also names the selected metadata owner.
SCHEDULE = {
    'anchor': {4: 'L4 I4', 5: 'L5 I5', 6: 'L6 S0 I6', 7: 'L7 I7'},
    'keys': {6: 'L0 I0 h5 H5 I5 L5 I5', 7: 'L6 I6', 8: 'L7 I7', 9: 'L8 I8', 11: 'L9 I9'},
    'repeat': {8: 'L6 I6 h5 H5 S0 I5'},
    'path': {6: 'L0 I0 F0 U0 X0 F0', 8: 'L5 I5 L0 I0', 9: '', 10: 'L7 I7'},
    'value': {6: 'v2 V2', 7: '', 8: 'U3 v3 V3 h3 H3 I3',
              9: 'R4/5 U4 X4 v4 V4 h4 H4 L4 M4 I4',
              10: 'R4/4 M5 U4 X4 v4 V4 h4 H4 L4 I4'},
    'key-change': {9: 'R2/2 M3 U2 X2 v6 V6 h2 H2 L2 I2',
                   10: 'U4 v7 V7 h4 H4 I4', 14: 'v8 V8'},
    'flags': {6: '', 7: ''},
    'remove': {8: 'R5/6 U5 X5', 9: 'R6/6 M4 U6 S0 X6 F6', 11: 'U2 X2',
               12: 'U3 X3 F3', 13: 'U7 X7', 14: 'R4/4 U4 X4'},
    'sort': {12: 'U7 X7 L7 M7 I7 U8 X8 L8 M8 I8 L9 I9', 13: 'L10 M10 I10'},
    'cleanup': {14: 'S0'},
}
STATUS = {'path': {6: 7, 9: 4}, 'value': {7: 11}, 'flags': {6: 4, 7: 11}}
VISITS = {'keys': [8], 'repeat': [42], 'path': [8, 29, 37, 38]}


def schedule(case, rows, hooks):
    commands = {r['operation']: r for r in rows if r['event'] in COMMANDS}
    handles = {b['generation']: b['handle'] for b in rows[-1]['bindings'] if b['generation']}
    assert {op: r['rc'] for op, r in commands.items() if r['rc']} == STATUS.get(case, {})
    assert [r['visits'] for r in commands.values() if 'visits' in r] == VISITS.get(case, [])
    actual = defaultdict(list)
    for r in rows:
        event, op = r['event'], r['operation']
        if event.startswith('producer.'):
            assert hooks and event in STEPS and r['rc'] == 0
        if op not in SCHEDULE[case] or event not in STEPS:
            continue
        assert hooks, 'intermediate producer observation in control'
        g = r['node_generation']
        step = STEPS[event] + str(handles.get(g, 0))
        if event == 'producer.rb.select':
            step += '/' + str(handles[r['source_generation']])
        if event == 'lyd_insert_hash.after':
            assert r['rc'] == (6 if case == 'repeat' and g != commands[op]['output_generation'] else 0)
        if event.startswith(('producer.hash.', 'producer.value.')):
            before = commands[op-1]['nodes']
            n = r['nodes'][g-1]
            assert n['generation'] == g and n['alive']
            if event.startswith('producer.value.'):
                expected = before if event.endswith('before') else commands[op]['nodes']
                assert n['value'] == expected[g-1]['value'] and n['hash'] == before[g-1]['hash']
            else:
                source = r['source_generation']
                assert source and (source == g or r['nodes'][source-1]['parent'] == g)
                if event.endswith('after'):
                    assert n['hash'] == commands[op]['nodes'][g-1]['hash']
                elif g <= len(before):
                    assert n['hash'] == before[g-1]['hash']
        actual[op].append(step)
    for op, expected in SCHEDULE[case].items():
        assert op in commands and ' '.join(actual[op]) == (expected if hooks else ''), (case, op, actual[op])


def verify(binary, plain, request_script, replay):
    for case in SCHEDULE:
        name = 'producer/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            for instrumented in (True, False):
                rc, rows = replay(name, mode, not instrumented)
                assert rc == 0, (case, mode, instrumented, rc)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (case, mode, instrumented)
                expected = result
                hooks = instrumented and mode == '--events'
                schedule(case, rows, hooks)
                if hooks:
                    for index, row in enumerate(rows):
                        if row['event'] not in STEPS or row['operation'] not in SCHEDULE[case]:
                            continue
                        try:
                            schedule(case, rows[:index] + rows[index+1:], True)
                        except AssertionError:
                            continue
                        raise AssertionError((case, 'accepted missing step', row['event']))
    refusals = request_script('producer/refuse').rstrip('\n').split('\n\n')
    assert len(refusals) == 17
    for script in refusals:
        prefix, _ = split_refusal(script)
        expected = None
        for mode in ('--quiet', '--events'):
            for driver, role in ((binary, True), (plain, False)):
                def run(data):
                    return native_run(driver, instrumented=role, options=[mode, '--read-schema'], input=data)
                before, refused = run(prefix), run(script + '\n')
                assert (before.returncode, refused.returncode) == (0, 4), script
                assert before.stdout == refused.stdout, 'changed producer prefix'
                rows = replay_rows(before.stdout, role)
                completion(prefix, rows)
                result = validate(prefix, rows, read_context=True, events=mode == '--events')
                assert expected is None or expected == result, 'different producer prefixes'
                expected = result
    print(json.dumps(dict(producer_cases=len(SCHEDULE), refusals=len(refusals), modes=2, builds=2)))
