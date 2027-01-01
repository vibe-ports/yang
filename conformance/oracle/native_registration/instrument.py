# SPDX-License-Identifier: BSD-3-Clause
"""Apply narrowly scoped observational hooks to an isolated pinned source copy.

Every replacement is required to match once; no algorithm is copied or replaced.
"""
import pathlib
import re
import sys

root = pathlib.Path(sys.argv[1])


def replace(path, old, new, count=1):
    assert path.read_text().count(old) == count, (path, old)
    path.write_text(path.read_text().replace(old, new))


def wrap(file, name, node="NULL", table="NULL", args="", void=False, source="NULL"):
    path = root / "src" / file
    text = path.read_text()
    pattern = r"(?m)^(?P<prefix>(?:static |LIBYANG_API_DEF )?(?:LY_ERR|void))\n" + name + r"(?P<params>\([^;]*?\))\n\{"
    match = re.search(pattern, text)
    assert match, name
    start = match.end() - 1
    # Skip comments and literals when finding the closing function brace.
    token = re.compile(r'/\*.*?\*/|//[^\n]*|"(?:\\.|[^"\\])*"|\'(?:\\.|[^\'\\])*\'|[{}]', re.S)
    depth = 0
    end = None
    for t in token.finditer(text, start):
        if t.group() == "{":
            depth += 1
        elif t.group() == "}":
            depth -= 1
            if depth == 0:
                end = t.end()
                break
    assert end
    signature = match.group("prefix") + "\n" + name + match.group("params")
    impl = text[match.start():end].replace(name + "(", name + "_nr_impl(", 1)
    call = name + "_nr_impl(" + args + ")"
    body = (call + ";\n" if void else "LY_ERR nr_rc = " + call + ";\n")
    body += '    nr_event("' + name + '.after", ' + node + ", " + table + ", " + ("0" if void else "nr_rc") + ", " + source + ");\n"
    if not void:
        body += "    return nr_rc;\n"
    wrapper = signature + '\n{\n    nr_event("' + name + '.before", ' + node + ", " + table + ", 0, " + source + ");\n    " + body + "}\n"
    text = text[:match.start()] + impl + "\n\n" + wrapper + text[end:]
    if '#include "native_observer.h"' not in text:
        text = '#include "native_observer.h"\n' + text
    path.write_text(text)


