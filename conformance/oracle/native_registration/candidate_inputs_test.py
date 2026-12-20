# SPDX-License-Identifier: BSD-3-Clause
"""Input validation controls for retained candidates and empty parser evidence."""
import copy
import json
import pathlib

from drivers import native_run
from identity import completion, validate
from transport import read_script, replay_rows, split_refusal

ROOT = pathlib.Path(__file__).resolve().parent
DEFAULT_SCHEMA_CANDIDATES = {'change-remote-last.calls', 'change-two-instances.calls'}
SECOND_LEADERS = {
    'change-key-leader.calls', 'unlink-sorted-leader.calls', 'detach-siblings-sorted-leader.calls',
    'free-sorted-leader.calls', 'attach-source-leader.calls',
}
LINEAR_MISSES = {'unlink-linear-leader.calls', 'change-detached-leader.calls'}
# The key handle aliases a child. Its list owns the hash and sibling links.
SINGLETON_CHANGES = {
    'change-remote-last.calls': (14, 14, '32', '34'),
    'change-key-singleton.calls': (4, 6, '43', '44'),
}


def bound_nodes(row):
    live = {n['generation']: n for n in row['nodes'] if n['alive']}
    return {b['handle']: live[b['generation']] for b in row['bindings'] if b['generation'] in live}


def check_selection(name, rows):
    nodes = bound_nodes(rows[-1])
    first, second = (13, 14) if name == 'change-two-instances.calls' else (4, 5)
    parent = 0 if name == 'change-detached-leader.calls' else nodes[1]['generation']
    assert nodes[first]['parent'] == nodes[second]['parent'] == parent
    assert nodes[first]['next'] == nodes[second]['generation'] and nodes[second]['prev'] == nodes[first]['generation']
    assert nodes[first]['schema_identity'] == nodes[second]['schema_identity']
    assert {r['node'] for r in nodes[first]['rb']} == {nodes[first]['generation'], nodes[second]['generation']}
    lookup = rows[-2]  # The native result immediately precedes the completed schema command.
    if name in LINEAR_MISSES:
        assert nodes[6]['next'] == nodes[first]['generation'] and not nodes[6].get('schema')
        assert lookup['event'] == 'read.selection.schema' and not lookup['before']['present']
        assert lookup['rc'] == 5 and lookup['winner'] == 0
        return
    assert lookup['before']['present'] and lookup['rc'] == 0
    assert lookup['queried_parent'] == lookup['current_parent'] == parent
    if name == 'change-two-instances.calls':
        assert lookup['event'] == 'read.schema' and lookup['winner'] == nodes[first]['generation']
        return
    assert lookup['event'] == 'read.selection.schema' and lookup['winner'] == nodes[second]['generation']
    if name == 'change-key-leader.calls':
        changed = next(row for row in rows if row['event'] == 'change')
        assert changed['rc'] == 0 and nodes[6]['value'] == '41'
        assert nodes[7]['parent'] == nodes[5]['generation'] and nodes[7]['value'] == '42'
        original = next(row for row in rows if row['event'] == 'read.schema')
        assert original['rc'] == 0 and original['winner'] == nodes[4]['generation']
        assert original['schema_hash'] != nodes[5]['hash']
        assert any(r['hash'] == original['schema_hash'] and r['generation'] == lookup['winner']
                   for r in lookup['before']['chains'])


def check_singleton(name, before, after, events):
    target, term, old_value, new_value = SINGLETON_CHANGES[name]
    assert after[-1]['event'] == 'change' and after[-1]['rc'] == 0
    old, new = bound_nodes(before[-1]), bound_nodes(after[-1])
    assert (old[term]['value'], new[term]['value']) == (old_value, new_value)
    assert old[target]['hash'] != new[target]['hash']
    assert all(old[target][k] == new[target][k] for k in ('generation', 'parent', 'prev', 'next'))
    if events:
        hooks = [r['event'] for r in after if r['operation'] == after[-1]['operation']]
        assert 'lyd_unlink_hash.before' in hooks and 'lyd_insert_hash.after' in hooks
        assert 'lyd_unlink_ignore_lyds.before' not in hooks


