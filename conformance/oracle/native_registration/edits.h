/* SPDX-License-Identifier: BSD-3-Clause */
/* Finite merge and diff controls. Included only by the test driver.
 * The request selects a complete, immutable pair of inputs. No arbitrary
 * annotations, callbacks, node references or option bits reach libyang. */
#include "diff.h"

static const char edit_schema[] =
    "module m {yang-version 1.1;namespace urn:m;prefix m;"
    "import ietf-yang-metadata {prefix md;}md:annotation tag {type string;}"
    "container c {presence yes;"
    "leaf p {type string;}leaf q {type string;}leaf r {type string;}leaf s {type string;}"
    "list l {key k;ordered-by user;leaf k {type string;}leaf x {type string;}"
    "leaf y {type string;}leaf z {type string;}}"
    "leaf-list ll {type binary;ordered-by user;}"
    "leaf-list u {type string;config false;ordered-by user;}"
    "list n {config false;leaf x {type string;}}"
    "anydata a;leaf-list v {type uint32;}}}";

struct edit_case {
    const char *name, *action, *first, *second;
    unsigned stop;
};
#define C_DATA(body) "{\"m:c\":{" body "}}"
#define FOUR "\"p\":\"P\",\"q\":\"Q\",\"r\":\"R\",\"s\":\"S\""
#define PAIR "\"l\":[{\"k\":\"K\",\"x\":\"1\"},{\"k\":\"K\",\"x\":\"2\"}]"
#define MANY "\"@\":{\"m:tag\":\"T\"}," FOUR ",\"u\":[\"a\",\"b\",\"c\"]"
#define ORDER "\"ll\":[\"QQ==\",\"Qg==\",\"Qw==\",\"RA==\",\"RQ==\",\"Rg==\",\"SA==\"]"
static const struct edit_case edit_cases[] = {
    {"linear", "collect", C_DATA(PAIR), C_DATA(""), 0},
    {"indexed", "collect", C_DATA(FOUR "," PAIR), C_DATA(""), 0},
    {"state", "collect", C_DATA(FOUR ",\"u\":[\"a\",\"b\",\"a\"]"), C_DATA(""), 0},
    {"keyless", "collect", C_DATA(FOUR ",\"n\":[{\"x\":\"a\"},{\"x\":\"b\"},{\"x\":\"a\"}]"), C_DATA(""), 0},
    {"pending", "merge", C_DATA("\"p\":\"old\",\"q\":\"Q\""), C_DATA(FOUR "," PAIR), 0},
    {"nested", "merge", C_DATA(FOUR "," PAIR), C_DATA("\"l\":[{\"k\":\"K\",\"x\":\"3\"},{\"k\":\"K\",\"x\":\"4\"}]"), 0},
    {"any", "merge", C_DATA("\"a\":{\"m:c\":{\"p\":\"old\"}}"), C_DATA("\"a\":{\"m:c\":{" FOUR "}}"), 0},
    {"parent", "apply", NULL, C_DATA(MANY), 1},
    {"child", "apply", NULL, C_DATA(MANY), 3},
    {"create", "apply", NULL, C_DATA(MANY), 0},
    {"keys", "apply", C_DATA(""), C_DATA("\"l\":[{\"k\":\"K\",\"x\":\"1\",\"y\":\"2\",\"z\":\"3\"}]"), 2},
    {"payload", "apply", C_DATA(""), C_DATA("\"a\":{\"m:c\":{" FOUR "}}"), 0},
    {"delete", "apply", C_DATA(FOUR), C_DATA("\"p\":\"new\",\"q\":\"Q\",\"s\":\"S\""), 0},
    {"anchor", "apply", C_DATA(ORDER), C_DATA("\"ll\":[\"Qw==\",\"QQ==\",\"Rw==\",\"Qg==\",\"RA==\",\"RQ==\",\"Rg==\",\"SA==\"]"), 0},
    {"position", "apply", C_DATA("\"u\":[\"a\",\"b\"]"), C_DATA("\"u\":[\"a\",\"b\",\"c\"]"), 0},
    {"remote", "apply", C_DATA("\"u\":[\"a\",\"b\"]"), C_DATA("\"u\":[\"a\",\"b\",\"c\"]"), 0},
    {"partial", "apply", C_DATA("\"ll\":[\"QQ==\"]"), C_DATA("\"ll\":[\"QQ==\",\"Qg==\"]"), 0},
    {"ancestor", "add", NULL, C_DATA(FOUR ",\"l\":[{\"k\":\"K\",\"x\":\"1\",\"y\":\"2\"}]"), 0},
    {"generate", "generate", C_DATA("\"l\":[{\"k\":\"K\",\"x\":\"0\"}]"), C_DATA(FOUR ",\"l\":[{\"k\":\"K\",\"x\":\"1\"}]"), 0},
    {"metadata", "generate", C_DATA("\"l\":[{\"k\":\"A\"},{\"k\":\"B\",\"@k\":{\"m:tag\":\"old\"}}]"),
        C_DATA("\"l\":[{\"k\":\"B\",\"@k\":{\"m:tag\":\"new\"}},{\"k\":\"A\"}]"), 0},
    {"same", "generate", C_DATA(FOUR), C_DATA(FOUR), 0},
    {"compose", "compose", NULL, C_DATA(FOUR), 0},
    {"reverse", "reverse", C_DATA(""), C_DATA(ORDER), 0},
    {"collision", "reverse", C_DATA(""), C_DATA("\"ll\":[\"Qg==\",\"KpfzBg==\",\"QQ==\",\"Qw==\",\"RA==\",\"RQ==\",\"SA==\"]"), 0},
    {"value", "reverse", C_DATA("\"p\":\"old\""), C_DATA("\"p\":\"new\""), 0},
    {"defaults", "reverse", C_DATA("\"p\":\"old\""), C_DATA("\"p\":\"new\""), 0},
    {"empty", "apply", C_DATA("\"ll\":[\"\"]"), C_DATA("\"ll\":[\"\",\"QQ==\"]"), 0},
    {"stationary", "generate", C_DATA("\"l\":[{\"k\":\"B\",\"@k\":{\"m:tag\":\"old\"}}]"),
        C_DATA("\"l\":[{\"k\":\"B\",\"@k\":{\"m:tag\":\"new\"}}]"), 0},
    {"tag", "generate", C_DATA(""), C_DATA("\"@\":{\"m:tag\":\"T\"}"), 0},
    {"keycopy", "merge", C_DATA(""), C_DATA("\"l\":[{\"k\":\"K\",\"@k\":{\"m:tag\":\"T\"}}]"), 0},
    {"keylesscopy", "merge", C_DATA(FOUR), C_DATA("\"n\":[{\"x\":\"a\"}]"), 0},
    {"keylessdrop", "compose", NULL, C_DATA("\"n\":[{\"x\":\"a\"}]"), 0},
    {"sorted", "merge", C_DATA("\"v\":[1,4]"), C_DATA("\"v\":[2,2,3]"), 0}
};

