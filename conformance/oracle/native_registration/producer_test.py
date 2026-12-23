# SPDX-License-Identifier: BSD-3-Clause
"""Public producer requests and the intermediate native call sequence."""
import json
import os
from pathlib import Path
import re
import sys

from drivers import native_run
from identity import (completion, requests, validate, MIN_ARGUMENTS, MAX_ARGUMENTS,
                      UINT_ARGUMENTS, TOKEN_LIMITS)
from producer_contract import children, schedule, SCHEDULE
from protocol import COMMANDS, encoded
from transport import read_script, replay_rows, split_refusal


def inventory():
    root = Path(__file__).parent
    text = (root/'driver.c').read_text().split('command_formats[] = {')[1].split('};')[0]
    formats = re.findall(r'\{"([^"]+)",(\d+),"([^"]*)"\}', text)
    doc = (root/'README.md').read_text().split('| Command family | Driver command(s) |')[1].split('\n\n')[0]
    commands = {c for row in doc.splitlines()[2:] for c in re.findall(r'`([\w-]+)`', row.split('|')[2])}
    assert len(formats) == 51 and {c for c, _, _ in formats} == commands == COMMANDS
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


def reservations(request_script, replay):
    checked = 0
    for case in ('reuse', 'reuse-child', 'reuse-parent'):
        name = 'producer/' + case
        script = request_script(name)
        expected = None
        for mode in ('--quiet', '--events'):
            for plain in (False, True):
                rc, rows = replay(name, mode, plain)
                assert rc == 0 and all(r['rc'] == 0 for r in rows if r['event'] in COMMANDS)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (case, mode, plain)
                expected = result
                # Directives have no request row. Change only the selection
                # and require rejection even with the original reuse notice.
                if case == 'reuse':
                    bad = script.replace('# reuse-free 2 self', '#reuse-free 2 self')
                elif case == 'reuse-child':
                    # Inserting p changes the first child from q to p.
                    bad = script.replace('# reuse-free 1 child\nterm 3 1 p P', 'term 3 1 p P\n# reuse-free 1 child')
                else:
                    bad = script.replace('2 parent', '2 self')
                try:
                    validate(bad, rows, project=False, events=mode == '--events')
                except AssertionError as err:
                    assert str(err) in ('invalid historical reuse binding', 'missing reserved address reuse'), err
                else:
                    raise AssertionError((case, 'accepted unarmed or misdirected reuse'))
                checked += 1
    return checked


TWO_KEYS = {'missing': [2], 'opaque': [1, 4, 2], 'nonkey': [1, 3, 2], 'complete': [1, 2]}


def two_key_replays(request_script, replay):
    from evidence_test import request_substitutions
    seen, checked = set(), 0
    for case, steps in TWO_KEYS.items():
        name = 'producer/two-key-' + case
        script = request_script(name)
        req = requests(script)
        assert [int(f[3]) for f in req[2:]] == [0, *steps]
        source, = json.loads(req[1][2])['m:c']['l']
        for key in ('a', 'b'):
            assert source[key] and source[key] not in seen
            seen.add(source[key])
        expected = None
        for mode in ('--quiet', '--events'):
            peers = []
            for plain in (False, True):
                rc, rows = replay(name, mode, plain)
                assert rc == 0, (name, mode, plain, rc)
                completion(script, rows)
                result = validate(script, rows, events=mode == '--events')
                assert expected is None or expected == result, (name, mode, plain)
                expected = result
                parsed, = (r for r in rows if r['event'] == 'parse')
                nodes = {n['generation']: n for n in parsed['nodes']}
                owner = nodes[parsed['output_generation']]['tail']
                assert [(nodes[g]['schema'], nodes[g]['value']) for g in children(nodes, owner)] == [
                    (encoded(k), encoded(source[k])) for k in ('a', 'b', 'x')]
                checked += sum(r['event'] == 'key-step' and r['operation'] > 3 for r in rows)
                peers.append(rows)
            assert request_substitutions(script, *peers)
    return checked


