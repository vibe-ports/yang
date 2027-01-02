# SPDX-License-Identifier: BSD-3-Clause
# Ported from libyang v5.8.6 src/tree_data_hash.c and src/hash_table.c (BSD-3-Clause, © CESNET).
"""Local evidence invariants for the fixed, single-context edit requests."""
from collections import Counter, deque
from contextlib import contextmanager
from move_contract import Table, INSERT, REMOVE, check_table
import re

from identity import cursor_schema_hash
from producer_contract import storage
from protocol import encoded, messages, text

READY = 'driver.ready.actual-children-callback'
END = ('edit.prepare', 'edit.action', 'edit.probe')
PAIRS = frozenset('''lyd_insert_node_last lyd_insert_after_node lyd_insert_before_node
lyd_insert_only_child lyd_insert_hash lyd_insert_hash_add lyd_unlink_hash
lyd_unlink_ignore_lyds producer.hash producer.value lyht_resize
_lyht_insert_with_resize_cb lyht_remove_with_resize_cb lyht_find_next_with_collision_cb'''.split())
SINGLE = frozenset('''table.allocate table.retire node.retiring node.free any.cleared
dup.hash.final dup.table.initialized edit.merge edit.match edit.run edit.metadata
edit.presence edit.reverse'''.split())
TABLE = frozenset('''lyd_insert_hash_add lyht_resize _lyht_insert_with_resize_cb
lyht_remove_with_resize_cb lyht_find_next_with_collision_cb table.retire'''.split())
KIND = dict(c=1, l=16, n=16, a=96, ll=8, u=8, v=8, **dict.fromkeys('pqrskxyz',4))


def at(r, g):
    assert 0 < g <= len(r['nodes'])
    n = r['nodes'][g-1]
    assert n['generation'] == g and n['alive']
    return n


def kids(r, g):
    n = at(r, g)
    result = []
    x, prev = n.get('first', 0), n.get('tail', 0)
    while x:
        child = at(r, x)
        assert len(result) < 64 and (child['parent'], child['prev']) == (g, prev)
        result.append(x)
        prev, x = x, child['next']
    assert (result[-1] if result else 0) == n.get('tail', 0)
    return result


def bindings(r):
    return {b['handle']: b['generation'] for b in r['bindings']}


def forest(r, roots):
    todo = list(filter(bool, roots))
    seen = set()
    for g in todo:
        n = at(r,g)
        assert not n['parent'] and not n['next'] and n['prev'] == g
    while todo:
        g = todo.pop()
        assert g not in seen
        seen.add(g)
        todo.extend(kids(r,g))
    assert seen == {n['generation'] for n in r['nodes'] if n['alive'] and n['creation_operation']}


def annotations(n):
    names = [text(k) for k in n['metadata'] if k != encoded('lyds_tree')]
    result = []
    for key, a in zip(names,n['annotations'],strict=True):
        assert text(a['origin']) == ('m' if key == 'tag' else 'yang')
        result.append((key,text(a['canonical'])))
    return result


def expected_notes(case, h, path, n):
    # Paths use physical child offsets within the specified handle.
    if case in ('create','parent','child') and not path:
        return [('operation','create'),('meta-create','m:tag=T')] if h==3 else [('tag','T')]
    if case=='tag' and not path:
        return {1:[],2:[('tag','T')],5:[('operation','none'),('meta-create','m:tag=T')]}[h]
    if case=='keycopy' and path==(0,0):
        return [('tag','T')]
    if case in ('metadata','stationary'):
        if h==1 and path==((1 if case=='metadata' else 0),0):
            return [('tag','old')]
        if h==2 and path==(0,0):
            return [('tag','new')]
        if h==5 and path==(0,0):
            return [('meta-replace','m:tag=new'),('meta-orig','m:tag=old')]
        if case=='metadata' and h==5 and path==(0,):
            return [('operation','replace'),('key',''),('orig-key',"[k='A']")]
    if case in ('compose','keylessdrop'):
        if not path and h in (3,4):
            return [('operation','create' if h==3 else 'delete')]
        if h==3 and path==(0,) and case=='keylessdrop':
            return [('position','')]
        return []
    if h not in (3,5):
        return []
    if not path:
        return [('operation','none')]
    create = [('operation','create')]
    replace = [('operation','replace'),('orig-default','false')]
    if case in ('create','parent','child') and path[0]>=4:
        return [('position',str(path[0]-4) if path[0]>4 else '')]
    if case in ('reverse','collision'):
        values = ['','QQ==','Qg==','Qw==','RA==','RQ==','Rg==']
        if case=='collision':
            values = ['','Qg==','KpfzBg==','QQ==','Qw==','RA==','RQ==']
        if h==5:
            return [('operation','delete'),('orig-value',values[-1-path[0]])]
        return create+[('value',values[path[0]])]
    if case=='anchor':
        return (replace+[('orig-value','Qg=='),('value','')] if path==(0,) else
                create+[('value','QQ==')])
    if case in ('value','defaults'):
        return [('operation','replace'),('orig-default','true' if case=='defaults' and h==3 else 'false'),
                ('orig-value','old' if h==3 else 'new')]
    if case in ('position','remote'):
        return create+[('position','2')]
    if case in ('partial','empty'):
        return create+[('value','' if case=='empty' else 'QQ==')]
    if case=='keys' and len(path)==1:
        return create+[('key','')]
    if case=='payload' and len(path)==1:
        return create
    if case=='delete':
        return replace+[('orig-value','P')] if path==(0,) else [('operation','delete')]
    if case=='generate':
        if path==(4,1):
            return replace+[('orig-value','0')]
        if path[0]<4:
            return create
    if case=='ancestor' and path in ((0,1),(0,2)):
        return create
    return []


