# SPDX-License-Identifier: BSD-3-Clause
# Ported from libyang v5.8.6 src/tree_data.c and src/tree_data_sorted.c (BSD-3-Clause, © CESNET).
"""Move and sorted merge observations for the two native test drivers."""
import json
from pathlib import Path
from drivers import native_run
from identity import completion, validate, requests
from protocol import COMMANDS, RESULTS
from transport import read_script, replay_rows, split_refusal

# Expected public JSON and schema selections, in script handle space.
EXPECTED = {
    'empty-slot': (['{"m:c":{"v":[2]}}', '{"m:c":{"v":[1]}}'], []),
    'two-slots': (['{"m:c":{"v":[1]}}', '{"m:c":{"v":[1]}}'], []),
    'cold-origin': (['{"m:c":{"v":[3]}}', '{"m:c":{"v":[1,3]}}'], []),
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


def check(case, rows, hooks, script, mutants=False):
    from move_contract import compare, profile
    assert script == read_script(Path(__file__).parent / 'cases' / 'move' / (case+'.calls'))
    completion(script, rows)
    model = profile(requests(script))
    assert model and model.case == case
    compare(model, rows, hooks)
    removed = 0
    if mutants and hooks:
        for i, row in enumerate(rows[1:], 1):
            if row['event'] in COMMANDS or row['event'] in RESULTS:
                continue
            try:
                validate(script, rows[:i]+rows[i+1:], events=True)
            except AssertionError:
                removed += 1
            else:
                raise AssertionError(('missing callback accepted', row['event']))
    return removed


def verify(binary, plain, request_script, replay):
    from producer_test import setup
    from move_contract import compare, profile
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
                if requests(prefix):
                    compare(profile(requests(prefix)), rows, role and mode == "--events")
                result = validate(prefix, rows, events=mode == '--events')
                assert peer is None or peer == result
                peer = result
    print(json.dumps(dict(move_cases=len(EXPECTED), removed=removed, refusals=len(refusals), modes=2, builds=2)))
