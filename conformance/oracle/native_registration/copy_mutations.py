# SPDX-License-Identifier: BSD-3-Clause
"""Independent changes to one finite control at a time, before peer comparison."""
from copy import deepcopy

from protocol import encoded


def impossible_reads(rows):
    """Keep the request, result, binding and allocation identities consistent."""
    prefix = [r for r in rows if r['operation'] <= 4]
    last = prefix[-1]
    dst, = [b['generation'] for b in last['bindings'] if b['handle'] == 2]
    child, = [n['first'] for n in last['nodes'] if n['generation'] == dst]
    assert child
    for request, reason in (('child 3 2 0', 'invalid ordinary parent'),
                            ('equal 2 2 0', 'nonempty any comparison')):
        fields = dict(operation=5, request=[encoded(f) for f in request.split()])
        changed = list(prefix)
        if request.startswith('child'):
            binding = dict(operation=5, handle=3, generation=child, revision=1)
            changed.append(dict(last, **fields, event='child', output_handle=3, output_generation=child,
                                bindings=last['bindings']+[binding]))
        else:
            if last['allocation_scope'] == 'every-allocation':
                changed.append(dict(fields, event='read.compare', left=dst, right=dst, options=0))
            changed.append(dict(fields, event='read.equal', left_generation=dst, right_generation=dst,
                                options=0, rc=0))
            changed.append(dict(last, **fields, event='equal'))
        yield request, reason, changed


def public_reads(path, role, mode, script, rows):
    from drivers import native_run
    from identity import validate
    prefix = script.split('print 2\n', 1)[0]
    def invoke(data):
        return native_run(path, instrumented=role, options=[mode, '--read-schema'], input=data)
    before = invoke(prefix)
    assert before.returncode == 0
    for request, reason, changed in impossible_reads(rows):
        test = prefix+request+'\n'
        result = invoke(test)
        assert result.returncode == 4 and result.stdout == before.stdout
        try:
            validate(test, changed, events=mode == '--events')
        except AssertionError as error:
            assert str(error) == reason, (request, error)
        else:
            raise AssertionError(('accepted impossible operation', request))


