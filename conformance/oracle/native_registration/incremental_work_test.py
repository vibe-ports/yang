# SPDX-License-Identifier: BSD-3-Clause
"""Measure public calls and validator work on identical main and head requests."""
import json
import pathlib
import sys
import tempfile
import types
from unittest.mock import patch

from cursor_work_test import ROOT, probe
from drivers import verify_driver
from identity import Comparison, validate, completion
from transport import decode_rows, run

BASE = 'cd8152286e79314235f48eafef88021af6e3d9a8'


def baseline(name):
    path = BASE + ':conformance/oracle/native_registration/' + name
    return run(['git', 'show', path], cwd=ROOT, check=True, text=True).stdout


def pinned(name):
    module = types.ModuleType(name)
    exec(compile(baseline(name + '.py'), BASE + '/' + name, 'exec'), vars(module))
    return module


def measure(binary, script, validator, replay):
    result = run([binary, '--quiet', '--read-schema'], input=script, check=True)
    rows = decode_rows(result.stdout)
    completion(script, rows)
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
    assert all(r.get('rc', 0) == 0 for r in rows), 'work replay must succeed'
    labels, counts = [], []
    for line in result.stderr.splitlines():
        label, probes, allocations = line.split()
        labels.append(label)
        counts.append([int(probes), int(allocations)])
    assert labels == [b'equal', b'equal', b'read-instance', b'read-value']
    assert all(p > 0 and a > 0 for p, a in counts)
    return counts, lines


def verify():
    with patch.dict(sys.modules, protocol=pinned('protocol')):
        old = pinned('identity')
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
                    main, before = measure(binaries[0], script, old.validate, None)
                    replay = Comparison()
                    head, after = measure(binaries[1], script, validate, replay)
                    assert main[:3] == head[:3] and main[3][0] == head[3][0]
                    assert 0 < head[3][1] - main[3][1] <= 20, (main, head)
                    assert replay.hits and replay.visits < 32*n and 0 < after <= 2*before
                    print(json.dumps(dict(incremental_work=n, reverse=reverse, plain=plain,
                                          main=main, head=head, lines=[before, after], visits=replay.visits)))


if __name__ == '__main__':
    verify()
