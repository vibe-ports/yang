# SPDX-License-Identifier: BSD-3-Clause
"""Count admission visits and allocations against the approved main baseline."""
import json
import pathlib
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent
BASELINE = 'a10a82a567a1fc79cb8c01e3479522be4afef932'


def verify():
    baseline = subprocess.run(['git', 'show', BASELINE + ':conformance/oracle/native_registration/driver.c'],
                              check=True, capture_output=True, text=True).stdout
    samples = []
    with tempfile.TemporaryDirectory(dir=ROOT / '.build') as temporary:
        work = pathlib.Path(temporary)
        for label, source in (('main', baseline), ('head', (ROOT / 'driver.c').read_text())):
            (work / 'driver.c').write_text(source)
            guarded = 'struct candidate_walk' in source
            assert guarded == (label == 'head')
            (work / 'probe.c').write_text(r'''
#define _POSIX_C_SOURCE 200809L
#include <stdlib.h>
#include <stdio.h>
static unsigned admitting, allocations;
void *__real_malloc(size_t);
void *__real_calloc(size_t,size_t);
void *__real_realloc(void *,size_t);
void *__wrap_malloc(size_t n) {if(admitting)++allocations;return __real_malloc(n);}
void *__wrap_calloc(size_t n,size_t s) {if(admitting)++allocations;return __real_calloc(n,s);}
void *__wrap_realloc(void *p,size_t n) {if(admitting)++allocations;return __real_realloc(p,n);}
#define main native_driver_main
#include "driver.c"
#undef main
int main(int argc,char **argv) {
    if(argc!=4)return 101;
    unsigned n=(unsigned)strtoul(argv[1],NULL,10), aliases=(unsigned)strtoul(argv[2],NULL,10);
    int reverse=atoi(argv[3]);
    struct lys_module *module=NULL;struct lyd_node *root=NULL,*leaf=NULL;
    const char *text="module w {yang-version 1.1;namespace urn:w;prefix w;container c {leaf-list ll {config false;type string;}}}";
    if(ly_ctx_new(ly_yang_module_dir(),LY_CTX_NO_YANGLIBRARY,&ctx) ||
            lys_parse_mem(ctx,text,LYS_IN_YANG,&module) || lyd_new_inner(NULL,module,"c",0,&root))return 102;
    for(unsigned i=0;i<n;++i) {
        char value[32];int written=snprintf(value,sizeof value,"%08u",reverse?n-i:i);
        if(written<0 || (size_t)written>=sizeof value || lyd_new_term(root,module,"ll",value,0,&leaf))return 103;
    }
    struct ly_ht *ht=((struct lyd_node_inner*)root)->children_ht;
    if(!ht)return 104;
    for(unsigned i=0;i<aliases;++i)if(lyht_insert_no_check(ht,&leaf,leaf->hash,NULL))return 105;
    unsigned visits=0;int accepted=1, duplicate_ok=1, attach_ok=1;
    admitting=1;
''' + (r'''
    struct candidate_walk walk={0};
    accepted=candidate_tree(root,1,&walk);visits=walk.visits;
    if(n==256 && aliases==638) {
        duplicate_ok=duplicate_inputs(leaf,root,ctx,LYD_DUP_RECURSIVE);
        attach_ok=attachment_inputs(root,leaf);
    }
''' if guarded else '/* Main has no candidate-admission traversal. */\n') + r'''
    admitting=0;
    printf("{\"nodes\":%u,\"aliases\":%u,\"reverse\":%d,\"buckets\":%u,\"records\":%u,\"visits\":%u,\"allocations\":%u,\"accepted\":%d,\"duplicate_ok\":%d,\"attach_ok\":%d}\n",n,aliases,reverse,ht->size,ht->used,visits,allocations,accepted,duplicate_ok,attach_ok);
    return 0;
}
''')
            build, native = ROOT / '.build/config', ROOT / '.build/source'
            binary = work / label
            command = ['gcc', '-DNR_UNMODIFIED', '-DNDEBUG', '-O2', '-std=c11', '-Dlys_find_child=nr_entry_find_child',
                       '-Wl,--wrap=free,--wrap=malloc,--wrap=calloc,--wrap=realloc',
                       *(['-Wl,--wrap=lyht_remove,--wrap=lyht_remove_with_resize_cb,--wrap=lyht_find_next,--wrap=lyht_find_next_with_collision_cb']
                         if '__wrap_lyht_remove_with_resize_cb' in source else []),
                       '-I' + str(ROOT), '-I' + str(native / 'src'), '-I' + str(build / 'libyang'),
                       '-I' + str(build / 'compat'), '-I' + str(native / 'src/plugins_exts'),
                       '-o', str(binary), str(work / 'probe.c'), str(ROOT / 'entry_contracts.c'),
                       str(ROOT / '../cjson/cJSON.c'), str(ROOT / '.build/libyang-unmodified.a'),
                       '-lpcre2-8', '-lm', '-lpthread', '-ldl']
            result = subprocess.run(command, capture_output=True, text=True)
            assert result.returncode == 0, result.stderr
            for n, aliases in ((16, 0), (64, 0), (256, 0), (16, 32), (64, 128), (256, 512), (256, 638), (1024, 0)):
                for reverse in (0, 1):
                    result = subprocess.run([binary, str(n), str(aliases), str(reverse)], check=True, capture_output=True, text=True)
                    sample = json.loads(result.stdout)
                    assert sample['allocations'] == 0, sample
                    expected = 1 + n + sample['buckets'] + 2*sample['records'] if guarded else 0
                    assert sample['visits'] == min(4097, expected), sample
                    assert sample['accepted'] == int(expected <= 4096), sample
                    if guarded and (n, aliases) == (256, 638):
                        assert sample['visits'] == 4095 and sample['duplicate_ok'] == sample['attach_ok'] == 0, sample
                    samples.append({'revision': label} | sample)
    print(json.dumps({'candidate_work': samples}), flush=True)
    return samples


if __name__ == '__main__':
    verify()
