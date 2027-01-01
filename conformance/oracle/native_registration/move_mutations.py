# SPDX-License-Identifier: BSD-3-Clause
"""Independent negative controls for move evidence, including matched peer errors."""
import copy
import os
from pathlib import Path

from drivers import native_run, comparison_driver
from identity import completion, validate, table_records
from producer_test import setup
from move_test import check
from protocol import encoded
from transport import replay_rows, read_script


def node(row, h):
    g = next(b['generation'] for b in row['bindings'] if b['handle'] == h)
    return row['nodes'][g-1]


def changes(case, rows, hooks, observed):
    def event(name, op, index=0):
        return [r for r in rows if r['event'] == name and r['operation'] == op][index]

    def patch(label, obj, **kwargs):
        old = obj.copy()
        obj.update(kwargs)
        yield label, rows
        obj.clear()
        obj.update(old)

    def omit(label, obj, key):
        value = obj.pop(key)
        yield label, rows
        obj[key] = value

    def inject(at, name):
        i = rows.index(at)
        extra = dict(at, event=name, rc=7)
        yield 'injection', rows[:i] + [extra] + rows[i:]

    if case.startswith('merge2-'):
        end = rows[-1]
        yield from patch('boundary', end, rc=7)
        yield from patch('setup', next(r for r in rows if r['event']=='detach-siblings'), rc=4)
        yield from patch('suffix', node(end, 21), next=0)
        yield from patch('value', node(end, 22), value=encoded('99'))
        yield from patch('owner', node(end, 21)['rb'][0], owner=node(end, 11)['generation'])
        yield from inject(end, 'lyds_merge_nodes2_front.before')
    elif case == 'cold-origin':
        # A matched change in all four replays must still fail the model.
        completed = event('attach', 10)
        empty, populated = node(completed, 12)['rb_slots']
        yield from patch('callback-origin', populated, origin=node(completed, 11)['generation'])
        yield from patch('swapped-empty-origin', empty, origin=populated['origin'])
    elif case == 'alone':
        end = rows[-1]
        yield from inject(rows[1], 'move.released')
        yield from inject(end, 'move.released')
        yield from patch('print-flags', node(end, 11), flags=128)
        yield from patch('print-value', node(end, 11), value=encoded('99'))
        yield from patch('print-log', end, logs=[dict(code=7, line=0, level=0)])
        yield from patch('print-error', end, diagnostics=[dict(code=7, context_generation=1)])
        singleton = event('attach', 6)
        edge = node(singleton, 12)['rb'][0]
        yield from patch('singleton-owner', edge, owner=node(singleton, 11)['generation'])
        yield from patch('singleton-colour', edge, color=2)
        yield from patch('unexpected-empty', node(event('attach', 7), 12),
                         metadata=[encoded('lyds_tree')], rb=[], rb_root=0, rb_stored_root=0)
        if hooks:
            obj = node(event('lyd_unlink_ignore_lyds.after', 6), 12)
            old = obj.copy()
            obj.update(metadata=[])
            for k in ('rb', 'rb_root', 'rb_stored_root'):
                del obj[k]
            yield 'lost-singleton', rows
            obj.update(old)
    elif case == 'descendant':
        yield from patch('destination', node(event('attach', 5), 2), flags=128)
        if hooks:
            yield from patch('source', node(event('lyd_unlink_ignore_lyds.after', 5), 1), flags=4)
    elif case == 'relocate':
        if observed:
            tables = [t for r in rows if r['operation'] >= 17 for _, t in table_records(r)
                      if t.get('identity') == 2]
            for t in tables: t['continuity'] = 'unknown'
            yield 'assurance', rows
            for t in tables: t['continuity'] = 'observed'
            yield from patch('unowned', rows[-1], table_count=4, tables=rows[-1]['tables']+[dict(identity=4, alive=True)])
            for label, mapping in [('retired', {36: 8, 37: 9}), ('survivor', {10: 10000})]:
                changed = []
                for r in rows:
                    if r['operation'] < 17: continue
                    for _, table in table_records(r):
                        for rec in table.get('chains', ()):
                            old = rec['occurrence']
                            if old in mapping:
                                changed.append((rec, old))
                                rec['occurrence'] = mapping[old]
                assert changed
                yield label, rows
                for rec, old in changed:
                    rec['occurrence'] = old
        if hooks:
            before = event('lyht_remove_with_resize_cb.before', 12)
            after = event('lyht_remove_with_resize_cb.after', 12)
            yield from patch('wrong-parent', before, table=node(before, 2)['table'])
            yield from patch('no-removal', after, table=before['table'], nodes=before['nodes'])
            yield from omit('missing-insert-table', event('lyd_insert_hash.after', 12), 'table')
            i = rows.index(event('lyht_resize.before', 12))+1
            yield 'resize-order', rows[:i]+rows[i+2:i+4]+rows[i:i+2]+rows[i+4:]
            yield 'resize-delta', rows[:i+1]+[dict(rows[i], event=rows[i+1]['event'])]+rows[i+2:]
    elif hooks and case == 'empty':
        yield from omit('missing-allocation', event('table.allocate', 10), 'table')
    elif hooks and case == 'single':
        r = event('lyds_move_meta.after', 10, 1)
        yield from patch('publication', node(r, 13), rb_stored_root=node(r, 22)['generation'])
    elif hooks and case in ('postorder', 'defined'):
        op = 11 if case == 'postorder' else 14
        yield 'no-detach', [r for r in rows if r['operation'] != op-1 or r['event'] == 'detach-siblings']
        r = event('lyd_unlink_ignore_lyds.after', op)
        i = rows.index(r)
        pair = copy.deepcopy(rows[i:i+2])
        for item in pair:
            node(item, 22)['prev'] = node(r, 22 if op == 11 else 21)['generation']
        yield 'tail', rows[:i]+pair+rows[i+2:]
        if op == 14:
            old = event('lyds_merge_nodes2_front.before', op)
            yield from patch('missing-front', node(event('lyds_merge_nodes2_among.before', op), 21),
                             rb=node(old, 21)['rb'])
        else:
            r = event('move.released', op)
            yield from patch('working-root', r, working_rb_root=node(r, 21)['generation'])
            yield from patch('output', r, output_handle=21, output_generation=node(r, 21)['generation'])
            old = node(event('move.nodes3', op), 21)
            yield from patch('surviving-release', node(r, 23), **{k: old[k] for k in ('metadata','rb','rb_root','rb_stored_root')})
            i = rows.index(r)+1
            delayed = copy.deepcopy(rows[i:i+4])
            for item in delayed:
                node(item, 12).update(node(r, 12))
            yield 'late-add', rows[:i]+delayed+rows[i+4:]
    elif hooks and case == 'cold':
        r = event('move.nodes1', 15)
        yield from patch('cold', node(r, 12), rb_root=0, rb_stored_root=0, rb=[])
    elif hooks and case == 'mixed':
        for name in ('move.nodes3', 'move.released'):
            r = event(name, 11)
            yield from patch(name, r, node_generation=node(r, 21)['generation'])


