# SPDX-License-Identifier: BSD-3-Clause
"""Count admission visits and allocations against the approved main baseline."""
import json
import pathlib
from transport import run, decode_rows
import tempfile

ROOT = pathlib.Path(__file__).resolve().parent
BASELINE = 'a10a82a567a1fc79cb8c01e3479522be4afef932'


PRODUCER_BASELINE = 'c7e1c2f3a7683753705aeeb98fcc1315b0ab9923'


PARSING_BASELINE = 'a557da4c638db665044419ea917102e8502475c9'


FIELDS = frozenset("""nodes aliases reverse buckets records path_visits parse_visits
numeric_fields mapped_ok mapped_visits mapped_allocations meta_ok meta_visits
meta_allocations live_checks retired_checks validation_visits promotion_visits key_visits
json_allocations canon_allocations typed_allocations typed_visits visits destination_visits
detached_visits allocations accepted destination_ok duplicate_ok attach_ok
change_ok unlink_ok detach_ok validate_ok""".split())


def measurement(output, n, aliases, reverse):
    rows = decode_rows(output)
    assert len(rows) == 1, 'expected exactly one probe record'
    sample = rows[0]
    assert sample.keys() == FIELDS and all(type(x) is int and x >= 0 for x in sample.values()), 'invalid work fields'
    assert (sample['nodes'], sample['aliases'], sample['reverse']) == (n, aliases, reverse), 'wrong work coordinates'
    records, size = n + aliases + 1, 8
    while 4*records >= 3*size:
        size *= 2
    assert (sample['records'], sample['buckets']) == (records, size), 'wrong native table dimensions'
    return sample


def verify():
    parsing_main = run(['git', 'show', PARSING_BASELINE + ':conformance/oracle/native_registration/driver.c'],
                       check=True, capture_output=True, text=True).stdout
    producer_main = run(['git', 'show', PRODUCER_BASELINE + ':conformance/oracle/native_registration/driver.c'],
                        check=True, capture_output=True, text=True).stdout
    baseline = run(['git', 'show', BASELINE + ':conformance/oracle/native_registration/driver.c'],
                              check=True, capture_output=True, text=True).stdout
    # Compare the same insert fields. Main has no cross-context copy guard.
    scan = 'int fields=sscanf(line,"%*s %u %u %u %u",&a,&b,&c,&d);'
    assert scan in baseline and 'duplicate_tree(' not in baseline
    samples = []
    with tempfile.TemporaryDirectory(dir=ROOT / '.build') as temporary:
        work = pathlib.Path(temporary)
        for label, source in (('main', baseline), ('producer-main', producer_main),
                              ('parsing-main', parsing_main), ('head', (ROOT / 'driver.c').read_text())):
            (work / 'driver.c').write_text(source)
            guarded = 'struct candidate_walk' in source
            assert guarded == (label != 'main')
            producer = 'static int producer_inputs(' in source
            assert producer == (label in ('parsing-main', 'head'))
            parsing = 'static int parse_inputs(' in source
            assert parsing == (label == 'head')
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
    const char *text="module w {yang-version 1.1;namespace urn:w;prefix w;import ietf-yang-metadata {prefix md;}"
            "md:annotation a {type string;}md:annotation b {type string;}"
            "container c {leaf-list ll {type string;}list item {key k;leaf k {type string;}leaf-list value {type string;}}leaf probe {type string;}}"
            "container d {leaf-list same {config false;type string;}}"
            "rpc r {input {leaf-list ll {type string;}}}}";
    if(ly_ctx_new(ly_yang_module_dir(),LY_CTX_NO_YANGLIBRARY,&ctx) ||
            lys_parse_mem(ctx,text,LYS_IN_YANG,&module) || lyd_new_inner(NULL,module,"c",0,&root))return 102;
    for(unsigned i=0;i<n;++i) {
        char value[32];int written=snprintf(value,sizeof value,"%08u",reverse?n-i:i);
        if(written<0 || (size_t)written>=sizeof value || lyd_new_term(root,module,"ll",value,0,&leaf))return 103;
    }
    struct ly_ht *ht=((struct lyd_node_inner*)root)->children_ht;
    if(!ht)return 104;
    for(unsigned i=0;i<aliases;++i)if(lyht_insert_no_check(ht,&leaf,leaf->hash,NULL))return 105;
    unsigned buckets=ht->size, records=ht->used, visits=0, destination_visits=0, detached_visits=0;
    unsigned path_visits=0, parse_visits=0;
