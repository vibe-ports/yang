/* SPDX-License-Identifier: BSD-3-Clause */
/* Ported from libyang v5.8.6 src/tree_data_sorted.c (rb_node layout only; BSD-3-Clause, © CESNET). */
/* Observation only: algorithms and callback come from the pinned static library. */
#define _POSIX_C_SOURCE 200809L
#include <assert.h>
#include <float.h>
#include <inttypes.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include "libyang.h"
#include "hash_table_internal.h"
#include "tree_data_internal.h"
#include "tree_data_sorted.h"
#include "xml.h"
#include "ly_common.h"
#include "validation.h"
#include "native_observer.h"
#include "../cjson/cJSON.h"

/* Every cJSON construction/insertion is checked before evidence can be emitted.
 * Macros preserve each call's allocation count and evaluate arguments once. */
static cJSON *json_required(cJSON *item) { if(!item)exit(91); return item; }
static cJSON_bool json_added(cJSON_bool added) { if(!added)exit(91); return added; }
#define cJSON_CreateObject() json_required(cJSON_CreateObject())
#define cJSON_CreateArray() json_required(cJSON_CreateArray())
#define cJSON_CreateNull() json_required(cJSON_CreateNull())
#define cJSON_CreateString(v) json_required(cJSON_CreateString(v))
#define cJSON_CreateNumber(v) json_required(cJSON_CreateNumber(v))
#define cJSON_Duplicate(v,r) json_required(cJSON_Duplicate(v,r))
#define cJSON_AddArrayToObject(j,k) json_required(cJSON_AddArrayToObject(j,k))
#define cJSON_AddStringToObject(j,k,v) json_required(cJSON_AddStringToObject(j,k,v))
#define cJSON_AddNumberToObject(j,k,v) json_required(cJSON_AddNumberToObject(j,k,v))
#define cJSON_AddBoolToObject(j,k,v) json_required(cJSON_AddBoolToObject(j,k,v))
#define cJSON_AddItemToObject(j,k,v) json_added(cJSON_AddItemToObject(j,k,v))
#define cJSON_AddItemToArray(j,v) json_added(cJSON_AddItemToArray(j,v))

#define LIMIT 65536
struct identity { const struct lyd_node *ptr; unsigned generation, script, operation, ordinal, source, attempt; int alive; };
struct occurrence { const struct ly_ht *ht; uint32_t slot, hash; unsigned identity, serial; int live; };
struct table_identity { const struct ly_ht *ptr; int alive; };
/* Read-only pinned ABI mirror of src/tree_data_sorted.c:rb_node, no algorithm. */
struct nr_rb { struct nr_rb *parent, *left, *right; struct lyd_node *dnode; uint8_t color; };
static struct identity identities[LIMIT];
/* Reuse the generation translations already made for each snapshot.
 * Every command ends in a complete snapshot before a cursor can step.
 * No per-step pointer search through the allocation history. */
struct observed_links { unsigned prev, next, parent, first; uint16_t nodetype; };
static struct observed_links links[LIMIT];
static struct occurrence occurrences[LIMIT], resizing[LIMIT];
static unsigned identity_count, occurrence_count, serial, op, ordinal, resize_count;
static struct table_identity table_identities[LIMIT];
static unsigned table_identity_count;
#ifdef NR_UNMODIFIED
static uint32_t table_sizes[LIMIT];
#endif
static unsigned pending_script, output_handle, output_generation;
static unsigned producer_visits;
static struct {
    unsigned parent, context, format, type, options;
} parse_entry;
static int unsafe_snapshot;
static const struct lyd_node *reuse_target;
static unsigned reuse_generation;
static void *reuse_reserved, *reuse_held[LIMIT];
static unsigned reuse_held_count;
static uint16_t reuse_kind;
static size_t reuse_size = sizeof(struct lyd_node_term);
static char reuse_next[16];
static const struct ly_ht *table_reuse_target, *table_reuse_expected;
static void *table_reuse_reserved, *table_reuse_held[LIMIT];
static unsigned table_reuse_held_count, table_reuse_next;
static const struct lysc_node *schemas[256];
static unsigned schema_count;
static const struct ly_ctx *read_contexts[16];
static unsigned read_context_count;
static int event_schema_enabled, read_schema_enabled;
static int observe_read, edit_mode;
static const struct ly_ht *retired_tables[LIMIT];
static unsigned retired_count;
static struct lyd_node *nodes[4096];
static unsigned handle_generations[4096], handle_revisions[4096], handle_operations[4096];
static struct ly_ht *generic;
static const struct nr_rb *working_rb;
static lyht_value_equal_cb child_callback;
static void *child_data;
static struct ly_ctx *ctx;
static cJSON *log_messages;
static cJSON *request_arguments;
static int enabled, events = 1, hash_depth, remote_stop, remote_watch, remote_pending, ub_stop, context_setup;

static unsigned identity(const void *ptr)
{
    if (!ptr) return 0;
    for (unsigned i = identity_count; i; --i) if (identities[i].ptr == ptr) return i;
    /* References never manufacture allocations, particularly at reused addresses. */
    exit(90);
}

static unsigned table_identity(const struct ly_ht *ht)
{
    if(!ht)return 0;
    for(unsigned i=table_identity_count;i;--i)if(table_identities[i].ptr==ht)return i;
    exit(98);
}

static void number(cJSON *j, const char *key, double value) { cJSON_AddNumberToObject(j, key, value); }
/* The wire scheme is hex throughout. Existing eager byte fields retain their
 * allocation pattern; other native strings are marked for the final write pass. */
#define NR_NATIVE_BYTES 1024
static void encode_hex(const char *value, size_t len, char *hex)
{
    static const char digits[]="0123456789abcdef";
    for(size_t k=0;k<len;++k){unsigned char byte=(unsigned char)value[k];hex[2*k]=digits[byte>>4];hex[2*k+1]=digits[byte&15];}
}
static cJSON *bytes_value(const char *value)
{
    if(!value){cJSON *item=cJSON_CreateNull();if(!item)exit(91);return item;}
    size_t len=strlen(value);if(len>SIZE_MAX/2-1)exit(93);
    char *hex=malloc(2*len+1);if(!hex)exit(91);
    encode_hex(value,len,hex);
    hex[2*len]=0;cJSON *item=cJSON_CreateString(hex);free(hex);if(!item)exit(91);return item;
}
static void bytes_or_null(cJSON *j, const char *key, const char *value)
{
    if(!cJSON_AddItemToObject(j,key,bytes_value(value)))exit(91);
}
static cJSON *raw_bytes_value(const char *value)
{
    cJSON *item=value?cJSON_CreateString(value):cJSON_CreateNull();if(!item)exit(91);
    if(value)item->type|=NR_NATIVE_BYTES;
    return item;
}
static void raw_bytes_or_null(cJSON *j, const char *key, const char *value)
{
    if(!cJSON_AddItemToObject(j,key,raw_bytes_value(value)))exit(91);
}
static unsigned context_identity(const struct ly_ctx *context)
{
    for(unsigned i=1;i<=read_context_count;++i)if(read_contexts[i]==context)return i;
    if(read_context_count+1==16)exit(98);
    read_contexts[++read_context_count]=context;return read_context_count;
}
static unsigned schema_identity(const struct lysc_node *schema)
{
    if(!schema)return 0;
    for(unsigned i=1;i<=schema_count;++i)if(schemas[i]==schema)return i;
    schema_identity(schema->parent);
    if(schema_count+1==256)exit(98);
    schemas[++schema_count]=schema;return schema_count;
}
/* Copy cJSON's already-rendered tokens verbatim, except marked native string
 * values. The old render/allocation/free sequence remains intact for exact
 * native address controls; the extra write pass uses only a stack buffer.
 * No native JSON/XML payload is parsed here: it is one marked C string. */
static void output_bytes(const char *start, size_t len)
{
    if(len && fwrite(start,1,len,stdout)!=len)exit(91);
}
static const char *string_end(const char *cursor)
{
    if(*cursor++!='"')exit(91);
    while(*cursor) {
        if(*cursor=='"')return cursor+1;
        if(*cursor=='\\'){if(!cursor[1])exit(91);cursor+=2;}else ++cursor;
    }
    exit(91);
}
static void output_marked(const cJSON *item, const char **cursor, unsigned depth)
{
    if(depth>CJSON_NESTING_LIMIT)exit(91);
    if(cJSON_IsObject(item) || cJSON_IsArray(item)) {
        int object=cJSON_IsObject(item);char open=object?'{':'[',close=object?'}':']';
        if(*(*cursor)++!=open || fputc(open,stdout)==EOF)exit(91);
        int first=1;
        for(const cJSON *child=item->child;child;child=child->next) {
            if(!first){if(*(*cursor)++!=',' || fputc(',',stdout)==EOF)exit(91);}first=0;
            if(object) {
                const char *end=string_end(*cursor);output_bytes(*cursor,(size_t)(end-*cursor));*cursor=end;
                if(*(*cursor)++!=':' || fputc(':',stdout)==EOF)exit(91);
            }
            output_marked(child,cursor,depth+1);
        }
        if(*(*cursor)++!=close || fputc(close,stdout)==EOF)exit(91);
    } else if(cJSON_IsString(item)) {
        const char *end=string_end(*cursor);
        if(item->type&NR_NATIVE_BYTES) {
            if(fputc('"',stdout)==EOF)exit(91);
            const char *value=item->valuestring;size_t len=strlen(value);char hex[256];
            while(len){size_t count=len>sizeof(hex)/2?sizeof(hex)/2:len;encode_hex(value,count,hex);output_bytes(hex,2*count);value+=count;len-=count;}
            if(fputc('"',stdout)==EOF)exit(91);
        } else output_bytes(*cursor,(size_t)(end-*cursor));
        *cursor=end;
    } else {
        if(cJSON_IsRaw(item))exit(91);
        const char *end=*cursor;while(*end && *end!=',' && *end!=']' && *end!='}')++end;
        if(end==*cursor)exit(91);
        output_bytes(*cursor,(size_t)(end-*cursor));*cursor=end;
    }
}
static void emit(cJSON *j)
{
    /* Retain the exact token arguments, including omitted/defaulted operands.
     * The input line is capped at 1024 bytes; no unbounded request storage. */
    cJSON *args=request_arguments?cJSON_Duplicate(request_arguments,1):cJSON_CreateArray();
    if(!args || !cJSON_AddItemToObject(j,"request",args))exit(91);
    if(!cJSON_HasObjectItem(j,"operation") && !cJSON_AddNumberToObject(j,"operation",op))exit(91);
    char *s = cJSON_PrintUnformatted(j);
    if(!s)exit(91);
    const char *cursor=s;output_marked(j,&cursor,0);
    if(*cursor || fputc('\n',stdout)==EOF || fflush(stdout))exit(91);
    free(s);
    cJSON_Delete(j);
}

/* Keep the public lookup callback path independent of allocation history.
 * Chains are newest first so reuse selects the current incarnation. The
 * index stores only generation numbers. No borrowed temporary survives. */
static unsigned read_heads[LIMIT], read_next[LIMIT], read_probes;
static unsigned read_bucket(const void *ptr)
{
    return (unsigned)((((uintptr_t)ptr >> 4) * UINT64_C(11400714819323198485)) >> 48);
}
static unsigned read_generation(const void *ptr)
{
    for(unsigned i=read_heads[read_bucket(ptr)];i;i=read_next[i]) {
        if(++read_probes>LIMIT)exit(90);
        if(identities[i].ptr==ptr) {
            if(!identities[i].alive)exit(90);
            return i;
        }
    }
    exit(90);
}

/* Only a constructor hook or a walk of live native storage may call this.
 * Ordinary identity lookup must keep resolving freed pointers to tombstones. */
static unsigned allocation(const struct lyd_node *node, const struct lyd_node *source)
{
    if(!node)exit(90);
    unsigned old=0, i;
    for(unsigned n=identity_count;n;--n)if(identities[n].ptr==node){old=n;break;}
    if(old && identities[old].alive)return old;
    if(identity_count+1==LIMIT)exit(90);
    i=++identity_count;
    identities[i]=(struct identity){node,i,0,op,++ordinal,source?identity(source):0,pending_script,1};
    if(read_schema_enabled) {
        unsigned bucket=read_bucket(node);
        read_next[i]=read_heads[bucket];
        read_heads[bucket]=i;
    }
    if(old) {
        cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","allocation.address-reuse");
        number(j,"old_generation",old);number(j,"new_generation",i);emit(j);
    }
    return i;
}

static void logger(LY_LOG_LEVEL level, const char *msg, const char *data_path, const char *schema_path, uint64_t line)
{
    if(!log_messages)log_messages=cJSON_CreateArray();
    cJSON *j=cJSON_CreateObject(); number(j,"level",level);number(j,"line",(double)line);
    /* log_vprintf stores before calling the logger. Pointer equality binds
     * provenance without interpreting user-controlled message text. NULL-
     * context/unstored logs remain unknown and are compared byte-for-byte. */
    int code=-1;
    for(unsigned ci=1;ci<=read_context_count;++ci) {
        const struct ly_err_item *e=ly_err_last(read_contexts[ci]);
        if(e && e->msg==msg) {code=e->err;break;}
    }
    number(j,"code",code);
    if(msg)raw_bytes_or_null(j,"msg",msg);
    if(data_path)raw_bytes_or_null(j,"path",data_path);
    if(schema_path)raw_bytes_or_null(j,"schema_path",schema_path);
    cJSON_AddItemToArray(log_messages,j);
}

/* The two NULL-context LOGINT/LOGARG sites in pinned hash_table.c log
 * immediately before returning these exact statuses. Typed linker observers
 * recover that origin for the last log without parsing its message or changing
 * native calls, allocations, arguments or return values. All other unstored
 * logs retain unknown origin. Native objects remain unmodified in both builds. */
static cJSON *last_log(void)
{
    return log_messages && log_messages->child?log_messages->child->prev:NULL;
}
static void last_log_origin(cJSON *last, LY_ERR code)
{
    cJSON *field=cJSON_GetObjectItemCaseSensitive(last,"code");
    if(!cJSON_IsNumber(field) || (field->valuedouble!=-1 && field->valuedouble!=code))exit(91);
    cJSON_SetNumberValue(field,code);
}
LY_ERR __real_lyht_remove(struct ly_ht *, void *, uint32_t);
LY_ERR __wrap_lyht_remove(struct ly_ht *ht, void *value, uint32_t hash)
{
    cJSON *previous=last_log();
    LY_ERR rc=__real_lyht_remove(ht,value,hash);
    if(rc==LY_ENOTFOUND && last_log()!=previous)last_log_origin(last_log(),LY_EINVAL);
    return rc;
}
LY_ERR __real_lyht_find_next(const struct ly_ht *, void *, uint32_t, void **);
LY_ERR __wrap_lyht_find_next(const struct ly_ht *ht, void *value, uint32_t hash, void **match)
{
    cJSON *previous=last_log();
    LY_ERR rc=__real_lyht_find_next(ht,value,hash,match);
    if(rc==LY_EINT && last_log()!=previous)last_log_origin(last_log(),LY_EINT);
    return rc;
}
LY_ERR __real_lyht_remove_with_resize_cb(struct ly_ht *, void *, uint32_t, lyht_value_equal_cb);
LY_ERR __wrap_lyht_remove_with_resize_cb(struct ly_ht *ht, void *value, uint32_t hash, lyht_value_equal_cb callback)
{
    cJSON *previous=last_log();
    LY_ERR rc=__real_lyht_remove_with_resize_cb(ht,value,hash,callback);
    if(rc==LY_ENOTFOUND && last_log()!=previous)last_log_origin(last_log(),LY_EINVAL);
    return rc;
}
LY_ERR __real_lyht_find_next_with_collision_cb(const struct ly_ht *, void *, uint32_t, lyht_value_equal_cb, void **);
LY_ERR __wrap_lyht_find_next_with_collision_cb(const struct ly_ht *ht, void *value, uint32_t hash, lyht_value_equal_cb callback, void **match)
{
    cJSON *previous=last_log();
    LY_ERR rc=__real_lyht_find_next_with_collision_cb(ht,value,hash,callback,match);
    if(rc==LY_EINT && last_log()!=previous)last_log_origin(last_log(),LY_EINT);
    return rc;
}

static int observed(const struct ly_ht *ht)
{
    return ht && enabled && (ht == generic || (child_callback && ht->val_equal == child_callback));
}

static void retire_table(const struct ly_ht *ht)
{
    if (!ht) return;
    if (retired_count == LIMIT) exit(96);
    retired_tables[retired_count++] = ht;
    table_identities[table_identity(ht)].alive = 0;
    for (unsigned i = 0; i < occurrence_count; ++i)
        if (occurrences[i].ht == ht) occurrences[i].live = 0;
}

static void allocate_table(const struct ly_ht *ht)
{
    unsigned old=0;
    for(unsigned t=table_identity_count;t;--t)if(table_identities[t].ptr==ht){if(table_identities[t].alive)exit(98);old=t;break;}
    if(table_identity_count+1==LIMIT)exit(98);
    table_identities[++table_identity_count]=(struct table_identity){ht,1};
    if(old && op) {
        cJSON *j=cJSON_CreateObject();
        if(!j || !cJSON_AddStringToObject(j,"event","table.address-reuse") ||
                !cJSON_AddNumberToObject(j,"old_identity",old) ||
                !cJSON_AddNumberToObject(j,"new_identity",table_identity_count))exit(91);
        emit(j);
    }
    for(unsigned i=0;i<retired_count;++i)if(retired_tables[i]==ht)retired_tables[i]=NULL;
}

/* Multiple empty sorting items can have identical values. Remember each
 * item's first command-boundary owner, even while it is the only slot.
 * Never emit an address or dereference a retired item. */
struct sorting_origin { uintptr_t address; unsigned owner; };
static struct sorting_origin origins[LIMIT];
static unsigned origin_count;

static struct sorting_origin *origin_slot(const void *ptr)
{
    size_t i=((uintptr_t)ptr >> 4) % LIMIT;
    struct sorting_origin *free_slot=NULL;
    for(unsigned visits=0;visits<4096;++visits,i=(i+1)%LIMIT) {
        if(origins[i].address==(uintptr_t)ptr && origins[i].owner)return &origins[i];
        if(!free_slot && !origins[i].owner)free_slot=&origins[i];
        if(!origins[i].address)return free_slot;
    }
    exit(97);
}

/* Linker interposition observes actual frees in the untouched static objects,
 * including validation/autodeletion and failed public calls. Never inspect the
 * freed object, follow parent links, or retire retained foreign occurrences. */
void __real_free(void *ptr);
void __wrap_free(void *ptr)
{
    if(ptr && ptr==(const void *)reuse_target && reuse_reserved) {
        fputs("native reuse target freed twice\n",stderr);exit(100);
    }
#ifdef NR_UNMODIFIED
    if(enabled && ptr) {
        for(unsigned i=identity_count;i;--i)if(identities[i].ptr==ptr) {identities[i].alive=0;break;}
        for(unsigned i=table_identity_count;i;--i)if(table_identities[i].ptr==ptr) {
            if(table_identities[i].alive)retire_table(ptr);
            break;
        }
    }
#endif
    if(ptr && ptr==(const void *)table_reuse_target && table_reuse_reserved)exit(100);
    if(ptr && origin_count) {
        struct sorting_origin *slot=origin_slot(ptr);
        if(slot->owner) {slot->owner=0;--origin_count;}
    }
    __real_free(ptr);
    if(ptr && ptr==(const void *)table_reuse_target) {
        while(reuse_held_count+table_reuse_held_count<LIMIT-8) {
            void *candidate=malloc(sizeof(struct ly_ht));
            if(!candidate)exit(100);
            if(candidate==ptr){table_reuse_reserved=candidate;return;}
            table_reuse_held[table_reuse_held_count++]=candidate;
        }
        fputs("could not recover the freed table chunk\n",stderr);exit(100);
    }
    if(ptr && ptr==(const void *)reuse_target) {
        /* Reacquire immediately after the real native free, before any trace
         * allocation can split/coalesce or retain the released chunk. */
        while(reuse_held_count+table_reuse_held_count<LIMIT-8) {
            void *candidate=malloc(reuse_size);
            if(!candidate)exit(100);
            if(candidate==ptr) {reuse_reserved=candidate;return;}
            reuse_held[reuse_held_count++]=candidate;
        }
        fputs("could not recover the freed node chunk\n",stderr);exit(100);
    }
}

/* lyd_child deliberately skips an any value. Only lifetime and copy
 * walks cross this edge. Never admit a payload root as a handle. */
static const struct lyd_node *owned_child(const struct lyd_node *n)
{
    if(n->schema && (n->schema->nodetype&LYD_NODE_ANY))
        return ((const struct lyd_node_any *)n)->child;
    return lyd_child(n);
}

#ifdef NR_UNMODIFIED
/* The control has no constructor hooks. Discover all surviving allocations at
 * each public boundary, before handles, table records or node_json use them.
 * A visited set and the existing traversal cap bound shared/corrupt graphs.
 * Do not follow occurrence pointers: those may name an older allocation. */