def validation_work(binary):
    """Measure common prefixes on main and head, then the bounded G4 suffixes."""
    from candidate_work_test import PRODUCER_BASELINE
    from cursor_work_test import historical_validator
    from evidence_test import paths

    def measure(validator, script, rows):
        files = {validator.__code__.co_filename, children.__code__.co_filename}
        lines = 0
        def count(frame, event, arg):
            nonlocal lines
            if event == 'line' and frame.f_code.co_filename in files:
                lines += 1
            return count
        sys.settrace(count)
        try:
            result = validator(script, rows)
        finally:
            sys.settrace(None)
        return result, lines

    main = historical_validator(PRODUCER_BASELINE)
    for n in (4, 16):
        prefix = ('context module m {yang-version 1.1;namespace urn:m;prefix m;container c {'
                  'list i {key k;ordered-by user;leaf k {type string;}leaf-list v {config false;type uint32;}}}}\n'
                  'root 1 c\nlist 2 1 i A\n')
        # Reverse handles, duplicate values, and reuse each handle as its own output.
        for i in reversed(range(n)):
            h = i+4
            prefix += f'term {h} 2 v {i%3}\n# reuse-free {h} self\nfree {h}\nterm {h} 2 v {i%3} 0 {h}\n'
        script = prefix + 'repeat-key 3 2 k B\n'
        proc = native_run(binary, instrumented=True, options=['--quiet', '--read-schema'], input=script,
                          env=dict(os.environ, GLIBC_TUNABLES='glibc.malloc.tcache_count=7'), check=True)
        rows = replay_rows(proc.stdout, True)
        completion(script, rows)
        assert all(r['rc'] == 0 for r in rows if r['event'] in COMMANDS)
        baseline, before = measure(main, prefix, rows[:-1])
        candidate, after = measure(validate, prefix, rows[:-1])
        assert baseline == candidate and 0 < after <= 2*before
        _, full = measure(validate, script, rows)
        fields = sum(1 for _ in paths(rows[-1]))
        assert 0 < full-after < 64*fields, 'repeat-key evidence work exceeds linear field allowance'
        print(json.dumps(dict(producer_work=n, main=before, head=after, repeat=full-after,
                              fields=fields, visits=rows[-1]['visits'])))

    for case in TWO_KEYS:
        script = read_script(Path(__file__).parent / 'cases/producer' / f'two-key-{case}.calls')
        prefix = script.split('key-step', 1)[0]
        proc = native_run(binary, instrumented=True, options=['--quiet', '--read-schema'], input=script, check=True)
        rows = replay_rows(proc.stdout, True)
        completion(script, rows)
        baseline, before = measure(main, prefix, rows[:3])
        candidate, after = measure(validate, prefix, rows[:3])
        assert baseline == candidate and 0 < after <= 2*before
        _, full = measure(validate, script, rows)
        fields = sum(1 for row in rows[3:] for _ in paths(row))
        assert 0 < full-after < 64*fields
        print(json.dumps(dict(two_keys=case, main=before, head=after, suffix=full-after,
                              fields=fields, visits=[r['visits'] for r in rows[3:]])))


def verify(binary, plain, request_script, replay):
    from evidence_test import request_substitutions
    from producer_mutations import challenge
    inventory()
    limits(binary, plain)
    reuse = reservations(request_script, replay)
    appends = two_key_replays(request_script, replay)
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
                result = validate(prefix, rows, read_context=True, events=mode == '--events', pending_eof=index >= 24)
                setup(prefix, rows)
                assert expected is None or expected == result, 'different producer prefixes'
                expected = result
                peers.append(rows)
            assert request_substitutions(prefix, *peers)
    print(json.dumps(dict(producer_cases=len(coverage), deletions=coverage, refusals=len(refusals),
                          admission=len(admission), reuse=reuse, two_key_appends=appends, modes=2, builds=2)))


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