#ifdef PRODUCER_PROBE
    struct lyd_node *rpc=NULL, *rpc_item=NULL;
    if(lyd_new_inner(NULL,module,"r",0,&rpc))return 136;
    for(unsigned i=0;i<n;++i) {
        char value[32];int written=snprintf(value,sizeof value,"%08u",reverse?n-i:i);
        if(written<0 || (size_t)written>=sizeof value || lyd_new_term(rpc,module,"ll",value,0,&rpc_item))return 137;
    }
    struct ly_ht *rht=((struct lyd_node_inner*)rpc)->children_ht;
    if(!rht)return 138;
    for(unsigned i=0;i<aliases;++i)if(lyht_insert_no_check(rht,&rpc_item,rpc_item->hash,NULL))return 139;
    unsigned before_parse=allocations;
    admitting=1;
#ifdef PARSING_PROBE
    int parse_ok=parse_inputs(rpc,1,"{}",&parse_visits);
    /* A reply with unknown output uses the same bounded destination walk. */
    unsigned reply_visits=0;
    const char *reply="<rpc-reply xmlns='urn:ietf:params:xml:ns:netconf:base:1.0'>"
            "<extra xmlns='urn:m'>x</extra></rpc-reply>";
    if(parse_inputs(rpc,5,reply,&reply_visits)!=parse_ok || reply_visits!=parse_visits)return 154;
#else
    int parse_ok=destination_tree(rpc,&parse_visits);
#endif
    admitting=0;
    if(allocations!=before_parse || parse_ok!=(parse_visits<=4096))return 140;
    if(n<=256 && (!aliases || aliases==2*n)) {
        /* A schema record on a different parent can start a physical
         * continuation. The last duplicate has no continuation. */
        struct lyd_node *remote=NULL,*duplicate=NULL;
        if(lyd_new_inner(NULL,module,"d",0,&remote))return 141;
        for(unsigned i=0;i<n;++i)if(lyd_new_term(remote,module,"same","X",0,&duplicate))return 142;
        struct lyd_node *target=reverse?duplicate:lyd_child(remote);
        if(!lysc_is_dup_inst_list(target->schema) || (reverse && target->next) ||
                lyht_insert_no_check(rht,&target,schema_lookup_hash(target->schema),NULL))return 143;
        unsigned expected=rht->size+2*rht->used;
#ifdef PARSING_PROBE
        /* The RPC input also has a duplicate-instance schema record. */
        if(!lysc_is_dup_inst_list(rpc_item->schema))return 150;
        expected+=n-1;
        if(!reverse)expected+=n-1;
#endif
        struct candidate_walk walk={0};
        admitting=1;
        if(candidate_table(rht,rpc,1,&walk)!=(expected<=4096))return 145;
        if(walk.visits!=(expected<=4096?expected:4097))return 146;
        if(expected<=4096) {
            struct candidate_walk exact={.visits=4096-expected},short_walk={.visits=4097-expected};
            if(!candidate_table(rht,rpc,1,&exact) || exact.visits!=4096)return 147;
            if(candidate_table(rht,rpc,1,&short_walk) || short_walk.visits!=4097)return 148;
        }
        if(allocations!=before_parse)return 149;
        admitting=0;
        /* Repeated schema records pay the ordinary per-record cost,
         * without multiplying the continuation by the alias count. */
        unsigned continuation=expected-(rht->size+2*rht->used);
        for(unsigned i=0;i<n;++i)
            if(lyht_insert_no_check(rht,&target,schema_lookup_hash(target->schema),NULL))return 151;
        expected=rht->size+2*rht->used+continuation;
        struct candidate_walk repeated={0};
        admitting=1;
        if(candidate_table(rht,rpc,1,&repeated)!=(expected<=4096))return 152;
        if(repeated.visits!=(expected<=4096?expected:4097) || allocations!=before_parse)return 153;
        admitting=0;
    }