static unsigned discovered[LIMIT], discovery_epoch;
static void discover(const struct lyd_node *node, unsigned *visits)
{
    if(!node)return;
    unsigned i=allocation(node,NULL);
    if(discovered[i]==discovery_epoch)return;
    discovered[i]=discovery_epoch;
    if(++*visits>4096)exit(97);
    if(node->schema && (node->schema->nodetype&LYD_NODE_INNER)) {
        const struct ly_ht *ht=((const struct lyd_node_inner*)node)->children_ht;
        unsigned ti=0;
        for(unsigned t=table_identity_count;t;--t)if(table_identities[t].ptr==ht){ti=t;break;}
        if(ht && (!ti || !table_identities[ti].alive)) {
            /* Discovery must finish before any snapshot follows live links. */
            allocate_table(ht);
        }
    }
    discover((const struct lyd_node *)node->parent,visits);
    discover(node->prev,visits);
    discover(owned_child(node),visits);
    discover(node->next,visits);
}

static void discover_boundary(const struct lyd_node *result)
{
    unsigned visits=0;
    if(++discovery_epoch==0)exit(97);
    discover(result,&visits);
    for(unsigned i=1;i<=identity_count;++i)
        if(identities[i].alive)discover(identities[i].ptr,&visits);
}
#endif

void nr_occurrence(const void *table, unsigned slot, const void *value, unsigned hash, int insert)
{
    const struct ly_ht *ht = table;
    if (!observed(ht)) return;
    const void *node=NULL;
    if(insert)memcpy(&node,value,sizeof node);
    for (unsigned i = 0; i < occurrence_count; ++i) {
        if (occurrences[i].live && occurrences[i].ht == ht && occurrences[i].slot == slot) occurrences[i].live = 0;
    }
    if (!insert) return;
    if (occurrence_count == LIMIT) exit(92);
    struct occurrence occ = {ht, slot, hash, identity(node), ++serial, 1};
    for (unsigned i = 0; i < resize_count; ++i) {
        if (resizing[i].live && resizing[i].ht == ht && resizing[i].hash == hash && identities[resizing[i].identity].ptr == node) {
            occ.identity = resizing[i].identity;
            occ.serial = resizing[i].serial;
            resizing[i].live = 0;
            break;
        }
    }
    occurrences[occurrence_count++] = occ;
}

static struct occurrence *occurrence(const struct ly_ht *ht, uint32_t slot, const struct ly_ht_rec *rec)
{
    void *node;
    memcpy(&node, rec->val, sizeof node);
    for (unsigned i = occurrence_count; i; --i) {
        if (occurrences[i-1].live && occurrences[i-1].ht == ht && occurrences[i-1].slot == slot) {
#ifdef NR_UNMODIFIED
            /* No insertion/removal hooks: a native slot may have been reused. */
            if (occurrences[i-1].hash != rec->hash || identities[occurrences[i-1].identity].ptr != node) break;
#endif
            return &occurrences[i-1];
        }
    }
    nr_occurrence(ht, slot, &node, rec->hash, 1);
    return &occurrences[occurrence_count-1];
}

static cJSON *table_json(const struct ly_ht *ht)
{
    cJSON *j = cJSON_CreateObject();
    cJSON_AddBoolToObject(j, "present", ht != NULL);
    if (!ht) return j;
    number(j,"identity",table_identity(ht));
    for(unsigned i=0;i<retired_count;++i) if(retired_tables[i]==ht) {cJSON_AddBoolToObject(j,"retired",1);return j;}
#ifdef NR_UNMODIFIED
    /* Slots are addresses in a particular table layout, not lifetime IDs.
     * Rehash moves records; carry old generations forward by pointer/hash in
     * FIFO order, just as the hooked resize observer does. In particular a
     * checked shrink may retain a tombstone and discard its live replacement. */
    unsigned ti=table_identity(ht);
    if(table_sizes[ti] && table_sizes[ti]!=ht->size) {
        resize_count=0;
        for(unsigned i=0;i<occurrence_count;++i)if(occurrences[i].live && occurrences[i].ht==ht) {
            if(resize_count==LIMIT)exit(92);
            resizing[resize_count++]=occurrences[i];
            occurrences[i].live=0;
        }
    }
    table_sizes[ti]=ht->size;
#endif
#ifdef NR_UNMODIFIED
    /* Reconciliation tokens are not occurrence-lifetime evidence. In
     * particular same-slot removal/reinsertion is observationally ambiguous.
     * Keep retained generation references, but never assert their continuity. */
    cJSON_AddStringToObject(j,"continuity",ht==generic?"observed-generic":"unknown");
#else
    cJSON_AddStringToObject(j,"continuity","observed");
#endif
    number(j,"size",ht->size); number(j,"used",ht->used); number(j,"mode",ht->resize); number(j,"free",ht->first_free_rec);
    cJSON *buckets=cJSON_AddArrayToObject(j,"buckets"), *slots=cJSON_AddArrayToObject(j,"slots"), *chains=cJSON_AddArrayToObject(j,"chains");
    unsigned char active[LIMIT] = {0};
    if (ht->size >= LIMIT) exit(93);
    for (uint32_t b=0; b<ht->size; ++b) {
        cJSON *bj=cJSON_CreateObject(); number(bj,"first",ht->hlists[b].first); number(bj,"last",ht->hlists[b].last); cJSON_AddItemToArray(buckets,bj);
        uint32_t s=ht->hlists[b].first, n=0;
        while (s != LYHT_NO_RECORD) {
            if (s>=ht->size || n++>=ht->size) exit(94);
            struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,s);
            struct occurrence *occ=occurrence(ht,s,rec);
            active[s]=1;
            cJSON *cj=cJSON_CreateObject(); number(cj,"bucket",b); number(cj,"slot",s); number(cj,"ordinal",n-1); number(cj,"node",identities[occ->identity].script); number(cj,"generation",occ->identity); number(cj,"occurrence",occ->serial); number(cj,"hash",rec->hash); cJSON_AddBoolToObject(cj,"alive",identities[occ->identity].alive); cJSON_AddItemToArray(chains,cj);
            s=rec->next;
        }
    }
    for (uint32_t s=0;s<ht->size;++s) {
        struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,s);
        cJSON *sj=cJSON_CreateObject(); number(sj,"next",rec->next);
        if(active[s]) { struct occurrence *occ=occurrence(ht,s,rec); number(sj,"node",identities[occ->identity].script); number(sj,"hash",rec->hash); }
        else { number(sj,"node",0); number(sj,"hash",0); }
        cJSON_AddItemToArray(slots,sj);
    }
#ifdef NR_UNMODIFIED
    /* A completed mutation's snapshot reconciles removed native slots. Keep
     * retained foreign/generic occurrences that are still physically present. */
    for (unsigned i=0;i<occurrence_count;++i)
        if(occurrences[i].ht==ht && (occurrences[i].slot>=ht->size || !active[occurrences[i].slot])) occurrences[i].live=0;
    resize_count=0;
#endif
    cJSON *free_chain=cJSON_AddArrayToObject(j,"free_chain");
    uint32_t s=ht->first_free_rec, n=0;
    while (s != LYHT_NO_RECORD && s<ht->size) {
        if(n++>=ht->size) exit(95);
        cJSON_AddItemToArray(free_chain,cJSON_CreateNumber(s)); s=lyht_get_rec(ht->recs,ht->rec_size,s)->next;
    }
    number(j,"free_terminal",s);
    return j;
}

void nr_working_rb(const void *root) { working_rb=root; }

static const struct nr_rb *rb_root(const struct nr_rb *r)
{
    unsigned visits=0;
    while(r && r->parent) {if(++visits>4096)exit(97);r=r->parent;}
    return r;
}

/* lyds_create_metadata uses the built-in yang annotation. A same-named
 * extension is not a storage contract. Check both the defining module and
 * the compiled type selected by lyd_create_meta before LYD_VALUE_GET. */
static const struct nr_rb *sorting_tree(const struct lyd_meta *meta)
{
    const struct lysc_ext_instance *annotation=meta->annotation;
    const struct lysc_type *type=NULL;
    if(!annotation || !annotation->module || strcmp(annotation->module->name,"yang") ||
            annotation!=lyd_get_meta_annotation(annotation->module,"lyds_tree",9) ||
            lyplg_ext_get_storage(annotation,LY_STMT_TYPE,sizeof type,(const void **)&type) ||
            !type || type!=meta->value.realtype)exit(4);
    struct lyd_value_lyds_tree *tree;
    LYD_VALUE_GET(&meta->value,tree);
    return tree?(const void *)tree->rbt:NULL;
}

/* ly_store_prefix_data and ly_dup_prefix_data retain a ly_set in capture
 * order. Never resolve a namespace or dereference a retired operand here. */
static void xml_prefixes(cJSON *j, const struct lyd_node_opaq *o)
{
    if(o->format!=LY_VALUE_XML || !o->val_prefix_data)return;
    const struct ly_set *set=o->val_prefix_data;
    if(set->count>4096)exit(93);
    cJSON *entries=cJSON_AddArrayToObject(j,"prefixes");
    for(uint32_t i=0;i<set->count;++i) {
        const struct lyxml_ns *ns=set->objs[i];
        cJSON *entry=cJSON_CreateObject();
        raw_bytes_or_null(entry,"prefix",ns->prefix);
        raw_bytes_or_null(entry,"uri",ns->uri);
        cJSON_AddItemToArray(entries,entry);
    }
}

static cJSON *node_json(unsigned i, int command_boundary)
{
    cJSON *j=cJSON_CreateObject(); struct identity *id=&identities[i];
    number(j,"generation",i); number(j,"id",id->script); number(j,"creation_operation",id->operation); number(j,"creation_ordinal",id->ordinal); number(j,"source",id->source); number(j,"attempt",id->attempt); cJSON_AddBoolToObject(j,"alive",id->alive);
    if (!id->alive) { cJSON_AddStringToObject(j,"current","unavailable"); return j; }
    if(unsafe_snapshot && id->operation) { cJSON_AddStringToObject(j,"current","unsafe-native-links");return j; }
    const struct lyd_node *n=id->ptr;
    /* lyd_dup_r initializes an opaque parent only after copying its children. */
    if(id->source && !n->schema && !((const struct lyd_node_opaq *)n)->name.name) {
        cJSON_AddStringToObject(j,"current","constructing");
        return j;
    }
    number(j,"context",LYD_CTX(n)==ctx?1:0);
    if(read_schema_enabled || edit_mode)number(j,"context_generation",context_identity(LYD_CTX(n)));
    number(j,"hash",n->hash); number(j,"flags",n->flags);
    struct observed_links *out=&links[i];
    out->nodetype=n->schema?n->schema->nodetype:0;
    out->prev=identity(n->prev);
    out->next=identity(n->next);
    out->parent=identity(n->parent);
    number(j,"prev",out->prev); number(j,"next",out->next); number(j,"parent",out->parent);
    if(n->schema) {number(j,"nodetype",n->schema->nodetype);cJSON_AddBoolToObject(j,"key",lysc_is_key(n->schema));raw_bytes_or_null(j,"schema",n->schema->name);number(j,"schema_identity",schema_identity(n->schema));if(event_schema_enabled || read_schema_enabled){raw_bytes_or_null(j,"module",n->schema->module->name);}if(n->schema->nodetype&LYD_NODE_TERM)raw_bytes_or_null(j,"value",lyd_get_value(n));}
    else {const struct lyd_node_opaq *o=(const void*)n;
        bytes_or_null(j,"opaque_name",o->name.name);
        bytes_or_null(j,"opaque_module",o->name.module_name);
        bytes_or_null(j,"opaque_prefix",o->name.prefix);
        bytes_or_null(j,"opaque_value",o->value);
        xml_prefixes(j,o);number(j,"hints",o->hints);
        number(j,"first",identity(o->child));number(j,"tail",identity(o->child?o->child->prev:NULL));number(j,"prefix_format",o->format);cJSON_AddBoolToObject(j,"prefix_bound",o->val_prefix_data!=NULL);}

    if(n->schema && (n->schema->nodetype & LYD_NODE_INNER)) { const struct lyd_node_inner *in=(const void*)n; out->first=identity(in->child); number(j,"first",out->first); number(j,"tail",identity(in->child ? in->child->prev : NULL)); cJSON_AddItemToObject(j,"table",table_json(in->children_ht)); }
    if(n->schema && (n->schema->nodetype&LYD_NODE_ANY)) {
        const struct lyd_node_any *a=(const void*)n;
        if(a->children_ht || (a->value && a->child))exit(90);
        out->first=identity(a->child);
        number(j,"first",out->first);
        number(j,"tail",out->first && identities[out->first].alive?identity(a->child->prev):0);
        number(j,"hints",a->hints);
        raw_bytes_or_null(j,"value",a->value);
    }
    cJSON *slots=NULL;
    unsigned sorted=0, budget=4096;
    cJSON *annotations=edit_mode ? cJSON_AddArrayToObject(j,"annotations") : NULL;
    if(edit_mode && !annotations)exit(91);
    cJSON *metas=cJSON_AddArrayToObject(j,"metadata"); for(const struct lyd_meta *m=n->meta;m;m=m->next) {
        if(!budget--)exit(97);
        if(!cJSON_AddItemToArray(metas,raw_bytes_value(m->name)))exit(91);
        if(!strcmp(m->name,"lyds_tree"))++sorted;
        else if(edit_mode) {
            /* The RB annotation is a pointer. Only read fixed scalar
             * annotations from the edit schema and the diff module. */
            if(!m->annotation || !m->annotation->module)exit(90);
            const char *canonical=lyd_get_meta_value(m);
            cJSON *a=cJSON_CreateObject();
            if(!canonical || !a || !cJSON_AddItemToArray(annotations,a))exit(91);
            raw_bytes_or_null(a,"origin",m->annotation->module->name);
            raw_bytes_or_null(a,"canonical",canonical);
        }
    }
    budget=4096;
    if(sorted>1 && !(slots=cJSON_AddArrayToObject(j,"rb_slots")))exit(91);
    for(const struct lyd_meta *m=n->meta;sorted && m;m=m->next) {
        if(!strcmp(m->name,"lyds_tree")) {
            --sorted;
            /* A callback may see a new item before lyds_move_meta. Use its
             * current owner locally until both builds reach the boundary. */
            unsigned owner=i;
            if(command_boundary || slots) {
                struct sorting_origin *origin=origin_slot(m);
                if(origin->owner)owner=origin->owner;
                else if(command_boundary) {
                    *origin=(struct sorting_origin){(uintptr_t)m,i};
                    ++origin_count;
                }
            }
            cJSON *slot=j;
            if(slots) {
                slot=cJSON_CreateObject();
                if(!slot || !cJSON_AddItemToArray(slots,slot) ||
                   !cJSON_AddNumberToObject(slot,"owner",i) ||
                   !cJSON_AddNumberToObject(slot,"origin",owner))exit(91);
            }
            cJSON *rb=cJSON_AddArrayToObject(slot,"rb");
            const struct nr_rb *stack[4096];unsigned count=0;
            const struct nr_rb *stored=sorting_tree(m), *root=rb_root(stored);
            if(!rb || !cJSON_AddNumberToObject(slot,"rb_stored_root",identity(stored?stored->dnode:NULL)) ||
               !cJSON_AddNumberToObject(slot,"rb_root",identity(root?root->dnode:NULL)))exit(91);
            if(root)stack[count++]=root;
            while(count) {
                if(!budget--)exit(97);
                const struct nr_rb *r=stack[--count];
                cJSON *rj=cJSON_CreateObject();
                if(!rj || !cJSON_AddItemToArray(rb,rj) ||
                   !cJSON_AddNumberToObject(rj,"owner",i) ||
                   !cJSON_AddNumberToObject(rj,"node",identity(r->dnode)) ||
                   !cJSON_AddNumberToObject(rj,"parent",identity(r->parent?r->parent->dnode:NULL)) ||
                   !cJSON_AddNumberToObject(rj,"left",identity(r->left?r->left->dnode:NULL)) ||
                   !cJSON_AddNumberToObject(rj,"right",identity(r->right?r->right->dnode:NULL)) ||
                   !cJSON_AddNumberToObject(rj,"color",r->color))exit(91);
                if(count+2>4096)exit(97);
                if(r->right)stack[count++]=r->right;
                if(r->left)stack[count++]=r->left;
            }
        }
    }
    return j;
}

/* Only the direct public call has a source handle. Recursive copies
 * identify their operand by the destination's duplication provenance. */
static const struct lyd_node *any_target, *any_source;
static void snapshot_args(const char *event, const void *node, const struct ly_ht *ht, int rc, const void *source,
        const char *value, unsigned argument, int command_boundary)
{
    cJSON *j=cJSON_CreateObject(); cJSON_AddStringToObject(j,"event",event); number(j,"operation",op); number(j,"rc",rc); number(j,"node_generation",identity(node)); number(j,"source_generation",identity(source));
    if(!strcmp(event,"any.cleared")) {
        raw_bytes_or_null(j,"input_value",value);
        number(j,"input_hints",argument);
        number(j,"input_generation",node==any_target?identity(any_source):0);
    } else if(!strcmp(event,"prefix.compare"))number(j,"options",argument);
    if(working_rb && !unsafe_snapshot)number(j,"working_rb_root",identity(working_rb->dnode));
    if(ht) cJSON_AddItemToObject(j,"table",table_json(ht));
    number(j,"output_handle",output_handle);number(j,"output_generation",output_generation);
    if(!strcmp(event,"any-text") || !strcmp(event,"any-copy") || !strcmp(event,"prefix-replace") || !strcmp(event,"new-path") || !strcmp(event,"repeat-key") || !strcmp(event,"key-step") || !strcmp(event,"parse-op"))number(j,"visits",producer_visits);
    if(edit_mode && command_boundary && op)number(j,"visits",producer_visits);
    if(!strcmp(event,"parse-op")) {
        number(j,"parse_parent",parse_entry.parent);
        number(j,"parse_context",parse_entry.context);
        number(j,"parse_format",parse_entry.format);
        number(j,"parse_type",parse_entry.type);
        number(j,"parse_options",parse_entry.options);
    }
    number(j,"node_count",identity_count);number(j,"table_count",table_identity_count);
#ifdef NR_UNMODIFIED
    cJSON_AddStringToObject(j,"allocation_scope","survivors-and-observed-frees");
#else
    cJSON_AddStringToObject(j,"allocation_scope","every-allocation");
#endif
    cJSON *bindings=cJSON_AddArrayToObject(j,"bindings");
    for(unsigned h=1;h<4096;++h)if(handle_revisions[h]) {
        cJSON *b=cJSON_CreateObject();number(b,"handle",h);number(b,"generation",handle_generations[h]);
        number(b,"revision",handle_revisions[h]);number(b,"operation",handle_operations[h]);cJSON_AddItemToArray(bindings,b);
    }
    cJSON *registry=cJSON_AddArrayToObject(j,"tables");
    for(unsigned t=1;t<=table_identity_count;++t) {
        cJSON *r=cJSON_CreateObject();number(r,"identity",t);cJSON_AddBoolToObject(r,"alive",table_identities[t].alive);
        if(unsafe_snapshot && table_identities[t].alive)cJSON_AddItemToObject(r,"storage",table_json(table_identities[t].ptr));
        cJSON_AddItemToArray(registry,r);
    }
    cJSON *a=cJSON_AddArrayToObject(j,"nodes"); for(unsigned i=1;i<=identity_count;++i) cJSON_AddItemToArray(a,node_json(i,command_boundary));
    /* Compiled ancestry is independent of the current data-parent links,
     * including RPC input/output and synthetic moved-schema frontiers. */
    cJSON *sr=cJSON_AddArrayToObject(j,"schemas");
    for(unsigned i=1;i<=schema_count;++i) {
        const struct lysc_node *s=schemas[i];cJSON *r=cJSON_CreateObject();
        number(r,"identity",i);number(r,"context",context_identity(s->module->ctx));number(r,"parent",schema_identity(s->parent));
        number(r,"nodetype",s->nodetype);raw_bytes_or_null(r,"module",s->module->name);
        if(read_schema_enabled && (s->nodetype & (LYS_LIST|LYS_LEAFLIST)))
            number(r,"dispatch",s->flags & (LYS_CONFIG_W|LYS_ORDBY_SYSTEM|LYS_KEYLESS));
        raw_bytes_or_null(r,"name",s->name);cJSON_AddItemToArray(sr,r);
    }
    if(read_schema_enabled && ctx) {
        cJSON *modules=cJSON_AddArrayToObject(j,"modules");uint32_t index=0;struct lys_module *m;
        while((m=ly_ctx_get_module_iter(ctx,&index))) {
            cJSON *mj=cJSON_CreateObject();raw_bytes_or_null(mj,"name",m->name);
            if(m->ns)raw_bytes_or_null(mj,"namespace",m->ns);
            if(m->revision)raw_bytes_or_null(mj,"revision",m->revision);
            cJSON_AddBoolToObject(mj,"implemented",m->implemented);number(mj,"latest",m->latest_revision);cJSON_AddItemToArray(modules,mj);
        }
    }
    cJSON *errs=cJSON_AddArrayToObject(j,"diagnostics"); for(unsigned ci=1;ci<=read_context_count;++ci)for(const struct ly_err_item *e=ly_err_first(read_contexts[ci]);e;e=e->next) { cJSON *ej=cJSON_CreateObject(); number(ej,"code",e->err);number(ej,"context_generation",ci); if(e->msg)raw_bytes_or_null(ej,"msg",e->msg); if(e->data_path)raw_bytes_or_null(ej,"path",e->data_path); if(e->apptag)raw_bytes_or_null(ej,"apptag",e->apptag); cJSON_AddItemToArray(errs,ej); }
    if(!cJSON_AddItemToObject(j,"logs",log_messages?cJSON_Duplicate(log_messages,1):cJSON_CreateArray()))exit(91);
    emit(j);
}

