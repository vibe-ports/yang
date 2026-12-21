# SPDX-License-Identifier: BSD-3-Clause
"""Independent, single-discrepancy controls against the live producer streams."""
from copy import deepcopy
from identity import validate, requests, request_evidence
from protocol import COMMANDS


def mutations(case, script, original):
    def edit(op, event, change):
        rows = list(original)
        index = max(i for i, r in enumerate(rows) if r['operation'] == op and r['event'] == event)
        rows[index] = deepcopy(rows[index])
        change(rows[index])
        assert rows[index] != original[index], (case, event, 'ineffective substitution')
        return script, rows

    def node(op, event, g, **changes):
        return edit(op, event, lambda r: r['nodes'][g-1].update(changes))

    def request(op, arg, new):
        fields = requests(script)
        fields[op-1][arg] = new
        return '\n'.join(' '.join(f) for f in fields), [
            dict(r, request=request_evidence(fields[op-1])) if r['operation'] == op else r for r in original]

    if case == 'repeat-before':
        # A consistent sibling chain can still put the new key after x.
        def append_key(row):
            owner, first, leaf, repeated = row['nodes'][9:13]
            owner['tail'] = 13
            first.update(prev=13, next=12)
            leaf.update(prev=11, next=13)
            repeated.update(prev=12, next=0)
        yield edit(9, 'repeat-key', append_key)
    if case == 'repeat':
        for src in (10, 11):
            yield script, [dict(r, source_generation=src) if r['operation'] == 8 and
                           r['event'].startswith('producer.hash.') else r for r in original]
        for field in (dict(source=11), dict(creation_ordinal=97)):
            rows = deepcopy(original)
            for r in rows:
                if len(r.get('nodes', [])) >= 12: r['nodes'][11].update(field)
            yield script, rows
        yield edit(8, 'lyd_insert_hash_add.after', lambda r: r.update(rc=0))
        yield edit(8, 'lyd_insert_hash.after', lambda r: r.update(logs=[], diagnostics=[]))
        yield node(8, 'repeat-key', 10, first=12)
        yield node(8, 'repeat-key', 12, value='41')
        yield request(8, 4, '\udcff')
    if case == 'keys':
        yield request(8, 4, '\udcff')
        yield edit(9, 'term', lambda r: r['nodes'][9]['table'].update(free_chain=[]))
        yield edit(9, 'term', lambda r: r['nodes'][9]['table']['chains'][0].update(bucket=101))
        yield edit(6, 'producer.hash.after', lambda r: r.update(event='producer.hash.before'))
    if case == 'anchor':
        yield edit(4, 'lyd_insert_before_node.after', lambda r: r.update(event='lyd_insert_after_node.after'))
    if case == 'value':
        yield node(8, 'lyd_unlink_hash.before', 8, value='51673d3d')
        yield node(8, 'producer.hash.before', 8, value='51513d3d')
        yield request(6, 1, '3')
        yield edit(11, 'read.schema', lambda r: r.update(schema_hash=2038338788, winner=9))
        yield node(6, 'change', 7, value='50')
        rows = list(original)
        i = next(i for i, r in enumerate(rows) if r['event'] == 'producer.value.after')
        rows[i:i+2] = reversed(rows[i:i+2])
        yield script, rows
    if case == 'key-change':
        yield node(9, 'producer.hash.before', 8, value='ff')
        yield node(9, 'producer.value.after', 7, hash=212927027)
        yield node(14, 'change', 15, value='43')
    if case == 'path':
        yield request(8, 3, 'nested/other')
        yield node(8, 'new-path', 13, parent=0)
        yield node(8, 'new-path', 13, value='')
        yield node(9, 'new-path', 13, value='3433')
        yield edit(6, 'lyd_unlink_hash.before', lambda r: r.update(node_generation=0))
        yield edit(6, 'node.free', lambda r: r['logs'][0].update(msg='ff'))
        yield edit(11, 'public.result', lambda r: r.update(json='7b7d'))
        yield edit(8, 'new-path', lambda r: r.update(visits=1))
        rows = deepcopy(original)
        for r in rows:
            if len(r.get('nodes', [])) >= 13:
                n = r['nodes'][12]
                n['schema'] = r['schemas'][n['schema_identity']-1]['name'] = '78'
        yield script, rows
    if case == 'remove':
        for op, g in ((8, 10), (9, 11)):
            rows = deepcopy(original)
            for r in rows:
                if r['operation'] < op or 'nodes' not in r: continue
                if op == 8 and r['operation'] == op and r['event'] != 'unlink': continue
                n = r['nodes'][g-1]
                if op == 8:
                    r['nodes'][g-1] = dict({k: n[k] for k in ('generation', 'id', 'creation_operation',
                        'creation_ordinal', 'source', 'attempt')}, alive=False, current='unavailable')
                elif n['alive']:
                    detached = dict(n, parent=0, prev=g, next=0)
                else:
                    r['nodes'][g-1] = detached
            yield script, rows
        yield request(8, 1, '4')
        yield request(9, 1, '4')
        yield node(8, 'lyd_unlink_hash.before', 10, parent=0)
        yield node(9, 'producer.rb.select', 11, rb=[])
        yield node(14, 'unlink', 6, flags=4)
        yield edit(9, 'lyht_resize.after', lambda r: r.update(rc=7))
    if case == 'flags':
        yield node(4, 'validate', 8, flags=0)
        yield node(6, 'change', 8, flags=1)
    if case == 'sort':
        yield node(13, 'term', 18, rb=[])
    if case == 'cleanup':
        yield edit(14, 'lyht_resize.after', lambda r: r.pop('table'))
        yield edit(14, 'remove', lambda r: r['table']['slots'][0].update(node=77))
        yield edit(14, 'remove', lambda r: r['table']['buckets'][2].update(first=99))
        yield edit(14, 'remove', lambda r: r.update(rc=7))


def challenge(case, script, rows):
    from producer_contract import schedule
    for altered, stream in mutations(case, script, rows):
        try:
            validate(altered, stream, events=True)
            schedule(case, stream, True)
        except AssertionError:
            continue
        raise AssertionError((case, 'accepted substituted producer evidence'))
    count = 0
    for index, row in enumerate(rows):
        if not row['operation'] or 'nodes' not in row or row['event'] in COMMANDS:
            continue
        try:
            schedule(case, rows[:index] + rows[index+1:], True)
        except AssertionError:
            count += 1
            continue
        raise AssertionError((case, 'accepted missing step', row['event']))
    return count
