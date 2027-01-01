# SPDX-License-Identifier: BSD-3-Clause
"""Count snapshot work for descending and repeated terms in the native driver."""
from pathlib import Path
from tempfile import TemporaryDirectory

from drivers import native_run
from identity import completion, validate
from reuse_test import ROOT, compile_control
from transport import replay_rows, run

MAIN = '8eb548974bee1e20bfc12146fb98f3240190f156'
BEFORE = '5e61a229ed608978f225ef889e3b75eafc22ecd1'


def probes(directory, revision):
    source = (run(['git', 'show', revision + ':conformance/oracle/native_registration/driver.c'],
                  cwd=ROOT, check=True, text=True).stdout if revision else (ROOT / 'driver.c').read_text())
    directory.mkdir()
    path = directory / 'driver.c'
    # Count allocation calls in the linked objects without changing the allocator.
    counters = '''
static size_t allocations, items, lookups;
void *__real_malloc(size_t);
void *__real_calloc(size_t, size_t);
void *__real_realloc(void *, size_t);
void *__wrap_malloc(size_t n) {++allocations; return __real_malloc(n);}
void *__wrap_calloc(size_t n, size_t s) {++allocations; return __real_calloc(n,s);}
void *__wrap_realloc(void *p, size_t n) {++allocations; return __real_realloc(p,n);}
'''
    for anchor, prefix in [
        ('#define LIMIT 65536', counters),
        ('const struct nr_rb *stored=sorting_tree(m)', '++items; '),
        ('/* Each trace process owns its forest', r'if(fprintf(stderr,"%zu %zu %zu\n",allocations,items,lookups)<0)return 102; '),
    ]:
        assert source.count(anchor) == 1, anchor
        source = source.replace(anchor, prefix + anchor)
    if revision != MAIN:
        assert source.count('origin_slot(m)') == 1
        source = source.replace('origin_slot(m)', '(++lookups,origin_slot(m))')
    path.write_text(source)
    return compile_control(path, directory, extra=['-Wl,--wrap=malloc,--wrap=calloc,--wrap=realloc'])


def measure(driver, instrumented, mode, script):
    proc = native_run(driver, instrumented=instrumented, options=[mode], input=script, check=True)
    rows = replay_rows(proc.stdout, instrumented)
    completion(script, rows)
    assert all(not r['rc'] and not r['diagnostics'] for r in rows)
    validate(script, rows, events=mode == '--events', project=False)
    allocations, items, lookups = map(int, proc.stderr.split())
    return allocations, items, lookups


def verify():
    with TemporaryDirectory(dir=ROOT / '.build') as temp:
        versions = [probes(Path(temp) / name, rev)
                    for name, rev in [('main', MAIN), ('before', BEFORE), ('head', None)]]
        for n in (8, 24):
            for repeated in (False, True):
                script = 'root 1 c\n' + ''.join(f'term {i+2} 1 v {i%3 if repeated else n-i}\n' for i in range(n))
                for role, drivers in zip((True, False), zip(*versions, strict=True), strict=True):
                    for mode in ('--quiet', '--events'):
                        main, before, head = [measure(driver, role, mode, script) for driver in drivers]
                        assert 0 < main[0] == before[0] == head[0], (main, before, head)
                        assert main[1] == before[1] == head[1] == before[2]
                        # The seed has one item at every boundary. The request
                        # has one from the second insertion onwards.
                        assert main[2] == 0 and head[2] == (n+2)+(n-1)
                        assert (head[2] < before[2]) == (role and mode == '--events')
                        print(n, repeated, role, mode, main, before, head)


if __name__ == '__main__':
    verify()