static void snapshot(const char *event, const void *node, const struct ly_ht *ht, int rc, const void *source)
{
    snapshot_args(event,node,ht,rc,source,NULL,0,0);
}

static void command_snapshot(const char *event, const struct ly_ht *ht, int rc)
{
    snapshot_args(event,NULL,ht,rc,NULL,NULL,0,1);
}

static cJSON *typed_result(LY_ERR rc, const struct lyd_node *temporary);
static cJSON *public_target, *selection_calls;
static unsigned public_generation, comparison_count;

static int comparison_operand(const void *ptr)
{
    unsigned generation=read_generation(ptr);
    return generation==public_generation?-1:(int)generation;
}

void nr_event(const char *event, const void *node, const void *table, int rc, const void *source)
{
    const struct ly_ht *ht=table;
    if(!enabled) return;
    if(!edit_mode && !strncmp(event,"edit.",5))return;
    /* These two events carry call arguments instead of table storage.
     * Keep the observer ABI linkable by the frozen historical probes. */
    if(!strcmp(event,"any.cleared")) {
        const struct nr_any_args *args=table;
        if(events)snapshot_args(event,node,NULL,rc,source,args->value,args->hints,0);
        return;
    }
    if(!strcmp(event,"prefix.compare")) {
        if(events)snapshot_args(event,node,NULL,rc,source,NULL,*(const uint32_t *)table,0);
        return;
    }
    if(!strcmp(event,"read.target")) {
        if(selection_calls) {
            if(public_target || !node)exit(90);
            public_generation=read_generation(node);
            public_target=typed_result(LY_SUCCESS,node);
        }
        return;
    }
    if(!strcmp(event,"read.compare")) {
        if(selection_calls) {
            if(++comparison_count>4096)exit(90);
            cJSON *pair=cJSON_CreateArray();
            cJSON_AddItemToArray(pair,cJSON_CreateNumber(comparison_operand(node)));
            cJSON_AddItemToArray(pair,cJSON_CreateNumber(comparison_operand(source)));
            cJSON_AddItemToArray(pair,cJSON_CreateNumber(rc));
            cJSON_AddItemToArray(selection_calls,pair);
        } else if(observe_read) {
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event",event);
            number(j,"operation",op);number(j,"left",identity(node));number(j,"right",identity(source));number(j,"options",rc);emit(j);
        }
        return;
    }
    /* lyd_insert_hash's only table allocation is its actual children table.
     * Capture its callback before the first reinsertion/record hook. */
    if(!strcmp(event,"table.allocate") && hash_depth && !child_callback) {child_callback=ht->val_equal;child_data=ht->cb_data;}
    if(!strcmp(event,"table.retire") && !observed(ht)) return;
    if(!strcmp(event,"table.allocate")) {
        if(observed(ht))allocate_table(ht);
        else {
            for(unsigned i=0;i<retired_count;++i)if(retired_tables[i]==ht)retired_tables[i]=NULL;
            /* Context construction can hold ly_ctx_data_rwlock. Snapshot
             * getters must wait for it to return. Unrelated allocation events
             * during data operations still carry their original evidence. */
            if(context_setup)return;
        }
    }
    if(!strcmp(event,"node.allocate") || !strcmp(event,"node.dup.allocate")) {
        allocation(node,source); return;
    }
    if(!strcmp(event,"lyd_insert_hash.before") || !strcmp(event,"lyd_unlink_hash.before")) ++hash_depth;
    if(!strcmp(event,"lyd_insert_hash.after") && node) {
        const struct lyd_node *n=node;
        if(n->parent && n->parent->schema && (n->parent->schema->nodetype & LYD_NODE_INNER)) {
            ht=((const struct lyd_node_inner*)n->parent)->children_ht;
            if(ht && !child_callback) {child_callback=ht->val_equal;child_data=ht->cb_data;}
        }
    }
    if(!strcmp(event,"lyht_resize.before") && observed(ht)) {
        resize_count=0;
        for(uint32_t b=0;b<ht->size;++b) for(uint32_t s=ht->hlists[b].first;s!=LYHT_NO_RECORD;) {
            struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,s); struct occurrence *occ=occurrence(ht,s,rec);
            resizing[resize_count++]=*occ; s=rec->next;
        }
    }
    int low=!strncmp(event,"lyht_",5) || !strncmp(event,"_lyht_",6);
    if(!strcmp(event,"node.retiring") || !strcmp(event,"node.free")) { unsigned i=identity(node); identities[i].alive=0; }
    if(events && (!low || observed(ht))) snapshot(event,node,observed(ht)?ht:NULL,rc,source);
    /* Keep old records observable until their before-snapshot is complete.
     * Retiring them earlier would let table_json consume resize identities. */
    if(!strcmp(event,"lyht_resize.before") && observed(ht))
        for(unsigned i=0;i<occurrence_count;++i) if(occurrences[i].ht==ht) occurrences[i].live=0;
    if(!strcmp(event,"lyht_resize.after")) resize_count=0;
    if(!strcmp(event,"table.retire")) retire_table(ht);
    if(!strcmp(event,"lyd_insert_hash.after") || !strcmp(event,"lyd_unlink_hash.after")) --hash_depth;
    if(remote_pending && !strcmp(event,"lyd_insert_after_node.after")) {
        snapshot("boundary.remote-last-corrupting-primitive",node,NULL,0,source);
        if(remote_stop) _Exit(0);
    }
    if(ub_stop && !strcmp(event,"merge2.back.no-successor")) { snapshot("boundary.merge2-before-uninitialized-continuation",node,NULL,0,source); _Exit(0); }
    if(ub_stop && !strcmp(event,"merge2.among.exhausted-forward")) { snapshot("boundary.merge2-exhausted-forward-iterator",node,NULL,0,source); _Exit(0); }
    if(ub_stop && !strcmp(event,"merge2.among.successor-schema")) { snapshot("boundary.merge2-successor-schema-precondition",node,NULL,0,source); _Exit(0); }
}

void nr_remote(const void *first, const void *sibling, const void *node)
{
    const struct lyd_node *f=first,*s=sibling;
    if(enabled && remote_watch && f && f->parent!=s->parent) {
        snapshot(s->next?"remote.nonlast.before":"remote.last.before",node,NULL,0,first);
        if(!s->next)remote_pending=1;
    }
}

static const char *schema="module m {yang-version 1.1; namespace urn:m; prefix m; container c {leaf p {type string;} leaf q {type string;} leaf-list ll {type binary; ordered-by user;} leaf-list v {type uint32;} leaf z {type string;}} rpc r {input {leaf a {type string;} leaf a2 {type string;} leaf-list v {type uint32;}} output {leaf o {type string;}}}}";
static const char *event_schema="module m {yang-version 1.1; namespace urn:m; prefix m; container c {leaf p {type string;} leaf q {type string;} leaf-list ll {type binary; ordered-by user;} leaf-list v {type uint32;} leaf z {type string;} list l {key k; ordered-by user; leaf k {type string;}} list kl {config false; leaf x {type string;}} leaf def {type string; default D;}} container d {presence synthetic; leaf-list ll {type binary; ordered-by user;}} rpc r {input {leaf a {type string;} leaf a2 {type string;} leaf-list v {type uint32;}} output {leaf o {type string;}}}}";
static const char *read_schema="module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf p {type string;} leaf q {type string;} list i {key k;leaf k {type string;}leaf v {type string;}} list j {config false;leaf v {type string;}} leaf-list ll {type string;ordered-by user;}} container other {leaf p {type string;}}}";
static const char *read_keyless_schema="module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf p {type string;} leaf q {type string;} list i {config false;leaf k {type string;}leaf v {type string;}} list j {config false;leaf v {type string;}} leaf-list ll {type string;ordered-by user;}} container other {leaf p {type string;}}}";

static void watchdog(int signal_number) { (void)signal_number; const char msg[]="{\"event\":\"boundary.watchdog\",\"classification\":\"nontermination-or-unsafe-traversal\"}\n"; ssize_t written=write(STDOUT_FILENO,msg,sizeof msg-1); (void)written; _Exit(124); }

/* Canonical Linux/glibc 2.41 allocator setup for exact-address controls.
 * The native free wrapper reserves the actual released node chunk. Fill then
 * drain the configured seven-entry tcache bin, keeping all returned chunks
 * allocated. Free the reserved chunk into the now-empty bin immediately before
 * the next native constructor's calloc. Check its actual returned address.
 * No identities/events are manufactured and no native allocator is replaced.
 * Recovery and auxiliary storage use the existing LIMIT cap. */
static const struct lyd_node *prepare_node_reuse(void)
{
    if(!reuse_target || !reuse_reserved || reuse_reserved!=(const void *)reuse_target ||
            !reuse_generation || identities[reuse_generation].alive)return NULL;
    const struct lyd_node *target=reuse_target;
    void *fill[7];
    if(reuse_held_count+table_reuse_held_count>LIMIT-7)exit(100);
    for(unsigned i=0;i<7;++i) {
        fill[i]=malloc(reuse_size);
        if(!fill[i])exit(100);
    }
    for(unsigned i=0;i<7;++i)free(fill[i]);
    for(unsigned i=0;i<7;++i) {
        void *ptr=malloc(reuse_size);
        if(!ptr)exit(100);
        reuse_held[reuse_held_count++]=ptr;
    }
    reuse_target=NULL;
    reuse_generation=0;
    __real_free(reuse_reserved);
    reuse_reserved=NULL;
    return target;
}

static int historical_term(unsigned handle)
{
    return handle && handle<4096 && reuse_generation && handle_generations[handle]==reuse_generation &&
            !identities[reuse_generation].alive && reuse_reserved && (reuse_kind&LYD_NODE_TERM);
}

/* Test setup directives do not bind aliases or change native call ordinals.
 * Select the real allocation while live, then reserve it in __wrap_free.
 * Self, direct parent, and first child cover the inventory. */
static const struct lyd_node *reuse_node(const struct lyd_node *node, const char *path)
{
    if(!strcmp(path,"self"))return node;
    if(!strcmp(path,"parent"))return node?(const struct lyd_node *)node->parent:NULL;
    if(!strcmp(path,"child"))return node?lyd_child(node):NULL;
    return NULL;
}

static void arm_node_reuse(const struct lyd_node *target)
{
    const char *tunables=getenv("GLIBC_TUNABLES");
    if(!tunables || strcmp(tunables,"glibc.malloc.tcache_count=7")) {
        fputs("node reuse control requires GLIBC_TUNABLES=glibc.malloc.tcache_count=7\n",stderr);exit(100);
    }
    if(!target || !target->schema || reuse_target || reuse_reserved)exit(100);
    if(target->schema->nodetype&LYD_NODE_TERM)reuse_size=sizeof(struct lyd_node_term);
    else if(target->schema->nodetype&LYD_NODE_INNER)reuse_size=sizeof(struct lyd_node_inner);
    else exit(100);
    reuse_kind=target->schema->nodetype;
    reuse_target=target;
    reuse_generation=identity(target);
}

static const struct lyd_node *begin_directed_reuse(void)
{
    if(!reuse_next[0])return NULL;
    const struct lyd_node *target=prepare_node_reuse();
    if(!target) {fputs("reuse target was not released before construction\n",stderr);exit(100);}
    return target;
}

static void finish_node_reuse(const struct lyd_node *expected, const struct lyd_node *actual, LY_ERR rc)
{
    if(!expected)return;
    if(rc || actual!=expected) {fputs("native constructor did not reuse the prepared node chunk\n",stderr);exit(100);}
    for(unsigned i=0;i<reuse_held_count;++i)free(reuse_held[i]);
    reuse_held_count=0;
}

/* Separate storage control: reserve the ly_ht object itself, independently
 * of node reuse. Every held allocation uses the existing LIMIT allowance. */
static void arm_table_reuse(const struct lyd_node *owner)
{
    const char *tunables=getenv("GLIBC_TUNABLES");
    if(!tunables || strcmp(tunables,"glibc.malloc.tcache_count=7"))exit(100);
    if(!owner || !owner->schema || !(owner->schema->nodetype&LYD_NODE_INNER) || table_reuse_target || table_reuse_reserved)exit(100);
    table_reuse_target=((const struct lyd_node_inner *)owner)->children_ht;
    if(!table_reuse_target)exit(100);
}

static void prepare_table_reuse(void)
{
    if(!table_reuse_next)return;
    if(!table_reuse_target || !table_reuse_reserved || table_identities[table_identity(table_reuse_target)].alive)exit(100);
    void *fill[7];
    if(reuse_held_count+table_reuse_held_count>LIMIT-7)exit(100);
    for(unsigned i=0;i<7;++i){fill[i]=malloc(sizeof(struct ly_ht));if(!fill[i])exit(100);}
    for(unsigned i=0;i<7;++i)free(fill[i]);
    for(unsigned i=0;i<7;++i){void *ptr=malloc(sizeof(struct ly_ht));if(!ptr)exit(100);table_reuse_held[table_reuse_held_count++]=ptr;}
    table_reuse_expected=table_reuse_target;table_reuse_target=NULL;
    __real_free(table_reuse_reserved);
    table_reuse_reserved=NULL;
}

static void finish_table_reuse(void)
{
    if(!table_reuse_next)return;
    const struct lyd_node *owner=nodes[table_reuse_next];
    const struct ly_ht *actual=owner && owner->schema && (owner->schema->nodetype&LYD_NODE_INNER)?((const struct lyd_node_inner *)owner)->children_ht:NULL;
    if(actual!=table_reuse_expected){fputs("native constructor did not reuse the prepared table chunk\n",stderr);exit(100);}
    for(unsigned i=0;i<table_reuse_held_count;++i)free(table_reuse_held[i]);
    table_reuse_held_count=0;table_reuse_next=0;table_reuse_expected=NULL;
}

static int tombstoned_occurrence(void)
{
    for(unsigned i=0;i<occurrence_count;++i) if(occurrences[i].live && !identities[occurrences[i].identity].alive)return 1;
    return 0;
}

/* Handles retain the allocation generation, even if a descendant is freed by
 * an API invoked on its parent, or its raw address is subsequently reused. */
static int live_handle(unsigned handle)
{
    if(!handle || handle>=4096)return 0;
    unsigned generation=handle_generations[handle];
    return generation && identities[generation].alive && nodes[handle] && identities[generation].ptr==nodes[handle];
}

/* Only dispatched requests own an operation and can emit a boundary.
 * Setup directives use live_handle directly. */
static int require_handle(unsigned handle)
{
    if(live_handle(handle))return 1;
    unsigned generation=handle<4096?handle_generations[handle]:0;
    if(generation && !identities[generation].alive) {
        cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","boundary.tombstoned-handle");
        number(j,"operation",op);number(j,"handle",handle);number(j,"generation",generation);
        cJSON_AddStringToObject(j,"current","unavailable");emit(j);exit(0);
    }
    return 0;
}

/* Check the live allocation before inspecting its schema or a kind-specific
 * layout. Opaque parents have their own child layout, never an inner table. */
static int node_kind(const struct lyd_node *node, uint16_t mask)
{
    return node && node->schema && (node->schema->nodetype & mask);
}

static int require_kind(unsigned handle, uint16_t mask)
{
    return require_handle(handle) && node_kind(nodes[handle],mask);
}

static int parent_kind(const struct lyd_node *node)
{
    return !node->schema || node_kind(node,LYD_NODE_INNER);
}

static int require_parent(unsigned handle)
{
    return require_handle(handle) && parent_kind(nodes[handle]);
}

/* Native entry contracts, audited against the pinned sources in README.
 * Tree walks share the existing 4096-visit cap. They inspect only live
 * storage, allocate nothing, and run before output/reuse/native mutation.
 * Text decoding and temporary typed values are bounded separately below. */
struct candidate_walk {
    unsigned visits;
    const struct ly_ctx *context;
    int foreign, opaque, validating, parsing;
    int recursive, indexed, zero_member;
    const struct lysc_node *no_lyds;
    /* Relative producer paths use the same physical and indexed walk. */
    const struct lyd_node *path_parent;
    const struct lysc_node *path_inner, *path_leaf;
};

static int candidate_tree(const struct lyd_node *, int, struct candidate_walk *);

/* libyang v5.8.6 lyd_find_sibling_schema hashes the module and schema name,
 * without an instance value or list keys. */
static uint32_t schema_lookup_hash(const struct lysc_node *schema)
{
    uint32_t hash=lyht_hash_multi(0,schema->module->name,strlen(schema->module->name));
    hash=lyht_hash_multi(hash,schema->name,strlen(schema->name));
    return lyht_hash_multi(hash,NULL,0);
}

/* Mirror the first matching record in lyht_find_rec. The destination walk
 * also requires every record to have the owner's context, in which native
 * schema comparison is pointer equality. Charge the bucket and each probe. */
static int sorted_leader_matches(const struct ly_ht *ht, const struct lyd_node *first,
        unsigned *visits)
{
    if(++*visits>4096)return 0;
    uint32_t hash=schema_lookup_hash(first->schema);
    uint32_t slot=ht->hlists[hash & (ht->size-1)].first;
    while(slot!=LYHT_NO_RECORD) {
        if(++*visits>4096 || slot>=ht->size)return 0;
        const struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,slot);
        if(rec->hash==hash) {
            const struct lyd_node *candidate=NULL;
            memcpy(&candidate,rec->val,sizeof candidate);
            if(!candidate || !candidate->schema)return 0;
            if(candidate->schema==first->schema)return candidate==first;
        }
        slot=rec->next;
    }
    return 0;
}

/* A positional key read must see the exact compiled prefix. Check the
 * entire physical sequence too: neither a repeated nor a late key belongs
 * to it. An optional required key must be this very allocation. */
static int key_prefix(const struct lyd_node *list, const struct lyd_node *required, unsigned *visits)
{
    if(!node_kind(list,LYS_LIST))return 0;
    const struct lysc_node *key=lysc_node_child(list->schema);
    for(const struct lyd_node *n=lyd_child(list);n;n=n->next) {
        if(++*visits>4096)return 0;
        if(lysc_is_key(key)) {
            if(n->schema!=key || lyd_parent(n)!=list)return 0;
            if(n==required)required=NULL;
            key=key->next;
        } else if(lysc_is_key(n->schema))return 0;
    }
    return !required && !lysc_is_key(key);
}

/* In-order traversal must consume the physical run exactly. Charge each
 * descent once. A reciprocal edge is checked before following it, including
 * when ascending from a leaf. No recursion or allocation per RB member. */
static int run_members(const struct lyd_node *first, const struct nr_rb *root, unsigned *visits)
{
    if(root->parent)return 0;
    const struct lyd_node *member=first;
    const struct nr_rb *node=root, *from=NULL;
    while(node) {
        const struct nr_rb *next;
        if(from==node->parent) {
            if(++*visits>4096 || (node->left && node->left==node->right))return 0;
            if(node->left) {
                if(node->left->parent!=node)return 0;
                from=node;node=node->left;continue;
            }
        }
        if(from==node->parent || from==node->left) {
            if(!member || member->schema!=first->schema || member!=node->dnode)return 0;
            member=member->next;
            if(node->right && node->right->parent!=node)return 0;
            next=node->right?node->right:node->parent;
        } else {
            if(from!=node->right)return 0;
            next=node->parent;
        }
        from=node;node=next;
    }
    return !member || member->schema!=first->schema;
}

/* Per-sibling-set state. The schema registry is bounded to 255 entries.
 * Each physical node has already appeared in a completed snapshot. */
struct run_state {
    const struct lysc_node *previous;
    uint64_t seen[4];
    int opaque;
};

static int run_input(struct run_state *state, const struct lyd_node *node, const struct ly_ht *ht,
        struct candidate_walk *walk)
{
    const struct lysc_node *schema=node->schema;
    if(walk->path_leaf && schema) {
        const struct lyd_node *owner=lyd_parent(node);
        if(!owner || lysc_data_parent(schema)!=owner->schema)return 0;
        /* sorted_leader_matches binds the indexed winner to the first
         * physical instance. A later duplicate is not the path winner. */
        if(schema==walk->path_leaf && schema!=state->previous && (node->flags&LYD_DEFAULT) &&
                (walk->path_inner ? owner->schema==walk->path_inner && lyd_parent(owner)==walk->path_parent :
                 owner==walk->path_parent))return 0;
    }
    int first=schema!=state->previous;
    state->previous=schema;
    if(!schema) {state->opaque=1;return 1;}
    if(walk->validating && state->opaque)return 0;
    int sorted=lyds_is_supported(node);
    if(first) {
        unsigned id=schema_identity(schema);
        uint64_t bit=UINT64_C(1)<<(id%64);
        int seen=(state->seen[id/64]&bit)!=0;
        if(seen && (sorted || ht))return 0;
        state->seen[id/64]|=bit;
        if(ht ? !sorted_leader_matches(ht,node,&walk->visits) : state->opaque && !seen)return 0;
    }
    if(!sorted)return 1;
    for(const struct lyd_meta *m=node->meta;m;m=m->next) {
        if(++walk->visits>4096)return 0;
        if(strcmp(m->name,"lyds_tree"))continue;
        const struct nr_rb *root=sorting_tree(m);
        if(root && (!first || walk->no_lyds==schema || !run_members(node,root,&walk->visits)))return 0;
    }
    return 1;
}

