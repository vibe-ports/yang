# SPDX-License-Identifier: BSD-3-Clause
"""Compare main and head selection work outside the full snapshot emitter."""
import json
import pathlib
import tempfile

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
        if(!strncmp(cmd,"read-",5) && fprintf(stderr,"%s %zu %zu\\n",cmd,probes,allocations)<0)return 102;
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


def verify():
    baseline = run(['git', 'show', BASE + ':conformance/oracle/native_registration/driver.c'],
                   cwd=ROOT, check=True, text=True).stdout
    with tempfile.TemporaryDirectory(dir=ROOT / '.build') as temp:
        for plain in (False, True):
            main = probe(pathlib.Path(temp), 'main', baseline, plain)
            head = probe(pathlib.Path(temp), 'head', (ROOT / 'driver.c').read_text(), plain)
            for n in (16, 64):
                for reverse in (False, True):
                    values = [str(i % 7) for i in range(n)]
                    data = json.dumps({'m:c': {'ll': values[::-1] if reverse else values}})
                    script = f'parse 1 {data}\nchild 2 1 {n-1}\nread-schema 2 2 1\n'
                    def measure(binary, request):
                        proc = run([binary, '--quiet', '--read-schema'], input=request, check=True)
                        rows = decode_rows(proc.stdout)
                        assert rows[-1]['rc'] == 0
                        return [tuple(map(int, line.split()[1:])) for line in proc.stderr.splitlines()]
                    old, = measure(main, script)
                    current, *steps = measure(head, script + 'read-cursor next\n' * (n-1))
                    assert 0 < current[0] <= old[0] and 0 < current[1] == old[1], (old, current)
                    assert len(steps) == n-1 and all(p == 0 and 0 < a <= 64 for p, a in steps), steps
                    print(json.dumps(dict(cursor_work=n, reverse=reverse, plain=plain, main=old,
                                          head=current, step_max=max(steps))))


if __name__ == '__main__':
    verify()
