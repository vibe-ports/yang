# SPDX-License-Identifier: BSD-3-Clause
"""Negative controls use only the live replay and never change native storage."""
from copy import deepcopy


def mutations(case, rows, private):
    def index(event, occurrence=0):
        return [i for i, r in enumerate(rows) if r['event'] == event][occurrence]

    def change(event, field, value, occurrence=0):
        i = index(event, occurrence)
        result = rows.copy()
        result[i] = deepcopy(rows[i])
        if callable(value):
            value(result[i])
        else:
            assert result[i].get(field) != value
            result[i][field] = value
        return event + '/' + field, result

    def earlier(event, occurrence, before, offset):
        result = rows.copy()
        i, j = index(event, occurrence), index(before, offset)
        assert j < i
        result.insert(j, result.pop(i))
        return 'early ' + event, result

    def binding(r, h):
        return next(b for b in r['bindings'] if b['handle'] == h)

    def root(r, h):
        return r['nodes'][binding(r, h)['generation']-1]

    def node(r):
        return r['nodes'][r['node_generation']-1]

    if case == 'same':
        yield 'post-terminal command', rows+[rows[-1]]
        yield change('edit.prepare','request',lambda r:r.pop('request'))
        yield change('edit.prepare','rc',lambda r:r.update(rc=None))
        yield change('edit.prepare','width',lambda r:r['nodes'][1].update(schema_identity=0))
        yield change('edit.action', 'bindings', lambda r: r['bindings'].append(dict(handle=5,generation=0,operation=2,revision=1)))
        yield change('edit.probe', 'modules', [])
        yield change('edit.prepare', 'schema', lambda r: r['schemas'][0].update(parent=1))
        yield change('edit.action', 'tables', [])
        yield change('edit.action', 'continuity', lambda r: root(r,1)['table'].update(continuity='invented'))
        yield change('edit.action', 'occurrence', lambda r: root(r,1)['table']['chains'][0].update(occurrence=-2))
        yield change('edit.action', 'bootstrap', lambda r: r['nodes'][1].update(value='ff'))
        yield change('edit.action', 'missing', lambda r: r.pop('rc'))
        yield change('public.result', 'json', 'GG')
        yield 'missing result', rows[:-2]+rows[-1:]
        if private:
            yield change('table.allocate','event','boundary.watchdog.find-next-cycle')
    if case == 'compose':
        yield change('edit.action','refresh',lambda r: r['bindings'].remove(binding(r,3)))
        if private:
            yield earlier('edit.match',-4,'edit.presence',-1)
    if case == 'value':
        yield change('edit.action','revision',lambda r: binding(r,5).update(revision=82))
        yield change('edit.lookup','value',lambda r: node(r).update(value='424144'))
        yield change('edit.probe','metadata',lambda r: r['nodes'][root(r,5)['first']-1].update(metadata=[]))
        result=rows.copy()
        for i in range(index('edit.action'),len(rows)):
            if 'nodes' in rows[i]:
                r=result[i]=deepcopy(rows[i])
                leaf=r['nodes'][root(r,5)['first']-1]
                leaf['metadata']=[]
                if 'annotations' in leaf:
                    leaf['annotations']=[]
        yield 'stripped output annotations',result
        yield change('edit.probe','ordinal',lambda r: root(r,5).update(creation_ordinal=-1))
        if private:
            yield change('dup.hash.final','event','dump')
    if case == 'generate':
        def foreign(r):
            root(r,5)['table']['identity'] = root(r,2)['table']['identity']
        yield change('edit.action','foreign',foreign)
        def duplicate(r):
            chain = root(r,5)['table']['chains']
            chain[-1]['occurrence'] = chain[0]['occurrence']
        yield change('edit.action','duplicate',duplicate)
    if case == 'state':
        # Permute both equal instances consistently through the two final
        # images. Keep the values, table layout and public result intact.
        setup=rows[index('edit.prepare')]
        a,b=root(setup,1)['tail'],rows[index('edit.member')]['node_generation']
        swap={a:b,b:a}
        result=rows.copy()
        for i in range(index('edit.action'),len(rows)):
            if 'nodes' not in rows[i]:
                continue
            r=result[i]=deepcopy(rows[i])
            nodes=r['nodes']
            for x in nodes:
                if not x['alive']:
                    continue
                for field in ('parent','prev','next','first','tail'):
                    if field in x:
                        x[field]=swap.get(x[field],x[field])
                for rec in x.get('table',{}).get('chains',[]):
                    rec['generation']=swap.get(rec['generation'],rec['generation'])
            for field in ('parent','prev','next'):
                x,y=nodes[a-1],nodes[b-1]
                x[field],y[field]=y[field],x[field]
            for field in ('node_generation','source_generation'):
                r[field]=swap.get(r[field],r[field])
        yield 'exchanged survivors',result
        yield change('edit.member','rc',3)
        if private:
            yield earlier('edit.used',1,'lyd_unlink_ignore_lyds.before',-1)
    if case == 'partial':
        yield change('edit.action','context',lambda r: r['diagnostics'][0].update(context_generation=2))
        yield change('edit.action','logger',lambda r: r['logs'][0].update(level=99,line=-1))
    if case == 'child':
        yield change('edit.callback','destination',lambda r: r.update(node_generation=r['source_generation']),-1)
        yield change('edit.callback','links',lambda r: node(r).update(parent=0,prev=0,next=777),-1)
    if case == 'keys':
        yield change('edit.callback','diff',lambda r: r.update(source_generation=root(r,2)['first']),-1)
        yield change('edit.lookup','tail',lambda r: r.update(source_generation=root(r,2)['tail']))
    if case == 'reverse':
        yield change('edit.lookup','tail',lambda r: r.update(source_generation=root(r,3)['tail']))
        if private:
            yield change('dup.table.initialized','capacity',lambda r: node(r).update(table=dict(present=False)),-1)
            yield change('edit.reverse','singleton',lambda r: r['nodes'][r['node_generation']-2].update(next=r['node_generation']))
    if not private:
        return
    if case == 'create':
        result=rows.copy()
        result.insert(index('edit.callback',1)-1,result.pop(index('edit.callback',0)))
        yield 'late parent callback',result
    if case == 'pending':
        yield earlier('edit.merge',-1,'dup.table.initialized',-2)
    if case=='partial':
        yield change('lyd_insert_hash.after','owner',lambda r:r.pop('table'),-2)
        def drop(r):
            assert not r['nodes'][-1]['alive']
            r['nodes'].pop()
            r['node_count']-=1
        yield change('edit.probe','tombstone',drop)
    if case=='generate':
        yield change('edit.run','event','edit.merge')
    if case=='metadata':
        yield change('edit.run','source_generation',lambda r:r.update(source_generation=root(r,1)['tail']),-1)
    if case in ('reverse','anchor'):
        helper='lyd_insert_after_node.before' if case=='reverse' else 'lyd_insert_before_node.before'
        start=index('edit.reverse' if case=='reverse' else 'edit.prepare')
        insert=next(i for i,r in enumerate(rows) if i>start and r['event']==helper)
        unlink=max(i for i,r in enumerate(rows) if i<insert and r['event']=='lyd_unlink_ignore_lyds.before'
                   and (case!='reverse' or i<index('edit.reverse')))
        result=rows.copy()
        result[unlink:insert+2]=result[insert:insert+2]+result[unlink:insert]
        yield 'insertion before unlink',result
    if case == 'any':
        if any(r['event']=='allocation.address-reuse' for r in rows):
            yield change('allocation.address-reuse','old_generation',1)
        yield change('any.cleared','input_generation',1,-1)
        yield change('node.free','event','node.retiring')
    if case == 'collision':
        yield change('edit.reverse','logs',[])
    for event, attribute in {'nested':('edit.merge','source_generation'), 'generate':('edit.match','rc'),
                             'metadata':('edit.metadata','rc'), 'reverse':('edit.reverse','source_generation')}.items():
        if case == event:
            yield change(attribute[0],attribute[1],1,-1)
    for helper in {'keys':['producer.hash'], 'remote':['lyd_insert_after_node'], 'anchor':['lyd_insert_before_node'],
                   'reverse':['lyd_insert_after_node']}.get(case, ()):
        result = rows.copy()
        for suffix in ('.before','.after'):
            i = index(helper+suffix,-1)
            result[i] = dict(rows[i],source_generation=rows[i]['source_generation']-1)
        yield helper + ' pair', result
    for event in ('_lyht_insert_with_resize_cb.after','lyd_insert_hash.after','lyd_insert_hash_add.after',
                  'lyht_find_next_with_collision_cb.after'):
        for i,r in enumerate(rows):
            if r['event']==event and r['rc']:
                result=rows.copy()
                result[i]=dict(r,rc=0 if r['rc']!=5 else 6)
                yield event+' status',result
                break