#endif
    unsigned validation_visits=0, promotion_visits=0, key_visits=0, json_allocations=0, canon_allocations=0;
    unsigned typed_allocations=0, typed_visits=0;
    unsigned mapped_visits=0, mapped_allocations=0, numeric_fields=0;
    unsigned meta_visits=0, meta_allocations=0, live_checks=0, retired_checks=0;
    int mapped_ok=1, meta_ok=1;
    int accepted=1, destination_ok=1, duplicate_ok=1, attach_ok=1;
    int change_ok=1, unlink_ok=1, detach_ok=1, validate_ok=1;
    /* Two generations at the same address. Only handle 1 is live. */
    nodes[1]=nodes[2]=leaf;
    handle_generations[1]=2;handle_generations[2]=1;
    identities[1].ptr=identities[2].ptr=leaf;
    identities[2].alive=1;
    admitting=1;
    for(unsigned i=0;i<n+aliases;++i) {
        if(!require_handle(1))return 129;
        ++live_checks;
        unsigned id=i<n?(reverse?n-i:i+1):1;
        char line[64];
        int len=snprintf(line,sizeof line,"insert %u +4294967295 0 2",id);
        if(len<0 || (size_t)len>=sizeof line)return 123;
''' + (r'''
        char directive[]="reuse-free 2 self";
        if(reuse_directive(directive))return 130;
        ++retired_checks;
        char *cursor=line;
        const char *cmd=request_word(&cursor);
        struct request req={0};
        if(!command_arguments(cmd,cursor,&req))return 124;
        unsigned fields=req.count,a=req.numbers[0],b=req.numbers[1],c=req.numbers[2],d=req.numbers[3];
''' if guarded else '        unsigned a,b,c,d;\n        ' + scan + '\n') + r'''
        if(fields!=4 || a!=id || b!=UINT32_MAX || c || d!=2)return 125;
        numeric_fields+=fields;
    }
    if(allocations)return 126;
    admitting=0;
    /* Repeated annotations belong to physical children, never table aliases. */
    struct lyd_meta *notes[1024];
    if(n>1024)return 131;
    struct lyd_node *item=lyd_child(root);
    for(unsigned i=0;i<n;++i,item=item->next)
        if(!item || lyd_new_meta(ctx,item,module,"b","X",0,&notes[i]))return 132;
''' + (r'''
    /* A mapped root and eight-byte strings. Duplicate table records must
     * not duplicate physical children or consume extra validation work. */
    struct ly_ctx *dest=NULL;
    struct lys_module *other=NULL;
    const struct lysc_node *mapped=NULL;
    if(ly_ctx_new(ly_yang_module_dir(),LY_CTX_NO_YANGLIBRARY,&dest) ||
            lys_parse_mem(dest,text,LYS_IN_YANG,&other))return 127;
    admitting=1;
    uint32_t plain=LYD_DUP_RECURSIVE|LYD_DUP_NO_META;
    mapped_ok=duplicate_tree(root,dest,NULL,plain,0,&mapped,&mapped_visits);
    mapped_allocations=allocations;
    meta_ok=duplicate_tree(root,dest,NULL,LYD_DUP_RECURSIVE,0,&mapped,&meta_visits);
    meta_allocations=allocations-mapped_allocations;
    admitting=0;
    if(mapped_ok) {
        unsigned exact=4096-mapped_visits, short_by_one=exact+1;
        if(!duplicate_tree(root,dest,NULL,plain,0,&mapped,&exact) || exact!=4096 ||
                duplicate_tree(root,dest,NULL,plain,0,&mapped,&short_by_one))return 128;
    }
    if(meta_ok) {
        unsigned exact=4096-meta_visits, short_by_one=exact+1;
        if(!duplicate_tree(root,dest,NULL,LYD_DUP_RECURSIVE,0,&mapped,&exact) || exact!=4096 ||
                duplicate_tree(root,dest,NULL,LYD_DUP_RECURSIVE,0,&mapped,&short_by_one))return 133;
    }
    ly_ctx_destroy(dest);
    for(unsigned i=0;i<n;++i)lyd_free_meta_single(notes[i]);
    admitting=1;
    struct candidate_walk walk={0};
    accepted=candidate_tree(root,1,&walk);visits=walk.visits;
    destination_ok=destination_tree(root,&destination_visits);