wrap("tree_data_hash.c", "lyd_insert_hash", "node", args="node")
wrap("tree_data_hash.c", "lyd_unlink_hash", "node", args="node", void=True)
wrap("tree_data_hash.c", "lyd_insert_hash_add", "node", "ht", "ht, node, empty_ht")
wrap("hash_table.c", "lyht_resize", table="ht", args="ht, operation, check")
wrap("hash_table.c", "_lyht_insert_with_resize_cb", table="ht", args="ht, val_p, hash, resize_val_equal, match_p, check")
wrap("hash_table.c", "lyht_remove_with_resize_cb", table="ht", args="ht, val_p, hash, resize_val_equal")
wrap("hash_table.c", "lyht_find_next_with_collision_cb", table="ht", args="ht, val_p, hash, val_equal, match_p")
wrap("tree_data.c", "lyd_insert_after_node", "node", args="first_sibling_p, sibling, node", void=True, source="sibling")
wrap("tree_data.c", "lyd_insert_before_node", "node", args="sibling, node", void=True, source="sibling")
wrap("tree_data.c", "lyd_unlink_ignore_lyds", "node", args="first_sibling_p, node", void=True)
wrap("tree_data.c", "lyd_insert_only_child", "node", args="parent, node", void=True, source="parent")
wrap("tree_data.c", "lyd_insert_node_last", "node", args="parent, first_sibling, node", void=True, source="parent")
wrap("tree_data_sorted.c", "lyds_move_meta", "dst", args="dst, meta", void=True)
wrap("tree_data_sorted.c", "lyds_merge_nodes2_front", "*leader_dst", args="leader_dst, first_src, leader_src, rbt_src, dst_iter, next_p")
wrap("tree_data_sorted.c", "lyds_merge_nodes2_among", "*leader_dst", args="first_dst, leader_dst, first_src, rbt_src, dst_iter, next_p")
wrap("tree_data_sorted.c", "lyds_merge_nodes2_back", args="first_dst, first_src, dst_iter, next_p", void=True)
wrap("validation.c", "lyd_validate_duplicates", "node", args="first, node, val_opts")
path = root / "src/hash_table.c"
replace(path, "    return ht;\n}\n\nLIBYANG_API_DEF lyht_value_equal_cb", '    nr_event("table.allocate", NULL, ht, 0, NULL);\n    return ht;\n}\n\nLIBYANG_API_DEF lyht_value_equal_cb')
replace(path, "    ++ht->used;", "    nr_occurrence(ht, rec_idx, val_p, hash, 1);\n    ++ht->used;")
replace(path, "    rec->next = ht->first_free_rec;", "    nr_occurrence(ht, rec_idx, NULL, hash, 0);\n    rec->next = ht->first_free_rec;")
replace(path, "lyht_free(struct ly_ht *ht, void (*val_free)(void *val_p))\n{", 'lyht_free(struct ly_ht *ht, void (*val_free)(void *val_p))\n{\n    if (ht) nr_event("table.retire", NULL, ht, 0, NULL);')
path = root / "src/tree_data_free.c"
replace(path, "    assert(node);\n\n    if (!node->schema)", '    assert(node);\n    nr_event("node.retiring", node, NULL, 0, NULL);\n\n    if (!node->schema)')
replace(path, "    free(node);\n}", '    nr_event("node.free", node, NULL, 0, NULL);\n    free(node);\n}')
path.write_text('#include "native_observer.h"\n' + path.read_text())
path = root / "src/tree_data.c"
# Successful construction, including a target that will miss without a comparison.
replace(path, "        rc = lyd_find_sibling_first(siblings, target, match);",
        '        nr_event("read.target", target, NULL, 0, NULL);\n        rc = lyd_find_sibling_first(siblings, target, match);')
replace(path, "lyd_compare_single(const struct lyd_node *node1, const struct lyd_node *node2, uint32_t options)\n{", 'lyd_compare_single(const struct lyd_node *node1, const struct lyd_node *node2, uint32_t options)\n{\n    nr_event("read.compare", node1, NULL, options, node2);')
replace(path, "    if (sibling->next) {\n        /* sibling had a succeeding node */", "    nr_remote(first_sibling_p ? *first_sibling_p : NULL, sibling, node);\n    if (sibling->next) {\n        /* sibling had a succeeding node */")
replace(path, "sizeof(struct lyd_node *), lyd_hash_table_val_equal, NULL, 1);\n            }\n\n            /* duplicate all the children */", 'sizeof(struct lyd_node *), lyd_hash_table_val_equal, NULL, 1);\n            }\n            nr_event("dup.table.initialized", dup, ((struct lyd_node_inner *)dup)->children_ht, 0, node);\n\n            /* duplicate all the children */')
replace(path, "    if (options & LYD_DUP_WITH_FLAGS) {", '    nr_event("node.dup.allocate", dup, NULL, 0, node);\n    if (options & LYD_DUP_WITH_FLAGS) {')
replace(path, "            free(dup);", '            nr_event("node.free", dup, NULL, rc, NULL);\n            free(dup);')
replace(path, "            rc = ly_dup_prefix_data(trg_ctx, opaq->format, orig->val_prefix_data, &opaq->val_prefix_data);", '            nr_event("prefix.copy.before", dup, NULL, 0, node);\n            rc = ly_dup_prefix_data(trg_ctx, opaq->format, orig->val_prefix_data, &opaq->val_prefix_data);\n            nr_event("prefix.copy.after", dup, NULL, rc, node);')
replace(path, "            if (lyd_compare_single(sibling_src, match_trg, 0)) {",
        """            const uint32_t nr_options = 0;
            LY_ERR nr_rc = lyd_compare_single(sibling_src, match_trg, nr_options);
            nr_event("prefix.compare", sibling_src, &nr_options, nr_rc, match_trg);
            if (nr_rc) {""")
