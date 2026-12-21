# SPDX-License-Identifier: BSD-3-Clause
"""Transport controls use synthetic producers, never native role evidence."""
import json
import pathlib
import sys
import tempfile
import unittest
from unittest.mock import patch

from transport import TransportError, decode_rows, read_script, run, split_refusal


class TransportControls(unittest.TestCase):
    def test_refusal_framing(self):
        prefix = b'parse 1 {} \r\n'
        for suffix in (b'next\xc2\xa0', b'next\r', b'next  ', b'\xff'):
            command = b'read-cursor ' + suffix
            with patch.object(pathlib.Path, 'read_bytes', return_value=prefix + command + b'\n'):
                before, last = split_refusal(read_script(pathlib.Path('fixture')))
            self.assertEqual(before.encode(), prefix)
            self.assertEqual(last.encode('utf-8', 'surrogateescape'), command)

    def test_strict_jsonl(self):
        record = json.dumps({'event': 'control'})
        self.assertEqual(decode_rows((record + '\n').encode()), [{'event': 'control'}])
        malformed = [b'{"event":"\xff"}\n', b'{"event":"\xfe"}\n', b'{}',
                     b'{}\r\n', b'{}\n\n', b'\xef\xbb\xbf{}\n']
        malformed.extend(b'{"n":' + token + b'}\n' for token in (b'Infinity', b'-Infinity', b'NaN'))
        for encoding in ('utf-16', 'utf-16-le', 'utf-16-be', 'utf-32', 'utf-32-le', 'utf-32-be'):
            malformed.append(record.encode(encoding) + b'\n')
        for output in malformed:
            with self.subTest(output=output):
                with self.assertRaises((ValueError, UnicodeError)):
                    decode_rows(output)

    def test_unique_members(self):
        for row in (r'{"length":9,"length":0}', r'{"prefixes":[{"uri":"ff","u\u0072i":"aa"}]}',
                    r'{"prefix":null,"prefix":""}', r'{"rows":[],"rows":[]}'):
            with self.assertRaisesRegex(TransportError, 'duplicate'):
                decode_rows(row + '\n')

    def test_optimized_execution(self):
        result = run([sys.executable, '-O', '-c', 'import identity'], cwd=pathlib.Path(__file__).parent)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b'require Python assertions', result.stderr)

    def test_capture_budgets(self):
        cases = (
            ('stdout', {'MAX_STDOUT': 1024}, 'import os; os.write(1, b"x\\n" * 65536)'),
            ('stderr', {'MAX_STDERR': 1024}, 'import os; os.write(2, b"x" * 65536)'),
            ('record', {'MAX_RECORD': 1024}, 'import os; os.write(1, b"x" * 65536)'),
            ('records', {'MAX_RECORDS': 3}, 'import os; os.write(1, b"{}\\n" * 65536)'),
        )
        for name, budgets, program in cases:
            with self.subTest(name=name), patch.multiple('transport', **budgets):
                with self.assertRaisesRegex(TransportError, 'budget exceeded'):
                    run([sys.executable, '-c', program], timeout=5)

    def test_separate_pipes(self):
        result = run([sys.executable, '-c', 'import os; os.write(1,b"{}\\n"); os.write(2,b"diagnostic")'])
        self.assertEqual(decode_rows(result.stdout), [{}])
        self.assertEqual(result.stderr, b'diagnostic')

    def test_worker_cleanup(self):
        # A worker inherits the lock before the parent exhausts capture.
        # Killing the parent alone leaves the lock held for ten seconds.
        program = """
import fcntl, os, time
with open('worker', 'w') as f:
    fcntl.flock(f, fcntl.LOCK_EX)
    if os.fork():
        os.write(1, b'overflow')
    time.sleep(10)
"""
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaisesRegex(TransportError, 'stdout byte budget'):
                run([sys.executable, '-c', program], cwd=tmp, stdout_limit=1)
            run(['flock', '-w', '2', 'worker', 'true'], cwd=tmp, check=True, timeout=5)


if __name__ == '__main__':
    unittest.main()
