# SPDX-License-Identifier: BSD-3-Clause
"""Compare main and head selection work outside the full snapshot emitter."""
import json
import pathlib
import re
import tempfile

from drivers import verify_driver
from identity import completion, validate
from transport import run, decode_rows

ROOT = pathlib.Path(__file__).resolve().parent
BASE = 'd15e26e4c473a81317e0370717b6316413dbb536'


def probe(work, label, source, plain):
    # Count the actual identity loop, including misses within that loop.
    loop = 'if (identities[i].ptr == ptr) return i;'
    entry = '        if(!strcmp(cmd,"new")) {'
    end = '        if(directed_reuse) {'
    for marker in (loop, entry, end):
        assert source.count(marker) == 1, marker
    source = source.replace(loop, '{++probes; ' + loop + '}')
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
    command = ['gcc', '-DNDEBUG', '-O3', '-std=c11', '-Dlys_find_child=nr_entry_find_child',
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


def measurements(proc, script, values, plain, steps):
    """Credit only the requested quiet replay on the selected native build."""
    assert proc.returncode == 0, 'work replay exit'
    rows = decode_rows(proc.stdout)
    events = ['driver.ready.actual-children-callback', 'parse', 'child', 'read.selection.schema', 'read-schema']
    events += ['read.cursor', 'read-cursor'] * steps
    assert [r.get('event') for r in rows] == events, 'work replay schedule'
    completion(script, rows)
    validate(script, rows, read_context=True, project=False)
    scope = 'survivors-and-observed-frees' if plain else 'every-allocation'
    assert rows[0]['allocation_scope'] == scope, 'work driver role'
    assert rows[0]['rc'] == 0 and not rows[0]['diagnostics'] and all(log['level'] == 2 for log in rows[0]['logs'])
    assert all(r['rc'] == 0 and not r.get('logs') and not r.get('diagnostics') for r in rows[1:]), 'work replay status'
    # The unmodified build discovers nodes in a different order. Walk
    # actual siblings from the parsed parent, independently of numbering.
    nodes = {n['generation']: n for n in rows[1]['nodes']}
    root = rows[1]['output_generation']
    current = nodes[root]['first']
    winners = []
    for value in values:
        node = nodes[current]
        assert node['parent'] == root and node['schema'] == '6c6c' and node['value'] == value.encode().hex()
        winners.append(current)
        current = node['next']
    assert not current and rows[2]['output_generation'] == winners[-1], 'wrong work target'
    assert [r['winner'] for r in rows[3::2]] == winners[:steps + 1], 'wrong work winners'
    lines = proc.stderr.split(b'\n')
    assert lines.pop() == b'' and len(lines) == steps + 1, 'measurement framing'
    counts = []
    for index, line in enumerate(lines):
        match = re.fullmatch(rb'(read-schema|read-cursor) (0|[1-9][0-9]{0,19}) ([1-9][0-9]{0,19})', line)
        assert match and match[1] == (b'read-cursor' if index else b'read-schema'), 'measurement command'
        counts.append((int(match[2]), int(match[3])))
    return counts


def verify():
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
                        return measurements(proc, request, values, plain, count)
                    old, = measure(main, 0)
                    current, *steps = measure(head, n-1)
                    assert 0 < current[0] <= old[0] and 0 < current[1] == old[1], (old, current)
                    assert len(steps) == n-1 and all(p == 0 and 0 < a <= 64 for p, a in steps), steps
                    print(json.dumps(dict(cursor_work=n, reverse=reverse, plain=plain, main=old,
                                          head=current, step_max=max(steps))))


if __name__ == '__main__':
    verify()
