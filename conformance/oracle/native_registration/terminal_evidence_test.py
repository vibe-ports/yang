# SPDX-License-Identifier: BSD-3-Clause
"""Live terminal snapshot comparison controls for both native builds."""
import copy
import json
import importlib.util
import os
import pathlib
import sys
import unittest

import check
from transport import read_script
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
    'lifetime/retained-links': (13, 'unlink'),
}


def terminal_work(validator, script, rows, terminal_only=True):
    """Count executed Python lines in the terminal normalization, not wall time."""
    count = 0
    def trace(frame, event, arg):
        nonlocal count
        if event == 'line' and frame.f_code.co_filename == validator.__code__.co_filename:
            parent = frame
            while parent and parent.f_code is not validator.__code__:
                parent = parent.f_back
            if parent and (not terminal_only or parent.f_locals.get('operation') == rows[-1]['operation']):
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


def replace_table(rows, identity_number):
    """Retire one table and give its identical storage fresh local identities."""
    mutant = copy.deepcopy(rows)
    row = mutant[-1]
    new = row['table_count'] + 1
    occurrences = {}
    def walk(value):
        if isinstance(value, dict):
            if value.get('present') and value.get('identity') == identity_number:
                value['identity'] = new
                for item in value['chains']:
                    old = item['occurrence']
                    item['occurrence'] = occurrences.setdefault(old, 100000 + len(occurrences))
            else:
                for item in value.values(): walk(item)
        elif isinstance(value, list):
            for item in value: walk(item)
    entry = next(t for t in row['tables'] if t['identity'] == identity_number)
    replacement = copy.deepcopy(entry)
    entry['alive'] = False
    entry.pop('storage', None)
    row['tables'].append(replacement)
    walk(row)
    replacement['identity'] = new
    row['table_count'] = new
    return mutant


