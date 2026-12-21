# SPDX-License-Identifier: BSD-3-Clause
"""Public producer requests and the intermediate native call sequence."""
import json
import os
from pathlib import Path
import re

from drivers import native_run
from identity import (completion, requests, validate, MIN_ARGUMENTS, MAX_ARGUMENTS,
                      UINT_ARGUMENTS, TOKEN_LIMITS)
from producer_contract import children, schedule, SCHEDULE
from protocol import COMMANDS, encoded
from transport import replay_rows, split_refusal


def inventory():
    root = Path(__file__).parent
    text = (root/'driver.c').read_text().split('command_formats[] = {')[1].split('};')[0]
    formats = re.findall(r'\{"([^"]+)",(\d+),"([^"]*)"\}', text)
    doc = (root/'README.md').read_text().split('| Command family | Driver command(s) |')[1].split('\n\n')[0]
    commands = {c for row in doc.splitlines()[2:] for c in re.findall(r'`([\w-]+)`', row.split('|')[2])}
    assert len(formats) == 46 and {c for c, _, _ in formats} == commands == COMMANDS
    from evidence_test import BYTE_REQUESTS
    covered = {(f[0], i) for _, script, _ in BYTE_REQUESTS for f in requests(script)
               for i, arg in enumerate(f) if '@' in arg}
    required = {(cmd, i) for cmd, _, types in formats for i, t in enumerate(types, 1) if t in 'nvp'}
    assert required <= covered, ('missing byte positions', required - covered)
    for cmd, minimum, types in formats:
        assert (int(minimum), len(types)) == (MIN_ARGUMENTS[cmd], MAX_ARGUMENTS[cmd])
        assert tuple(i for i, t in enumerate(types, 1) if t == 'u') == UINT_ARGUMENTS.get(cmd, ())
        assert {i: 79 if t == 'n' else 255 for i, t in enumerate(types, 1) if t in 'nv'} == TOKEN_LIMITS.get(cmd, {})


def setup(script, rows):
    bound = {}
    for fields, row in zip(requests(script), (r for r in rows if r['event'] in COMMANDS), strict=True):
        assert row['rc'] == 0, 'producer refusal setup failed'
        nodes = {n['generation']: n for n in row['nodes']}
        event = fields[0]
        g = row['output_generation']
        if event in ('root', 'term', 'list', 'opaque', 'repeat-key', 'child', 'dup-to-context', 'validate', 'new-path'):
            assert g and nodes[g]['alive']
            n = nodes[g]
            if event == 'root':
                assert n['nodetype'] == 1 and n['schema'] == encoded(fields[2]) and not n['parent']
            if event in ('term', 'list', 'opaque', 'repeat-key'):
                assert n['parent'] == bound.get(int(fields[2]), 0)
                assert n.get('schema', n.get('opaque_name')) == encoded(fields[3])
                if event == 'list':
                    key, = children(nodes, g)
                    assert nodes[key]['key'] and nodes[key]['value'] == encoded(fields[4])
                else:
                    assert n.get('value', n.get('opaque_value')) == encoded(fields[4])
            if event == 'child':
                assert children(nodes, bound[int(fields[2])])[int(fields[3])] == g
            if event == 'dup-to-context':
                assert n['flags'] & 1 and n['parent'] == bound[int(fields[3])] and n['value'] == encoded('D')
        if event == 'free':
            assert not nodes[bound[int(fields[1])]]['alive']
        if event == 'frontier':
            assert children(nodes, bound[int(fields[1])]) == [bound[int(x)] for x in fields[2:]]
        if event == 'U':
            target = bound[int(fields[1])]
            table = nodes[nodes[target]['parent']]['table']
            assert table['present'] and all(x['generation'] != target for x in table['chains'])
        bound = {b['handle']: b['generation'] for b in row['bindings']}
        if event == 'insert':
            assert row['table']['chains'][0]['generation'] == bound[int(fields[1])]


def verify(binary, plain, request_script, replay):
    from evidence_test import request_substitutions
    from producer_mutations import challenge
    inventory()
    limits(binary, plain)
    coverage = {}
    for case in SCHEDULE:
        name = 'producer/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for instrumented in (True, False):
                rc, rows = replay(name, mode, not instrumented)
                assert rc == 0, (case, mode, instrumented, rc)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (case, mode, instrumented)
                expected = result
                hooks = instrumented and mode == '--events'
                schedule(case, rows, hooks, mode == '--events')
                peers.append(rows)
                if hooks:
                    coverage[case] = challenge(case, script, rows)
            assert request_substitutions(script, *peers)
    refusals = request_script('producer/refuse').rstrip('\n').split('\n\n')
    admission = request_script('producer/admission').rstrip('\n').split('\n\n')
    assert (len(refusals), len(admission)) == (17, 9)
    for index, script in enumerate(refusals + admission):
        prefix, _ = split_refusal(script)
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for driver, role in ((binary, True), (plain, False)):
                def run(data):
                    return native_run(driver, instrumented=role, options=[mode, '--read-schema'], input=data,
                                      env=dict(os.environ, GLIBC_TUNABLES='glibc.malloc.tcache_count=7'))
                before, refused = run(prefix), run(script + '\n')
                # The last two controls end with a deliberately held reservation.
                assert (before.returncode, refused.returncode) == (100 if index >= 24 else 0, 4), script
                assert before.stdout == refused.stdout, 'changed producer prefix'
                rows = replay_rows(before.stdout, role)
                completion(prefix, rows)
                result = validate(prefix, rows, read_context=True, events=mode == '--events')
                setup(prefix, rows)
                assert expected is None or expected == result, 'different producer prefixes'
                expected = result
                peers.append(rows)
            assert request_substitutions(prefix, *peers)
    print(json.dumps(dict(producer_cases=len(coverage), deletions=coverage, refusals=len(refusals),
                          admission=len(admission), modes=2, builds=2)))


def limits(binary, plain):
    """Use a real maximum-length schema name so the positive control reaches creation."""
    from evidence_test import KEY_SETUP
    for cmd in ('new-path', 'repeat-key'):
        name = 'K' * 79
        if cmd == 'new-path':
            prefix = ('context module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf ' +
                      name+' {type string;}}}\nroot 1 c\n')
            start = cmd+' 2 1 '
        else:
            prefix = KEY_SETUP.replace('K', name)
            start = cmd+' 3 2 '
        for mode in ('--quiet', '--events'):
            expected = {}
            for driver, role in ((binary, True), (plain, False)):
                def run(s):
                    return native_run(driver, instrumented=role, options=[mode, '--read-schema'], input=s.encode())
                before = run(prefix)
                assert before.returncode == 0
                setup(prefix, replay_rows(before.stdout, role))
                for i, (key, value, status) in enumerate(((name, 'X'*255, 0), (name, '\x01', 7),
                        (name+'a', 'X', None), (name, 'X'*256, None), ('.K', 'X', None),
                        ('1K', 'X', None), ('K\x01', 'X', None), ('K\x00', 'X', None), (name, 'X\x00', None))):
                    script = prefix + start + key + ' ' + value + '\n'
                    result = run(script)
                    if status is None:
                        assert result.returncode == 4 and result.stdout == before.stdout, (cmd, i)
                        continue
                    assert result.returncode == 0
                    rows = replay_rows(result.stdout, role)
                    completion(script, rows)
                    assert rows[-1]['rc'] == status
                    if not status:
                        assert rows[-1]['nodes'][-1]['value'] == encoded(value)
                    state = validate(script, rows, events=mode == '--events')
                    assert expected.setdefault(i, state) == state