/* Walk native buckets, not the retained occurrence journal. Charge empty
 * buckets and every chain edge too, including repeated aliases and cycles. */
static int candidate_table(const struct ly_ht *ht, const struct lyd_node *owner,
        int comparison, struct candidate_walk *walk)
{
    if(!ht)return 1;
    uint64_t leaders[4]={0};
    for(uint32_t bucket=0;bucket<ht->size;++bucket) {
        if(++walk->visits>4096)return 0;
        for(uint32_t slot=ht->hlists[bucket].first;slot!=LYHT_NO_RECORD;) {
            if(++walk->visits>4096 || slot>=ht->size)return 0;
            const struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,slot);
            const struct lyd_node *candidate=NULL;
            memcpy(&candidate,rec->val,sizeof candidate);
            if(!candidate || !candidate->schema)return 0;
            /* Schema lookup may return an anchor or sorting leader. Such a
             * candidate must belong to the destination being modified. */
            if(!comparison && (lyd_parent(candidate)!=owner || LYD_CTX(candidate)!=LYD_CTX(owner)))return 0;
            if(!candidate_tree(candidate,comparison,walk))return 0;
            /* Account for each schema once, on the charged chain visit.
             * Full instance records do not select a schema winner. */
            if(((walk->parsing && lyds_is_supported(candidate)) ||
                    (comparison && lysc_is_dup_inst_list(candidate->schema))) &&
                    rec->hash==schema_lookup_hash(candidate->schema)) {
                unsigned id=schema_identity(candidate->schema);
                uint64_t bit=UINT64_C(1)<<(id%64);
                int seen=(leaders[id/64]&bit)!=0;
                leaders[id/64]|=bit;
                /* run_input checked the initial parse winner. A second
                 * record can displace it after a minimum is promoted. */
                if(walk->parsing && seen)return 0;
                /* A read cannot promote a new winner. Follow only the
                 * first one's physical run, even on a remote parent. */
                if(comparison && !seen) {
                    for(const struct lyd_node *n=candidate->next;n && n->schema==candidate->schema;n=n->next)
                        if(!candidate_tree(n,1,walk))return 0;
                }
            }
            slot=rec->next;
        }
    }
    return 1;
}

/* lyd_validate_duplicates starts with semantic equality even for its
 * first find. A distinct, equivalent new instance is a valid starting
 * record. Check representations before invoking the native callback. */
static int validation_record(const struct ly_ht *ht, const struct lyd_node *node, unsigned *visits)
{
    if(++*visits>4096)return 0;
    for(uint32_t slot=ht->hlists[node->hash & (ht->size-1)].first;slot!=LYHT_NO_RECORD;) {
        if(++*visits>4096 || slot>=ht->size)return 0;
        const struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,slot);
        if(rec->hash==node->hash) {
            const struct lyd_node *candidate=NULL;
            memcpy(&candidate,rec->val,sizeof candidate);
            if(candidate==node)return 1;
            if(!candidate || !candidate->schema || lyd_parent(candidate)!=lyd_parent(node))return 0;
            if(candidate->schema==node->schema) {
                if(node_kind(candidate,LYS_LIST) && !key_prefix(candidate,NULL,visits))return 0;
                if(lyd_hash_table_val_equal(&node,&candidate,0,NULL))return 1;
            }
        }
        slot=rec->next;
    }
    return 0;
}

static int candidate_siblings(const struct lyd_node *first, const struct ly_ht *ht,
        int comparison, struct candidate_walk *walk)
{
    struct run_state state={0};
    for(const struct lyd_node *child=first;child;child=child->next) {
        if(!candidate_tree(child,comparison,walk))return 0;
        if(comparison) {
            /* Recursive sibling comparison may turn a physical member
             * into a lookup target on the other operand's child table. */
            if(walk->recursive && !child->hash && lyds_is_supported(child) &&
                    (node_kind(child,LYS_LIST) || (child->schema->flags&LYS_CONFIG_W)))walk->zero_member=1;
            continue;
        }
        if(!run_input(&state,child,ht,walk))return 0;
        if(!walk->validating || !child->schema)continue;
        if(child->parent && !node_kind(lyd_parent(child),LYD_NODE_INNER))return 0;
        if(ht && (child->flags&LYD_NEW) && !lysc_is_dup_inst_list(child->schema) &&
                !validation_record(ht,child,&walk->visits))return 0;
    }
    return 1;
}

static int candidate_tree(const struct lyd_node *node, int comparison, struct candidate_walk *walk)
{
    if(!node)return 1;
    if(++walk->visits>4096)return 0;
    if(node_kind(node,LYS_LIST) && !key_prefix(node,NULL,&walk->visits))return 0;
    if(comparison) {
        if(!walk->context)walk->context=LYD_CTX(node);
        walk->foreign|=walk->context!=LYD_CTX(node);
        walk->opaque|=!node->schema;
        if(walk->foreign && walk->opaque)return 0;
        if(node_kind(node,LYD_NODE_ANY)) {
            const struct lyd_node_any *any=(const void*)node;
            /* Embedded any payloads have no part-1 representation model.
             * Native comparison does not check both value pointers. */
            if(any->child || any->value)return 0;
        }
    }
    const struct ly_ht *ht=node_kind(node,LYD_NODE_INNER)?((const struct lyd_node_inner*)node)->children_ht:NULL;
    if(comparison && ht)walk->indexed=1;
    return candidate_siblings(lyd_child(node),ht,comparison,walk) && candidate_table(ht,node,comparison,walk);
}

static int destination_tree(const struct lyd_node *parent, unsigned *visits)
{
    struct candidate_walk walk={.visits=*visits};
    int valid=candidate_tree(parent,0,&walk);
    *visits=walk.visits;
    return valid;
}

static int destination_inputs(const struct lyd_node *parent)
{
    unsigned visits=0;
    return destination_tree(parent,&visits);
}

/* Restrict the producer probes to short direct data paths. Do not pass an
 * arbitrary expression to the path parser. Count schema steps, physical
 * children and retained candidates against one destination allowance. */
static int producer_identifier(const char *name, size_t length)
{
    if(!length)return 0;
    for(size_t i=0;i<length;++i) {
        char c=name[i];
        if((c>='a' && c<='z') || (c>='A' && c<='Z') || c=='_')continue;
        if(!i || !((c>='0' && c<='9') || c=='-' || c=='.'))return 0;
    }
    return 1;
}

static int producer_syntax(const char *path, int repeat)
{
    const char *slash=strchr(path,'/');
    if(!slash)return producer_identifier(path,strlen(path));
    return !repeat && producer_identifier(path,(size_t)(slash-path)) &&
            producer_identifier(slash+1,strlen(slash+1));
}

static const struct lysc_node *producer_child(const struct lysc_node *parent,
        const char *name, size_t length, unsigned *visits)
{
    for(const struct lysc_node *s=lysc_node_child(parent);s;s=s->next) {
        if(++*visits>4096)return NULL;
        if(s->module==parent->module && !strncmp(name,s->name,length) && !s->name[length])return s;
    }
    return NULL;
}

static int producer_inputs(const struct lyd_node *parent, const char *path, int repeat, unsigned *visits)
{
    *visits=0;
    if(!node_kind(parent,LYS_CONTAINER|LYS_LIST) || LYD_CTX(parent)!=ctx)return 0;
    const struct lysc_node *s=parent->schema;
    const char *slash=strchr(path,'/');
    if(slash) {
        if(repeat)return 0;
        s=producer_child(s,path,(size_t)(slash-path),visits);
        if(!s || s->nodetype!=LYS_CONTAINER)return 0;
        path=slash+1;
    }
    const struct lysc_node *leaf=producer_child(s,path,strlen(path),visits);
    if(!leaf || leaf->nodetype!=LYS_LEAF)return 0;
    const struct lysc_node_leaf *term=(const struct lysc_node_leaf *)leaf;
    if(repeat) {
        const struct lyd_node *owner=lyd_parent(parent);
        if(!node_kind(owner,LYS_CONTAINER) || LYD_CTX(owner)!=ctx ||
                s->nodetype!=LYS_LIST || lysc_data_parent(s)!=owner->schema || !(s->flags&LYS_ORDBY_USER) ||
                leaf!=lysc_node_child(s) || !lysc_is_key(leaf) || lysc_is_key(leaf->next) ||
                term->type->basetype!=LY_TYPE_STRING)return 0;
        /* Verify that the list is reached by the same destination walk. */
        for(const struct lyd_node *n=lyd_child(owner);n;n=n->next) {
            if(++*visits>4096)return 0;
            if(n==parent)return destination_tree(owner,visits);
        }
        return 0;
    }
    if(lysc_is_key(leaf) || term->dflt.str)return 0;
    struct candidate_walk walk={.visits=*visits,.path_parent=parent,.path_inner=slash?s:NULL,.path_leaf=leaf};
    int valid=candidate_tree(parent,0,&walk);
    *visits=walk.visits;
    return valid;
}

/* The parser can select an existing leader both on insertion and on
 * error cleanup. Restrict key refusal to one terminal XML control with
 * the same parent and prefix requirements as repeat-key. */
static int parse_syntax(unsigned mode, const char *text)
{
    return mode && mode<=6 && (mode!=6 || !strcmp(text,"<k xmlns=\"urn:m\">B</k>"));
}

static int parse_inputs(const struct lyd_node *parent, unsigned mode, const char *text, unsigned *visits)
{
    if(!parse_syntax(mode,text))return 0;
    if(mode==6) {
        if(!producer_inputs(parent,"k",1,visits) || strcmp(parent->schema->module->ns,"urn:m"))return 0;
        /* producer_inputs verified list membership. Follow the same actual
         * parents as lyd_parser_find_operation above the container. */
        for(const struct lyd_node *n=lyd_parent(parent);n;n=lyd_parent(n)) {
            if(++*visits>4096 || !node_kind(n,LYS_CONTAINER|LYS_LIST) || LYD_CTX(n)!=ctx)return 0;
            const struct lyd_node *up=lyd_parent(n);
            if(!up)return !lysc_data_parent(n->schema);
            if(!node_kind(up,LYS_CONTAINER|LYS_LIST) || lysc_data_parent(n->schema)!=up->schema)return 0;
            const struct lyd_node *child=lyd_child(up);
            for(;child;child=child->next) {
                if(++*visits>4096)return 0;
                if(child==n)break;
            }
            if(!child)return 0;
        }
        return 0;
    }
    *visits=0;
    if(!node_kind(parent,LYS_RPC) || lyd_parent(parent) || LYD_CTX(parent)!=ctx)return 0;
    for(const struct lyd_node *n=lyd_child(parent);n;n=n->next) {
        if(++*visits>4096 || !n->schema || lysc_data_parent(n->schema)!=parent->schema)return 0;
    }
    struct candidate_walk walk={.visits=*visits,.parsing=1};
    int valid=candidate_tree(parent,0,&walk);
    *visits=walk.visits;
    return valid;
}

/* Capture the actual call operands, independently of the request echo. */
static LY_ERR parse_operation(struct ly_ctx *context, unsigned generation, struct lyd_node *parent, struct ly_in *in,
        LYD_FORMAT format, enum lyd_type type, uint32_t options, struct lyd_node **tree)
{
    if(identities[generation].ptr!=parent || !identities[generation].alive)exit(91);
    parse_entry.parent=generation;
    parse_entry.context=context_identity(context);
    parse_entry.format=format;
    parse_entry.type=type;
    parse_entry.options=options;
    return lyd_parse_op(context,parent,in,format,type,options,tree,NULL);
}

/* A parsed two-key instance supplies the exact compiled leaves and values.
 * Keep it intact and detached. Only the four short append sequences can
 * follow setup, so no general command ever consumes an incomplete list. */
struct key_probe {
    int custom;
    struct lyd_node *root, *source, *list;
    const struct lysc_node *leaves[3];
    const char *values[3];
    unsigned last;
};

static int key_inputs(struct key_probe *probe, struct lyd_node *parent, unsigned step)
{
    producer_visits=1;
    if(probe->list) {
        if(parent!=probe->list)return 0;
        return step==2 || (!probe->last && step==1) || (probe->last==1 && (step==3 || step==4));
    }
    if(step || op!=3 || parent!=probe->root || reuse_target || table_reuse_target ||
            !node_kind(parent,LYS_CONTAINER) || LYD_CTX(parent)!=ctx || parent->parent || parent->next ||
            !((struct lyd_node_inner *)parent)->children_ht)return 0;
    struct lyd_node *n=lyd_child(parent);
    for(unsigned i=0;i<3;++i,n=n->next)
        if(++producer_visits>4096 || !node_kind(n,LYS_LEAF))return 0;
    if(!node_kind(n,LYS_LIST) || n->next || !(n->schema->flags&LYS_ORDBY_USER) ||
            n->schema->parent!=parent->schema || !destination_tree(parent,&producer_visits))return 0;
    probe->source=n;
    const struct lysc_node *s=lysc_node_child(n->schema);
    n=lyd_child(n);
    for(unsigned i=0;i<3;++i,n=n->next,s=s->next) {
        if(++producer_visits>4096 || !node_kind(n,LYS_LEAF) || n->schema!=s ||
                !!lysc_is_key(s)!=(i<2) || ((const struct lysc_node_leaf *)s)->type->basetype!=LY_TYPE_STRING)return 0;
        probe->leaves[i]=s;
        probe->values[i]=lyd_get_value(n);
        if(!probe->values[i] || strlen(probe->values[i])>255)return 0;
    }
    return !n && !s;
}

static LY_ERR key_step(struct key_probe *probe, unsigned step, struct lyd_node **out)
{
    LY_ERR rc;
    if(!step) {
        struct lyd_node *tail=probe->source->prev;
        if((rc=lyd_create_inner(probe->source->schema,out)))return rc;
        if((rc=lyd_unlink_tree(probe->source)))return rc;
        /* Link only. lyd_insert_node requires a hashed incoming list. */
        lyd_insert_after_node(NULL,tail,*out);
        probe->list=*out;
        return LY_SUCCESS;
    }
    if(step==4) {
        rc=lyd_new_opaq(NULL,ctx,"u","gap",NULL,"m",out);
    } else {
        const char *value=probe->values[step-1];
        rc=lyd_create_term(probe->leaves[step-1],probe->list,value,strlen(value)*8,0,0,NULL,LY_VALUE_JSON,
                NULL,LYD_HINT_DATA,NULL,out);
    }
    if(rc)return rc;
    lyd_insert_node(probe->list,NULL,*out,LYD_INSERT_NODE_LAST);
    probe->last=step;
    return LY_SUCCESS;
}

static int comparison_inputs(const struct lyd_node *left, const struct lyd_node *right, uint32_t options)
{
    if(!left || !right)return 1; /* native NULL short circuit */
    struct candidate_walk walk={.recursive=options&LYD_COMPARE_FULL_RECURSION};
    if(!candidate_tree(left,1,&walk))return 0;
    /* lyd_compare_siblings_ searches the right table for a left target. */
    walk.recursive=0;
    walk.indexed=0;
    if(!candidate_tree(right,1,&walk) || (walk.indexed && walk.zero_member))return 0;
    /* LYD_COMPARE_OPAQ resolves omitted schemas via lyd_node_schema.
     * The snapshot cannot represent that resolution. Shallow compiled
     * comparisons never consult an opaque non-key descendant. */
    if((options&LYD_COMPARE_OPAQ) && !!left->schema!=!!right->schema && strcmp(LYD_NAME(left),LYD_NAME(right)))return 1;
    return !(options&LYD_COMPARE_OPAQ) || (left->schema && right->schema &&
            (!(options&LYD_COMPARE_FULL_RECURSION) || !walk.opaque));
}

/* log.h:252-271. A plugin flag qualifies an error, never success. */
static int constructor_status(LY_ERR rc)
{
    unsigned code=(unsigned)rc & ~(unsigned)LY_EPLUGIN;
    return code && code<=LY_EOTHER && code!=LY_EMEM && code!=LY_EINT;
}

/* Copy canonical bytes in physical key order while the target is live.
 * Both scratch and public observations use this same marked-byte path. */
static cJSON *typed_result(LY_ERR rc, const struct lyd_node *temporary)
{
    cJSON *j=cJSON_CreateObject();
    number(j,"rc",rc);
    if(rc) {
        if(!constructor_status(rc))exit(91);
        return j;
    }
    if(!temporary)exit(91);
    number(j,"hash",temporary->hash);
    cJSON *values=cJSON_AddArrayToObject(j,"values");
    const struct lyd_node *term=node_kind(temporary,LYS_LIST)?lyd_child(temporary):temporary;
    unsigned count=0;
    for(;term;term=term->next) {
        if(++count>4096 || !node_kind(term,LYD_NODE_TERM))exit(91);
        const char *canonical=lyd_get_value(term);
        if(!canonical || !cJSON_AddItemToArray(values,raw_bytes_value(canonical)))exit(91);
    }
    return j;
}

/* Typed lookup hashes a temporary instance, not the schema handle. Use
 * the same pinned constructors as lyd_find_sibling_val. Keep this scratch
 * allocation out of the replay and restore both observers before the real
 * request. Invalid text still goes to the public API for its diagnostics. */
static int typed_hash(const struct lysc_node *schema, const char *value, unsigned *visits,
        int indexed, cJSON **evidence)
{
    size_t len=strlen(value);
    if(len>4096-*visits)return 0;
    *visits+=(unsigned)len;
    struct lyd_node *temporary=NULL;
    uint32_t quiet=0, *previous=ly_temp_log_options(&quiet);
    int observing=enabled;
    enabled=0;
    LY_ERR rc=schema->nodetype==LYS_LEAFLIST?
            lyd_create_term(schema,NULL,value,len*8,0,1,NULL,LY_VALUE_JSON,NULL,LYD_HINT_DATA,NULL,&temporary):
            lyd_create_list2(schema,value,len,1,&temporary);
    int valid=rc?constructor_status(rc):temporary && (!indexed || temporary->hash);
    if(valid && evidence)*evidence=typed_result(rc,temporary);
    lyd_free_tree(temporary);
    enabled=observing;
    ly_temp_log_options(previous);
    return valid;
}

static int instance_inputs(const struct lyd_node *start, const struct lyd_node *target, const char *value, cJSON **evidence)
{
    if(!start)return 1; /* native checks the target then returns ENOTFOUND */
    struct candidate_walk walk={.recursive=lysc_is_dup_inst_list(target->schema)};
    const struct lyd_node *first=start;
    if(first->parent)first=lyd_child(lyd_parent(first));
    else while(first->prev && first->prev->next) {
        if(++walk.visits>4096)return 0;
        first=first->prev;
    }
    if(!candidate_tree(target,1,&walk))return 0;
    for(const struct lyd_node *n=first;n;n=n->next)
        if(!candidate_tree(n,1,&walk))return 0;
    const struct lyd_node *parent=lyd_parent(start);
    const struct ly_ht *ht=node_kind(parent,LYD_NODE_INNER)?((const struct lyd_node_inner*)parent)->children_ht:NULL;
    if(!candidate_table(ht,parent,1,&walk) || (walk.indexed && walk.zero_member))return 0;
    int indexed=ht && target->schema && (!start->schema ||
            lyd_compare_schema_equal(lysc_data_parent(start->schema),lysc_data_parent(target->schema),1));
    if(!value)return !indexed || target->hash!=0;
    /* Only the indexed gate needs the extra admission debit. The linear
     * observation has the same 255-byte request limit and no hash guard. */
    unsigned text_visits=0;
    return typed_hash(target->schema,value,indexed?&walk.visits:&text_visits,indexed,evidence);
}

static int acyclic_destination(const struct lyd_node *parent, const struct lyd_node *node, unsigned *visits)
{
    for(;parent;parent=lyd_parent(parent)) {
        if(++*visits>4096 || parent==node)return 0;
    }
    return 1;
}

/* Unlinking the first instance removes one full-hash occurrence and
 * then one schema occurrence. Promotion appends the successor unless it
 * already has a record. Only the earliest surviving schema match wins. */