static void edit_discover(struct lyd_node *root)
{
#ifdef NR_UNMODIFIED
    discover_boundary(root);
#else
    (void)root;
#endif
}

static void edit_bind(unsigned h)
{
    if (!nodes[h]) return;
    edit_discover(nodes[h]);
    bind_handle(h);
    identities[identity(nodes[h])].script = h;
}

static LY_ERR edit_parse(unsigned h, const char *json)
{
    if (!json) return LY_SUCCESS;
    pending_script = h;
    LY_ERR rc = lyd_parse_data_mem(ctx, json, LYD_JSON, LYD_PARSE_ONLY | LYD_PARSE_STRICT | LYD_PARSE_ORDERED, 0, &nodes[h]);
    if (rc || !nodes[h]) return rc ? rc : LY_EINT;
    edit_bind(h);
    return LY_SUCCESS;
}

/* 1 and 2 are the inputs, 3 is the generated change, 4 is an optional
 * second change or alternate destination. 5 owns an independent result. */
static LY_ERR edit_prepare(const struct edit_case *c)
{
    LY_ERR rc = edit_parse(1, c->first);
    if (!rc) rc = edit_parse(2, c->second);
    if (rc || !strcmp(c->action,"collect") || !strcmp(c->action,"merge") ||
            !strcmp(c->action,"add") || !strcmp(c->action,"generate")) return rc;
    pending_script = 3;
    uint16_t options = LYD_DIFF_META;
    if (!strcmp(c->name,"defaults")) {
        struct lyd_node *p = lyd_child(nodes[1]);
        if (!p) return LY_EINT;
        p->flags |= LYD_DEFAULT;
        options |= LYD_DIFF_DEFAULTS;
    }
    rc = lyd_diff_siblings(nodes[1], nodes[2], options, &nodes[3]);
    if (rc || !nodes[3]) return rc ? rc : LY_EINT;
    edit_bind(3);
    if (!strcmp(c->action,"compose")) {
        pending_script = 4;
        rc = lyd_diff_siblings(nodes[2], NULL, LYD_DIFF_META, &nodes[4]);
        if (!rc && nodes[4]) edit_bind(4);
        else if (!rc) return LY_EINT;
    } else if (!strcmp(c->name,"partial")) {
        rc = edit_parse(4, C_DATA("\"p\":\"P\",\"q\":\"Q\",\"ll\":[\"KpfzBg==\",\"QQ==\"]"));
    } else if (!strcmp(c->name,"remote")) {
        /* Synthetic retained schema occurrence, no stale addresses. */
        rc = edit_parse(4, C_DATA(FOUR));
        if (rc) return rc;
        struct ly_ht *ht = ((struct lyd_node_inner *)nodes[4])->children_ht;
        struct lyd_node *leader = lyd_child(nodes[1]);
        if (!ht || !leader || !leader->next) return LY_EINT;
        rc = lyht_insert(ht, &leader, schema_lookup_hash(leader->schema), NULL);
    }
    return rc;
}