def notes(case,r,h,g,path=()):
    if not g:
        return
    n = at(r,g)
    want = expected_notes(case,h,path,n)
    assert annotations(n)==want, (case,h,path,annotations(n),want)
    for i,c in enumerate(kids(r,g)):
        notes(case,r,h,c,path+(i,))


def seed(r):
    assert (r['node_count'],r['table_count'],len(r['schemas']))==(5,1,2)
    root = at(r,1)
    assert root['schema']==encoded('c') and root['prev']==1 and not root['parent'] and not root['next']
    xs = kids(r,1)
    assert [text(at(r,x)['value']) for x in xs]==list('0123')
    assert all(at(r,x)['schema']==encoded('v') and at(r,x)['flags']==4 for x in xs)
    assert at(r,xs[0])['metadata']==[encoded('lyds_tree')]
    assert at(r,xs[0])['rb_root']==at(r,xs[0])['rb_stored_root']==xs[1]
    t = root['table']
    assert (t['size'],t['used'],t['mode'])==(8,5,2)
    slots = sorted(t['chains'],key=lambda x:x['slot'])
    assert [x['generation'] for x in slots]==xs[:1]+xs
    assert [x['hash'] for x in slots]==[3669834665,3096147493,2906684519,2269196393,2038338788]
    assert not r['diagnostics']
    # Informational module search directories depend on the replay cwd.
    logs = r['logs']
    assert all(set(x)=={'level','line','code','msg'} and
               (x['level'],x['line'],x['code'])==(2,0,-1) for x in logs)
    words = [text(x['msg']) for x in logs]
    assert words[-2:]==['The ordered-by statement is ignored in lists representing state data (/m:c/u).',
                       'Use of anydata to define configuration data is not recommended. /m:c/a']
    assert all(re.fullmatch(r'(Searching for "[\w-]+" in ".+"|Loading schema from ".+" file|Newer revision than ".+" not found, using this as the latest revision)\.',x) for x in words[:-2])
    return words


def schema_set(r):
    seen = set()
    for i,s in enumerate(r['schemas'],1):
        parent = s['parent']
        assert 0<=parent<i and s['identity']==i and s['context']==1 and s['module']==encoded('m')
        key = text(s['name'])
        assert KIND.get(key)==s['nodetype'] and (key,parent) not in seen
        seen.add((key,parent))
        owner = text(r['schemas'][parent-1]['name']) if parent else ''
        assert owner in ({''} if key=='c' else {'l','n'} if key=='x' else {'l'} if key in ('k','y','z') else {'c'})


def output(case,action):
    if case in ('partial','remote'):
        return 4
    if action=='compose':
        return 3
    return 5 if action in ('add','generate','reverse') else 1