def verify(driver, plain):
    counts = dict(rejections=0, empty_parses=0, zero_outputs=0, positive_reads=0, singleton_changes=0, skips=0)
    files = sorted((ROOT / 'cases/candidates').glob('*.calls'))
    assert len(files) == 29
    for mode in ('--quiet', '--events'):
        for instrumented, binary in ((True, driver), (False, plain)):
            def run(script, schema_options=('--read-schema',)):
                result = native_run(binary, instrumented=instrumented, options=[mode, *schema_options],
                                    input=script, timeout=30)
                return result.returncode, replay_rows(result.stdout, instrumented), result.stdout
            for file in files:
                script = read_script(file)
                prefix, _ = split_refusal(script)
                schema_options = () if file.name in DEFAULT_SCHEMA_CANDIDATES else ('--read-schema',)
                rc, before, accepted = run(prefix, schema_options)
                assert rc == 0, (file.name, 'setup', rc)
                completion(prefix, before)
                validate(prefix, before, read_context=bool(schema_options))
                if file.name in SECOND_LEADERS or file.name in LINEAR_MISSES or file.name == 'change-two-instances.calls':
                    check_selection(file.name, before)
                rc, after, refused = run(script, schema_options)
                if file.name in SINGLETON_CHANGES:
                    assert rc == 0, (file.name, mode, instrumented, rc)
                    completion(script, after)
                    validate(script, after, read_context=bool(schema_options))
                    check_singleton(file.name, before, after, instrumented and mode == '--events')
                    counts['singleton_changes'] += 1
                    continue
                assert rc == 4 and refused == accepted, (file.name, mode, instrumented, rc)
                counts['rejections'] += 1
            # Retained schema results and physical printing remain supported.
            script = read_script(ROOT / 'cases/lifetime/retained-reads.calls')
            result = native_run(binary, instrumented=instrumented, options=[mode],
                                input=script, capture_output=True, timeout=30)
            assert result.returncode == 0
            rows = replay_rows(result.stdout, instrumented)
            completion(script, rows)
            validate(script, rows)
            lookup = next(row for row in rows if row['event'] == 'read.schema')
            bindings = {b['handle']: b['generation'] for b in rows[-1]['bindings']}
            assert (lookup['winner'], lookup['current_parent']) == (bindings[16], bindings[2])
            counts['positive_reads'] += 4
            script = read_script(ROOT / 'cases/read/read-empty-parser.calls')
            rc, rows, _ = run(script)
            assert rc == 0
            completion(script, rows)
            validate(script, rows)
            outputs = [r for r in rows if r['event'] in ('parse', 'parse-xml')]
            assert len(outputs) == 4 and all(r['rc'] == r['output_generation'] == 0 for r in outputs)
            counts['empty_parses'] += len(outputs)
            for request in ('print 1', 'validate 1', 'rewind 1', 'child 2 1 0',
                            'dup 2 1 0 1', 'dup-to-context 2 1 0 1', 'free 1',
                            'free-root 1', 'instance 0 1', 'read-instance 0 1', 'equal 1 0 1'):
                prefix = 'parse-xml 1 <!--empty-->\n'
                rc, before, accepted = run(prefix)
                assert rc == 0
                completion(prefix, before)
                validate(prefix, before, read_context=True)
                rc, _, refused = run(prefix + request + '\n')
                assert rc == 4 and refused == accepted, (request, mode, instrumented, rc)
                counts['rejections'] += 1
            for command in ('root 1 c', 'term 1 2 p A', 'list 1 2 i A', 'opaque 1 0 u A',
                            'opaque-invalid-xml 1 0', 'dup 1 2 0 1', 'dup-to-context 1 2 0 1',
                            'child 1 2 0', 'rewind 2'):
                script = 'context\nroot 2 c\nterm 3 2 p A\n' + command + '\n'
                rc, rows, _ = run(script)
                assert rc == 0
                validate(script, rows)
                # Mutate just the completed output, so verbose observation
                # cannot fail earlier on an unrelated construction snapshot.
                mutant = copy.deepcopy(rows)
                row = mutant[-1]
                assert row['event'] == command.split()[0] and row['rc'] == 0 and row['output_generation']
                handle = row['output_handle']
                row['output_generation'] = 0
                for binding in row['bindings']:
                    if binding['handle'] == handle:
                        binding['generation'] = 0
                        if command.startswith('rewind'):
                            binding['revision'] += 1
                            binding['operation'] = row['operation']
                for snapshot in mutant:
                    if snapshot['operation'] == 4:
                        for node in snapshot.get('nodes', []):
                            if node['creation_operation'] == 4: node['id'] = 0
                try:
                    validate(script, mutant)
                except AssertionError as error:
                    assert str(error) == 'invalid returned binding', (command, error)
                else:
                    raise AssertionError(('accepted generation-zero non-parser output', command))
                counts['zero_outputs'] += 1
            # These paths do not compare payloads. Printing uses physical
            # children with JSON/SHRINK, and schema reads use schema callbacks.
            script = read_script(ROOT / 'cases/candidates/equal-retained-any.calls')
            script = script[:script.rindex('equal 1 2')] + 'schema 2 31\nread-schema 31 31 2\nprint 2\nprint 3\nequal 0 2 1\n'
            rc, rows, _ = run(script)
            assert rc == 0
            completion(script, rows)
            validate(script, rows)
            counts['positive_reads'] += 5
            # Non-key leaf change and user-ordered leaf-list change do not
            # re-choose a sorting leader or destination anchor from children_ht.
            script = read_script(ROOT / 'cases/candidates/change-remote-last.calls')
            script = script[:script.rindex('change 14 4')] + 'change 11 Z\n'
            rc, rows, _ = run(script, ())
            assert rc == 0
            completion(script, rows)
            validate(script, rows)
            counts['positive_reads'] += 1
            script = (
                'context module m {yang-version 1.1;namespace urn:m;prefix m;'
                'container c {leaf p {type string;}leaf q {type string;}'
                'leaf-list ll {type string;ordered-by user;}}}\n'
                'root 1 c\nterm 2 1 p A\nterm 3 1 q B\nterm 4 1 ll A\nterm 5 1 ll B\n'
                'root 10 c\nterm 11 10 ll C\nU 4\nU 5\nrecord-as 1 11 4 0\n'
                'change 4 Z\n'
            )
            rc, rows, _ = run(script)
            assert rc == 0
            completion(script, rows)
            validate(script, rows)
            counts['positive_reads'] += 1
    print(json.dumps({'candidate_inputs': counts}), flush=True)
    return counts



def verify_retained_substitutions(driver, plain):
    """An incomplete positive schedule cannot satisfy argument rejection tests."""
    import check
    from evidence_test import request_substitutions
    check.binary, check.plain = pathlib.Path(driver), pathlib.Path(plain)
    controls = 0
    for name in sorted(check.REFUSALS):
        script = read_script(ROOT / 'cases' / (name + '.calls'))
        for unmodified in (False, True):
            rc, rows = check.run(name, unmodified=unmodified)
            assert rc == 4
            prefix = check.accepted_prefix(name)
            assert request_substitutions(prefix, rows, rows) > 0
            try:
                request_substitutions(script, rows, rows)
            except AssertionError as error:
                assert str(error) == 'incomplete/out-of-order completed commands', str(error)
            else:
                raise AssertionError('accepted incomplete request-substitution control')
            controls += 1
    print(json.dumps(dict(retained_substitution_controls=controls, skips=0)), flush=True)
