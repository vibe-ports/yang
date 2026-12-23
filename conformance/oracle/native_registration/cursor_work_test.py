# SPDX-License-Identifier: BSD-3-Clause
"""Compare main and head selection work outside the full snapshot emitter."""
import json
import pathlib
import re
import tempfile
import sys
import types
from unittest.mock import patch

from drivers import verify_driver
from identity import completion, validate
from transport import run, decode_rows

ROOT = pathlib.Path(__file__).resolve().parent
BASE = 'd15e26e4c473a81317e0370717b6316413dbb536'


def probe(work, label, source, plain, *, extra=()):
    # Count the actual identity loop, including misses within that loop.
    loop = 'if (identities[i].ptr == ptr) return i;'
    entry = '        if(!strcmp(cmd,"new")) {'
    end = '        if(directed_reuse) {'
    for marker in (loop, entry, end):
        assert source.count(marker) == 1, marker
    source = source.replace(loop, '{++probes; ' + loop + '}')
    # Include the public operand index probes in the identity count.
    source = source.replace('if(++read_probes>LIMIT)', '++probes; if(++read_probes>LIMIT)')
    source = source.replace(entry, '        probes=allocations=0;\n' + entry)
    source = source.replace(end, '''
        if((!strncmp(cmd,"read-",5) || !strcmp(cmd,"equal")) && fprintf(stderr,"%s %zu %zu\\n",cmd,probes,allocations)<0)return 102;
''' + end)
    path = work / (label + '.c')
    path.write_text('''#include <stddef.h>
static size_t probes, allocations;
void *__real_malloc(size_t);
void *__wrap_malloc(size_t size) {++allocations;return __real_malloc(size);}
''' + source)
    build = ROOT / '.build' / ('config' if plain else 'static')
    native = ROOT / '.build' / ('source' if plain else 'instrumented')
    library = ROOT / '.build/libyang-unmodified.a' if plain else build / 'libyang.a'
    binary = work / label
    command = ['gcc', *extra, '-DNDEBUG', '-O3', '-std=c11', '-Dlys_find_child=nr_entry_find_child',
               '-Wl,--wrap=free,--wrap=malloc,--wrap=lyht_remove,--wrap=lyht_remove_with_resize_cb',
               '-Wl,--wrap=lyht_find_next,--wrap=lyht_find_next_with_collision_cb',
               *(['-DNR_UNMODIFIED'] if plain else []),
               '-I' + str(ROOT), '-I' + str(native / 'src'), '-I' + str(build / 'libyang'),
               '-I' + str(build / 'compat'), '-I' + str(native / 'src/plugins_exts'),
               '-o', str(binary), str(path), str(ROOT / 'entry_contracts.c'),
               str(ROOT / '../cjson/cJSON.c'), str(library), '-lpcre2-8', '-lm', '-lpthread', '-ldl']
    result = run(command)
    assert result.returncode == 0, result.stderr
    return binary


def historical_validator(commit):
    def module(name):
        path = commit + ':conformance/oracle/native_registration/' + name + '.py'
        src = run(['git', 'show', path], cwd=ROOT, check=True, text=True).stdout
        obj = types.ModuleType(name)
        exec(compile(src, path, 'exec'), vars(obj))
        return obj
    with patch.dict(sys.modules, protocol=module('protocol')):
        return module('identity').validate


def decode_counts(data, expected):
    lines = data.split(b'\n')
    assert lines.pop() == b'' and len(lines) == len(expected), 'measurement framing'
    counts = []
    for line, label in zip(lines, expected, strict=True):
        match = re.fullmatch(rb'([a-z-]+) (0|[1-9][0-9]{0,19}) ([1-9][0-9]{0,19})', line)
        assert match and match[1] == label, 'measurement command'
        pair = int(match[2]), int(match[3])
        assert max(pair) < 1 << 64, 'measurement overflow'
        counts.append(pair)
    return counts


def quiet_rows(proc, script, plain, events):
    assert proc.returncode == 0, 'work replay exit'
    rows = decode_rows(proc.stdout)
    scope = 'survivors-and-observed-frees' if plain else 'every-allocation'
    assert all(r['allocation_scope'] == scope for r in rows if 'nodes' in r), 'work driver role'
    assert [r.get('event') for r in rows] == ['driver.ready.actual-children-callback', *events], 'work replay schedule'
    completion(script, rows)
    assert rows[0]['rc'] == 0 and not rows[0]['diagnostics'] and all(log['level'] == 2 for log in rows[0]['logs'])
    assert all((r['event'] == 'read.compare' or r['rc'] == 0) and not r.get('logs') and not r.get('diagnostics')
               for r in rows[1:]), 'work replay status'
    return rows


def siblings(row, values):
    nodes = {n['generation']: n for n in row['nodes']}
    root = row['output_generation']
    assert nodes[root]['schema'] == '63' and not nodes[root]['parent']
    current = nodes[root]['first']
    winners = []
    for value in values:
        node = nodes[current]
        assert node['parent'] == root and node['schema'] == '6c6c' and node['value'] == value.encode().hex()
        winners.append(current)
        current = node['next']
    assert not current, 'extra work sibling'
    return winners


def measurements(proc, script, values, plain, steps, validator=validate):
    events = ['parse', 'child', 'read.selection.schema', 'read-schema'] + ['read.cursor', 'read-cursor'] * steps
    rows = quiet_rows(proc, script, plain, events)
    validator(script, rows, read_context=True, project=False)
    winners = siblings(rows[1], values)
    assert rows[2]['output_generation'] == winners[-1], 'wrong work target'
    assert [r['winner'] for r in rows[3::2]] == winners[:steps + 1], 'wrong work winners'
    return decode_counts(proc.stderr, [b'read-schema'] + [b'read-cursor'] * steps)


def verify():
    old_validate = historical_validator(BASE)
    baseline = run(['git', 'show', BASE + ':conformance/oracle/native_registration/driver.c'],
                   cwd=ROOT, check=True, text=True).stdout
    with tempfile.TemporaryDirectory(dir=ROOT / '.build') as temp:
        for plain in (False, True):
            main = probe(pathlib.Path(temp), 'main', baseline, plain)
            head = probe(pathlib.Path(temp), 'head', (ROOT / 'driver.c').read_text(), plain)
            for binary in (main, head): verify_driver(binary, not plain)
            for n in (16, 64):
                for reverse in (False, True):
                    values = [str(i % 7) for i in range(n)]
                    if reverse: values.reverse()
                    data = json.dumps({'m:c': {'ll': values}})
                    script = f'parse 1 {data}\nchild 2 1 {n-1}\nread-schema 2 2 1\n'
                    def measure(binary, count):
                        request = script + 'read-cursor next\n' * count
                        proc = run([binary, '--quiet', '--read-schema'], input=request, check=True)
                        return measurements(proc, request, values, plain, count, old_validate if binary == main else validate)
                    old, = measure(main, 0)
                    current, *steps = measure(head, n-1)
                    assert 0 < current[0] <= old[0] and 0 < current[1] == old[1], (old, current)
                    assert len(steps) == n-1 and all(p == 0 and 0 < a <= 64 for p, a in steps), steps
                    print(json.dumps(dict(cursor_work=n, reverse=reverse, plain=plain, main=old,
                                          head=current, step_max=max(steps))))


if __name__ == '__main__':
    verify()