static LY_ERR edit_callback(const struct lyd_node *diff, struct lyd_node *data, void *arg)
{
    unsigned *stop = arg;
    LY_ERR rc = *stop && !--*stop ? LY_EINVAL : LY_SUCCESS;
    edit_discover(data);
    snapshot("edit.callback", data, NULL, rc, diff);
    return rc;
}

static LY_ERR edit_collect(void)
{
    struct lyd_node *first = lyd_child(nodes[1]);
    if (!first) return LY_EINT;
    struct lyd_node *target = first->prev;
    struct ly_set *set = NULL;
    LY_ERR rc = lyd_find_sibling_dup_inst_set(first, target, &set);
    if (!rc && (!set || set->count != 2)) rc = LY_EINT;
    struct ly_ht *cache = NULL;
    if (!rc) {
        for (unsigned i = 0; i < set->count; ++i)
            snapshot("edit.member", set->dnodes[i], NULL, 0, target);
        for (unsigned i = 0; i < 3; ++i) {
            struct lyd_node *x = set->dnodes[0];
            rc = lyd_dup_inst_next(&x, &cache);
            if (rc) break;
            snapshot("edit.used", x, NULL, 0, set->dnodes[0]);
            if (i) continue;
            if (x != set->dnodes[0]) {rc = LY_EINT; break;}
            if (x->schema->nodetype == LYS_LIST) {
                struct lyd_node *value = lyd_child_no_keys(x);
                if (!value) {rc = LY_EINT; break;}
                rc = lyd_change_term(value, "changed");
                if (rc) break;
            }
            rc = lyd_insert_child(nodes[2], x);
            if (rc) break;
        }
    }
    lyd_dup_inst_free(cache);
    ly_set_free(set, NULL);
    return rc;
}

