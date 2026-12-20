# SPDX-License-Identifier: BSD-3-Clause
"""Measure public calls and validator work on identical main and head requests."""
import json
import pathlib
import sys
import tempfile
import unittest
from unittest.mock import patch

from cursor_work_test import ROOT, decode_counts, historical_validator, probe, quiet_rows, siblings
from drivers import verify_driver
from identity import Comparison, validate
from transport import run

BASE = 'cd8152286e79314235f48eafef88021af6e3d9a8'


def baseline(name):
    path = BASE + ':conformance/oracle/native_registration/' + name
    return run(['git', 'show', path], cwd=ROOT, check=True, text=True).stdout


def measure(binary, script, validator, replay, plain, values):
    result = run([binary, '--quiet', '--read-schema'], input=script, check=True)
    equality = ([] if plain else ['read.compare']) + ['read.equal', 'equal']
    events = ['parse', 'parse', 'child'] + equality * 2 + [
        'read.selection.instance', 'read-instance', 'read.selection.value', 'read-value']
    counts = decode_counts(result.stderr, [b'equal', b'equal', b'read-instance', b'read-value'])
    assert all(p > 0 and a > 0 for p, a in counts)
    rows = quiet_rows(result, script, plain, events)
    first, second = [row['output_generation'] for row in rows[1:3]]
    assert first != second and siblings(rows[1], values)
    children = siblings(rows[2], values)
    assert rows[3]['output_generation'] == children[-1]
    for row in rows[4:-4]:
        if row['event'] == 'read.equal':
            assert (row['left_generation'], row['right_generation'], row['options']) == (first, second, 1)
    for row, value in ((rows[-4], values[-1]), (rows[-2], '0')):
        assert row['start_generation'] == row['target_generation'] == children[-1]
        assert row['queried_parent'] == second and row['winner'] == children[values.index(value)]
    assert rows[-2]['value'] == '30'
    lines = 0

    def trace(frame, event, arg):
        nonlocal lines
        if event == 'line' and frame.f_code.co_filename == validator.__code__.co_filename:
            lines += 1
        return trace

    sys.settrace(trace)
    try:
        validator(script, rows, **({'comparison': replay} if replay else {}))
    finally:
        sys.settrace(None)
    return counts, lines


def verify():
    old = historical_validator(BASE)
    with tempfile.TemporaryDirectory(dir=ROOT / '.build') as temp:
        for plain in (False, True):
            binaries = []
            for label, src in [('main', baseline('driver.c')), ('head', (ROOT / 'driver.c').read_text())]:
                binary = probe(pathlib.Path(temp), label, src, plain)
                verify_driver(binary, not plain)
                binaries.append(binary)
            for n in (16, 64):
                for reverse in (False, True):
                    values = [str(i % 7) for i in range(n)]
                    if reverse: values.reverse()
                    tree = json.dumps({'m:c': {'ll': values}})
                    script = (f'parse 1 {tree}\nparse 2 {tree}\nchild 3 2 {n-1}\n'
                              'equal 1 2 1\nequal 1 2 1\nread-instance 3 3 2\nread-value 3 3 2 0\n')
                    main, before = measure(binaries[0], script, old, None, plain, values)
                    replay = Comparison()
                    head, after = measure(binaries[1], script, validate, replay, plain, values)
                    assert main[:2] == head[:2] and main[0] == main[1]
                    for i in (2, 3):
                        probes, allocs = (head[i][j] - main[i][j] for j in (0, 1))
                        assert (0 if plain else i) <= probes <= (0 if plain else 8), (main, head)
                        assert allocs == ((0, 10) if plain else (6, 28))[i-2], (main, head)
                    assert replay.hits and 0 < replay.visits < 32*n and 0 < after <= 2*before and before <= 1 << 26
                    print(json.dumps(dict(incremental_work=n, reverse=reverse, plain=plain,
                                          main=main, head=head, lines=[before, after], visits=replay.visits)))


class WorkContract(unittest.TestCase):
    def test_credit(self):
        import os
        from drivers import comparison_driver
        values = [str(i % 7) for i in range(16)]
        tree = json.dumps({'m:c': {'ll': values}})
        request = (f'parse 1 {tree}\nparse 2 {tree}\nchild 3 2 15\n'
                   'equal 1 2 1\nequal 1 2 1\nread-instance 3 3 2\nread-value 3 3 2 0\n')
        counts = b'equal 1 2\nequal 1 2\nread-instance 1 2\nread-value 1 2\n'
        for plain, path in enumerate((os.environ['YANG_NATIVE_REGISTRATION_DRIVER'], comparison_driver())):
            proc = run([path, '--quiet', '--read-schema'], input=request, check=True)
            def credit(data):
                proc.stderr = data
                with patch(__name__ + '.run', return_value=proc):
                    measure(path, request, validate, Comparison(), plain, values)
            credit(counts)
            for bad in (counts[:-1], counts.replace(b'\n', b'\r'), counts.replace(b'\n', b'\r\n'),
                        counts.replace(b' 1 ', b' +01 '), counts.replace(b' 2', b' 02'),
                        counts.replace(b' 1', b' 18446744073709551616'), counts.replace(b' ', b'  ')):
                with self.subTest(plain=plain, bad=bad), self.assertRaises(AssertionError):
                    credit(bad)

            with self.assertRaisesRegex(AssertionError, 'work driver role'):
                with patch(__name__ + '.run', return_value=proc):
                    proc.stderr = counts
                    measure(path, request, validate, Comparison(), not plain, values)
            from transport import decode_rows
            original = proc.stdout
            for field in ('winner', 'logs', 'value', 'operands', 'schedule'):
                rows = decode_rows(original)
                if field == 'winner': rows[-2]['winner'] = 0
                elif field == 'logs': rows[-1]['logs'] = [dict(level=2, line=0, code=0)]
                elif field == 'value': rows[1]['nodes'][-1]['value'] = '7878'
                elif field == 'operands': rows[-2]['start_generation'] = 0
                else: rows.pop(3)
                proc.stdout = b''.join(json.dumps(r).encode() + b'\n' for r in rows)
                with self.subTest(plain=plain, field=field), self.assertRaises(AssertionError):
                    credit(counts)


if __name__ == '__main__':
    verify()