static int promoted_leader(const struct lyd_node *node, unsigned *visits)
{
    if(!node_kind(lyd_parent(node),LYD_NODE_INNER) || !node_kind(node,LYS_LIST|LYS_LEAFLIST) ||
            (node->prev->next && node->prev->schema==node->schema))return 1;
    const struct ly_ht *ht=((const struct lyd_node_inner *)node->parent)->children_ht;
    if(!ht)return 1;
    const struct lyd_node *successor=node->next && node->next->schema==node->schema?node->next:NULL;
    uint32_t hash=schema_lookup_hash(node->schema);
    /* A checked shrink after the full-hash removal coalesces repeated
     * pointer/hash pairs before the simple-hash removal. */
    int shrink=ht->resize==2 && ht->size>LYHT_MIN_SIZE && ht->used &&
            ((ht->used-1)*LYHT_HUNDRED_PERCENTAGE)/ht->size<LYHT_SHRINK_PERCENTAGE;
    for(unsigned phase=0;phase<2;++phase) {
        uint32_t wanted=phase?hash:node->hash;
        if(++*visits>4096)return 0;
        int removed=0;
        for(uint32_t slot=ht->hlists[wanted & (ht->size-1)].first;slot!=LYHT_NO_RECORD;) {
            if(++*visits>4096 || slot>=ht->size)return 0;
            const struct ly_ht_rec *rec=lyht_get_rec(ht->recs,ht->rec_size,slot);
            slot=rec->next;
            if(rec->hash!=wanted)continue;
            const struct lyd_node *candidate=NULL;
            memcpy(&candidate,rec->val,sizeof candidate);
            if(!candidate || candidate->schema!=node->schema)continue;
            if(!phase) {
                if(candidate==node) {removed=1;break;}
            } else if(candidate==node && (shrink || removed<1+(node->hash==hash))) {
                ++removed;
            } else return removed>=1+(node->hash==hash) && candidate==successor;
        }
        if(removed<1+(phase && node->hash==hash))return 0;
    }
    return 1;
}

/* Removal of a first instance does not query the parent table. Check the
 * physical run and its RB membership even then. Detached lookup must cross
 * the whole linear prefix and select the same contiguous run. */
static int physical_runs(const struct lyd_node *node, unsigned *visits)
{
    struct candidate_walk walk={.visits=*visits};
    struct run_state state={0};
    if(node->parent)node=lyd_child(lyd_parent(node));
    else while(node->prev && node->prev->next) {
        if(++walk.visits>4096)goto invalid;
        node=node->prev;
    }
    for(;node;node=node->next) {
        if(++walk.visits>4096 || !run_input(&state,node,NULL,&walk) ||
                (lyds_is_supported(node) && node_kind(node,LYS_LIST) && !key_prefix(node,NULL,&walk.visits)))goto invalid;
    }
    *visits=walk.visits;
    return 1;
invalid:
    *visits=walk.visits;
    return 0;
}

static int sorting_inputs(const struct lyd_node *node, unsigned *visits)
{
    return node->parent?destination_tree(lyd_parent(node),visits):physical_runs(node,visits);
}

static int sorted_unlink_source(const struct lyd_node *node, unsigned *visits)
{
    if(!lyds_is_supported(node))return 1;
    if(!node->prev)return 0;
    if(!node->prev->next || node->prev->schema!=node->schema)return physical_runs(node,visits);
    return sorting_inputs(node,visits);
}

static int change_inputs(const struct lyd_node *term)
{
    unsigned visits=0;
    const struct lyd_node *target=NULL;
    if(node_kind(term,LYS_LEAFLIST))target=term;
    else if(lysc_is_key(term->schema) && term->parent) {
        target=lyd_parent(term);
        if(!key_prefix(target,term,&visits))return 0;
    }
    if(!target)return 1;
    if(!target->prev)return 0;
    if(!lyds_is_supported(target))return 1;
    if(LYD_NODE_IS_ALONE(target))return physical_runs(target,&visits);
    return sorting_inputs(target,&visits) && promoted_leader(target,&visits);
}

static int validation_inputs(const struct lyd_node *node)
{
    struct candidate_walk walk={.validating=1};
    const struct lyd_node *top=node;
    while(top->parent) {
        if(++walk.visits>4096)return 0;
        top=lyd_parent(top);
    }
    while(top->prev && top->prev->next) {
        if(++walk.visits>4096)return 0;
        top=top->prev;
    }
    return candidate_siblings(top,NULL,0,&walk);
}

static int attachment_inputs(const struct lyd_node *parent, const struct lyd_node *node)
{
    int siblings=!node->parent && !node->prev->next && node->next;
    unsigned visits=0;
    if(!destination_tree(parent,&visits))return 0;
    if(siblings) {
        if(!physical_runs(node,&visits))return 0;
    } else if(lyd_parent(node)==parent) {
        if(!promoted_leader(node,&visits))return 0;
    } else if(!sorted_unlink_source(node,&visits))return 0;
    for(const struct lyd_node *n=node;n;n=siblings?n->next:NULL) {
        if(++visits>4096 || LYD_CTX(parent)!=LYD_CTX(n) || !acyclic_destination(parent,n,&visits))return 0;
        if(lysc_is_key(n->schema) && (n->parent || parent->schema))return 0;
        if(n->schema && parent->schema && lysc_data_parent(n->schema)!=parent->schema)return 0;
    }
    return 1;
}

/* Follow lyd_find_schema_ctx's destination-relative lookup. With a compiled
 * parent and a nested source, native starts at that supplied parent, not at
 * the source's original root. Otherwise it resolves the complete data ancestry.
 * Every visited mapping must exist and preserve the source allocation layout. */
static int duplicate_schema(const struct lysc_node *source, const struct ly_ctx *destination,
        const struct lysc_node *parent, const struct lysc_node **mapped, unsigned *visits)
{
    *mapped=NULL;
    if(!source)return 1;
    if(++*visits>4096)return 0;
    if(source->module->ctx==destination) {
        *mapped=source;
    } else {
        const struct lysc_node *source_parent=lysc_data_parent(source);
        if(!parent && source_parent && !duplicate_schema(source_parent,destination,NULL,&parent,visits))return 0;
        /* A top-level source ignores the supplied parent during native lookup. */
        *mapped=lys_find_child(destination,source_parent?parent:NULL,NULL,source->module->name,0,source->name,0,0);
        if(!*mapped || (*mapped)->nodetype!=source->nodetype)return 0;
    }
    if(source->nodetype==LYS_LIST) {
        const struct lysc_node *a=lysc_node_child(source), *b=lysc_node_child(*mapped);
        if((source->flags&LYS_KEYLESS)!=((*mapped)->flags&LYS_KEYLESS))return 0;
        while((a && (a->flags&LYS_KEY)) || (b && (b->flags&LYS_KEY))) {
            if(++*visits>4096 || !a || !b || !(a->flags&LYS_KEY) || !(b->flags&LYS_KEY) || strcmp(a->name,b->name))return 0;
            a=a->next;b=b->next;
        }
    }
    return 1;
}

/* union_find_type tries members in order, even with CANON. A successful
 * JSON fallback cannot vouch for a binary decoder tried before the winner.
 * Follow leafrefs and nested union selections. Once a binary member is
 * reached, one lexical check covers all subsequent binary decoders. */
static int union_input(const struct lysc_type *type, const struct lyd_value *selected,
        const struct lysc_type **binary, unsigned *visits)
{
    const struct lysc_type_union *u=(const struct lysc_type_union *)type;
    for(LY_ARRAY_COUNT_TYPE i=0;i<LY_ARRAY_COUNT(u->types);++i) {
        if(++*visits>4096)return 0;
        const struct lysc_type *member=u->types[i];
        if(member->basetype==LY_TYPE_LEAFREF)member=((const struct lysc_type_leafref *)member)->realtype;
        int winner=selected && member==selected->realtype;
        if(member->basetype==LY_TYPE_UNION) {
            if(!union_input(member,winner?&selected->subvalue->value:NULL,binary,visits))return 0;
        } else if(!winner && member->basetype==LY_TYPE_BINARY)*binary=member;
        if(winner || *binary)return 1;
    }
    return !selected;
}

/* Use validating JSON storage, retaining the chosen union member until
 * all CANON preconditions have been checked. lyd_value_store defers tree
 * references exactly as it does for the subsequent copy. */
static int canonical_store(const struct lysc_node *schema, const struct lysc_type *type,
        const char *value, size_t len, const struct lysc_type **binary, unsigned *visits)
{
    if(len>4096-*visits)return 0;
    *visits+=(unsigned)len;
    const struct ly_ctx *dest=schema->module->ctx;
    const struct lyplg_type *plugin=lysc_get_type_plugin(type->plugin_ref);
    struct lyd_value stored={0};
    if(!plugin || !plugin->free || lyd_value_store(dest,NULL,&stored,type,value,len*8,
            0,binary==NULL,NULL,LY_VALUE_JSON,NULL,LYD_HINT_DATA,schema,NULL))return 0;
    const char *canonical=lyd_value_get_canonical(dest,&stored);
    int valid=canonical && !strcmp(value,canonical);
    if(valid && binary && stored.realtype->basetype==LY_TYPE_UNION)
        valid=union_input(stored.realtype,&stored.subvalue->value,binary,visits);
    plugin->free(dest,&stored);
    return valid;
}

static int canonical_typed_input(const struct lysc_node *schema, const struct lysc_type *type,
        const char *value, unsigned *visits)
{
    if(!value)return 0;
    size_t len=strnlen(value,4096-*visits+1);
    const struct lysc_type *binary=NULL;
    /* Scratch type storage must not produce replay events or diagnostics. */
    int observing=enabled;
    uint32_t quiet=0, *previous=ly_temp_log_options(&quiet);
    enabled=0;
    int valid=canonical_store(schema,type,value,len,&binary,visits);
    /* An earlier binary member needs only the encoding check. Its length
     * restriction may legitimately select a later member. */
    if(valid && binary)valid=canonical_store(schema,binary,value,len,NULL,visits);
    enabled=observing;
    ly_temp_log_options(previous);
    return valid;
}

static int canonical_input(const struct lysc_node *schema, const char *value, unsigned *visits)
{
    return canonical_typed_input(schema,((const struct lysc_node_leaf *)schema)->type,value,visits);
}

/* lyd_dup_meta_single_to_ctx looks up the defining module by exact revision
 * and stores CANON against the annotation type, with the copied node (which
 * need not be a terminal) as schema context. Check storage before dispatch. */
static int duplicate_metadata(const struct lyd_meta *meta, const struct lysc_node *mapped, unsigned *visits)
{
    const struct ly_ctx *destination=mapped->module->ctx;
    for(;meta;meta=meta->next) {
        if(++*visits>4096 || !meta->annotation || !meta->annotation->module || !meta->name)return 0;
        const struct lys_module *source=meta->annotation->module;
        if(source->ctx==destination)continue;
        const struct lys_module *module=ly_ctx_get_module(destination,source->name,source->revision);
        if(!module || !module->compiled)return 0;
        size_t len=strnlen(meta->name,4096-*visits+1);
        if(len>4096-*visits)return 0;
        *visits+=(unsigned)len;
        const struct lysc_ext_instance *annotation=lyd_get_meta_annotation(module,meta->name,len);
        if(!annotation)return 0;
        /* The lookup scans the compiled extensions in order. Charge the
         * entries preceding the match in addition to this metadata visit. */
        size_t skipped=(size_t)(annotation-module->compiled->exts);
        if(skipped>4096-*visits)return 0;
        *visits+=(unsigned)skipped;
        const struct lysc_type *type=NULL;
        if(lyplg_ext_get_storage(annotation,LY_STMT_TYPE,sizeof type,(const void **)&type) || !type)return 0;
        const char *value=lyd_value_get_canonical(source->ctx,&meta->value);
        /* The built-in yang:lyds_tree plugin accepts only CANON (empty)
         * and LYB. Its JSON store would reject a valid sorted copy. */
        if(!strcmp(module->name,"yang") && !strcmp(meta->name,"lyds_tree")) {
            if(!value || *value)return 0;
        } else if(!canonical_typed_input(mapped,type,value,visits))return 0;
    }
    return 1;
}

static int duplicate_tree(const struct lyd_node *node, const struct ly_ctx *destination,
        const struct lysc_node *parent, uint32_t options, int lookup_key,
        const struct lysc_node **mapped, unsigned *visits)
{
    if(++*visits>4096 || !duplicate_schema(node->schema,destination,parent,mapped,visits))return 0;
    if(parent && *mapped && lysc_data_parent(*mapped)!=parent)return 0;
    if(node_kind(node,LYS_LIST) && !key_prefix(node,NULL,visits))return 0;
    if(*mapped && lysc_is_key((*mapped)) && !lysc_is_key(node->schema))return 0;
    /* lyd_dup_r trusts source text as CANON with STORE_ONLY in the mapped
     * type. Same-context copies use the plugin's duplicate callback. A
     * key returned by lyd_dup from a local parent is only looked up here. */
    if(!lookup_key && *mapped && LYD_CTX(node)!=destination) {
        if(!(options&LYD_DUP_NO_META) && !duplicate_metadata(node->meta,*mapped,visits))return 0;
        if(node_kind(node,LYD_NODE_TERM) && !canonical_input(*mapped,lyd_get_value(node),visits))return 0;
    }
    if(node_kind(node,LYD_NODE_ANY)) {
        /* lyd_any_copy_value starts a new recursive sibling copy. Neither
         * outer flags nor the mapped parent/context cross this edge. */
        const struct lyd_node *first=owned_child(node);
        for(const struct lyd_node *child=first;child;child=child->next) {
            const struct lysc_node *child_schema=NULL;
            if(child->parent!=node || lysc_is_key(child->schema) ||
                    !duplicate_tree(child,LYD_CTX(first),NULL,LYD_DUP_RECURSIVE,0,&child_schema,visits))return 0;
        }
        return 1;
    }
    /* Native copies list keys even without RECURSIVE. Child lookups start at
     * the newly mapped parent, including when the original ancestry is absent. */
    for(const struct lyd_node *child=lyd_child(node);child;child=child->next) {
        if(!(options&LYD_DUP_RECURSIVE) && (!node_kind(node,LYS_LIST) || !lysc_is_key(child->schema)))break;
        const struct lysc_node *child_schema=NULL;
        if(!duplicate_tree(child,destination,*mapped,options,0,&child_schema,visits))return 0;
    }
    return 1;
}

/* lyd_dup_get_local_parent matches complete compiled ancestry (choice/case
 * included), while ordinary mapping above follows data parents. */
static int duplicate_parent_match(const struct lysc_node *a, const struct lysc_node *b, unsigned *visits)
{
    for(;a && b;a=a->parent,b=b->parent) {
        if(++*visits>4096 || a->nodetype!=b->nodetype || strcmp(a->name,b->name) || strcmp(a->module->name,b->module->name))return 0;
    }
    return !a && !b;
}

/* lyd_dup handles a top-level key before lyd_dup_r: it returns an existing
 * key from the local parent instead of allocating/copying the source. Native
 * linear lookup matches foreign names without checking key flags or ancestry.
 * Validate that dispatch explicitly. Only walk the key prefix, not payloads. */
static int duplicate_key(const struct lyd_node *source, const struct lysc_node *mapped,
        const struct lysc_node *parent, const struct lyd_node *existing, unsigned *visits)
{
    if(!parent || parent->nodetype!=LYS_LIST || !lysc_is_key(mapped))return 0;
    if(source->schema->module->ctx==mapped->module->ctx) {
        if(source->schema!=mapped)return 0;
    } else if(!duplicate_parent_match(source->schema,mapped,visits))return 0;
    if(!existing)return 1; /* duplicate_tree already checked the copied list's key prefix */
    for(const struct lyd_node *key=lyd_child(existing);key && lysc_is_key(key->schema);key=key->next) {
        if(++*visits>4096)return 0;
        if(key->schema==mapped) {
            const struct ly_ht *ht=((const struct lyd_node_inner *)existing)->children_ht;
            return !ht || sorted_leader_matches(ht,key,visits);
        }
    }
    return 0;
}

static int free_reuse_input(const struct lyd_node *node, const struct lyd_node *target, int all)
{
    unsigned visits=0;
    if(!all && lysc_is_key(node->schema) && node->parent)return 0;
    if(all) {
        while(node->parent) {if(++visits>4096)return 0;node=lyd_parent(node);}
        while(target->parent) {if(++visits>4096)return 0;target=lyd_parent(target);}
        return lyd_first_sibling(node)==lyd_first_sibling(target);
    }
    for(;target;target=lyd_parent(target)) {
        if(++visits>4096)return 0;
        if(node==target)return 1;
    }
    return 0;
}

/* Isolate the opaque value branch. No merge miss, children, siblings,
 * destructive merge or schema selection can occur in this control. */
static int replacement_inputs(const struct lyd_node *target, const struct lyd_node *source)
{
    producer_visits=2;
    if(target==source || target->schema || source->schema || LYD_CTX(target)!=LYD_CTX(source) ||
            target->parent || source->parent || target->next || source->next ||
            target->prev!=target || source->prev!=source || lyd_child(target) || lyd_child(source))return 0;
    const struct lyd_node_opaq *o=(const void*)source;
    if(o->format==LY_VALUE_XML && !o->val_prefix_data)return 0;
    const char *a=LYD_NAME(target), *b=LYD_NAME(source);
    while(++producer_visits<=4096 && *a==*b) {
        if(!*a)return 1;
        ++a;++b;
    }
    return 0;
}

static int duplicate_options(uint32_t options)
{
    return !(options & ~(LYD_DUP_RECURSIVE|LYD_DUP_NO_META|LYD_DUP_WITH_PARENTS|LYD_DUP_WITH_FLAGS|
            LYD_DUP_NO_EXT|LYD_DUP_WITH_PRIV|LYD_DUP_NO_LYDS));
}

static int duplicate_inputs(const struct lyd_node *source, const struct lyd_node *parent,
        const struct ly_ctx *destination, uint32_t options)
{
    unsigned visits=0;
    if(!duplicate_options(options))return 0;
    if((options&LYD_DUP_WITH_PARENTS) && !source->parent && lysc_is_key(source->schema))return 0;
    if(parent && LYD_CTX(parent)!=destination)return 0;
    /* Retain the existing direct-parent contract for compiled nested sources:
     * an opaque destination cannot supply their compiled data ancestry. */
    if(!(options&LYD_DUP_WITH_PARENTS) && parent && !parent->schema &&
            source->schema && lysc_data_parent(source->schema))return 0;
    const struct lysc_node *local_parent=parent?parent->schema:NULL, *mapped=NULL;
    const struct lyd_node *existing_parent=parent;
    int has_local_parent=parent!=NULL;
    if(options&LYD_DUP_WITH_PARENTS) {
        /* Native ignores the supplied parent if the source has no parents. */
        local_parent=NULL;existing_parent=NULL;has_local_parent=source->parent!=NULL;
        int matched=!parent || !source->parent, first=1;
        const struct lysc_node *previous_parent=NULL;
        for(const struct lyd_node *n=lyd_parent(source);n;n=lyd_parent(n)) {
            if(++visits>4096)return 0;
            if(parent && LYD_CTX(parent)!=LYD_CTX(n) && !parent->schema && !n->schema)return 0;
            int match=parent && (LYD_CTX(parent)==LYD_CTX(n)?parent->schema==n->schema:
                    parent->schema && n->schema && duplicate_parent_match(parent->schema,n->schema,&visits));
            if(match) {
                if(previous_parent && parent->schema && lysc_data_parent(previous_parent)!=parent->schema)return 0;
                if(first) {local_parent=parent->schema;existing_parent=parent;}
                matched=1;break;
            }
            uint32_t parent_options=options&(LYD_DUP_WITH_FLAGS|LYD_DUP_NO_META);
            if(!duplicate_tree(n,destination,NULL,parent_options,0,&mapped,&visits))return 0;
            if(previous_parent && mapped && lysc_data_parent(previous_parent)!=mapped)return 0;
            if(first)local_parent=mapped;
            previous_parent=mapped;first=0;
        }
        if(!matched)return 0;
    }
    int lookup_key=has_local_parent && lysc_is_key(source->schema);
    if(!duplicate_tree(source,destination,local_parent,options,lookup_key,&mapped,&visits))return 0;
    if(parent) {
        struct candidate_walk walk={.visits=visits};
        if(existing_parent && (options&LYD_DUP_NO_LYDS))walk.no_lyds=mapped;
        if(!candidate_tree(parent,0,&walk))return 0;
        visits=walk.visits;
    }
    return !lookup_key || duplicate_key(source,mapped,local_parent,existing_parent,&visits);
}

static int unlink_inputs(const struct lyd_node *node, int siblings)
{
    unsigned visits=0;
    if(!sorted_unlink_source(node,&visits))return 0;
    for(;node;node=siblings?node->next:NULL)
        if(++visits>4096 || (lysc_is_key(node->schema) && node->parent))return 0;
    return 1;
}

static int before_inputs(const struct lyd_node *sibling, const struct lyd_node *node)
{
    unsigned visits=0;
    if(sibling==node || LYD_CTX(sibling)!=LYD_CTX(node) || !acyclic_destination(lyd_parent(sibling),node,&visits))return 0;
    if(!node->schema && sibling->schema)return 0;
    if(node->schema) {
        const struct lyd_node *parent=lyd_parent(sibling);
        if(parent && parent->schema && lysc_data_parent(node->schema)!=parent->schema)return 0;
        if(!(node->schema->nodetype&(LYS_LIST|LYS_LEAFLIST)) || !(node->schema->flags&LYS_ORDBY_USER))return 0;
        if(sibling->schema && node->schema!=sibling->schema)return 0;
        if(!sibling->schema) {
            /* The first opaque anchor must follow the last instance of
             * this schema, or occupy its schema-order insertion position. */
            const struct lyd_node *prev=sibling->prev;
            if(prev==node && prev->next)prev=prev->prev;
            if(prev->next && !prev->schema)return 0;
            if(prev->next && prev->schema!=node->schema) {
                for(const struct lyd_node *n=prev;n->next;n=n->prev) {
                    if(++visits>4096 || (n!=node && (!n->schema || n->schema==node->schema)))return 0;
                }
                const struct lysc_node *schema=node->schema;
                uint32_t options=schema->flags&LYS_IS_OUTPUT?LYS_GETNEXT_OUTPUT:0;
                while((schema=lys_getnext(schema,lysc_data_parent(node->schema),
                        node->schema->module->compiled,options))) {
                    if(++visits>4096 || prev->schema==schema)return 0;
                }
            }
        }
    }
    for(const struct lyd_node *n=sibling;n && !sibling->schema;n=n->next) {
        if(++visits>4096 || (n!=node && n->schema))return 0;
    }
    return 1;
}

