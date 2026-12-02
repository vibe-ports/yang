# SPDX-License-Identifier: BSD-3-Clause
"""Live terminal snapshot comparison controls for both native builds."""
import copy
import json
import os
import pathlib
import sys
import unittest

import check
from drivers import comparison_driver
from protocol import encoded
import identity
from evidence_test import replay

# Independent expected stops, including all shared snapshot-producing families.
CASES = {
    'merge2-before': (11, 'boundary.merge2-driver-safe-prefix'),
    'merge2-defined': (12, 'boundary.merge2-driver-safe-prefix'),
    'merge2-successor': (13, 'boundary.merge2-driver-safe-prefix'),
    'merge2-unsorted': (12, 'boundary.merge2-driver-safe-prefix'),
    'find-next-watchdog': (4, 'boundary.watchdog.find-next-cycle'),
    'free-slot-cap': (13, 'boundary.primitive-free-slot-cap'),
    'dead-occurrence': (5, 'boundary.tombstoned-semantic-probe'),
    'lifetime/retained-links': (16, 'boundary.retained-dangling-links'),
}


def terminal_work(validator, script, rows):
    """Count executed Python lines in the terminal normalization, not wall time."""
    count = 0
    def trace(frame, event, arg):
        nonlocal count
        if event == 'line' and frame.f_code.co_filename == validator.__code__.co_filename:
            parent = frame
            while parent and parent.f_code is not validator.__code__:
                parent = parent.f_back
            if parent and parent.f_locals.get('operation') == rows[-1]['operation']:
                count += 1
        return trace
    sys.settrace(trace)
    try:
        validator(script, rows)
    finally:
        sys.settrace(None)
    return count


def work_replay(size, plain=False):
    # Reverse insertion order with duplicate-heavy native leaf-list values.
    script = 'root 100 c\n' + ''.join(
        f'term {i+101} 100 ll QQ==\n' for i in reversed(range(size)))
    script += 'new 8 0\n' + 'insert 1 7 0\n' * 8 + 'insert 1 7 0\n'
    return script, replay(script, read=False, plain=plain)


class TerminalEvidence(unittest.TestCase):
    def test_allocation_refusal_snapshot(self):
        # OOM is not induced in libyang. Exercise its emitted snapshot layout
        # with an independently requested new(), keeping exit 5 fail-closed.
        from check_test import snapshot
        from identity import request_evidence
        ready = snapshot('driver.ready.actual-children-callback', 0)
        ready.update(nodes=ready['nodes'][:5], node_count=5, bindings=[])
        row = snapshot('boundary.new-null', 2)
        row['request'] = request_evidence(['new', '8', '1'])
        rows = [ready, snapshot('root', 1), row]
        script = 'root 1 c\nnew 8 1\n'
        expected = identity.validate(script, rows)
        for field in ('rc', 'diagnostic', 'value'):
            mutant = copy.deepcopy(rows)
            if field == 'rc': mutant[-1]['rc'] = 7
            elif field == 'diagnostic':
                mutant[-1]['diagnostics'].append(dict(code=7, context_generation=1, msg=encoded('terminal diagnostic')))
            else: mutant[-1]['nodes'][1]['value'] = encoded('terminal changed')
            self.assertNotEqual(expected, identity.validate(script, mutant))

    def test_terminal_record_inventory(self):
        import re
        source = (check.root / 'driver.c').read_text()
        labels = set(re.findall(r'"(boundary\.[a-z0-9.-]+)', source))
        self.assertEqual(labels, identity.BOUNDARY_COMMANDS.keys() | {'boundary.watchdog'})
        # Async alarm records cannot claim a usable snapshot, even on both peers.
        from check_test import snapshot
        ready = snapshot('driver.ready.actual-children-callback', 0)
        for rows in ([dict(event='boundary.watchdog', classification='nontermination-or-unsafe-traversal')],
                     [ready, dict(event='boundary.watchdog', classification='nontermination-or-unsafe-traversal')]):
            with self.assertRaises((AssertionError, KeyError)):
                identity.validate('dump\n', rows)

    def test_terminal_projection_work(self):
        for plain in (False, True):
            previous = 0
            for size in (16, 32, 64):
                script, rows = work_replay(size, plain)
                self.assertEqual(rows[-1]['event'], 'boundary.primitive-free-slot-cap')
                count = terminal_work(identity.validate, script, rows)
                self.assertLess(count, 300 * (size + 20))
                if previous:
                    self.assertLess(count, 3 * previous)
                previous = count
                print(json.dumps(dict(terminal_work_lines=count, size=size, unmodified=plain)))

    def test_terminal_snapshots(self):
        check.binary = pathlib.Path(os.environ['YANG_NATIVE_REGISTRATION_DRIVER'])
        check.plain = comparison_driver(check.binary)
        for name, stop in CASES.items():
            self.assertEqual(check.STOPS[name], stop)
            rc, left = check.run(name)
            plain_rc, right = check.run(name, unmodified=True)
            check.compare_control(name, rc, left, plain_rc, right)
            for side in ('instrumented', 'unmodified'):
                for field in ('rc', 'diagnostic', 'value'):
                    with self.subTest(case=name, side=side, field=field):
                        a, b = copy.deepcopy(left), copy.deepcopy(right)
                        row = (a if side == 'instrumented' else b)[-1]
                        self.assertEqual((row['operation'], row['event']), stop)
                        if field == 'rc':
                            row['rc'] = 7
                        elif field == 'diagnostic':
                            row['diagnostics'].append(dict(code=7, context_generation=1,
                                msg=encoded('terminal diagnostic'), path=encoded('/m:c'), apptag=encoded('terminal')))
                        else:
                            node = next(n for n in row['nodes'] if n['alive'] and 'value' in n)
                            node['value'] = encoded('terminal changed')
                        with self.assertRaises(AssertionError):
                            check.compare_control(name, rc, a, plain_rc, b)
                        print(json.dumps(dict(case=name, peer=side, field=field, rejected=True)))


if __name__ == '__main__':
    unittest.main()