def diagnostic_queue(case,r,previous):
    op = r['operation']
    if not op:
        return
    logs, diag = r['logs'],r['diagnostics']
    assert all(x['level']==x['line']==0 for x in logs)
    assert all(x['context_generation']==1 for x in diag)
    want = []
    if case=='partial':
        if op==1 and (previous or r['event']=='lyd_insert_hash_add.after' and r['rc']==6 or r['event']=='edit.prepare'):
            want = [6]
        if op==2 and (previous or r['event']=='edit.action' or
                      r['event']=='lyd_unlink_ignore_lyds.before' and r['nodes'][r['node_generation']-1]['source']):
            want = [3]
    if case=='collision' and op==2:
        want = previous[:]
        if r['event']=='lyht_remove_with_resize_cb.after' and r['rc']==5:
            want.append(-1)
        if r['event']=='lyd_unlink_hash.after' and at(r,r['node_generation'])['parent']:
            if want:
                assert want[-1]==-1
                want[-1]=3
            want.append(6)
        if r['event']=='edit.action':
            want = [6]+[3,6]*5
    assert [x['code'] for x in logs]==want and [x['code'] for x in diag]==[x for x in want if x==6 or case=='partial'],(case,r['event'],want)
    for x in messages(logs+diag):
        assert 'path' not in x and 'apptag' not in x and 'schema_path' not in x
        msg = text(x['msg'])
        if x['code']==6:
            assert msg=='Internal error.'
        elif case=='collision':
            assert msg=='Invalid argument hash (lyht_remove_with_resize_cb'+('_nr_impl' if x['code']==-1 else '')+'()).'
        else:
            assert msg=='Node "ll" instance to insert next to not found.'
    return want


class Registrations:
    """Replay generic changes from the enclosing node operation, including
    nested resize callbacks. A failed operation preserves its entire image.
    """
    def __init__(self, case):
        self.case = case
        self.serial = 5  # the bootstrap schema record and four values
        self.tables = {}
        self.current = {}
        self.expected = deque()
        self.build = None

    @contextmanager
    def call(self, name, table):
        self.expected.append((name+'.before', table.image(), 0))
        yield
        self.expected.append((name+'.after', table.image(), 0))

    def refusal(self, table, helper, status):
        self.expected.append((helper+'.before', table.image(), 0))
        self.expected.append((helper+'.after', table.image(), status))

    def registration(self, row, g, remove):
        x = at(row,g)
        if not x['parent']:
            return
        parent = at(row,x['parent'])
        if not parent.get('table',{}).get('present'):
            return
        table = self.tables[parent['table']['identity']]
        table.change(g,x['hash'],remove)
        if x['nodetype'] not in (8,16):
            return
        seq = kids(row,x['parent'])
        i = seq.index(g)
        schema = x['schema_identity']
        if i and at(row,seq[i-1])['schema_identity']==schema:
            return
        key = cursor_schema_hash(row['schemas'][schema-1])
        following = x['next'] and at(row,x['next'])['schema_identity']==schema
        if remove:
            if any(rec[:2]==(g,key) for rec in table.image()[-1]):
                table.change(g,key,True)
            else:
                self.refusal(table,REMOVE,5)
                return
            if not following:
                return
            g = x['next']
        elif following and self.build!=table.identity:
            table.change(x['next'],key,True)
        if any(rec[:2]==(g,key) for rec in table.image()[-1]):
            self.refusal(table,INSERT,4)
        else:
            table.change(g,key)

    def step(self, r, stack, owned):
        event, g = r['event'],r['node_generation']
        t = r.get('table')
        if event=='table.allocate' and t:
            i = t['identity']
            assert i not in self.tables and i!=1
            tab = self.tables[i] = Table(self,i)
            if stack and stack[-1][0]=='lyd_insert_hash':
                self.build = i
            else:
                tab.reset(t['size'])  # dup.table.initialized also checks the source
            self.current[i]=tab.image()
        if event=='lyd_insert_hash.after':
            self.build = None
            x = at(r,g)
            owner = at(r,x['parent']).get('table',{}) if x['parent'] else {}
            assert bool(t)==owner.get('present',False)
        if event in ('lyd_insert_hash_add.before','lyd_unlink_hash.before'):
            assert not self.expected
            self.registration(r,g,event=='lyd_unlink_hash.before')
        if event==INSERT+'.before' and not stack:
            # One retained occurrence is part of the fixed remote setup.
            assert self.case=='remote' and r['operation']==1 and not self.expected
            root = at(r,bindings(r)[4])
            target = at(r,at(r,bindings(r)[1])['first'])
            self.tables[root['table']['identity']].change(
                target['generation'],cursor_schema_hash(r['schemas'][target['schema_identity']-1]))
        if self.expected and event not in ('lyd_insert_hash_add.before','lyd_unlink_hash.before'):
            want, image, rc = self.expected.popleft()
            assert (event,r['rc'])==(want,rc), (self.case,event,want,rc)
            assert t['identity']==image[0]
            self.current[image[0]]=image
        else:
            assert event.rpartition('.')[0] not in (INSERT,REMOVE,'lyht_resize')
        for i,value in owned.items():
            if i!=1:
                check_table(value,self.current[i],range(65),True)


