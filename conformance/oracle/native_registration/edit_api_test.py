# SPDX-License-Identifier: BSD-3-Clause
"""Fixed native calls outside the published request language."""
from pathlib import Path
import tempfile

from cursor_work_test import ROOT, probe
from drivers import verify_driver
from transport import run


# No synthetic recovered addresses. All alternate destinations remain live.
# Use the existing schema, parser, drivers and bounded process transport.
CHECKS = r'''
static LY_ERR count_calls(const struct lyd_node *diff, struct lyd_node *data, void *arg)
{
    if (!diff || !data) return LY_EINT;
    ++*(unsigned *)arg;
    return LY_SUCCESS;
}
static int contract(const struct edit_case *c)
{
    struct lyd_node *a, *b, *diff = NULL, *result = NULL;
    struct ly_ht *ht;
    LY_ERR rc;
    if (!strcmp(c->name, "remote")) {
        if (edit_prepare(c) || edit_parse(5, C_DATA("\"ll\":[\"QQ==\"]"))) return 101;
        a = lyd_child(nodes[1]);
        if (lyd_merge_tree(&nodes[4], nodes[5], 0)) return 102;
        b = lyd_child(nodes[1]);
        return !b || b->next != a || lyd_parent(b) != nodes[1] ||
                strcmp(b->schema->name, "ll") || lyd_child(nodes[4])->prev->next ? 103 : 0;
    }
    if (!strcmp(c->name, "anchor")) {
        if (edit_parse(1,C_DATA("\"ll\":[\"QQ==\",\"Qg==\"]")) ||
                edit_parse(2,C_DATA("\"ll\":[\"Qg==\",\"QQ==\"]")) ||
                edit_parse(4,C_DATA("\"p\":\"P\",\"q\":\"Q\",\"ll\":[\"QQ==\",\"Qg==\"]")) ||
                lyd_diff_siblings(nodes[1], nodes[2], LYD_DIFF_META, &diff) || !diff) return 104;
        b = lyd_child(nodes[4])->prev;
        a = b->prev;
        ht = ((struct lyd_node_inner *)nodes[4])->children_ht;
        if (!ht || lyht_remove(ht, &a, schema_lookup_hash(a->schema))) return 105;
        if (lyd_diff_apply_all(&nodes[4],diff)) return 106;
        return lyd_child(nodes[4])->prev != b || a->next != b ? 107 : 0;
    }
    if (!strcmp(c->name, "position")) {
        if (edit_parse(1, C_DATA("\"u\":[\"a\"]")) ||
                lyd_diff_siblings(nodes[1], NULL, LYD_DIFF_META, &diff) || !diff) return 108;
        rc = lyd_diff_reverse_all(diff, &result);
        return rc == LY_EINVAL && !result ? 0 : 109;
    }
    if (!strcmp(c->name, "any")) {
        if (edit_parse(1, C_DATA("\"a\":{\"m:c\":{\"v\":[1,2]}}")) ||
                edit_parse(2, C_DATA("\"a\":{\"m:c\":{\"v\":[2,1]}}"))) return 110;
        a = lyd_child(nodes[1]); b = lyd_child(nodes[2]);
        return lyd_compare_single(a,b,0) || lyd_compare_single(b,a,0) ? 111 : 0;
    }
    if (edit_parse(1, c->first) || edit_parse(2, c->second) ||
            lyd_diff_siblings(nodes[1], nodes[2], LYD_DIFF_META, &diff) || !diff) return 112;
    if (!strcmp(c->name, "metadata")) {
        if (edit_parse(4, C_DATA("\"l\":[{\"k\":\"A\"},{\"k\":\"B\",\"@k\":{\"m:tag\":\"other\"}}]"))) return 113;
        b = lyd_child(nodes[4])->next;
        rc = lyd_diff_apply_all(&nodes[4],diff);
        return rc == LY_EINT && lyd_child(nodes[4]) == b ? 0 : 114;
    }
    if (edit_parse(4, !strcmp(c->name, "value") ? c->second : C_DATA(""))) return 115;
    unsigned calls = 0;
    rc = lyd_diff_apply_module(&nodes[4],diff,NULL,count_calls,&calls);
    return rc == LY_EINVAL && calls == 1 ? 0 : 116;
}
'''


def verify_calls():
    header = (ROOT / 'edits.h').read_text()
    start = 'static int edit_replay(void)'
    command = '        LY_ERR rc = op == 1 ? edit_prepare(c)'
    assert header.count(start) == header.count(command) == 1
    header = header.replace(start, CHECKS + start).replace(command, '        return contract(c);\n' + command)
    source = (ROOT / 'driver.c').read_text().replace('#include "edits.h"', header)
    with tempfile.TemporaryDirectory(dir=ROOT/'.build') as temp:
        for plain in (False, True):
            binary = probe(Path(temp), 'contracts', source, plain)
            verify_driver(binary, not plain)
            for mode in ('--quiet','--events'):
                for case in ('remote','anchor','position','any','value','defaults','metadata'):
                    result = run([binary, mode, '--edits'],input=case+'\n')
                    assert not result.returncode, (case,plain,mode,result.returncode,result.stderr)