#ifdef PRODUCER_PROBE
    /* Three direct schemas. Share the *same* allowance with destination_tree. */
    unsigned before_path=allocations;
    int path_ok=producer_inputs(root,"probe",0,&path_visits);
    if(before_path!=allocations || path_ok!=(destination_visits<=4093))return 134;
#endif
    struct lyd_node *first=lyd_child(root), *second=first->next;
    duplicate_ok=duplicate_inputs(leaf,root,ctx,LYD_DUP_RECURSIVE);
    attach_ok=attachment_inputs(root,leaf);
    change_ok=change_inputs(leaf);
    unlink_ok=unlink_inputs(second,0);
    detach_ok=unlink_inputs(second,1);
    validate_ok=validation_inputs(root);
    struct candidate_walk validating={.validating=1};
    if(candidate_siblings(root,NULL,0,&validating)!=validate_ok)return 115;
    validation_visits=validating.visits;
    if(!promoted_leader(first,&promotion_visits))return 116;
    if(n==16 && !aliases) {
        admitting=0;
        struct lyd_node *list=NULL;
        if(lyd_new_list(root,module,"item",0,&list,"K"))return 117;
        for(unsigned j=0;j<16;++j) {
            char value[8];
            int len=snprintf(value,sizeof value,"%u",reverse?16-j:j);
            if(len<0 || (size_t)len>=sizeof value || lyd_new_term(list,module,"value",value,0,NULL))return 118;
        }
        admitting=1;
        unsigned exact=4096-17, short_by_one=exact+1;
        if(!key_prefix(list,lyd_child(list),&key_visits) || key_visits!=17 ||
                !key_prefix(list,NULL,&exact) || exact!=4096 ||
                key_prefix(list,NULL,&short_by_one) || short_by_one!=4097)return 119;
        unsigned before=allocations;
        uint32_t options=0;
        if(!json_inputs("{\"w:c\":{\"ll\":[\"A\",\"B\"]}}",&options) ||
                !(options&LYD_PARSE_ORDERED))return 120;
        json_allocations=allocations-before;
        if(!term_inputs(root,module,"ll","A",LYD_NEW_VAL_CANON))return 121;
        canon_allocations=allocations-before-json_allocations;
        before=allocations;
        if(!typed_hash(leaf->schema,"A",&typed_visits,1,NULL) ||
                !typed_hash(list->schema,"[k='K']",&typed_visits,1,NULL))return 122;
        typed_allocations=allocations-before;
        admitting=0;
        lyd_free_tree(list);
        admitting=1;
    }
    if(n==16 && !aliases) {
        /* Put a bucket collision ahead of both schema records. Only the
         * native winner matters, even when both records have the same owner. */
        admitting=0;
        uint32_t hash=schema_lookup_hash(first->schema);
        if(lyht_remove(ht,&first,hash) || lyht_insert_no_check(ht,&second,hash^ht->size,NULL) ||
                lyht_insert_no_check(ht,&first,hash,NULL) || lyht_insert_no_check(ht,&second,hash,NULL))return 106;
        struct lyd_node *winner=NULL;
        if(lyd_find_sibling_val(second,second->schema,NULL,0,&winner) || winner!=first)return 107;
        unsigned probes=0;
        admitting=1;
        if(!sorted_leader_matches(ht,first,&probes) || probes<3)return 108;
        unsigned exact=4096-probes, short_by_one=exact+1;
        if(!sorted_leader_matches(ht,first,&exact) || exact!=4096 ||
                sorted_leader_matches(ht,first,&short_by_one) || short_by_one!=4097)return 109;
        unsigned total=0;
        if(!destination_tree(root,&total) || total!=1+n+ht->size+2*ht->used+probes+n+1)return 110;
        admitting=0;
        if(lyht_remove(ht,&first,hash) || lyht_insert_no_check(ht,&first,hash,NULL) ||
                lyd_find_sibling_val(second,second->schema,NULL,0,&winner) || winner!=second)return 111;
        admitting=1;
        if(unlink_inputs(second,0) || unlink_inputs(second,1) || attachment_inputs(root,second) ||
                duplicate_inputs(second,root,ctx,0) || change_inputs(second) || validation_inputs(root))return 112;
    }
    if(n>=64 && !aliases) {
        admitting=0;
        if(lyd_unlink_siblings(first))return 113;
        struct lyd_node *last=first->prev;
        unsigned exact=4096-3*n, short_by_one=exact+1;
        admitting=1;
        if(!sorted_unlink_source(last,&detached_visits) || detached_visits!=3*n ||
                !sorted_unlink_source(last,&exact) || exact!=4096 ||
                sorted_unlink_source(last,&short_by_one) || short_by_one!=4097)return 114;
    }
