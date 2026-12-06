# SPDX-License-Identifier: BSD-3-Clause
"""Input validation controls for retained candidates and empty parser evidence."""
import copy
import json
import pathlib

from drivers import native_run
from identity import completion, validate
from transport import decode_rows

ROOT = pathlib.Path(__file__).resolve().parent


def verify(driver, plain):
    counts = dict(rejections=0, empty_parses=0, zero_outputs=0, positive_reads=0, skips=0)
    files = sorted((ROOT / 'cases/candidates').glob('*.calls'))
    assert len(files) == 17
    for mode in ('--quiet', '--events'):
        for instrumented, binary in ((True, driver), (False, plain)):
            def run(script):
                result = native_run(binary, instrumented=instrumented, options=[mode, '--read-schema'],
                                    input=script, timeout=30)
                return result.returncode, decode_rows(result.stdout)
            for file in files:
                script = file.read_text()
                prefix = script[:script.rstrip().rindex('\n') + 1]
                rc, before = run(prefix)
                assert rc == 0, (file.name, 'setup', rc)
                completion(prefix, before)
                validate(prefix, before)
                rc, after = run(script)
                assert rc == 4 and after == before, (file.name, mode, instrumented, rc)
                counts['rejections'] += 1
            # Retained schema results and physical printing remain supported.
            script = (ROOT / 'cases/lifetime/retained-reads.calls').read_text()
            result = native_run(binary, instrumented=instrumented, options=[mode],
                                input=script, capture_output=True, timeout=30)
            assert result.returncode == 0
            rows = decode_rows(result.stdout)
            completion(script, rows)
            validate(script, rows)
            lookup = next(row for row in rows if row['event'] == 'read.schema')
            bindings = {b['handle']: b['generation'] for b in rows[-1]['bindings']}
            assert (lookup['winner'], lookup['current_parent']) == (bindings[16], bindings[2])
            counts['positive_reads'] += 4
            script = (ROOT / 'cases/read/read-empty-parser.calls').read_text()
            rc, rows = run(script)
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
                rc, before = run(prefix)
                assert rc == 0
                rc, after = run(prefix + request + '\n')
                assert rc == 4 and after == before, (request, mode, instrumented, rc)
                counts['rejections'] += 1
            for command in ('root 1 c', 'term 1 2 p A', 'list 1 2 i A', 'opaque 1 0 u A',
                            'opaque-invalid-xml 1 0', 'dup 1 2 0 1', 'dup-to-context 1 2 0 1',
                            'child 1 2 0', 'rewind 2'):
                script = 'context\nroot 2 c\nterm 3 2 p A\n' + command + '\n'
                rc, rows = run(script)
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
            script = (ROOT / 'cases/candidates/equal-retained-any.calls').read_text()
            script = script[:script.rindex('equal 1 2')] + 'schema 2 31\nread-schema 31 31 2\nprint 2\nprint 3\nequal 0 2 1\n'
            rc, rows = run(script)
            assert rc == 0
            completion(script, rows)
            validate(script, rows)
            counts['positive_reads'] += 5
    print(json.dumps({'candidate_inputs': counts}), flush=True)
    return counts



def verify_retained_substitutions(driver, plain):
    """An incomplete positive schedule cannot satisfy argument rejection tests."""
    import check
    from evidence_test import request_substitutions
    check.binary, check.plain = pathlib.Path(driver), pathlib.Path(plain)
    controls = 0
    for name in sorted(check.REFUSALS):
        script = (ROOT / 'cases' / (name + '.calls')).read_text()
        for unmodified in (False, True):
            rc, rows = check.run(name, unmodified=unmodified)
            check.retained_refusal(name, rc, rows, unmodified=unmodified)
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