static LY_ERR edit_action(const struct edit_case *c, struct lyd_node **result)
{
    LY_ERR rc;
    unsigned stop = c->stop;
    unsigned dst = 1;
    pending_script = 1;
    if (!strcmp(c->action,"collect")) {
        rc = edit_collect();
    } else if (!strcmp(c->action,"merge")) {
        rc = lyd_merge_tree(&nodes[1], nodes[2], 0);
    } else if (!strcmp(c->action,"apply")) {
        if (nodes[4]) dst = 4;
        pending_script = dst;
        rc = lyd_diff_apply_module(&nodes[dst], nodes[3], NULL, edit_callback, &stop);
        if (!c->first) edit_bind(dst);
    } else if (!strcmp(c->action,"compose")) {
        pending_script = dst = 3;
        rc = lyd_diff_merge_all(&nodes[3], nodes[4], 0);
        bind_handle(3);
    } else {
        pending_script = dst = 5;
        if (!strcmp(c->action,"generate")) {
            rc = lyd_diff_siblings(nodes[1], nodes[2], LYD_DIFF_META, &nodes[5]);
        } else if (!strcmp(c->action,"add")) {
            struct lyd_node *list = lyd_child(nodes[2]);
            if (!list) return LY_EINT;
            list = list->prev;
            if (list->schema->nodetype != LYS_LIST) return LY_EINT;
            rc = LY_SUCCESS;
            unsigned visits = 0;
            for (struct lyd_node *x = lyd_child_no_keys(list); x && !rc; x = x->next) {
                if (++visits > 4096) return LY_EINT;
                rc = lyd_diff_add(x, LYD_DIFF_OP_CREATE, NULL, NULL, NULL, NULL, NULL, NULL, NULL, &nodes[5], NULL);
            }
        } else {
            rc = lyd_diff_reverse_all(nodes[3], &nodes[5]);
        }
        if (!rc) edit_bind(dst);
    }
    *result = nodes[dst];
    edit_discover(*result);
    output_handle = dst;
    output_generation = *result ? identity(*result) : 0;
    return rc;
}

static LY_ERR edit_probe(struct lyd_node *root)
{
    struct lyd_node *first = lyd_child(root), *winner = NULL;
    if (first) {
        LY_ERR rc = lyd_find_sibling_schema(first, first->prev->schema, &winner);
        if (rc && rc != LY_ENOTFOUND) return rc;
        snapshot("edit.lookup", winner, NULL, rc, first->prev);
    }
    return print_result(root);
}

static int edit_replay(void)
{
    const struct edit_case *c = NULL;
    struct lyd_node *result = NULL;
    char line[1024];
    while (read_request_line(line, sizeof line)) {
        producer_visits = 0;
        if (!op) {
            for (size_t i = 0; i < sizeof edit_cases / sizeof *edit_cases; ++i) {
                ++producer_visits;
                if (!strcmp(line, edit_cases[i].name)) {c = &edit_cases[i]; break;}
            }
            if (!c) return 4;
        } else {
            ++producer_visits;
            if (op > 2 || strcmp(line, op == 1 ? c->action : "probe")) return 4;
        }
        cJSON_Delete(request_arguments);
        request_arguments = cJSON_CreateArray();
        if (!request_arguments) exit(91);
        request_argument(line);
        ++op;
        ordinal = pending_script = output_handle = output_generation = 0;
        ly_err_clean(ctx,NULL);
        cJSON_Delete(log_messages);
        log_messages = NULL;
        observe_read = events && op == 2 && !strcmp(c->action,"collect");
        LY_ERR rc = op == 1 ? edit_prepare(c) : op == 2 ? edit_action(c, &result) : edit_probe(result);
        command_snapshot(op == 1 ? "edit.prepare" : op == 2 ? "edit.action" : "edit.probe", NULL, rc);
        if (op == 2 && (c->stop || !strcmp(c->name,"partial"))) {
            if (rc != LY_EINVAL) return 5;
        } else if (rc) return 5;
    }
    return ferror(stdin) ? 6 : 0;
}