static int schema_read_inputs(unsigned start, unsigned target)
{
    /* lyd_find_sibling_schema's linear branch casts a non-NULL parent to inner. */
    unsigned parent=links[start].parent;
    return links[target].nodetype && (!parent || (links[parent].nodetype&LYD_NODE_INNER));
}

static int next_inputs(const struct lyd_node *node, uint32_t hash)
{
    if(!node->schema)return 0;
    struct candidate_walk walk={0};
    if(!candidate_tree(node,1,&walk))return 0;
    int found=0;
    for(uint32_t bucket=0;bucket<generic->size;++bucket) {
        if(++walk.visits>4096)return 0;
        for(uint32_t slot=generic->hlists[bucket].first;slot!=LYHT_NO_RECORD;) {
            if(++walk.visits>4096 || slot>=generic->size)return 0;
            const struct ly_ht_rec *rec=lyht_get_rec(generic->recs,generic->rec_size,slot);
            const struct lyd_node *candidate=NULL;memcpy(&candidate,rec->val,sizeof candidate);
            if(candidate==node && rec->hash==hash)found=1;
            if(!candidate || !candidate->schema || !candidate_tree(candidate,1,&walk))return 0;
            slot=rec->next;
        }
    }
    return found;
}

static int opaque_read_inputs(const struct lyd_node *start, const char *name)
{
    unsigned visits=0;
    if(start && start->schema) {
        start=lyd_first_sibling(start)->prev;
        if(start->schema)return 1;
        while(!start->prev->schema) {
            if(++visits>4096)return 0;
            start=start->prev;
        }
    }
    /* Native asserts opaque layout at every visited node, even when its name
     * is not a match. An earlier match in a synthetic mixed run is safe. */
    for(;start;start=start->next) {
        if(++visits>4096 || start->schema)return 0;
        if(!strcmp(LYD_NAME(start),name))break;
    }
    return 1;
}

/* A cursor is a reference into the allocation registry. In particular a
 * free followed by reuse must never make the reference live again. Only
 * compiled schemas outlive every command in their retained context. */
struct read_position {
    unsigned selection, current, saved;
    const struct lysc_node *schema;
    int safe;
};

/* Admission reads only the preceding snapshot and the handle registry.
 * Validate ranges first. Stop at the first retired input in dispatch
 * order, so a later tombstone cannot mask an unbound earlier handle. */
static int selection_inputs(const char *cmd, unsigned a, unsigned b, unsigned c, unsigned *retired)
{
    if(a>=4096 || !b || b>=4096 || c>=4096)return 0;
    unsigned handles[]={a,b,c};
    for(unsigned i=0;i<3;++i) {
        unsigned h=handles[i];
        if(!h || live_handle(h))continue;
        unsigned g=handle_generations[h];
        if(!g || identities[g].alive)return 0;
        *retired=h;
        return 1;
    }
    if(c && !(links[handle_generations[c]].nodetype&LYD_NODE_INNER))return 0;
    if(!strcmp(cmd,"read-schema") || !strcmp(cmd,"read-run") || !strcmp(cmd,"read-value")) {
        return schema_read_inputs(handle_generations[a],handle_generations[b]);
    }
    return 1;
}

static int cursor_inputs(const struct read_position *position, const char *action)
{
    int saved=!strcmp(action,"saved"), run=!strcmp(action,"run");
    if(!position->selection || (run && !position->schema) ||
            !(saved || run || !strcmp(action,"first") || !strcmp(action,"prev") ||
            !strcmp(action,"next") || !strcmp(action,"stay")))return 0;
    unsigned from=saved?position->saved:position->current;
    return !from || identities[from].alive;
}

static int cursor_step(struct read_position *position, const char *action, LY_ERR *rc)
{
    int saved=!strcmp(action,"saved"), run=!strcmp(action,"run");
    int first=!strcmp(action,"first"), previous=!strcmp(action,"prev");
    int next=!strcmp(action,"next");
    /* SAFE may resume after the body freed current. Never inspect the
     * other reference here, including when a saved successor was freed. */
    unsigned from=saved?position->saved:position->current, visits=0;
    unsigned dest=from;
    if(from) {
        if(!identities[from].alive)return 0;
        const struct lyd_node *node=identities[from].ptr;
        ++visits;
        if(first) {
            if(node->parent) {
                if(!node_kind(lyd_parent(node),LYD_NODE_INNER))return 0;
                dest=links[links[from].parent].first;
            } else {
                /* Bound the native predecessor walk before entering it. */
                for(const struct lyd_node *p=node;p->prev->next;p=p->prev) {
                    if(++visits>4096)return 0;
                    dest=links[dest].prev;
                }
            }
            node=lyd_first_sibling(node);
        } else if(previous) {
            node=node->prev->next?node->prev:NULL;
            dest=node?links[from].prev:0;
        } else if(next || run) {
            node=node->next;
            dest=links[from].next;
        }
        if(node!=identities[dest].ptr || (dest && !identities[dest].alive))return 0;
        if((run || (saved && position->safe)) && node && node->schema!=position->schema)dest=0;
    }

    *rc=dest?LY_SUCCESS:LY_ENOTFOUND;
    position->current=dest;
    position->saved=links[dest].next;
    cJSON *j=cJSON_CreateObject();
    cJSON_AddStringToObject(j,"event","read.cursor");
    number(j,"operation",op);number(j,"rc",*rc);
    number(j,"selection_operation",position->selection);number(j,"from_generation",from);
    number(j,"winner",dest);number(j,"current_parent",links[dest].parent);
    number(j,"prev_generation",links[dest].prev);number(j,"next_generation",position->saved);
    number(j,"visits",visits);
    emit(j);
    return 1;
}

static void bind_handle(unsigned handle)
{
    unsigned generation=nodes[handle]?identity(nodes[handle]):0;
    if(generation!=handle_generations[handle] || !handle_revisions[handle]) {
        handle_generations[handle]=generation;
        if(++handle_revisions[handle]==0)exit(98);
        handle_operations[handle]=op;
    }
}

/* Destruction creates no data allocations. A known retired link after free
 * cannot be a newly returned ancestor: never dereference it during discovery.
 * Preserve allocation/binding/table evidence at an explicitly unsafe boundary. */
static int retired_links_after_free(void)
{
    unsigned visits=0;
    for(unsigned i=1;i<=identity_count;++i)if(identities[i].alive) {
#ifdef NR_UNMODIFIED
        if(++visits>4096)exit(97);
#else
        if(++visits>=LIMIT)exit(97);
#endif
        const struct lyd_node *n=identities[i].ptr;
        if(n->schema && (n->schema->nodetype&LYD_NODE_INNER)) {
            const struct ly_ht *ht=((const struct lyd_node_inner*)n)->children_ht;
            if(ht && !table_identities[table_identity(ht)].alive)return 1;
        }
        const struct lyd_node *links[]={ (const struct lyd_node*)n->parent,n->prev,n->next,owned_child(n) };
        for(unsigned k=0;k<sizeof links/sizeof *links;++k)
            if(links[k] && !identities[identity(links[k])].alive)return 1;
    }
    return 0;
}

static int available_output(unsigned handle)
{
    return handle && handle<4096 && (!handle_generations[handle] || !identities[handle_generations[handle]].alive);
}

static int prepare_output(unsigned handle)
{
    if(!available_output(handle))return 0;
    nodes[handle]=NULL;
    return 1;
}

static void free_slot_boundary(void)
{
    snapshot("boundary.primitive-free-slot-cap",NULL,generic,0,NULL);
    exit(0);
}

/* Bounded physical framing: LF terminates a request and is never parser data.
 * No partial request, NUL, or overlong physical line can reach native code. */
static int read_request_line(char *line, size_t capacity)
{
    size_t len=0;int byte;
    while((byte=fgetc(stdin))!=EOF && byte!='\n') {
        if(!byte || len+1>=capacity)exit(4);
        line[len++]=(char)byte;
    }
    if(ferror(stdin))exit(91);
    line[len]=0;return len || byte!=EOF;
}

/* Accept one complete decimal uint32, with the same optional plus sign
 * as the evidence contract. Never convert a prefix or wrap on overflow. */
static int uint_token(const char *arg, unsigned *out)
{
    if(*arg=='+')++arg;
    if(!*arg)return 0;
    uint32_t value=0;
    for(;*arg;++arg) {
        unsigned digit=(unsigned)(*arg-'0');
        if(digit>9 || value>(UINT32_MAX-digit)/10)return 0;
        value=value*10+digit;
    }
    *out=value;
    return 1;
}

static int term_inputs(const struct lyd_node *parent, const struct lys_module *module,
        const char *name, const char *value, uint32_t options)
{
    if(options & ~(LYD_NEW_VAL_OUTPUT|LYD_NEW_VAL_STORE_ONLY|LYD_NEW_VAL_CANON))return 0;
    const struct lysc_node *schema=lys_find_child(module->ctx,parent?parent->schema:NULL,module,NULL,
            0,name,0,options&LYD_NEW_VAL_OUTPUT?LYS_GETNEXT_OUTPUT:0);
    /* Lists are constructed with all their keys. Another key insertion
     * would rehash and register an already complete list a second time. */
    if(lysc_is_key(schema))return 0;
    if(!(options&LYD_NEW_VAL_CANON))return 1;
    if(!schema || !(schema->nodetype&LYD_NODE_TERM))return 0;
    unsigned visits=0;
    return canonical_input(schema,value,&visits);
}

/* The 1023-byte line bounds JSON decoding. Walk the compiled data children
 * in order, not declaration text (choice/case and key order matter). The
 * cursor advances only forward within each object, including list items.
 * Metadata members do not occupy a sibling position. */
static int json_order(const cJSON *object, const struct lysc_node *parent, unsigned *visits,
        uint32_t *options)
{
    if(!cJSON_IsObject(object))return 1;
    const struct lysc_node *last=NULL;
    for(const cJSON *item=object->child;item;item=item->next) {
        if(++*visits>4096)return 0;
        const char *name=item->string, *colon=strchr(name,':');
        if(*name=='@')continue;
        const struct lysc_node *schema=NULL;
        if(colon && colon!=name && colon[1])
            schema=lys_find_child(ctx,parent,NULL,name,(uint32_t)(colon-name),colon+1,0,0);
        else if(!colon && parent)
            schema=lys_find_child(ctx,parent,parent->module,NULL,0,name,0,0);
        if(!schema || (schema->nodetype&LYD_NODE_ANY)) {*options=LYD_PARSE_ONLY;continue;}
        if(!parent && last && last->module!=schema->module) {
            if(strcmp(last->module->name,schema->module->name)>0)return 0;
            last=NULL;
        }
        while(last!=schema) {
            if(++*visits>4096)return 0;
            last=lys_getnext(last,parent,schema->module->compiled,0);
            if(!last)return 0;
        }
        if(schema->nodetype==LYS_LIST && cJSON_IsArray(item)) {
            for(const cJSON *entry=item->child;entry;entry=entry->next)
                if(++*visits>4096 || !json_order(entry,schema,visits,options))return 0;
        } else if((schema->nodetype&LYD_NODE_INNER) && !json_order(item,schema,visits,options))return 0;
    }
    return 1;
}

/* cJSON reports both syntax errors and allocation failure as NULL.
 * This single-threaded driver uses the standard allocator outside admission. */
static void *json_allocate(size_t size)
{
    void *p=malloc(size);
    if(!p)exit(91);
    return p;
}

static int json_inputs(const char *text, uint32_t *options)
{
    unsigned visits=0;
    cJSON_Hooks hooks={json_allocate,free};
    cJSON_InitHooks(&hooks);
    cJSON *object=cJSON_ParseWithOpts(text,NULL,1);
    cJSON_InitHooks(NULL);
    /* Preserve native diagnostics on malformed input. Never promise
     * ordered insertion when the member sequence cannot be established. */
    *options=cJSON_IsObject(object)?LYD_PARSE_ONLY|LYD_PARSE_ORDERED:LYD_PARSE_ONLY;
    int valid=json_order(object,NULL,&visits,options);
    cJSON_Delete(object);
    return valid;
}

/* The required count and the length of the format bound each request.
 * u = unsigned, n = name, v = value, m = literal mixed, p = parser text.
 * Reuse directives also use r for the allocation selector.
 * Only p consumes the untouched remainder, including trailing whitespace. */
static const struct request_format {
    const char *command;
    unsigned required;
    char types[7];
} command_formats[] = {
    {"new",2,"uu"}, {"root",2,"un"}, {"term",4,"uunvuu"}, {"list",4,"uunv"},
    {"new-path",4,"uunv"}, {"repeat-key",4,"uunv"}, {"key-step",3,"uuu"},
    {"opaque",4,"uunv"}, {"opaque-invalid-xml",2,"uu"}, {"frontier",5,"uuuuum"},
    {"parse-op",4,"uuup"}, {"parse",2,"up"}, {"parse-xml",2,"up"}, {"context",0,"p"}, {"context-keyless",0,"p"},
    {"any-copy",2,"uu"}, {"any-text",2,"uv"}, {"prefix-replace",2,"uu"},
    {"dup",4,"uuuu"}, {"dup-to-context",4,"uuuu"}, {"child",3,"uuu"},
    {"unlink",1,"u"}, {"detach-siblings",1,"u"}, {"attach",2,"uu"}, {"before",2,"uu"},
    {"change",2,"uv"}, {"I",1,"u"}, {"U",1,"u"}, {"record",4,"uuuu"}, {"record-as",4,"uuuu"},
    {"insert",2,"uuuu"}, {"remove",2,"uu"}, {"free",1,"uu"}, {"free-root",1,"uu"},
    {"rewind",1,"u"}, {"validate",1,"u"}, {"check-handle",1,"u"}, {"print",1,"u"},
    {"find-next-loop",3,"uuu"}, {"dump",0,""}, {"schema",2,"uu"}, {"null-reads",2,"uu"},
    {"instance",2,"uu"}, {"opaq-find",2,"un"}, {"equal",3,"uuu"},
    {"read-cursor",1,"n"}, {"read-run",2,"uuu"},
    {"read-schema",2,"uuu"}, {"read-instance",2,"uuu"}, {"read-value",2,"uuuv"}, {"read-opaque",2,"uuuv"},
};

struct request {
    const char *args[6], *name, *value, *payload;
    unsigned count, numbers[6]; /* Numeric arguments in dispatch order. */
};

static const char whitespace[]=" \t\r\n\v\f";

static char *request_word(char **cursor)
{
    char *start=*cursor+strspn(*cursor,whitespace);
    char *end=start+strcspn(start,whitespace);
    if(*end)*end++=0;
    *cursor=end;
    return start;
}

/* Parse in the bounded line buffer before reuse, observer state or native
 * dispatch. The same tokens supply the evidence and the call arguments. */
static int parse_arguments(char *cursor, const char *types, unsigned required, struct request *request)
{
    unsigned numeric=0;
    for(;;) {
        cursor+=strspn(cursor,whitespace);
        if(!*cursor)return request->count>=required;
        char type=types[request->count];
        if(!type || request->count>=6)return 0;
        const char *arg=type=='p'?cursor:request_word(&cursor);
        request->args[request->count++]=arg;
        switch(type) {
        case 'u':
            if(!uint_token(arg,&request->numbers[numeric++]))return 0;
            break;
        case 'n':
            if(strlen(arg)>79)return 0;
            request->name=arg;
            break;
        case 'v':
            if(strlen(arg)>255)return 0;
            request->value=arg;
            break;
        case 'm':
            if(strcmp(arg,"mixed"))return 0;
            break;
        case 'r':
            if(strcmp(arg,"self") && strcmp(arg,"child") && strcmp(arg,"parent"))return 0;
            request->name=arg;
            break;
        case 'p':
            request->payload=arg;
            return request->count>=required;
        default:
            return 0;
        }
    }
}

static int command_arguments(const char *command, char *cursor, struct request *request)
{
    for(size_t i=0;i<sizeof command_formats/sizeof *command_formats;++i) {
        const struct request_format *format=&command_formats[i];
        if(!strcmp(command,format->command))
            return parse_arguments(cursor,format->types,format->required,request);
    }
    return 0;
}

/* Directives are comments in the evidence stream. Validate all supplied
 * fields before looking up a handle or changing the next reuse action. */
static int reuse_comment(char *cursor, int terminal)
{
    struct request request={0};
    const char *directive=request_word(&cursor);
    if(terminal)return strcmp(directive,"reuse-free") && strcmp(directive,"reuse-next") &&
            strcmp(directive,"reuse-table-free") && strcmp(directive,"reuse-table-next");
    if(!strcmp(directive,"reuse-table-free")) {
        if(!parse_arguments(cursor,"u",1,&request) || !live_handle(request.numbers[0]))return 0;
        arm_table_reuse(nodes[request.numbers[0]]);
    } else if(!strcmp(directive,"reuse-table-next")) {
        if(!parse_arguments(cursor,"u",1,&request) || table_reuse_next || !live_handle(request.numbers[0]) ||
                !parent_kind(nodes[request.numbers[0]]))return 0;
        table_reuse_next=request.numbers[0];
    } else if(!strcmp(directive,"reuse-free")) {
        if(!parse_arguments(cursor,"ur",2,&request) || !live_handle(request.numbers[0]))return 0;
        const struct lyd_node *target=reuse_node(nodes[request.numbers[0]],request.name);
        if(!node_kind(target,LYD_NODE_INNER|LYD_NODE_TERM))return 0;
        arm_node_reuse(target);
    } else if(!strcmp(directive,"reuse-next")) {
        if(!parse_arguments(cursor,"r",1,&request) || reuse_next[0])return 0;
        strcpy(reuse_next,request.name);
    }
    return 1;
}

static int reuse_directive(char *cursor)
{
    return reuse_comment(cursor,0);
}

/* Only constructors with a directed finish check can consume a reservation.
 * Table forcing is the fourth-child control on the nominated live owner. */
static int pending_inputs(const char *cmd, unsigned b, unsigned fields, unsigned d)
{
    int term=!strcmp(cmd,"term"), insert=!strcmp(cmd,"insert");
    if((term && fields==6) || (insert && fields==4))
        return !reuse_next[0] && !table_reuse_next && historical_term(d);
    if(table_reuse_next) {
        if(!term || reuse_next[0] || b>=4096 || !live_handle(b) || nodes[b]!=nodes[table_reuse_next] ||
                !node_kind(nodes[b],LYD_NODE_INNER) || ((struct lyd_node_inner*)nodes[b])->children_ht ||
                !table_reuse_reserved)return 0;
        const struct lyd_node *n=lyd_child(nodes[b]);
        for(unsigned i=0;i<3;++i) {
            if(!n || !n->schema)return 0;
            n=n->next;
        }
        if(n)return 0;
    }
    if(!reuse_next[0])return 1;
    if(!reuse_generation || !reuse_reserved || identities[reuse_generation].alive)return 0;
    if(term || !strcmp(cmd,"root"))return !strcmp(reuse_next,"self") &&
            (term ? (reuse_kind&LYD_NODE_TERM) : (reuse_kind&LYD_NODE_INNER));
    if(!strcmp(cmd,"list"))return (!strcmp(reuse_next,"self") && (reuse_kind&LYD_NODE_INNER)) ||
            (!strcmp(reuse_next,"child") && (reuse_kind&LYD_NODE_TERM));
    return !strcmp(cmd,"dup") || !strcmp(cmd,"parse") || !strcmp(cmd,"validate");
}

/* Conservatively refuse the whole merge2 dispatch before entering native code.
 * The untouched control has no primitive callbacks; an internal stop cannot
 * protect it. This observes representation/dispatch only, never simulates RB
 * insertion, comparison, or the unsafe continuation. One 4096-visit allowance
 * covers both sibling runs and their metadata. */
static int merge2_tree(const struct lyd_node *node, unsigned *visits)
{
    for(const struct lyd_meta *m=node->meta;m;m=m->next) {
        if(++*visits>4096)exit(97);
        if(!strcmp(m->name,"lyds_tree"))return sorting_tree(m)!=NULL;
    }
    return 0;
}
static int merge2_input(const struct lyd_node *parent, const struct lyd_node *source)
{
    if(source->parent || source->prev->next || !source->next)return 0;
    unsigned visits=0;unsigned char seen[256]={0},without_tree[256]={0};
    for(const struct lyd_node *n=lyd_child(parent);n;n=n->next) {
        if(++visits>4096)exit(97);
        if(!n->schema || !lyds_is_supported(n))continue;
        unsigned s=schema_identity(n->schema);
        if(!seen[s]){seen[s]=1;without_tree[s]=!merge2_tree(n,&visits);}
    }
    for(const struct lyd_node *n=source;n;n=n->next) {
        if(++visits>4096)exit(97);
        if(!n->schema || !lyds_is_supported(n))continue;
        unsigned s=schema_identity(n->schema);
        if(without_tree[s] && merge2_tree(n,&visits))return 1;
    }
    return 0;
}