def mutations(case, rows, hooks):
    def edit(op, kind, change):
        result = list(rows)
        i = next(i for i, r in enumerate(result) if r['operation'] == op and r['event'] == kind)
        result[i] = deepcopy(result[i])
        change(result[i])
        return result

    def node(g, **updates):
        def change(r):
            n, = [n for n in r['nodes'] if n['generation'] == g]
            n.update(updates)
        return change

    if case == 'late':
        yield 'empty print', edit(9, 'public.result', lambda r: r.update(json=''))
        yield 'partial print', edit(9, 'public.result', lambda r: r.update(json=r['json'][:-2]))
        yield 'extra callback', rows[:-2]+[dict(rows[-1], event='lyd_insert_hash.before')]+rows[-2:]
        for field in (dict(value='58'), dict(key=True), dict(flags=0), dict(hash=0), dict(next=0)):
            yield 'mapped '+next(iter(field)), edit(8, 'dup-to-context', node(11, **field))
        yield 'mapped ancestry', [dict(r, schemas=[dict(s, parent=0) if s['identity'] == 8 else s for s in r['schemas']])
                                  if 'schemas' in r else r for r in rows]
    if case == 'partial':
        yield 'diagnostic', edit(8, 'dup', lambda r: r.update(diagnostics=[dict(code=6, context_generation=1)], logs=[]))
        if hooks:
            yield 'missing successes', [r for r in rows if not (r['operation'] == 8 and
                (r['event'].startswith('_lyht_') or 'insert_hash' in r['event'] and not r['rc']))]
            for name, changes in [('lyd_insert_hash.after', {'node_generation': 12}), ('lyd_insert_hash_add.after', {'rc': 0})]:
                yield name, [dict(r, **changes) if r['event'] == name and r['operation'] == 8 and r['rc'] else r for r in rows]
    if case == 'suffix' and hooks:
        yield 'unlink history', [r for r in rows if 'nodes' not in r or '.' not in r['event'] or r['operation'] < 8]
    if case == 'keys' and hooks:
        yield 'completing key', [dict(r, source_generation=14) if r['event'].startswith('producer.hash.') and r['operation'] == 3 else r for r in rows]
        yield 'initial hash', edit(3, 'producer.hash.before', node(13, hash=1234))
    if case == 'capacity':
        yield 'default flag', edit(12, 'dup', node(16, flags=4))
        if hooks:
            yield 'event storage', edit(10, 'dup.table.initialized', lambda r: r.pop('table'))
    if case == 'parents' and hooks:
        final = next(r for r in rows if r['operation'] == 6 and r['event'] == 'dup.hash.final')
        yield 'duplicate final', [final if r['operation'] == 6 and r['event'] == 'dup.hash.final' else r for r in rows]
    if case == 'nested':
        yield 'payload tail', edit(3, 'dup', node(13, tail=0))
        yield 'unowned table', [dict(r, tables=[dict(t, alive=True) if t['identity'] == 2 else t for t in r['tables']])
                                if 'tables' in r else r for r in rows]
        if hooks:
            yield 'disposal', [r for r in rows if r['event'] not in ('node.retiring', 'node.free', 'table.retire')]
            yield 'canonical bytes', edit(3, 'dup.hash.final', node(16, value='51'))
            yield 'clear source', edit(3, 'any.cleared', lambda r: r.update(source_generation=0))
            yield 'clear target', [dict(r, node_generation=7) if r['event'] == 'any.cleared' and r['operation'] == 4 else r for r in rows]
    if case == 'payload':
        yield 'survivor', edit(9, 'print', node(13, first=0, tail=0))
        yield 'attempt', [dict(r, nodes=[dict(n, attempt=12) if n['creation_operation'] == 7 else n
                          for n in r['nodes']]) if 'nodes' in r else r for r in rows]
    if case == 'adopt':
        yield 'failed copy', edit(6, 'dup', lambda r: r.update(rc=11))
        for value in (None, ''):
            yield 'text loss', edit(10, 'print', node(6, value=value))
        if hooks:
            yield 'missing any history', [r for r in rows if not r['event'].startswith('any.')]
            yield 'old text', edit(3, 'any.adopt', node(6, value=encoded('old')))
            yield 'early hints', edit(3, 'any.adopt', node(6, hints=0))
            yield 'redirected clear', edit(13, 'any.cleared', lambda r: r.update(node_generation=14))
    if case == 'prefix':
        yield 'source name', [dict(r, nodes=[dict(n, opaque_name='76') if n['generation'] == 7 and n['alive'] else n
                              for n in r['nodes']]) if 'nodes' in r else r for r in rows]
        old = next(r for r in rows if r['event'] == 'dup-to-context' and r['operation'] == 23)
        yield 'ignored release', [dict(r, nodes=old['nodes']) if r['operation'] in (24, 25) and 'nodes' in r
                                  else r for r in rows if not (r['operation'] == 24 and r['event'] != 'free')]
        if hooks and any(r['event'] == 'prefix.compare' for r in rows):
            yield 'operand order', edit(4, 'prefix.compare', lambda r: r.update(node_generation=6, source_generation=7))
            yield 'comparison result', edit(4, 'prefix.compare', lambda r: r.update(rc=0))


def substitutions(case, script, rows):
    """Substitute the input and every echo, leaving the original effects intact."""
    for name, op, replacement in (('adopt', 3, 'any-text 1 plain'), ('adopt', 3, 'any-text 1 other'),
                                  ('adopt', 13, 'any-copy 1 0'), ('late', 9, 'print 5')):
        if case != name: continue
        original = next(r['request'] for r in rows if r['operation'] == op)
        line = ' '.join(bytes.fromhex(f).decode() for f in original)
        assert script.count(line+'\n') == 1
        echo = [encoded(x) for x in replacement.split()]
        yield script.replace(line+'\n', replacement+'\n'), [
            dict(r, request=echo) if r['operation'] == op else r for r in rows]


def reject(case, rows, hooks):
    from copy_contract import check
    from copy_test import check_transitions, fixture
    for script, changed in substitutions(case, fixture(case), rows):
        try:
            check(case, script, changed, hooks)
        except AssertionError:
            continue
        raise AssertionError((case, 'accepted substituted request'))
    for label, changed in mutations(case, rows, hooks):
        assert changed != rows, (case, label, 'vacuous mutation')
        try:
            check_transitions(case, changed, hooks)
        except AssertionError:
            continue
        raise AssertionError((case, label, 'accepted changed evidence'))