replace(path, "                lydict_remove(LYD_CTX(opaq_trg), opaq_trg->value);", '                nr_event("prefix.replace.before", match_trg, NULL, 0, sibling_src);\n                lydict_remove(LYD_CTX(opaq_trg), opaq_trg->value);')
replace(path, "                        &opaq_trg->val_prefix_data);", '                        &opaq_trg->val_prefix_data);\n                nr_event("prefix.replace.after", match_trg, NULL, 0, sibling_src);')
path = root / "src/tree_data_new.c"
replace(path, "    term->schema = schema;\n    term->prev = &term->node;\n    term->flags = LYD_NEW;", '    nr_event("node.allocate", &term->node, NULL, 0, NULL);\n    term->schema = schema;\n    term->prev = &term->node;\n    term->flags = LYD_NEW;', count=2)
replace(path, "    LY_CHECK_ERR_RET(ret, free(term), ret);", '    LY_CHECK_ERR_RET(ret, nr_event("node.free", &term->node, NULL, ret, NULL); free(term), ret);')
replace(path, "    in->schema = schema;", '    nr_event("node.allocate", &in->node, NULL, 0, NULL);\n    in->schema = schema;')
replace(path, "    any->schema = schema;", '    nr_event("node.allocate", &any->node, NULL, 0, NULL);\n    any->schema = schema;')
replace(path, "    opaq->prev = &opaq->node;", '    nr_event("node.allocate", &opaq->node, NULL, 0, NULL);\n    opaq->prev = &opaq->node;')
replace(path, "        LY_CHECK_ERR_RET(r, free(term), r);", '        LY_CHECK_ERR_RET(r, nr_event("node.free", &term->node, NULL, r, NULL); free(term), r);')
path.write_text('#include "native_observer.h"\n' + path.read_text())
path = root / "src/tree_data_sorted.c"
replace(path, "    begin = rb_next(dst_iter);\n    LY_CHECK_RET(!begin,; );", '    begin = rb_next(dst_iter);\n    if (!begin) nr_event("merge2.back.no-successor", RBN_DNODE(dst_iter), NULL, 0, NULL);\n    LY_CHECK_RET(!begin,; );')
replace(path, "        ret = rb_insert(node->next, rbt_src, &rbn);", '        if (node->next->schema != schema) nr_event("merge2.among.successor-schema", node->next, NULL, 0, node);\n        ret = rb_insert(node->next, rbt_src, &rbn);')

# Observe the evolving local RB root separately from the metadata pointer.
replace(path, "    ret = rb_insert(*leader_dst, rbt_src, dst_iter);", "    ret = rb_insert(*leader_dst, rbt_src, dst_iter);\n    nr_working_rb(*rbt_src);")
replace(path, "        ret = rb_insert(node->next, rbt_src, &rbn);", "        ret = rb_insert(node->next, rbt_src, &rbn);\n        nr_working_rb(*rbt_src);")
replace(path, "        for (iter = rb_next(rbn_prev); iter != rbn; iter = rb_next(iter)) {", "        for (iter = rb_next(rbn_prev); iter != rbn; iter = rb_next(iter)) {\n            if (!iter) nr_event(\"merge2.among.exhausted-forward\", node, NULL, 0, RBN_DNODE(rbn));")
replace(path, "cleanup:\n    RBT_SET(root_meta_src, rbt_src);", "cleanup:\n    RBT_SET(root_meta_src, rbt_src);\n    nr_working_rb(NULL);")

# G4. Limit hash observations to the two producer sites. Constructors also
# compute initial hashes before a node is safe to inspect. Never take a
# snapshot while a terminal has released its old value but lacks a new one.
path = root / "src/tree_data.c"
replace(path, "        lyd_hash(parent);\n\n        /* now we can insert",
        '        nr_event("producer.hash.before", parent, NULL, 0, node);\n'
        '        lyd_hash(parent);\n'
        '        nr_event("producer.hash.after", parent, NULL, 0, node);\n\n        /* now we can insert')