def archive_case(name, script, rows, mutant):
    directory = check.root / '.build/round10/terminal-cases'
    directory.mkdir(parents=True, exist_ok=True)
    (directory / (name.replace('/', '-') + '.json')).write_text(
        json.dumps(dict(script=script, rows=rows, mutant=mutant)))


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

    def test_terminal_table_continuity(self):
        # Every shared snapshot kind gets live controls on both peers. Keep a
        # non-bootstrap generic table even in schedules about owned children.
        for name, (_, event) in CASES.items():
            script = (check.accepted_prefix(name) if name in check.REFUSALS else
                      read_script(check.root / 'cases' / (name + '.calls')))
            if 'new 8 ' not in script:
                script = 'new 8 0\ninsert 4000 7 0\n' + script
            for plain in (False, True):
                rows = replay(script, read=False, plain=plain)
                self.assertEqual(rows[-1]['event'], event)
                identity.validate(script, rows)
                mutant = replace_table(rows, rows[-1]['table']['identity'])
                for project in (False, True):
                    with self.subTest(case=name, plain=plain, project=project), self.assertRaisesRegex(AssertionError, 'table identity|generic storage'):
                        identity.validate(script, mutant, project=project)
                # Preserve actual controls/mutants for independent pre-fix proof.
                archive_case(name + str(plain), script, rows, mutant)

    def test_other_boundary_table_continuity(self):
        # Callback-only boundaries are unreachable after the shared admission
        # guard. Relabel its native snapshot, without claiming native execution.
        name = 'merge2-defined'
        script = 'new 8 0\ninsert 4000 7 0\n' + read_script(check.root / 'cases' / (name + '.calls'))
        for plain in (False, True):
            source = replay(script, read=False, plain=plain)
            for event in ('boundary.merge2-before-uninitialized-continuation',
                          'boundary.merge2-exhausted-forward-iterator',
                          'boundary.merge2-successor-schema-precondition'):
                rows = copy.deepcopy(source)
                rows[-1]['event'] = event
                identity.validate(script, rows)
                mutant = replace_table(rows, rows[-1]['table']['identity'])
                archive_case(event + str(plain), script, rows, mutant)
                with self.subTest(event=event, plain=plain), self.assertRaisesRegex(AssertionError, 'table identity'):
                    identity.validate(script, mutant)
        # OOM is synthetic: native new() destroys the old generic table. Owned
        # children storage must still survive; this is not an accepted exit 0.
        from identity import request_evidence
        setup = 'root 10 c\n' + ''.join(f'term {i} 10 ll QQ==\n' for i in range(11, 17))
        for plain in (False, True):
            rows = replay(setup, read=False, plain=plain)
            row = copy.deepcopy(rows[-1])
            row.update(event='boundary.new-null', operation=row['operation'] + 1, request=request_evidence(['new', '8', '0']), output_handle=0, output_generation=0)
            rows.append(row)
            script = setup + 'new 8 0\n'
            identity.validate(script, rows)
            owned = next(n['table']['identity'] for n in row['nodes'] if n['id'] == 10)
            mutant = replace_table(rows, owned)
            archive_case('boundary.new-null' + str(plain), script, rows, mutant)
            with self.assertRaisesRegex(AssertionError, 'table identity'):
                identity.validate(script, mutant)
        # These historical stops are no longer reached by retained-link scripts.
        # Exercise only their snapshot contracts with explicitly synthetic rows.
        setup = 'root 10 c\nterm 11 10 p P\nnew 8 0\ninsert 4000 7 0\n'
        for plain in (False, True):
            source = replay(setup, read=False, plain=plain)
            for event, request in (('boundary.remote-last-corrupting-primitive', ['term', '12', '10', 'q', 'Q']),
                                   ('boundary.retained-dangling-links', ['free-root', '10'])):
                rows = copy.deepcopy(source)
                row = copy.deepcopy(rows[-1])
                row.update(event=event, operation=row['operation'] + 1,
                           request=request_evidence(request), node_generation=0, source_generation=0,
                           output_handle=0, output_generation=0)
                if event == 'boundary.retained-dangling-links':
                    # Retain registry storage before making current native links
                    # unavailable, exactly as the driver serializes this layout.
                    storage = {table['identity']: table for _, table in identity.table_records(row) if table.get('present')}
                    for entry in row['tables']:
                        if entry['alive'] and entry['identity'] in storage:
                            entry['storage'] = copy.deepcopy(storage[entry['identity']])
                    for node in row['nodes']:
                        if node['alive'] and node['creation_operation']:
                            retained = {k: node[k] for k in ('generation', 'id', 'creation_operation',
                                        'creation_ordinal', 'source', 'attempt', 'alive')}
                            node.clear()
                            node.update(retained, current='unsafe-native-links')
                rows.append(row)
                script = setup + ' '.join(request) + '\n'
                identity.validate(script, rows)
                mutant = replace_table(rows, row['table']['identity'])
                with self.subTest(event=event, plain=plain), self.assertRaisesRegex(AssertionError, 'table identity|generic storage'):
                    identity.validate(script, mutant)
                archive_case(event + str(plain), script, rows, mutant)

    def test_validation_work_main_head(self):
        from transport import run
        source = run(['git', 'show', 'a10a82a:conformance/oracle/native_registration/identity.py'], cwd=check.root, text=True)
        self.assertEqual(source.returncode, 0, source.stderr)
        path = check.root / '.build/round10/main_identity.py'
        path.write_text(source.stdout)
        spec = importlib.util.spec_from_file_location('main_identity', path)
        baseline = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(baseline)
        measured = []
        for plain in (False, True):
            previous = 0
            for size in (16, 32, 64):
                script, rows = work_replay(size, plain)
                # main used text strings; decode only the changed wire encoding.
                main_rows = copy.deepcopy(rows)
                for row in main_rows:
                    for record in row.get('nodes', []) + row.get('schemas', []):
                        for field in ('schema', 'module', 'name', 'value'):
                            if isinstance(record.get(field), str):
                                record[field] = bytes.fromhex(record[field]).decode('utf-8')
                main = terminal_work(baseline.validate, script, main_rows, terminal_only=False)
                head = terminal_work(identity.validate, script, rows, terminal_only=False)
                self.assertLessEqual(head, main * 2)
                if previous: self.assertLess(head, 4 * previous)
                previous = head
                measured.append(dict(unmodified=plain, size=size, main=main, head=head))
        print(json.dumps(dict(validation_work_main_head=measured)), flush=True)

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