class History:
    def __init__(self,case,action,role,private):
        self.case, self.role, self.private = case, role, private
        self.dst = output(case,action)
        self.prepare = {1,2}
        if action in ('apply','compose','reverse'):
            self.prepare.add(3)
        if case in ('parent','child','create','ancestor') or action=='compose':
            self.prepare.remove(1)
        if self.dst in (3,4):
            self.prepare.add(4)
        self.prior = None
        self.owners = {}
        self.serials = {}
        self.birth = Counter()
        self.pending = {}
        self.reused = set()
        self.retiring = []
        self.queue = []
        self.find = 0
        self.storage = Registrations(case)

    def reuse(self,r):
        table = r['event']=='table.address-reuse'
        suffix = 'identity' if table else 'generation'
        old,new = r['old_'+suffix],r['new_'+suffix]
        assert 0<old<new<=64 and (table,old) not in self.reused
        assert (table,new) not in self.pending
        assert new>len(self.prior['tables' if table else 'nodes'])
        self.reused.add((table,old))
        self.pending[table,new]=old

    def table(self,r,t,owner=None):
        if not t['present']:
            return
        storage(t)
        i = t['identity']
        assert t['continuity']==('observed' if self.role else 'unknown')
        assert 0<i<=len(r['tables']) and r['tables'][i-1]['alive']
        if owner is not None:
            assert self.owners.setdefault(i,owner)==owner
        serials = set()
        for rec in t['chains']:
            g,serial = rec['generation'],rec['occurrence']
            assert 0<serial<=65536 and serial not in serials and rec['alive']
            serials.add(serial)
            target = at(r,g)
            assert rec['node']==target['id'] and 0<=rec['hash']<=0xffffffff
            key = i,g,rec['hash']
            assert self.serials.setdefault(serial,key)==key

    def snapshot(self,r,stack):
        case,op,event = self.case,r['operation'],r['event']
        old = self.prior
        if not old or old['operation']!=op:
            self.queue=[]
        self.queue=diagnostic_queue(case,r,self.queue)
        assert 'modules' not in r and 'working_rb_root' not in r
        for (table,new),prior in self.pending.items():
            items = r['tables' if table else 'nodes']
            assert new<=len(items) and not items[prior-1]['alive']
        self.pending.clear()
        schema_set(r)
        if old:
            if self.private and old['tables'] != r['tables']:
                if event == 'table.allocate':
                    assert r['tables'][:-1] == old['tables']
                    assert r['tables'][-1]['identity'] == r['table']['identity']
                    assert r['table']['size'] in (8,16) and not r['table']['used']
                else:
                    assert (old['event'], event) == ('table.retire','node.free')
                    assert not r['tables'][old['table']['identity']-1]['alive']
            assert old['schemas']==r['schemas'][:len(old['schemas'])]
            assert len(old['nodes'])<=len(r['nodes']) and len(old['tables'])<=len(r['tables'])
            assert r['nodes'][:5]==old['nodes'][:5]
        for i,t in enumerate(r['tables'],1):
            assert set(t)=={'identity','alive'} and t['identity']==i
            if old and i<=len(old['tables']):
                assert not t['alive'] or old['tables'][i-1]['alive']
        owned = {}
        for g,n in enumerate(r['nodes'],1):
            prev = old['nodes'][g-1] if old and g<=len(old['nodes']) else None
            if prev:
                if self.private and n['alive']:
                    if n.get('table') != prev.get('table'):
                        assert event in ('_lyht_insert_with_resize_cb.after','lyd_insert_hash_add.before',
                                         'lyht_remove_with_resize_cb.after','lyht_resize.before',
                                         '_lyht_insert_with_resize_cb.before','dup.table.initialized')
                    if n['hash'] != prev['hash']:
                        assert event in ('producer.hash.after','dup.hash.final') and r['node_generation']==g
                    if n.get('value') != prev.get('value'):
                        assert event=='producer.value.after' and r['node_generation']==g
                    if any(n.get(k)!=prev.get(k) for k in ('parent','next','prev','first','tail')):
                        assert event in ('lyd_insert_only_child.after','lyd_insert_after_node.after',
                                         'lyd_insert_before_node.after','lyd_unlink_ignore_lyds.after',
                                         'lyd_insert_node_last.before','edit.action')
                assert all(n[k]==prev[k] for k in ('attempt','creation_operation','creation_ordinal','source'))
                if prev['id'] or not prev['alive']:
                    assert prev['id']==n['id']
                if not prev['alive']:
                    assert n==prev
                if self.private and prev['alive'] and not n['alive']:
                    assert event=='node.retiring' and r['node_generation']==g
            else:
                self.birth[op]+=1
                assert (n['creation_operation'],n['creation_ordinal'])==(op,self.birth[op])
                assert n['attempt'] in ({0} if not op else self.prepare if op==1 else {self.dst})
                if not self.role:
                    assert not n['source']
                elif n['source']:
                    src = at(r,n['source'])
                    assert src['creation_operation']<=op
                    expected = {3} if op==2 and self.dst in (4,5) and 3 in self.prepare else {1,2}
                    if op==2 and self.dst==1 and 3 in self.prepare:
                        expected={3}
                    if op==2 and self.dst==1 and 3 not in self.prepare:
                        expected={2}
                    assert src['attempt'] in expected
                elif self.role and op==2:
                    assert case in ('partial','anchor')
            if not n['alive']:
                continue
            assert 'current' not in n and 0<n['schema_identity']<=len(r['schemas'])
            assert n['key']==(n['schema']==encoded('k')) and n['context']==1
            if prev:
                assert prev['schema_identity']==n['schema_identity']
            assert 0<=n['hash']<=0xffffffff and 0<=n['flags']<=0xffffffff
            for key in ('parent','next','prev','first','tail'):
                assert 0<=n.get(key,0)<=len(r['nodes'])
            if n.get('table',{}).get('present'):
                self.table(r,n['table'],g)
                owned[n['table']['identity']]=n['table']
        if 'table' in r:
            self.table(r,r['table'])
            if r['table']['identity'] in owned:
                assert owned[r['table']['identity']]==r['table']
        live_tables={t['identity'] for t in r['tables'] if t['alive']}
        if event=='node.retiring':
            retired=at(old,r['node_generation']).get('table',{})
            if retired.get('present'):
                live_tables.remove(retired['identity'])
        if event in ('table.allocate','table.retire') and 'table' in r:
            live_tables.remove(r['table']['identity'])
        assert set(owned)==live_tables
        if self.private:
            self.storage.step(r,stack,owned)
        bs=bindings(r)
        assert list(bs)==sorted(bs) and len(bs)==len(r['bindings'])
        for b in r['bindings']:
            h,g=b['handle'],b['generation']
            refresh=h==3 and self.dst==3 and event in ('edit.action','edit.lookup','edit.probe')
            assert (b['revision'],b['operation'])==(2 if refresh else 1,2 if refresh or h not in self.prepare else 1)
            assert bool(g)!=refresh
            if g:
                n=r['nodes'][g-1]
                assert n['id']==n['attempt']==h
        for n in r['nodes']:
            if n['id']:
                assert n['id']==n['attempt'] and (bs.get(n['id'])==n['generation'] or not n['alive'])
        if op and (op>=2 or event=='edit.prepare'):
            want=self.prepare.copy()
            if event in ('edit.action','edit.probe','edit.lookup') and case!='same':
                want.add(self.dst)
            assert set(bs)==want, (case,event,bs,want)
        if op==1 and old:
            assert bindings(old).items()<=bs.items()
        if event=='edit.action':
            assert (r['output_handle'],r['output_generation'])==(self.dst,bs.get(self.dst,0))
        else:
            assert not r['output_handle'] and not r['output_generation']
        if op==3 or event in ('edit.action','edit.prepare'):
            forest(r,bs.values())
            for h,g in bs.items():
                notes(case,r,h,g)
        if op==3:
            assert all(old[k]==r[k] for k in ('nodes','schemas','bindings','tables'))
        if event not in END and event!=READY:
            self.primitive(r,old)
        self.prior=r

    def primitive(self,r,old):
        event,case = r['event'],self.case
        op,g,s,rc = (r[k] for k in ('operation','node_generation','source_generation','rc'))
        name,_,phase = event.rpartition('.')
        if event in ('edit.callback','edit.used','edit.member','edit.lookup'):
            if event!='edit.callback':
                assert not rc
            return
        assert self.private and op in (1,2)
        assert event in SINGLE or name in PAIRS and phase in ('before','after'),event
        if name in TABLE or event=='table.retire':
            assert 'table' in r
        elif event not in ('table.allocate','dup.table.initialized','lyd_insert_hash.after'):
            assert 'table' not in r
        if name.startswith(('lyht_','_lyht_')) or event in ('table.allocate','table.retire'):
            assert not g and not s
        if event=='lyht_find_next_with_collision_cb.after':
            pattern={'keyless':[0,0,5]*2,'indexed':[0,5]*2,'state':[0,5]*2,'nested':[0,5]}
            want=pattern.get(case,[])
            assert rc==(want[self.find] if self.find<len(want) else 5)
            self.find+=1
        elif event in ('_lyht_insert_with_resize_cb.after','lyht_remove_with_resize_cb.after'):
            delta=r['table']['used']-old['table']['used'] if old['event']==name+'.before' else None
            if delta is not None:
                if delta==0:
                    assert case in ('collision','partial') and rc==(4 if name.startswith('_') else 5)
                else:
                    assert not rc and delta==(1 if name.startswith('_') else -1)
            else:
                assert not rc and old['event']=='lyht_resize.after'
        elif event in ('lyd_insert_hash.after','lyd_insert_hash_add.after'):
            assert rc==(6 if old['rc'] else 0)
            n=at(r,g)
            if 'table' in r:
                assert at(r,n['parent'])['table']==r['table']
        elif event!='edit.merge':
            assert rc==0,(case,event,rc)
        if event=='node.retiring':
            assert not r['nodes'][g-1]['alive']
            self.retiring.append(g)
        if event=='node.free':
            assert self.retiring.pop()==g and not r['nodes'][g-1]['alive']
        if event in ('dup.hash.final','dup.table.initialized'):
            x,src=at(r,g),at(r,s)
            assert x['source']==s and x['schema_identity']==src['schema_identity']
            if event=='dup.table.initialized':
                assert not x['first'] and x['table']==r.get('table',{'present':False})
                assert x['table'].get('size')==src['table'].get('size') and not x['table'].get('used')
            else:
                assert x['hash']==src['hash']
        if name=='lyd_insert_node_last':
            x=at(r,g)
            if phase=='after':
                assert x['parent']==s and not x['next']
            else:
                assert not x['parent'] and not x['next'] and x['prev']==g
        if name=='producer.hash':
            x,k=at(r,g),at(r,s)
            assert k['key'] and k['parent']==g and x['first']==s and not k['next']
        if name in ('lyd_insert_after_node','lyd_insert_before_node','lyd_insert_only_child'):
            x,y=at(r,g),at(r,s)
            if phase=='after':
                if name=='lyd_insert_only_child':
                    assert kids(r,s)==[g]
                else:
                    assert x['parent']==y['parent']
                    if name=='lyd_insert_after_node':
                        assert y['next']==g and x['prev']==s
                    else:
                        assert x['next']==s and y['prev']==g
            else:
                assert g!=s
        if event=='any.cleared':
            x=at(r,g)
            other = at(r,x['source']) if x['source'] else at(r,bindings(r)[2])
            if not x['source']:
                other=at(r,other['first'])
            assert other['first']==s and not x['first'] and x['value'] is None
            assert not r['input_generation'] and r['input_value']==other['value'] and r['input_hints']==other['hints']
        if event=='edit.reverse':
            assert s==0
        if event.startswith('edit.') and op==2 and case in ('reverse','collision','value','defaults'):
            assert event=='edit.reverse'