/* Direct scanner control, separate from the C-string command transport.
 * The explicit end includes embedded zero bytes. Keep readable trailing
 * zeros for ly_getutf8 on a truncated multibyte character. */
static int value_prefix_scan(const char *hex)
{
    const char digits[]="0123456789abcdef";
    char input[511+4]={0};
    size_t size=strnlen(hex,1023);
    if(size%2)return 4;
    for(size_t i=0;i<size;i+=2) {
        const char *hi=strchr(digits,hex[i]), *lo=strchr(digits,hex[i+1]);
        if(!hi || !lo)return 4;
        input[i/2]=(char)((hi-digits)*16+(lo-digits));
    }
    const char *begin=input, *end=input+size/2, *next;
    do {
        uint32_t length;
        ly_bool prefix;
        LY_ERR rc=ly_value_prefix_next(begin,end,&length,&prefix,&next);
        if(next && (next<=begin || next>=end))return 98;
        if(printf("{\"input\":\"%s\",\"begin\":%td,\"rc\":%d,\"length\":%u,\"prefix\":%s,\"next\":%td}\n",
                hex,begin-input,(int)rc,length,prefix?"true":"false",next?next-input:-1)<0)return 91;
        if(rc)break;
        begin=next;
    } while(begin);
    return fflush(stdout)?91:0;
}

/* A separate fixed control for the defined nodes2 path. Check each whole
 * line before tokenization, including the header. No schema options, extra
 * input, aliases, alternative values or intervening requests are possible.
 * The two destination values increase, the run ends there, and 5 remains
 * after 4 so _back must initialize next_p. Ordinary replays always stop. */
static const char *const defined_move[] = {
    "# SPDX-License-Identifier: BSD-3-Clause",
    "root 1 c", "root 2 c", "root 3 c", "term 4 1 p P", "term 5 1 q Q",
    "term 31 3 v 2", "term 32 3 v 4", "dup 11 31 1 66", "dup 12 32 1 66",
    "term 21 2 v 1", "term 22 2 v 3", "term 23 2 v 5", "detach-siblings 21",
    "attach 1 21", "schema 1 12", "print 1", NULL
};

static void request_argument(const char *arg)
{
    cJSON *item=bytes_value(arg);
    if(!item || !cJSON_AddItemToArray(request_arguments,item))exit(91);
}

static LY_ERR print_result(const struct lyd_node *root)
{
    char *json=NULL;
    LY_ERR rc=lyd_print_mem(&json,root,LYD_JSON,LYD_PRINT_SHRINK);
    /* The JSON printer ignores some ly_print_ failures. These log
     * with a NULL context and never reach the diagnostic queue. */
    if(!rc) {
        cJSON *entry;
        if(!json)exit(91);
        cJSON_ArrayForEach(entry,log_messages) {
            const cJSON *level=cJSON_GetObjectItemCaseSensitive(entry,"level");
            if(!level || level->valueint==LY_LLERR) {free(json);exit(91);}
        }
    }
    if(rc && edit_mode){free(json);return rc;}
    cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","public.result");
    number(j,"operation",op);number(j,"rc",rc);
    if(json)raw_bytes_or_null(j,"json",json);
    emit(j);free(json);
    return rc;
}

#include "edits.h"