def verify():
    bad = []
    count = 0
    root = Path(__file__).parent / 'cases'
    for case in ('merge2-defined', 'merge2-successor', 'merge2-before', 'merge2-unsorted',
                 'alone', 'defined', 'postorder', 'descendant', 'relocate', 'single', 'empty', 'cold', 'cold-origin', 'mixed'):
        legacy = case.startswith('merge2-')
        script = read_script(root / (('' if legacy else 'move/') + case + '.calls'))
        for observed, driver in ((True, os.environ['YANG_NATIVE_REGISTRATION_DRIVER']), (False, comparison_driver())):
            for mode in ('--events', '--quiet'):
                hooks = observed and mode == '--events'
                opts = [mode] + (['--fixed-move'] if case == 'defined' else [])
                if case == 'descendant': opts.append('--read-schema')
                result = native_run(driver, instrumented=observed, options=opts, input=script.encode(), check=True)
                rows = replay_rows(result.stdout, observed)
                def accept(trace):
                    validate(script, trace, events=mode == '--events')
                    if not legacy:
                        check(case, trace, hooks, script)
                accept(rows)
                if case == 'defined':
                    rejected = native_run(driver, instrumented=observed, options=opts, input=(script+'dump\n').encode())
                    assert rejected.returncode == 4 and rejected.stdout == result.stdout

                    def prefix(trace):
                        completion(script, trace)
                        setup(script, trace)
                        validate(script, trace, events=mode == '--events')

                    prefix(rows)
                    mutations = [('prefix-print', [dict(r, json=encoded('{}')) if r['event']=='public.result' else r for r in rows])]
                    if hooks:
                        stripped = [r for r in rows if r['operation'] != 14 or r['event'] == 'attach']
                        assert len(stripped)+62 == len(rows)
                        mutations.append(('prefix-attach', stripped))
                    for label, mutant in mutations:
                        count += 1
                        try:
                            prefix(mutant)
                        except AssertionError:
                            continue
                        bad.append((case, label, observed, mode))
                for label, mutant in changes(case, rows, hooks, observed):
                    count += 1
                    try:
                        accept(mutant)
                    except AssertionError:
                        continue
                    bad.append((case, label, observed, mode))
    print('move mutation controls', count, 'accepted', len(bad))
    assert not bad, bad


if __name__ == '__main__':
    verify()