replace(path, "        lyds_unlink(&leader, node);",
        '        nr_event("producer.rb.select", node, NULL, 0, leader);\n        lyds_unlink(&leader, node);')
path = root / "src/tree_data_new.c"
release = "        realtype_plg->free(LYD_CTX(term), &term->value);"
replace(path, release, '        nr_event("producer.value.before", term, NULL, 0, NULL);\n' + release, count=3)
leaf = "        /* leaf that is not a key, its value is not used for its hash so it does not change */"
replace(path, leaf, '        if (!rc) nr_event("producer.value.after", term, NULL, 0, NULL);\n' + leaf)
replace(path, "        lyd_hash(target);",
        '        if (!rc) nr_event("producer.value.after", term, NULL, 0, NULL);\n'
        '        nr_event("producer.hash.before", target, NULL, 0, term);\n'
        '        lyd_hash(target);\n'
        '        nr_event("producer.hash.after", target, NULL, 0, term);', count=2)

# G6. Observe the final inner hash separately from key completion. The
# clear boundary is before any parse, adoption or sibling duplication.
path = root / "src/tree_data.c"
replace(path, "        lyd_hash(dup);", '        lyd_hash(dup);\n        nr_event("dup.hash.final", dup, NULL, 0, node);')
path = root / "src/tree_data_new.c"
replace(path, "    t->value = NULL;\n\n    if (!child && !value)",
        '    t->value = NULL;\n    nr_event("any.cleared", trg, &(struct nr_any_args){value, hints}, 0, child);\n\n    if (!child && !value)')
replace(path, "            t->child = (struct lyd_node *)child;",
        '            nr_event("any.adopt", trg, NULL, 0, child);\n            t->child = (struct lyd_node *)child;')

# G7. Observe the actual merge branches and the source metadata lifetime.
# Neither the native iterator nor the metadata being freed is dereferenced
# by the observer. The source data nodes remain live across both snapshots.
path = root / "src/tree_data_sorted.c"
start = "    schema = leader_src->schema;\n    for (iter = leader_src;"
replace(path, start, '    nr_event("move.nodes1", leader_src, NULL, 0, *leader_dst);\n' + start)
release = "    RBT_SET(root_meta_src, NULL);\n    lyd_free_meta_single(root_meta_src);"
replace(path, release,
        '    const struct lyd_node *nr_owner = root_meta_src->parent;\n'
        '    nr_event("move.nodes3", nr_owner, NULL, 0, *leader_dst);\n' + release +
        '\n    nr_event("move.released", nr_owner, NULL, 0, *leader_dst);')

# G8 and G9. Capture native choices with the arguments still alive. Do
# not repeat a lookup or infer an earlier match from the final links.
path = root / "src/tree_data.c"
mark = "    if (match_trg) {\n        /* call callback */"
replace(path, mark, '    nr_event("edit.merge", match_trg, NULL, first_inst, sibling_src);\n' + mark)
path = root / "src/diff.c"
path.write_text('#include "native_observer.h"\n' + path.read_text())
mark = "        *node = iter;"
replace(path, mark, mark + '\n            nr_event("edit.run", iter, NULL, 0, first);')
mark = "    if (*match && ((*match)->flags & LYD_DEFAULT) && !defaults) {"
replace(path, mark, '    nr_event("edit.match", *match, NULL, 0, target);\n' + mark)
mark = "        LY_CHECK_RET(lyd_diff_node_metadata_r(first, second, keys_only, diff_node));"
replace(path, mark, '        nr_event("edit.metadata", first, NULL, keys_only, second);\n' + mark)
mark = "            if (!r) {\n                LY_CHECK_RET(lyd_diff_change_op(child, cur_op));"
replace(path, mark, '            nr_event("edit.presence", child, NULL, r, src_diff);\n' + mark)
mark = "        /* use the last as the anchor, becomes the first node */\n        anchor = (*nodes_p)[u];"
replace(path, mark, mark + '\n        nr_event("edit.reverse", anchor, NULL, 0, NULL);')