''' if guarded else '/* Main has no candidate-admission traversal. */\n') + r'''
    admitting=0;
    if(printf("{\"nodes\":%u,\"aliases\":%u,\"reverse\":%d,\"buckets\":%u,\"records\":%u,"
           "\"path_visits\":%u,\"parse_visits\":%u,\"numeric_fields\":%u,\"mapped_ok\":%d,\"mapped_visits\":%u,\"mapped_allocations\":%u,"
           "\"meta_ok\":%d,\"meta_visits\":%u,\"meta_allocations\":%u,\"live_checks\":%u,\"retired_checks\":%u,"
           "\"validation_visits\":%u,\"promotion_visits\":%u,\"key_visits\":%u,\"json_allocations\":%u,\"canon_allocations\":%u,\"typed_allocations\":%u,\"typed_visits\":%u,"
           "\"visits\":%u,\"destination_visits\":%u,\"detached_visits\":%u,\"allocations\":%u,\"accepted\":%d,\"destination_ok\":%d,"
           "\"duplicate_ok\":%d,\"attach_ok\":%d,\"change_ok\":%d,\"unlink_ok\":%d,\"detach_ok\":%d,\"validate_ok\":%d}\n",
           n,aliases,reverse,buckets,records,path_visits,parse_visits,numeric_fields,mapped_ok,mapped_visits,mapped_allocations,
           meta_ok,meta_visits,meta_allocations,live_checks,retired_checks,
           validation_visits,promotion_visits,key_visits,json_allocations,canon_allocations,typed_allocations,typed_visits,
           visits,destination_visits,detached_visits,allocations-json_allocations-canon_allocations-typed_allocations-mapped_allocations-meta_allocations,accepted,destination_ok,
           duplicate_ok,attach_ok,change_ok,unlink_ok,detach_ok,validate_ok)<0 || fflush(stdout) || ferror(stdout))return 135;
    return 0;
}
''')
            build, native = ROOT / '.build/config', ROOT / '.build/source'
            binary = work / label
            command = ['gcc', '-DNR_UNMODIFIED', '-DNDEBUG', '-O2', '-std=c11', '-Dlys_find_child=nr_entry_find_child',
                       *(['-DPRODUCER_PROBE'] if producer else []),
                       *(['-DPARSING_PROBE'] if parsing else []),
                       '-Wl,--wrap=free,--wrap=malloc,--wrap=calloc,--wrap=realloc',
                       *(['-Wl,--wrap=lyht_remove,--wrap=lyht_remove_with_resize_cb,--wrap=lyht_find_next,--wrap=lyht_find_next_with_collision_cb']
                         if '__wrap_lyht_remove_with_resize_cb' in source else []),
                       '-I' + str(ROOT), '-I' + str(native / 'src'), '-I' + str(build / 'libyang'),
                       '-I' + str(build / 'compat'), '-I' + str(native / 'src/plugins_exts'),
                       '-o', str(binary), str(work / 'probe.c'), str(ROOT / 'entry_contracts.c'),
                       str(ROOT / '../cjson/cJSON.c'), str(ROOT / '.build/libyang-unmodified.a'),
                       '-lpcre2-8', '-lm', '-lpthread', '-ldl']
            result = run(command, capture_output=True, text=True)
            assert result.returncode == 0, result.stderr
            for n, aliases in ((16, 0), (64, 0), (256, 0), (16, 32), (64, 128), (256, 508), (256, 509), (256, 510), (256, 512),
                               (252, 516), (253, 515), (254, 514), (256, 637), (256, 638), (1024, 0)):
                for reverse in (0, 1):
                    result = run([binary, str(n), str(aliases), str(reverse)], check=True, capture_output=True, text=True)
                    sample = measurement(result.stdout, n, aliases, reverse)
                    if not samples:
                        for changed in (dict(reverse=1), dict(nodes=True), dict(records=n), dict(buckets=8),
                                        dict(other=0), dict(aliases=False), None):
                            altered = json.dumps(sample | changed) + '\n' if changed else result.stdout*2
                            try:
                                measurement(altered, n, aliases, reverse)
                            except AssertionError:
                                continue
                            raise AssertionError(('accepted wrong measurement', changed))
                    assert sample['allocations'] == 0, sample
                    assert sample['numeric_fields'] == 4*(n+aliases), sample
                    assert sample['live_checks'] == n+aliases, sample
                    assert sample['retired_checks'] == (n+aliases if guarded else 0), sample
                    # Two visits per node plus bytes. The next node costs
                    # two visits before the bounded length check refuses it.
                    assert sample['mapped_ok'] == int(not guarded or 2+10*n <= 4096), sample
                    assert sample['mapped_visits'] == (min(4094, 2+10*n) if guarded else 0), sample
                    assert sample['mapped_allocations'] == (min(n, 409) if guarded else 0), sample
                    # The leader adds 23 visits (lyds_tree after 13 extensions).
                    # Each b costs a visit, a skipped extension and two bytes.
                    # At 1024 children the 291st b fits but its terminal does not.
                    assert sample['meta_ok'] == int(not guarded or 25+14*n <= 4096), sample
                    assert sample['meta_visits'] == (min(4091, 25+14*n) if guarded else 0), sample
                    assert sample['meta_allocations'] == (min(2*n, 581) if guarded else 0), sample
                    expected = 1 + n + sample['buckets'] + 2*sample['records'] if guarded else 0
                    assert sample['visits'] == min(4097, expected), sample
                    assert sample['accepted'] == int(expected <= 4096), sample
                    # Here the sole run's schema record is first in its bucket.
                    destination = min(4097, expected + 2 + n + 1) if guarded else 0
                    assert sample['destination_visits'] == destination, sample
                    assert sample['path_visits'] == (min(4097, destination + 3) if producer else 0), sample
                    assert sample['parse_visits'] == (min(4097, destination + n*parsing) if producer else 0), sample
                    assert sample['detached_visits'] == (3*n if guarded and n >= 64 and not aliases else 0), sample
                    remaining = 4096 - sample['destination_visits']
                    assert sample['destination_ok'] == int(remaining >= 0), sample
                    assert sample['validate_ok'] == int(sample['validation_visits'] <= 4096), sample
                    if guarded:
                        assert min(4097, destination + 2*n) <= sample['validation_visits'] <= 4097, sample
                        assert sample['promotion_visits'] >= 4, sample
                        promotion = sample['promotion_visits'] if reverse else 0
                        assert sample['change_ok'] == int(remaining >= promotion), sample
                        if n == 16 and not aliases:
                            assert sample['key_visits'] == 17, sample
                            assert sample['typed_visits'] == 8 and 0 < sample['typed_allocations'] <= 64, sample
                            assert 0 < sample['json_allocations'] <= 16 and sample['canon_allocations'] <= 8, sample
                        assert sample['unlink_ok'] == int(remaining >= 1), sample
                        assert sample['detach_ok'] == int(remaining >= n - 1), sample
                        assert sample['duplicate_ok'] == int(remaining >= 2), sample
                        assert sample['attach_ok'] == int(remaining >= 2 + promotion), sample
                    samples.append({'revision': label} | sample)
    print(json.dumps({'candidate_work': samples}), flush=True)
    return samples


if __name__ == '__main__':
    verify()