int main(int argc, char **argv)
{
    int fixed=0;
    unsigned line_index=0;
    for(int i=1;i<argc;++i) {
        if(!strcmp(argv[i],"--edits")) {
            if(argc!=3 || i!=2 || (strcmp(argv[1],"--quiet") && strcmp(argv[1],"--events")))return 4;
            edit_mode=1;
        }
        if(strcmp(argv[i],"--fixed-move"))continue;
        if(argc!=3 || i!=2 || (strcmp(argv[1],"--quiet") && strcmp(argv[1],"--events")))return 4;
        fixed=1;
    }
    /* Exclusive controls must be admitted before any replay setup or ABI output. */
    for(int i=1;i<argc;++i) {
        if(!strcmp(argv[i],"--value-prefix"))
            return i==1 && argc==3 ? value_prefix_scan(argv[2]) : 4;
        if(!strcmp(argv[i],"--abi") && argc!=2)return 4;
    }
    if(argc>1 && !strcmp(argv[1],"--abi")) {
        int ndebug=0, instrumented=1;
#ifdef NR_UNMODIFIED
        instrumented=0;
#endif
#ifdef NDEBUG
        ndebug=1;
#endif
        int written=printf("{\"pointer_bytes\":%zu,\"long_double_bytes\":%zu,\"long_double_mantissa_bits\":%d,\"pointer_record_bytes\":%zu,\"rb_node_bytes\":%zu,\"ndebug\":%d,\"instrumented\":%d}\n",sizeof(void*),sizeof(long double),LDBL_MANT_DIG,(size_t)SIZEOF_LY_HT_REC+sizeof(struct lyd_node*),sizeof(struct nr_rb),ndebug,instrumented);
        return written<0 || fflush(stdout)?91:0;
    }
    if(signal(SIGALRM,watchdog)==SIG_ERR)return 99;
    alarm(15);
    if(argc>1 && !strcmp(argv[1],"--quiet")) events=0;
    if(argc>1 && !strcmp(argv[1],"--remote-stop")) remote_watch=remote_stop=1;
    if(argc>1 && !strcmp(argv[1],"--remote-watchdog")) remote_watch=1;
    if(argc>1 && !strcmp(argv[1],"--merge2-ub-stop")) ub_stop=1;
    ly_log_options(LY_LOSTORE | LY_LOLOG);
    ly_set_log_clb(logger);
    struct lys_module *mod=NULL;
    LY_ERR rc=ly_ctx_new(ly_yang_module_dir(),LY_CTX_NO_YANGLIBRARY,&ctx);
    for(int i=2;i<argc;++i)if(!strcmp(argv[i],"--event-schema"))event_schema_enabled=1;
    for(int i=2;i<argc;++i)if(!strcmp(argv[i],"--read-schema"))read_schema_enabled=1;
    if(ctx)context_identity(ctx);
    if(!rc) rc=lys_parse_mem(ctx,edit_mode?edit_schema:read_schema_enabled?read_schema:event_schema_enabled?event_schema:schema,LYS_IN_YANG,&mod);
    if(rc) return 2;
    enabled=1;
    /* A real children table supplies the hidden native callback. */
    struct lyd_node *seed=NULL,*child=NULL;
    events=0;
    rc=lyd_new_inner(NULL,mod,"c",0,&seed);
    for(unsigned i=0;!rc && i<4;++i) {char value[16];snprintf(value,sizeof value,"%u",i);rc=lyd_new_term(seed,mod,read_schema_enabled?"ll":"v",value,0,&child);}
    if(!rc) {struct ly_ht *ht=((struct lyd_node_inner*)seed)->children_ht;if(ht){child_callback=ht->val_equal;child_data=ht->cb_data;}}
    if(rc || !child_callback) return 3;
#ifdef NR_UNMODIFIED
    discover_boundary(seed);
#endif
    events=(argc>1 && !strcmp(argv[1],"--quiet"))?0:1;
    command_snapshot("driver.ready.actual-children-callback",NULL,0);
    if(edit_mode)return edit_replay();
    struct read_position position={0};
    int terminal=0;
    struct key_probe probe={0};
    char line[1024];
    while(read_request_line(line,sizeof line)) {
        if(fixed) {
            if(!defined_move[line_index] || strcmp(line,defined_move[line_index]))return 4;
            ++line_index;
        }
        char *cursor=line;
        const char *cmd=request_word(&cursor);
        if(!*cmd)continue;
        if(cmd[0]=='#') {
            if(!cmd[1] && !((terminal || probe.list)?reuse_comment(cursor,1):reuse_directive(cursor)))return 4;
            continue;
        }
        int step=!strcmp(cmd,"key-step"), parsing=!strcmp(cmd,"parse-op");
        if(terminal || (probe.list && !step))return 4;
        struct request request={0};
        if(!command_arguments(cmd,cursor,&request))return 4;
        unsigned a=request.numbers[0], b=request.numbers[1], c=request.numbers[2], d=request.numbers[3];
        if(!strcmp(cmd,"equal") && (c & ~(LYD_COMPARE_FULL_RECURSION|LYD_COMPARE_DEFAULTS|LYD_COMPARE_OPAQ)))return 4;
        if((!strcmp(cmd,"dup") || !strcmp(cmd,"dup-to-context")) && !duplicate_options(d))return 4;
        unsigned fields=request.count;
        const char *name=request.name, *value=request.value;
        int moving=!strcmp(cmd,"read-cursor");
        int repeat=!strcmp(cmd,"repeat-key"), path=!strcmp(cmd,"new-path");
        if((path || repeat) && (!available_output(a) || !b || b>=4096 || !producer_syntax(name,repeat)))return 4;
        if(parsing && (!available_output(a) || !b || b>=4096 || !parse_syntax(c,request.payload) ||
                reuse_target || reuse_reserved || table_reuse_target || table_reuse_reserved))return 4;
        if(!pending_inputs(cmd,b,fields,d))return 4;
        int selecting=!moving && !strncmp(cmd,"read-",5);
        unsigned retired=0;
        if(moving && !cursor_inputs(&position,name))return 4;
        if(selecting && !selection_inputs(cmd,a,b,c,&retired))return 4;
        int dead_record=!moving && tombstoned_occurrence();
        unsigned visits=0;
        if(parsing && !dead_record && !((handle_generations[b]) && !identities[handle_generations[b]].alive) &&
                (!live_handle(b) || !parse_inputs(nodes[b],c,request.payload,&visits)))return 4;
        int creating=0,refresh=0;
        cJSON_Delete(request_arguments);request_arguments=cJSON_CreateArray();
        for(unsigned i=0;i<=fields;++i) {
            const char *arg=i?request.args[i-1]:cmd;
            request_argument(arg);
        }
        const struct lyd_node *directed_reuse=NULL;
        ++op; ordinal=0;pending_script=0;output_handle=output_generation=0; for(unsigned i=1;i<=read_context_count;++i)ly_err_clean((struct ly_ctx*)read_contexts[i],NULL);cJSON_Delete(log_messages);log_messages=NULL;
        rc=LY_SUCCESS;
        if(retired && !require_handle(retired))return 4;
        /* Movement uses live physical links, never retained table records. */
        if(dead_record && (!strcmp(cmd,"any-text") || !strcmp(cmd,"any-copy") || !strcmp(cmd,"prefix-replace") || parsing || path || repeat || !strcmp(cmd,"instance") || !strcmp(cmd,"opaq-find") || !strcmp(cmd,"null-reads") || selecting || !strcmp(cmd,"equal") || !strcmp(cmd,"record") || !strcmp(cmd,"record-as") || !strcmp(cmd,"child") || !strcmp(cmd,"schema") || !strcmp(cmd,"validate") || !strcmp(cmd,"rewind") || !strcmp(cmd,"print") || !strcmp(cmd,"attach") || !strcmp(cmd,"before") || !strcmp(cmd,"change") || !strcmp(cmd,"find-next-loop") || !strcmp(cmd,"root") || !strcmp(cmd,"term") || !strcmp(cmd,"dup") || !strcmp(cmd,"dup-to-context") || !strcmp(cmd,"unlink") || !strcmp(cmd,"detach-siblings") || !strcmp(cmd,"free") || !strcmp(cmd,"free-root") || !strcmp(cmd,"opaque") || !strcmp(cmd,"opaque-invalid-xml") || !strcmp(cmd,"parse") || !strcmp(cmd,"parse-xml") || !strcmp(cmd,"list") || !strcmp(cmd,"frontier"))) {snapshot("boundary.tombstoned-semantic-probe",NULL,generic,0,NULL);return 0;}
        if(!strcmp(cmd,"new")) {
            if(a>32768 || (a&(a-1)) || b>1)return 4;
            if(generic) {
                lyht_free(generic,NULL);
            }
            generic=lyht_new(a,sizeof(struct lyd_node*),child_callback,child_data,b);
            if(!generic){snapshot("boundary.new-null",NULL,NULL,0,NULL);return 5;}
#ifdef NR_UNMODIFIED
            nr_event("table.allocate",NULL,generic,0,NULL);
#endif
        }
        else if(!strcmp(cmd,"root")) {if(!a||a>=4096||!mod)return 4;if(!prepare_output(a))return 4;creating=1;pending_script=a;directed_reuse=begin_directed_reuse();rc=lyd_new_inner(NULL,mod,name,0,&nodes[a]);}
        else if(path || repeat) {
            if(!a || a>=4096 || !b || b>=4096 || !require_handle(b) ||
                    !producer_inputs(nodes[b],name,repeat,&producer_visits) || !prepare_output(a))return 4;
            creating=1;pending_script=a;
            if(path)rc=lyd_new_path(nodes[b],ctx,name,value,0,&nodes[a]);
            else {
                terminal=1;
                rc=lyd_new_term(nodes[b],nodes[b]->schema->module,name,value,0,&nodes[a]);
            }
        }
        else if(step) {
            if(!available_output(a) || !live_handle(b) || !key_inputs(&probe,nodes[b],c) || !prepare_output(a))return 4;
            creating=1;pending_script=a;
            rc=key_step(&probe,c,&nodes[a]);
            terminal=rc || c==2;
        }
        else if(!strcmp(cmd,"term")) {
            if(!a || a>=4096 || b>=4096)return 4;
            if((b&&!require_kind(b,LYD_NODE_INNER)) || (!b&&!mod))return 4;
            if((c&LYD_NEW_VAL_STORE_ONLY) && (c&LYD_NEW_VAL_CANON))return 4;
            if(!term_inputs(nodes[b],b?nodes[b]->schema->module:mod,name,value,c))return 4;
            if(b && !destination_inputs(nodes[b]))return 4;
            if(!prepare_output(a))return 4;
            creating=1;pending_script=a;
            const struct lyd_node *reuse=NULL;
            prepare_table_reuse();
            if(fields==6 && !(reuse=prepare_node_reuse()))return 100;
            directed_reuse=begin_directed_reuse();rc=lyd_new_term(nodes[b],b&&nodes[b]->schema?nodes[b]->schema->module:mod,name,value,c,&nodes[a]);
            finish_node_reuse(reuse,nodes[a],rc);
        }
        else if(!strcmp(cmd,"list")) {
            if(!a || a>=4096 || b>=4096)return 4;
            if((b&&!require_kind(b,LYD_NODE_INNER)) || (!b&&!mod))return 4;
            const struct lys_module *module=b?nodes[b]->schema->module:mod;
            /* Match _lyd_new_list_node's input schema lookup before entering
             * lyd_new_list's schema-sized va_arg loop. The bounded protocol
             * represents zero or one key only; never read a second vararg.
             * The legacy value token is ignored for keyless lists. */
            const struct lysc_node *s=lys_find_child(ctx,b?nodes[b]->schema:NULL,module,NULL,0,name,0,0);
            if(!s || s->nodetype!=LYS_LIST)return 4;
            const struct lysc_node *key=lysc_node_child(s);
            unsigned keys=key && (key->flags&LYS_KEY)?1:0;
            if(keys && key->next && (key->next->flags&LYS_KEY))return 4;
            if(b && !destination_inputs(nodes[b]))return 4;
            if(!prepare_output(a))return 4;
            creating=1;pending_script=a;directed_reuse=begin_directed_reuse();
            if(keys)rc=lyd_new_list(nodes[b],module,name,0,&nodes[a],!strcmp(value,"~")?"":value);
            else rc=lyd_new_list(nodes[b],module,name,0,&nodes[a]);
        }
        else if(!strcmp(cmd,"frontier")) {
            /* Synthetic low-level evidence only. The four real allocations
             * retain their schema pointers; no public compatibility claim. */
            const unsigned *ids=&request.numbers[1];
            if(a>=4096 || !require_handle(a))return 4;
            /* A mixed frontier only permutes four existing children,
             * including an opaque one. It never calls a native insertion
             * function or changes the owner or a table. */
            int mixed=fields==6;
            if(!node_kind(nodes[a],mixed?LYS_CONTAINER|LYS_LIST:LYS_CONTAINER) ||
                    ((struct lyd_node_inner*)nodes[a])->children_ht)return 4;
            unsigned visits=0, opaque_count=0;
            for(unsigned i=0;i<4;++i) {
                if(ids[i]>=4096 || !require_handle(ids[i]))return 4;
                if(mixed) {
                    if(lyd_parent(nodes[ids[i]])!=nodes[a])return 4;
                    if(!nodes[ids[i]]->schema)++opaque_count;
                } else if(!nodes[ids[i]]->schema || (nodes[ids[i]]->parent && nodes[ids[i]]->parent!=nodes[a]))return 4;
                if(LYD_CTX(nodes[a])!=LYD_CTX(nodes[ids[i]]) || !acyclic_destination(nodes[a],nodes[ids[i]],&visits))return 4;
                if(!nodes[ids[i]]->parent && (nodes[ids[i]]->next || nodes[ids[i]]->prev!=nodes[ids[i]]))return 4;
                for(unsigned j=0;j<i;++j)if(nodes[ids[i]]==nodes[ids[j]])return 4;
            }
            unsigned position=0;
            for(const struct lyd_node *n=lyd_child(nodes[a]);n;n=n->next) {
                if(++visits>4096)return 4;
                unsigned i=0;
                while(i<4 && n!=nodes[ids[i]])++i;
                if(i==4)return 4;
                if(mixed && n->schema) {
                    if(i<position)return 4;
                    position=i+1;
                }
            }
            if(mixed && (!opaque_count || opaque_count==4))return 4;
            ((struct lyd_node_inner*)nodes[a])->child=nodes[ids[0]];
            for(unsigned i=0;i<4;++i) {
                nodes[ids[i]]->parent=nodes[a];
                nodes[ids[i]]->prev=nodes[ids[(i+3)%4]];
                nodes[ids[i]]->next=i<3?nodes[ids[i+1]]:NULL;
            }
        }
        else if(!strcmp(cmd,"opaque")) {if(!a||a>=4096||b>=4096)return 4;if(b&&!require_parent(b))return 4;if(!prepare_output(a))return 4;creating=1;pending_script=a;rc=lyd_new_opaq(nodes[b],b?LYD_CTX(nodes[b]):ctx,name,value,NULL,"m",&nodes[a]);}
        else if(!strcmp(cmd,"any-text") || !strcmp(cmd,"any-copy")) {
            if(a>=4096 || b>=4096 || !require_kind(a,LYD_NODE_ANY))return 4;
            producer_visits=1;
            const struct lyd_node_any *src=NULL;
            if(b) {
                if(!require_kind(b,LYD_NODE_ANY) || nodes[a]==nodes[b])return 4;
                const struct lysc_node *mapped=NULL;
                if(!duplicate_tree(nodes[b],LYD_CTX(nodes[b]),NULL,0,0,&mapped,&producer_visits))return 4;
                src=(const void*)nodes[b];
            }
            any_target=nodes[a];any_source=b?nodes[b]:NULL;
            rc=lyd_any_copy_value(nodes[a],src?src->child:NULL,src?src->value:value,src?src->hints:0);
            any_target=any_source=NULL;
        }
        else if(!strcmp(cmd,"prefix-replace")) {
            if(a>=4096 || b>=4096 || !require_handle(a) || !require_handle(b) ||
                    !replacement_inputs(nodes[a],nodes[b]))return 4;
            struct lyd_node *target=nodes[a];
            rc=lyd_merge_tree(&target,nodes[b],0);
            if(target!=nodes[a])return 90;
        }
        else if(!strcmp(cmd,"dup")) {if(!a||a>=4096||b>=4096||c>=4096)return 4;if(!require_handle(b)||(c&&!require_parent(c)))return 4;if(!duplicate_inputs(nodes[b],nodes[c],LYD_CTX(nodes[b]),d)||!prepare_output(a))return 4;creating=1;pending_script=a;directed_reuse=begin_directed_reuse();rc=lyd_dup_single(nodes[b],nodes[c],d,&nodes[a]);}
        else if(!strcmp(cmd,"dup-to-context")) {
            if(!a||a>=4096||b>=4096||c>=4096||!require_handle(b)||(c&&!require_parent(c))||!duplicate_inputs(nodes[b],nodes[c],ctx,d)||!prepare_output(a))return 4;
            creating=1;pending_script=a;rc=lyd_dup_single_to_ctx(nodes[b],ctx,nodes[c],d,&nodes[a]);
        }
        else if(!strcmp(cmd,"unlink")) {if(a>=4096||!require_handle(a)||!unlink_inputs(nodes[a],0))return 4;rc=lyd_unlink_tree(nodes[a]);}
        else if(!strcmp(cmd,"attach")) {
            if(a>=4096 || b>=4096 || !require_parent(a) || !require_handle(b))return 4;
            if(!attachment_inputs(nodes[a],nodes[b]))return 4;
            int second=merge2_input(nodes[a],nodes[b]);
            if(fixed) {
                if(!second || lyd_child(nodes[1])!=nodes[4] || nodes[4]->next!=nodes[5] ||
                        nodes[5]->next!=nodes[11] || nodes[11]->next!=nodes[12] || nodes[12]->next ||
                        nodes[21]->next!=nodes[22] || nodes[22]->next!=nodes[23] || nodes[23]->next)return 4;
            } else if(second) {
                snapshot("boundary.merge2-driver-safe-prefix",NULL,generic,0,NULL);
                return 0;
            }
            rc=lyd_insert_child(nodes[a],nodes[b]);
        }
        else if(!strcmp(cmd,"before")) {if(a>=4096||b>=4096||!require_handle(a)||!require_handle(b)||(nodes[b]->schema&&!node_kind(nodes[b],LYS_LIST|LYS_LEAFLIST)))return 4;if(!before_inputs(nodes[a],nodes[b]))return 4;rc=lyd_insert_before(nodes[a],nodes[b]);}
        else if(!strcmp(cmd,"detach-siblings")) {if(a>=4096||!require_handle(a)||!unlink_inputs(nodes[a],1))return 4;rc=lyd_unlink_siblings(nodes[a]);}
        else if(!strcmp(cmd,"change")) {if(a>=4096||!require_kind(a,LYD_NODE_TERM)||!change_inputs(nodes[a]))return 4;rc=lyd_change_term(nodes[a],value);}
        else if(parsing) {
            if(!require_handle(b) || !prepare_output(a))return 4;
            producer_visits=visits;
            LYD_FORMAT format=(c==1 || c==3)?LYD_JSON:LYD_XML;
            enum lyd_type type=c==5?LYD_TYPE_REPLY_NETCONF:
                    (c==3 || c==4)?LYD_TYPE_RPC_RESTCONF:LYD_TYPE_RPC_YANG;
            struct ly_in *in=NULL;
            if(ly_in_new_memory(request.payload,&in))return 91;
            creating=1;pending_script=a;
            rc=parse_operation(ctx,handle_generations[b],nodes[b],in,format,type,LYD_PARSE_STRICT,&nodes[a]);
            ly_in_free(in,0);
            if(c==6)terminal=1;
        }
        else if(!strcmp(cmd,"parse")) {
            uint32_t options;
            if(!a || a>=4096 ||
                    !json_inputs(request.payload,&options) || !prepare_output(a))return 4;
            creating=1;pending_script=a;directed_reuse=begin_directed_reuse();
            rc=lyd_parse_data_mem(ctx,request.payload,LYD_JSON,options,0,&nodes[a]);
            if(op==2 && probe.custom && !rc)probe.root=nodes[a];
        }
        else if(!strcmp(cmd,"instance") || !strcmp(cmd,"opaq-find")) {
            int instance=!strcmp(cmd,"instance");
            if(instance) {
                if(a>=4096||b>=4096||(a&&!require_handle(a))||!require_handle(b))return 4;
            } else if(a>=4096||(a&&!require_handle(a)))return 4;
            if(instance && !instance_inputs(nodes[a],nodes[b],NULL,NULL))return 4;
            if(!instance && !opaque_read_inputs(nodes[a],name))return 4;
            const struct lyd_node *start=nodes[a];
            const struct lyd_node *parent=start?lyd_parent(start):NULL;
            const struct ly_ht *queried=node_kind(parent,LYD_NODE_INNER)?((const struct lyd_node_inner*)parent)->children_ht:NULL;
            cJSON *before=table_json(queried);
            struct lyd_node *winner=NULL;
            observe_read=1;
            if(instance)rc=lyd_find_sibling_first(start,nodes[b],&winner);
            else rc=lyd_find_sibling_opaq_next(start,name,&winner);
            observe_read=0;
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event",instance?"read.instance":"read.opaque");
            number(j,"operation",op);number(j,"rc",rc);number(j,"supplied",identity(start));number(j,"winner",identity(winner));number(j,"current_parent",identity(winner?winner->parent:NULL));
            if(instance)number(j,"target",identity(nodes[b]));
            else bytes_or_null(j,"name",name);
            cJSON_AddItemToObject(j,"before",before);cJSON_AddItemToObject(j,"after",table_json(queried));emit(j);
        }
        else if(!strcmp(cmd,"null-reads")) {
            /* Entry-rule control only, not a G2 read adapter. Keep the parent's
             * retained table observable while supplying NULL to all three APIs.
             * An invalid binary value must not be prepared by the value API. */
            if(a>=4096||b>=4096||!require_kind(a,LYD_NODE_INNER)||!require_handle(b)||!nodes[b]->schema||lyd_child(nodes[a]))return 4;
            const struct ly_ht *queried=((const struct lyd_node_inner*)nodes[a])->children_ht;
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","read.null");
            number(j,"operation",op);number(j,"queried_parent",identity(nodes[a]));number(j,"target",identity(nodes[b]));
            cJSON_AddItemToObject(j,"before",table_json(queried));
            struct lyd_node *winner=nodes[b];
            LY_ERR schema_rc=lyd_find_sibling_schema(NULL,nodes[b]->schema,&winner);
            number(j,"schema_rc",schema_rc);number(j,"schema_winner",identity(winner));
            winner=nodes[b];
            LY_ERR instance_rc=lyd_find_sibling_first(NULL,nodes[b],&winner);
            number(j,"instance_rc",instance_rc);number(j,"instance_winner",identity(winner));
            winner=nodes[b];
            LY_ERR value_rc=lyd_find_sibling_val(NULL,nodes[b]->schema,"!invalid!",0,&winner);
            number(j,"value_rc",value_rc);number(j,"value_winner",identity(winner));
            cJSON_AddItemToObject(j,"after",table_json(queried));emit(j);
            if(schema_rc!=LY_ENOTFOUND||instance_rc!=LY_ENOTFOUND||value_rc!=LY_ENOTFOUND)return 7;
        }
        else if(!strcmp(cmd,"context") || !strcmp(cmd,"context-keyless")) {
            /* Independent public contexts; old nodes/contexts stay alive for the trace. */
            context_setup=1;
            rc=ly_ctx_new(ly_yang_module_dir(),LY_CTX_NO_YANGLIBRARY,&ctx);
            const char *text=request.payload?request.payload:!strcmp(cmd,"context-keyless")?read_keyless_schema:read_schema;
            if(ctx)context_identity(ctx);
            if(!rc)rc=lys_parse_mem(ctx,text,LYS_IN_YANG,&mod);
            /* Native sorting itself selects by local name. Refuse a
             * conflicting annotation definition before any parser or
             * cross-context copy can materialize it in this context. */
            if(!rc && lyd_get_meta_annotation(mod,"lyds_tree",9))return 4;
            if(op==1 && read_schema_enabled && !rc && request.payload && !strcmp(cmd,"context"))probe.custom=1;
            context_setup=0;
        }
        else if(!strcmp(cmd,"opaque-invalid-xml")) {
            if(!a||a>=4096||b>=4096||(b&&!require_parent(b))||!prepare_output(a))return 4;
            const char invalid[]={(char)0xff,0};creating=1;pending_script=a;
            rc=lyd_new_opaq2(nodes[b],b?LYD_CTX(nodes[b]):ctx,"u",invalid,NULL,"urn:unknown",&nodes[a]);
        }
        else if(!strcmp(cmd,"parse-xml")) {
            if(!a||a>=4096)return 4;
            if(!prepare_output(a))return 4;
            creating=1;pending_script=a;
            rc=lyd_parse_data_mem(ctx,request.payload,LYD_XML,LYD_PARSE_ONLY|LYD_PARSE_OPAQ,0,&nodes[a]);
        }
        else if(!strcmp(cmd,"child")) {
            if(!a||a>=4096||b>=4096||!require_parent(b)||c>=4096)return 4;
            struct lyd_node *selected=lyd_child(nodes[b]);
            while(c-- && selected)selected=selected->next;
            if(!selected || !prepare_output(a))return 4;
            nodes[a]=selected;
            refresh=1; /* Alias the returned child; allocation provenance is immutable. */
        }
        else if(!strcmp(cmd,"record") || !strcmp(cmd,"record-as")) {
            /* Synthetic occurrence control: retain real callback/schema/context. */
            if(a>=4096||b>=4096||!require_kind(a,LYD_NODE_INNER)||!require_handle(b))return 4;
            struct ly_ht *ht=((struct lyd_node_inner*)nodes[a])->children_ht;if(!ht || !nodes[b]->schema)return 4;
            if(!strcmp(cmd,"record-as")){if(c>=4096||!require_handle(c))return 4;c=nodes[c]->hash;}
            rc=d?lyht_insert(ht,&nodes[b],c,NULL):lyht_insert_no_check(ht,&nodes[b],c,NULL);
        }
        else if(!strcmp(cmd,"equal")) {
            if(a>=4096||b>=4096||(a&&!require_handle(a))||(b&&!require_handle(b)))return 4;
            if(!comparison_inputs(nodes[a],nodes[b],c))return 4;
            observe_read=1;
            rc=lyd_compare_single(nodes[a],nodes[b],c);
            observe_read=0;
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","read.equal");number(j,"operation",op);number(j,"rc",rc);number(j,"left_generation",identity(nodes[a]));number(j,"right_generation",identity(nodes[b]));number(j,"options",c);emit(j);
        }
        else if(moving) {
            if(!cursor_step(&position,name,&rc))return 4;
        }
        else if(selecting) {
            cJSON *typed=NULL;
            int run=!strcmp(cmd,"read-run");
            if(!strcmp(cmd,"read-instance") && !instance_inputs(nodes[a],nodes[b],NULL,NULL))return 4;
            if(!strcmp(cmd,"read-value") && fields==4 && node_kind(nodes[b],LYS_LIST|LYS_LEAFLIST) && !instance_inputs(nodes[a],nodes[b],value,&typed))return 4;
            if(!strcmp(cmd,"read-opaque") && !opaque_read_inputs(nodes[a],fields==4?value:"unknown"))return 4;
            const struct lyd_node *parent=c?nodes[c]:(a?(const struct lyd_node*)nodes[a]->parent:NULL);
            const struct ly_ht *queried=node_kind(parent,LYD_NODE_INNER)?((const struct lyd_node_inner*)parent)->children_ht:NULL;
            cJSON *before=table_json(queried);struct lyd_node *winner=NULL;
            struct lyd_node *saved=NULL;
#ifndef NR_UNMODIFIED
            if(typed || !strcmp(cmd,"read-instance")) {
                comparison_count=public_generation=read_probes=0;
                selection_calls=cJSON_CreateArray();
            }
#endif
            if(run) {
                struct lyd_node *item;
                LYD_LIST_FOR_INST_SAFE(nodes[a],nodes[b]->schema,saved,item) {
                    winner=item;
                    break;
                }
                rc=winner?LY_SUCCESS:LY_ENOTFOUND;
            }
            else if(!strcmp(cmd,"read-schema"))rc=lyd_find_sibling_val(nodes[a],nodes[b]->schema,NULL,0,&winner);
            else if(!strcmp(cmd,"read-instance"))rc=lyd_find_sibling_first(nodes[a],nodes[b],&winner);
            else if(!strcmp(cmd,"read-value"))rc=lyd_find_sibling_val(nodes[a],nodes[b]->schema,fields==4?value:NULL,0,&winner);
            else if(!strcmp(cmd,"read-opaque"))rc=lyd_find_sibling_opaq_next(nodes[a],fields==4?value:"unknown",&winner);
            else return 4;
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event",run?"read.selection.run":!strcmp(cmd,"read-schema")?"read.selection.schema":!strcmp(cmd,"read-instance")?"read.selection.instance":!strcmp(cmd,"read-value")?"read.selection.value":"read.selection.opaque");number(j,"operation",op);number(j,"rc",rc);
            number(j,"start_generation",identity(nodes[a]));number(j,"target_generation",identity(nodes[b]));number(j,"queried_parent",identity(parent));
            if(!strcmp(cmd,"read-value")) {
                bytes_or_null(j,"value",fields==4?value:NULL);
                if(typed && !cJSON_AddItemToObject(j,"typed",typed))exit(91);
            }
            if(selection_calls) {
                cJSON_AddItemToObject(j,"comparisons",selection_calls);
                selection_calls=NULL;
                if(typed) {
                    /* Without read.target the public API returned directly
                     * from the constructor. A lookup miss still has a target. */
                    if(!public_target)public_target=typed_result(rc,NULL);
                    cJSON_AddItemToObject(j,"observed",public_target);
                    number(j,"temporary",public_generation);
                    public_target=NULL;
                }
            }
            if(!strcmp(cmd,"read-opaque"))bytes_or_null(j,"name",fields==4?value:"unknown");
            position=(struct read_position){op,identity(winner),identity(run?saved:winner?winner->next:NULL),
                (run || !strcmp(cmd,"read-schema"))?nodes[b]->schema:NULL,run};
            unsigned parent_id=identity(winner?winner->parent:NULL);
            number(j,"winner",position.current);number(j,"winner_script",identities[position.current].script);
            number(j,"current_parent",parent_id);number(j,"parent_script",identities[parent_id].script);
            number(j,"next_generation",position.saved);number(j,"next_script",identities[position.saved].script);
            cJSON_AddItemToObject(j,"before",before);cJSON_AddItemToObject(j,"after",table_json(queried));emit(j);
        }
        else if(!strcmp(cmd,"schema")) {
            if(a>=4096||b>=4096||!require_kind(a,LYD_NODE_INNER)||!require_handle(b)||!nodes[b]->schema)return 4;
            const struct ly_ht *queried=((const struct lyd_node_inner*)nodes[a])->children_ht;
            cJSON *before=table_json(queried);
            struct lyd_node *winner=NULL;
            rc=lyd_find_sibling_val(lyd_child(nodes[a]),nodes[b]->schema,NULL,0,&winner);
            cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","read.schema");
            number(j,"operation",op);number(j,"rc",rc);number(j,"queried_parent",identity(nodes[a]));number(j,"target",identity(nodes[b]));
            /* Query hash observation: libyang v5.8.6 src/tree_data_common.c:lyd_find_sibling_schema. */
            number(j,"schema_hash",schema_lookup_hash(nodes[b]->schema));
            number(j,"winner",identity(winner));number(j,"current_parent",identity(winner?winner->parent:NULL));
            cJSON_AddItemToObject(j,"before",before);cJSON_AddItemToObject(j,"after",table_json(queried));emit(j);
        }
        else if(!strcmp(cmd,"find-next-loop")) {if(a>=4096||c>1024||!generic||!require_handle(a)||!next_inputs(nodes[a],b))return 4;struct lyd_node *iter=nodes[a];unsigned steps=0;for(;steps<c;++steps){void *match=NULL;rc=lyht_find_next(generic,&iter,b,&match);if(rc)break;memcpy(&iter,match,sizeof iter);}if(steps==c){snapshot("boundary.watchdog.find-next-cycle",iter,generic,0,NULL);return 0;}}
        else if(!strcmp(cmd,"insert") || !strcmp(cmd,"remove")) {
            if(!a||a>=4096||!generic)return 4;
            if(fields==4 && (strcmp(cmd,"insert") || nodes[a]))return 4;
            if(nodes[a] && (!require_handle(a) || !nodes[a]->schema))return 4;
            if(!nodes[a]) {
                pending_script=a;
                const struct lyd_node *reuse=NULL;
                if(fields==4 && !(reuse=prepare_node_reuse()))return 100;
                rc=lyd_dup_single(child,NULL,LYD_DUP_NO_META,&nodes[a]);
                finish_node_reuse(reuse,nodes[a],rc);
                if(rc)return 7;
#ifdef NR_UNMODIFIED
            discover_boundary(nodes[a]);
#endif
            if(!identities[identity(nodes[a])].script){identities[identity(nodes[a])].script=a;}bind_handle(a);} if(!require_handle(a))return 4;if(strcmp(cmd,"remove") && generic->first_free_rec>=generic->size) {
            int existing=0;
            if(c)for(uint32_t slot=generic->hlists[b&(generic->size-1)].first, steps=0;slot!=LYHT_NO_RECORD;) {
                if(slot>=generic->size || ++steps>generic->size)return 94;
                struct ly_ht_rec *rec=lyht_get_rec(generic->recs,generic->rec_size,slot);
                if(rec->hash==b && child_callback(&nodes[a],rec->val,1,child_data)){existing=1;break;}
                slot=rec->next;
            }
            if(!existing)free_slot_boundary();
        }if(!strcmp(cmd,"remove")) {
#ifdef NR_UNMODIFIED
            /* Native removal takes the earliest pointer/hash occurrence,
             * which may retain a generation older than this live handle. */
            struct occurrence *removed=NULL;
            for(uint32_t slot=generic->hlists[b&(generic->size-1)].first, steps=0;slot!=LYHT_NO_RECORD;) {
                if(slot>=generic->size || ++steps>generic->size)return 94;
                struct ly_ht_rec *rec=lyht_get_rec(generic->recs,generic->rec_size,slot);
                const struct lyd_node *candidate=NULL;memcpy(&candidate,rec->val,sizeof candidate);
                if(rec->hash==b && candidate==nodes[a]) {removed=occurrence(generic,slot,rec);break;}
                slot=rec->next;
            }
#endif
            rc=lyht_remove(generic,&nodes[a],b);
#ifdef NR_UNMODIFIED
            if(!rc && removed)removed->live=0;
#endif
        }else if(c)rc=lyht_insert(generic,&nodes[a],b,NULL);else rc=lyht_insert_no_check(generic,&nodes[a],b,NULL);}
        else if(!strcmp(cmd,"I") || !strcmp(cmd,"U")) {if(a>=4096||!require_handle(a))return 4;if(cmd[0]=='I')rc=lyd_insert_hash(nodes[a]);else lyd_unlink_hash(nodes[a]);}
        else if(!strcmp(cmd,"free") || !strcmp(cmd,"free-root")) {
            if(a>=4096||!require_handle(a))return 4;
            if(!strcmp(cmd,"free") && !unlink_inputs(nodes[a],0))return 4;
            if(fields==2) {
                if(b>=4096 || !require_kind(b,LYD_NODE_INNER|LYD_NODE_TERM) || !free_reuse_input(nodes[a],nodes[b],!strcmp(cmd,"free-root")))return 4;
                arm_node_reuse(nodes[b]);
            }
            if(!strcmp(cmd,"free-root"))lyd_free_all(nodes[a]);else lyd_free_tree(nodes[a]);if(!identities[handle_generations[a]].alive)nodes[a]=NULL;
            if(fields==2 && !reuse_reserved) {fputs("native free did not release the reuse target\n",stderr);return 100;}
        }
        else if(!strcmp(cmd,"rewind")) {if(a>=4096||!require_handle(a))return 4;refresh=1;nodes[a]=lyd_first_sibling(nodes[a]);cJSON *j=cJSON_CreateObject();cJSON_AddStringToObject(j,"event","read.first-sibling");number(j,"operation",op);number(j,"winner",identity(nodes[a]));emit(j);}
        else if(!strcmp(cmd,"validate")) {if(a>=4096||!require_handle(a)||LYD_CTX(nodes[a])!=ctx||!validation_inputs(nodes[a]))return 4;refresh=1;directed_reuse=begin_directed_reuse();rc=lyd_validate_all(&nodes[a],ctx,LYD_VALIDATE_PRESENT,NULL);}
        else if(!strcmp(cmd,"check-handle")) {if(!require_handle(a))return 4;}
        else if(!strcmp(cmd,"print")) {
            if(a>=4096||!require_handle(a))return 4;
            rc=print_result(nodes[a]);
        }
        else if(!strcmp(cmd,"dump")) { /* Snapshot below is the requested result. */ }
        else return 4;
        if(directed_reuse) {
            finish_node_reuse(directed_reuse,reuse_node(nodes[a],reuse_next),rc);
            reuse_next[0]=0;
        } else if(reuse_next[0]) {fputs("reuse-next requires a supported native constructor\n",stderr);return 100;}
        if((!strcmp(cmd,"free") || !strcmp(cmd,"free-root")) && retired_links_after_free()) {
            unsafe_snapshot=1;
            snapshot("boundary.retained-dangling-links",NULL,generic,rc,NULL);
            return 0;
        }
#ifdef NR_UNMODIFIED
        /* Free has no fresh nodes/tables to discover. The bounded link scan
         * above replaces discovery, preserving the same comparison visit cap. */
        if(strcmp(cmd,"free") && strcmp(cmd,"free-root"))discover_boundary((creating||refresh)?nodes[a]:NULL);
#endif
        if((creating||refresh) && a && a<4096) {
            bind_handle(a);output_handle=a;output_generation=nodes[a]?identity(nodes[a]):0;
            if(creating && nodes[a] && identities[identity(nodes[a])].operation==op && !identities[identity(nodes[a])].script)identities[identity(nodes[a])].script=a;
        }
        finish_table_reuse();
        command_snapshot(cmd,generic,rc);
        if(fixed && (rc || (creating && !nodes[a])))return 4;
    }
    if(ferror(stdin))return 6;
    if(reuse_target || reuse_reserved || reuse_next[0] || table_reuse_target || table_reuse_reserved || table_reuse_next)return 100;
    /* Each trace process owns its forest; avoid walking deliberately corrupt graphs. */
    return 0;
}
