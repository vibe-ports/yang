# SPDX-License-Identifier: BSD-3-Clause
"""Negative controls derived from the exact live captures used for comparison."""
import copy
import json
import os
import pathlib
import subprocess
import sys
import types
import unittest
from unittest.mock import patch

import check
import custom_schema_test as custom
from cursor_work_test import BASE, ROOT, measurements
from drivers import comparison_driver, native_run, verify_pair
from identity import completion, validate
from transport import decode_rows, run


class CursorContracts(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.drivers = pathlib.Path(os.environ['YANG_NATIVE_REGISTRATION_DRIVER']), comparison_driver()
        verify_pair(*cls.drivers)

    def captures(self, script, mode):
        return [native_run(driver, instrumented=not plain, options=[mode, '--read-schema'],
                           input=script, check=True).stdout for plain, driver in enumerate(self.drivers)]

    def test_selection_owner(self):
        for command in ('read-run', 'read-schema', 'read-instance', 'read-value', 'read-opaque'):
            for setup, args in (('root 1 c\nterm 2 1 p P\n', '2 2'),
                                ('root 1 c\nterm 2 1 ll a\nterm 3 1 ll b\nterm 4 1 ll c\nchild 5 1 0\n', '4 5')):
                for mode in ('--quiet', '--events'):
                    script = setup + command + ' ' + args + ' 1\n'
                    peers = list(map(decode_rows, self.captures(script, mode)))
                    check.compare_custom(script, *peers)
                    for rows in peers:
                        for row in rows[-2:]:
                            row['request'][-1] = '32'
                        rows[-2]['queried_parent'] = check.by_handle(rows[-1])[2]['generation']
                        self.assertEqual(rows[-2]['before'], {'present': False})
                    with self.subTest(command=command, mode=mode, args=args), self.assertRaises(AssertionError):
                        check.compare_custom(script[:-2] + '2\n', *peers)

    def test_transient(self):
        script = check.request_script('cursor/opaque')
        for mode in ('--quiet', '--events'):
            clean = list(map(decode_rows, self.captures(script, mode)))
            check.compare_custom(script, *clean)
            for side in (0, 1):
                peers = copy.deepcopy(clean)
                rows = peers[side]
                i = next(i for i, r in enumerate(rows) if r['operation'] == 10)
                state = rows[i + 1]
                self.assertEqual(state['event'], 'read-cursor')
                for event in ('lyd_unlink_ignore_lyds.before', 'lyd_unlink_ignore_lyds.after',
                              'lyd_insert_after_node.before', 'lyd_insert_after_node.after'):
                    hook = copy.deepcopy(state)
                    n = check.by_handle(hook)[4]
                    hook.update(event=event, node_generation=n['generation'])
                    if event in ('lyd_unlink_ignore_lyds.after', 'lyd_insert_after_node.before'):
                        nodes = {node['generation']: node for node in hook['nodes']}
                        nodes[n['prev']]['next'] = n['next']
                        nodes[n['next']]['prev'] = n['prev']
                        n.update(parent=0, prev=n['generation'], next=0)
                    rows.insert(i, hook)
                    i += 1
                with self.subTest(mode=mode, side=side), self.assertRaises(AssertionError):
                    check.compare_custom(script, *peers)

    def test_xml_callback(self):
        script = ('parse-xml 1 <u xmlns="urn:m" xmlns:p="urn:m">p:x</u>\n'
                  'read-opaque 1 1 0 u\nread-cursor stay\n')
        for mode in ('--quiet', '--events'):
            clean = list(map(decode_rows, self.captures(script, mode)))
            check.compare_custom(script, *clean)
            for side in (0, 1):
                peers = copy.deepcopy(clean)
                rows = peers[side]
                rows.insert(-2, dict(rows[-1], event='prefix.replace.before',
                                     node_generation=rows[-2]['winner']))
                with self.subTest(mode=mode, side=side), self.assertRaisesRegex(AssertionError, 'intermediate cursor'):
                    check.compare_custom(script, *peers)

    def test_terminal_order(self):
        for command in ('read-run', 'read-schema', 'read-value', 'read-opaque', 'read-instance'):
            script = 'root 1 c\nterm 2 1 p v\nfree 2\n' + command + ' 0 2\n'
            for mode in ('--quiet', '--events'):
                for raw in self.captures(script, mode):
                    rows = decode_rows(raw)
                    completion(script, rows, (4, 'boundary.tombstoned-handle'))
                    validate(script, rows)
                    rows[-1]['request'][1] = '313233'
                    with self.subTest(command=command, mode=mode), self.assertRaises(AssertionError):
                        validate(script.replace(' 0 2\n', ' 123 2\n'), rows)

    def test_validation_work(self):
        # Main predates cursor actions. Run its selection validator and the
        # current one over identical duplicate-heavy, descending inputs.
        def pinned(module):
            path = BASE + ':conformance/oracle/native_registration/' + module + '.py'
            source = run(['git', 'show', path], cwd=ROOT, check=True, text=True).stdout
            result = types.ModuleType(module)
            exec(compile(source, path, 'exec'), vars(result))
            return result
        with patch.dict(sys.modules, protocol=pinned('protocol')):
            baseline = pinned('identity')
        for size in (16, 64):
            values = [str(i % 7) for i in reversed(range(size))]
            script = 'parse 1 ' + json.dumps({'m:c': {'ll': values}}) + f'\nchild 2 1 {size-1}\n' + 'read-schema 2 2 1\n' * 8
            for plain, raw in enumerate(self.captures(script, '--quiet')):
                rows = decode_rows(raw)
                counts = []
                # The earlier closed schema layout predates G2d dispatch.
                old = copy.deepcopy(rows)
                for row in old:
                    for schema in row.get('schemas', []):
                        schema.pop('dispatch', None)
                for consumer, evidence in ((baseline.validate, old), (validate, rows)):
                    count = 0
                    def trace(frame, event, arg):
                        nonlocal count
                        if event == 'line' and frame.f_code.co_filename == consumer.__code__.co_filename:
                            count += 1
                        return trace
                    sys.settrace(trace)
                    try:
                        consumer(script, evidence)
                    finally:
                        sys.settrace(None)
                    counts.append(count)
                main, head = counts
                self.assertTrue(0 < head <= main * 2, counts)
                print(f'identity lines size={size} plain={plain} main={main} head={head}')

    def test_normalized_validation(self):
        script = 'root 1 c\nvalidate 1\n'
        a, b = map(decode_rows, self.captures(script, '--quiet'))
        for rows, line in ((a, 11), (b, 12)):
            rows[-1]['diagnostics'] = [dict(code=6, context_generation=1,
                                           msg=f'Internal error (first.c:{line}).'.encode().hex())]
        self.assertEqual(check.compared_results('custom', a, {}), check.compared_results('custom', b, {}))
        b[-1]['diagnostics'][0]['code'] = 7
        self.assertNotEqual(check.compared_results('custom', a, {}), check.compared_results('custom', b, {}))

    def test_work_evidence(self):
        values = [str(i % 7) for i in range(16)]
        script = 'parse 1 ' + json.dumps({'m:c': {'ll': values}}) + '\nchild 2 1 15\nread-schema 2 2 1\n'
        for steps in (0, 15):
            request = script + 'read-cursor next\n' * steps
            stderr = b'read-schema 1 1\n' + b'read-cursor 0 1\n' * steps
            for plain, raw in enumerate(self.captures(request, '--quiet')):
                def verify(output, counts=stderr, role=plain):
                    return measurements(subprocess.CompletedProcess([], 0, output, counts), request, values, role, steps)
                self.assertEqual(len(verify(raw)), steps + 1)
                with self.assertRaises(AssertionError):
                    verify(b'{"rc":false}\n', b'bogus 1 1\n' + b'bogus 0 1\n' * steps)
                with self.assertRaisesRegex(AssertionError, 'work driver role'):
                    verify(raw, role=not plain)
                for bad in (stderr[:-1], stderr + b'\n', stderr.replace(b'\n', b'\r\n'),
                            stderr.replace(b'read-schema', b'bogus'), stderr.replace(b' 1 ', b' +1 '),
                            stderr.replace(b' 1 ', b' 01 '), stderr.replace(b' 1 ', b'  1 ')):
                    with self.assertRaisesRegex(AssertionError, 'measurement'):
                        verify(raw, bad)
                for field in ('winner', 'rc', 'request', 'visits' if steps else 'target_generation'):
                    rows = decode_rows(raw)
                    rows[-2][field] = [] if field == 'request' else 0 if field != 'rc' else False
                    with self.assertRaises(AssertionError):
                        verify(b''.join(json.dumps(r).encode() + b'\n' for r in rows))

    def test_pre_entry(self):
        script = 'root 1 c\nterm 2 1 p v\nfree 2\nequal 1 2 1\n'
        for output in self.captures(script, '--events'):
            rows = decode_rows(output)
            validate(script, rows)
            last = rows[-1]
            rows.insert(-1, dict(event='read.compare', operation=4, request=last['request'],
                                 left=check.by_handle(rows[-2])[1]['generation'], right=last['generation'], options=1))
            with self.assertRaises(AssertionError):
                validate(script, rows)

    def test_storage_presence(self):
        script = 'root 1 c\nread-run 1 1\nread-cursor stay\n'
        a, b = map(decode_rows, self.captures(script, '--quiet'))
        check.compare_custom(script, a, b)
        a[-1]['working_rb_root'] = 0
        with self.assertRaises(AssertionError):
            check.compare_custom(script, a, b)
        del a[-1]['working_rb_root']
        for peer in (a, b):
            for row in peer:
                for entry in row.get('tables', []):
                    entry['storage'] = {'present': False}
        with self.assertRaises(AssertionError):
            check.compare_custom(script, a, b)

    def test_refusal_prefix(self):
        script = 'root 1 c\nread-run 0 1\nread-cursor stay\n'
        for mode in ('--quiet', '--events'):
            before = custom.paired(*self.drivers, script, mode)
            for replacement in (b'false', b'0.0', b'0 '):
                def altered(*args, **kwargs):
                    result = native_run(*args, **kwargs)
                    self.assertEqual(result.returncode, 4)
                    self.assertIn(b'"visits":0', result.stdout)
                    result.stdout = result.stdout.replace(b'"visits":0', b'"visits":' + replacement)
                    return result
                with self.subTest(mode=mode, value=replacement), patch.object(custom, 'native_run', altered):
                    with self.assertRaisesRegex(AssertionError, 'rejected command entered native code'):
                        custom.rejected(*self.drivers, script, 'read-cursor backward', mode, before)


if __name__ == '__main__':
    unittest.main()