def lookup(case,action,row):
    owner = bindings(row)[output(case,action)]
    tail = at(row,owner)['tail']
    t = at(row,owner)['table']
    query = at(row,tail)
    schema = row['schemas'][query['schema_identity']-1]
    if t['present']:
        key = cursor_schema_hash(schema)
        winner=next(rec['generation'] for rec in t['chains'] if rec['hash']==key and
                    at(row,rec['generation'])['schema_identity']==query['schema_identity'])
    else:
        winner=next(x for x in kids(row,owner) if at(row,x)['schema_identity']==query['schema_identity'])
    assert (row['source_generation'],row['node_generation'])==(tail,winner)


def decisions(case,action,rows,setup,done,private):
    """Check identity before normalizing process-local generation numbers."""
    initial, final = bindings(setup),bindings(done)
    left,right=initial.get(1),initial[2]
    first = kids(setup,left) if left else []
    second = kids(setup,right)
    result = final.get(output(case,action))
    events = [r for r in rows if r['operation']==2 and not r['event'].endswith('address-reuse')]
    def selected(name):
        return [r for r in events if r['event']==name]

    if action=='collect':
        peer = first[0 if case=='linear' else 4]
        moved = kids(done,right)
        assert moved==[peer] and kids(done,left)==[x for x in first if x!=peer]
        for j,r in enumerate(selected('edit.member')+selected('edit.used')):
            before=j<3
            expected=setup if before else done
            assert all(r[k]==expected[k] for k in ('nodes','tables','schemas','bindings'))
        if private:
            seq=[r['event'] for r in events if r['event'] in (
                'edit.member','edit.used','lyd_unlink_hash.before','lyd_insert_hash.after')]
            assert seq==['edit.member']*2+['edit.used','lyd_unlink_hash.before','lyd_insert_hash.after','edit.used','edit.used']
            assert all(r['node_generation']==peer for r in selected('lyd_unlink_hash.before')+selected('lyd_insert_hash.after'))
            for r in selected('producer.value.after'):
                assert r['node_generation']==at(setup,peer)['tail'] and at(r,r['node_generation'])['value']==encoded('changed')
    if action=='apply':
        diff=initial[3]
        callbacks=selected('edit.callback')
        target=initial.get(4,left) or result
        data=kids(done,target)
        expected=[(target,diff)]
        diffkids=kids(setup,diff)
        if case in ('create','child','parent','keys','payload'):
            expected.extend(zip(data,diffkids))
        elif case=='delete':
            expected.append((first[0],diffkids[0]))
        elif case=='remote':
            expected.append((kids(done,left)[-1],diffkids[0]))
        elif case=='anchor':
            expected.extend(((first[2],diffkids[0]),(data[2],diffkids[1])))
        elif case in ('position','empty'):
            expected.append((data[0 if case=='empty' else -1],diffkids[0]))
        assert [(r['node_generation'],r['source_generation']) for r in callbacks]==expected
        for i,r in enumerate(callbacks):
            roots=bindings(r)
            forest(r, list(roots.values())+([] if left else [target]))
            for h,g in roots.items():
                notes(case,r,h,g)
            if not left:
                notes(case,r,1,target)
            if case in ('create','child','parent','keys','payload'):
                assert kids(r,target)==data[:i]
                assert len(r['nodes'])==len(setup['nodes'])+int(not left)+i+(
                    1 if case=='keys' and i else 5 if case=='payload' and i else 0)
            if i==0 and left:
                assert r['nodes']==setup['nodes']
            if i==len(callbacks)-1 and case not in ('delete','partial'):
                for n,m in zip(r['nodes'],done['nodes'],strict=True):
                    assert dict(n,id=m['id'])==m
        if private:
            links=[r for r in events if r['event'] in ('lyd_insert_after_node.before','lyd_insert_before_node.before')]
            if case in ('anchor','position','remote','empty'):
                want={'anchor':[(first[2],first[0]),(data[2],first[0])] if case=='anchor' else [],
                      'position':[(data[-1],first[-1])], 'remote':[(kids(done,left)[-1],first[-1])],
                      'empty':[(data[0],first[0])]}[case]
                assert [(r['node_generation'],r['source_generation']) for r in links]==want
                for r in links:
                    x=at(r,r['node_generation'])
                    assert not x['parent'] and not x['next'] and x['prev']==x['generation']
            for r in callbacks:
                x=r['node_generation']
                if x>len(setup['nodes']):
                    i=events.index(r)
                    assert any(t['event']=='lyd_insert_hash.after' and t['node_generation']==x for t in events[:i])
    if not private:
        return
    # Keep decision records and the writes that separate them in one
    # sequence. Additional pair, state and operand checks are independent.
    symbols = {'edit.merge':'m', 'edit.match':'f', 'edit.metadata':'d',
               'edit.run':'r', 'edit.presence':'p', 'edit.callback':'c',
               'lyd_insert_hash.after':'+', 'lyd_unlink_hash.before':'-',
               'producer.value.after':'v', 'any.cleared':'x', 'node.retiring':'t'}
    timeline = ''.join(symbols.get(r['event'],'') for r in events)
    expected_times = {
        'pending':'mmvmm++m++m+++++m+++++', 'sorted':'mm++mm++',
        'keycopy':'mm++++', 'keylesscopy':'mm+++', 'nested':'mmmvmmv', 'any':'mm-ttx+++++',
        'compose':'fpppp'+'f-t'*4+'-t', 'keylessdrop':'fpf-tt-t',
        'generate':'ffrf+++++++-+ff++f++f++f++ff',
        'stationary':'ffrf+++++-+df', 'metadata':'ffrrff+++++-+dff', 'tag':'f+-+f',
        'keys':'fc+++-+c', 'anchor':'fcf-+c+-t-+c', 'delete':'fcfvcf-t',
        'position':'fc+-+c','remote':'fc+-+c','empty':'fc+-+c','partial':'fc+-t-t',
        'payload':'fcx++++++-+c', 'parent':'+-+c','child':'+-+c'*3,'create':'+-+c'*8,
    }
    if case in expected_times:
        assert timeline == expected_times[case], (case,timeline)
    if action=='merge':
        seq=selected('edit.merge')
        expected=[(left,right,0)]
        if case=='nested':
            for a,b in zip(first[-2:],second,strict=True):
                expected.extend([(a,b,0),(at(setup,a)['tail'],at(setup,b)['tail'],0)])
        elif case=='pending':
            expected.extend((first[i] if i<2 else 0,x,int(2<=i<=4)) for i,x in enumerate(second))
        elif case=='sorted':
            expected.extend([(0,second[0],1),(kids(done,left)[1],second[1],0),(0,second[2],1)])
        else:
            expected.append((first[0] if case=='any' else 0,second[0],int(case!='any')))
        assert [(r['node_generation'],r['source_generation'],r['rc']) for r in seq]==expected
        for i,r in enumerate(seq):
            if case=='pending':
                want=kids(done,left)[:max(2,i-1)]
                assert kids(r,left)==want
                if len(want)>=4:
                    assert at(r,left)['table']['used']==len(want)+int(len(want)==5)
            if case=='sorted' and i>=2:
                assert kids(r,left)==kids(done,left)[:2]+first[-1:]
        if case=='any':
            clear,=selected('any.cleared')
            assert len(clear['nodes'])==len(setup['nodes']) and not at(clear,first[0])['first']
            assert all(not n['alive'] for n in clear['nodes'] if n['generation'] in (at(setup,first[0])['first'],at(setup,first[0])['first']+1))
    if action=='reverse':
        source=initial[3]
        copies=kids(done,result)
        if case in ('reverse','collision'):
            copies=copies[::-1]
            boundary,=selected('edit.reverse')
            assert boundary['node_generation']==copies[-1]
            assert at(boundary,result)['table']['used']==(1 if case=='collision' else 2)
            for x in copies[:-1]:
                n=at(boundary,x)
                assert (n['parent'],n['prev'],n['next'])==(0,x,0)
                assert n['flags']==at(done,x)['flags']
            init,=selected('dup.table.initialized')
            assert at(init,result)['table']['size']==16
            b=events.index(boundary)
            assert all(r['event']!='lyd_insert_after_node.before' for r in events[events.index(selected('lyd_unlink_hash.before')[0]):b])
            assert [(r['node_generation'],r['source_generation']) for r in events[b:] if r['event']=='lyd_insert_after_node.before']==list(zip(copies[-2::-1],copies[:0:-1]))
        assert at(done,result)['source']==source
        for x,y in zip(copies,kids(setup,source),strict=True):
            assert at(done,x)['source']==y
    if action=='compose':
        seq=[r['event'] for r in events if r['event'] in ('edit.match','edit.presence')]
        count=len(kids(setup,initial[3]))
        assert seq==['edit.match']+['edit.presence']*count+['edit.match']*count
    for op in (1,2):
        subset=[r for r in rows if r['operation']==op]
        runs=[r for r in subset if r['event']=='edit.run']
        expected=first if op==1 and case in ('anchor','empty','position','remote','partial') else []
        if op==2 and case in ('generate','metadata','stationary'):
            expected=first
        assert [(r['node_generation'],r['source_generation']) for r in runs]==[(x,first[0]) for x in expected]
        metadata=[r for r in subset if r['event']=='edit.metadata']
        want=[]
        if op==1 and case in ('parent','create','child','keys','compose','keylessdrop'):
            xs=kids(setup,second[0]) if case=='keys' else second
            if case=='keylessdrop':
                xs=xs+kids(setup,second[0])
            want=[(0,x) for x in xs]
            if action=='compose':
                want.extend((x,0) for x in xs)
        elif op==2 and case in ('metadata','stationary'):
            want=[(at(setup,first[-1])['first'],at(setup,second[0])['first'])]
        assert [(r['node_generation'],r['source_generation']) for r in metadata]==want
