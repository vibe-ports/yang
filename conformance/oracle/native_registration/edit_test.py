# SPDX-License-Identifier: BSD-3-Clause
"""Finite G8 and G9 public-call controls. No trace files are inputs."""
import json
from pathlib import Path
from types import SimpleNamespace

from drivers import verify_pair
from edit_contract import History, seed, lookup, decisions
from edit_mutations import mutations
from producer_contract import storage
from protocol import EDIT_EVENTS, EDIT_STEPS, encoded, messages, shape, text
from transport import read_script, replay_rows, run

# Order is also the independent admission visit count. Snapshot counts
# exclude address reuse, which depends on the allocator.
CASES = {
    'linear': ('collect', 53, 23), 'indexed': ('collect', 118, 41),
    'state': ('collect', 96, 39), 'keyless': ('collect', 114, 49),
    'pending': ('merge', 130, 133), 'nested': ('merge', 162, 18),
    'any': ('merge', 80, 61), 'parent': ('apply', 187, 15),
    'child': ('apply', 187, 45), 'create': ('apply', 187, 161),
    'keys': ('apply', 139, 30), 'payload': ('apply', 138, 67),
    'delete': ('apply', 120, 22), 'anchor': ('apply', 282, 50),
    'position': ('apply', 75, 17), 'remote': ('apply', 122, 17),
    'partial': ('apply', 103, 20), 'ancestor': ('add', 94, 55),
    'generate': ('generate', 114, 133), 'metadata': ('generate', 73, 48),
    'same': ('generate', 91, 31), 'compose': ('compose', 166, 59),
    'reverse': ('reverse', 235, 235), 'collision': ('reverse', 235, 225),
    'value': ('reverse', 52, 15), 'defaults': ('reverse', 52, 15),
    'empty': ('apply',60,17), 'stationary': ('generate',41,46),
    'tag': ('generate',9,19), 'keycopy': ('merge',25,27),
    'keylesscopy': ('merge',62,45), 'keylessdrop': ('compose',79,20),
    'sorted': ('merge',39,44),
}
READY = 'driver.ready.actual-children-callback'
STOP = {'parent': 1, 'child': 3, 'keys': 2}
CALLS = dict(parent='c', child='cpq', create='cpqrsuuu', keys='cl', payload='ca',
             delete='cp', anchor='cLL', position='cu', remote='cu', partial='c', empty='cL')
FOUR = dict(p='P', q='Q', r='R', s='S')
NONE = {'@': {'yang:operation': 'none'}}
TAG = {'@': {'m:tag': 'T'}}
CREATE = {'yang:operation': 'create'}
ORDER = ['QQ==', 'Qg==', 'Qw==', 'RA==', 'RQ==', 'Rg==', 'SA==']


def expected(case):
    def keyed(*values):
        return [dict(k='K', x=str(i)) for i in values]

    def replace(value):
        return {'yang:operation': 'replace', 'yang:orig-default': False, 'yang:orig-value': value}

    if case in ('same', 'compose', 'keylessdrop'):
        return '{}'
    if case in ('reverse', 'collision'):
        values = ORDER if case == 'reverse' else ['Qg==', 'KpfzBg==', 'QQ==', 'Qw==', 'RA==', 'RQ==', 'SA==']
        content = NONE | {'ll': values[::-1], '@ll': [
            {'yang:operation': 'delete', 'yang:orig-value': v} for v in ([''] + values[:-1])[::-1]]}
    elif case == 'generate':
        content = dict(NONE)
        for k, v in FOUR.items():
            content.update({k: v, '@'+k: CREATE})
        content['l'] = [keyed(1)[0] | {'@x': replace('0')}]
    else:
        content = {
            'linear': dict(l=keyed(2)), 'indexed': FOUR | dict(l=keyed(2)),
            'state': FOUR | dict(u=['b', 'a']), 'keyless': FOUR | dict(n=[dict(x='b'), dict(x='a')]),
            'pending': FOUR | dict(l=keyed(1, 2)), 'nested': FOUR | dict(l=keyed(3, 4)),
            'any': dict(a=dict(c=FOUR)), 'payload': dict(a=dict(c=FOUR)),
            'parent': TAG, 'child': TAG | dict(p='P', q='Q'),
            'create': TAG | FOUR | dict(u=list('abc')), 'keys': dict(l=[dict(k='K')]),
            'delete': dict(p='new', q='Q', s='S'),
            'anchor': dict(ll=['Qw==', 'QQ==', 'Rw==', 'Qg=='] + ORDER[3:]),
            'position': dict(u=list('abc')), 'remote': FOUR,
            'partial': dict(p='P', q='Q', ll=['KpfzBg==', 'QQ==']),
            'empty': dict(ll=['QQ==','']),
            'stationary': NONE | {'l':[{'k':'B','@k':{'yang:meta-replace':'m:tag=new','yang:meta-orig':'m:tag=old'}}]},
            'tag': {'@':{'yang:operation':'none','yang:meta-create':'m:tag=T'}},
            'keycopy': {'l':[{'k':'K','@k':{'m:tag':'T'}}]},
            'keylesscopy': FOUR | dict(n=[dict(x='a')]), 'keylessdrop': {},
            'sorted': dict(v=[1,2,3,4]), 'defaults': NONE,
            'value': NONE | {'p': 'old', '@p': replace('new')},
            'ancestor': NONE | {'l': [{'k': 'K', 'x': '1', '@x': CREATE, 'y': '2', '@y': CREATE}]},
            'metadata': NONE | {'l': [{'@': {'yang:operation': 'replace', 'yang:key': [None],
                                              'yang:orig-key': "[k='A']"}, 'k': 'B',
                                        '@k': {'yang:meta-replace': 'm:tag=new', 'yang:meta-orig': 'm:tag=old'}}]},
        }[case]
    return json.dumps({'m:c': content}, separators=(',', ':'))


def live(row, g):
    assert 0 < g <= len(row['nodes'])
    n = row['nodes'][g-1]
    assert n['generation'] == g and n['alive']
    return n


def children(row, parent):
    g = parent['first']
    out = []
    prev = parent['tail']
    while g:
        n = live(row, g)
        assert len(out) < 64 and n['parent'] == parent['generation'] and n['prev'] == prev
        out.append(g)
        prev, g = g, n['next']
    assert (out[-1] if out else 0) == parent['tail']
    return out


def handles(row):
    return {b['handle']: b['generation'] for b in row['bindings']}


def image(row, known):
    # Anchor surviving nodes to the first completed path that names them.
    # This keeps equal-valued siblings distinct after movement and reversal.
    roots = handles(row)
    assert len(roots) == len(row['bindings'])
    seen = set()

    def visit(g, path):
        assert g not in seen and len(seen) < 64
        seen.add(g)
        known.setdefault(g, (row['operation'], path))
        n = live(row, g)
        if 'first' in n:
            for i, c in enumerate(children(row, n)):
                visit(c, path+(i,))

    for h, g in roots.items():
        if g:
            n = live(row, g)
            assert n['id'] == h and n['parent'] == n['next'] == 0 and n['prev'] == g
            visit(g, (h,))
    assert seen == {n['generation'] for n in row['nodes'] if n['alive'] and n['creation_operation']}
    assert len({known[g] for g in seen}) == len(seen)
    data = {}
    for g in seen:
        n = live(row, g)
        key = known[g]
        mapped = {k: known[v] if v else None for k, v in n.items() if k in ('prev','next','parent','first','tail')}
        table = n.get('table', {})
        if table.get('present'):
            mapped['table'] = {k: v for k, v in table.items() if k not in ('identity', 'continuity', 'chains')}
            mapped['table']['chains'] = [{**rec, 'generation': known[rec['generation']], 'occurrence': None}
                                         for rec in table['chains']]
        for k in ('schema','nodetype','key','context','context_generation','hash','flags','metadata','annotations','value','hints','id'):
            if k in n:
                mapped[k] = n[k]
        data[key] = mapped
    return data


def check_collect(case, rows, setup, private):
    xs = children(setup, live(setup, handles(setup)[1]))
    a, b = xs[0 if case == 'linear' else 4], xs[-1]
    seq = [(r['event'], r['node_generation'], r['source_generation']) for r in rows
           if r['event'] in ('edit.member', 'edit.used')]
    assert seq == [('edit.member', a, b), ('edit.member', b, b), ('edit.used', a, a),
                   ('edit.used', b, a), ('edit.used', 0, a)]
    calls = [(r['left'], r['right'], r['options']) for r in rows if r['event'] == 'read.compare']
    want = []
    for t in (b, a):
        if case == 'linear':
            want += [(t, a, 0), (t, b, 0)]
        else:
            full = int(case in ('keyless', 'state'))
            want += [(t, a, full), (t, a, 0)]
            if case == 'keyless':
                mid = xs[-2]
                want += [(a, mid, 0), (mid, t, 1), (mid, b, 0)]
            else:
                want.append((a, b, 0))
            want.append((b, t, full))
    assert calls == (want if private else [])


def callbacks(case, rows, setup):
    calls = [r for r in rows if r['event'] == 'edit.callback']
    assert len(calls) == len(CALLS.get(case, ''))
    for i, (row, name) in enumerate(zip(calls, CALLS.get(case, '')), 1):
        x, d = live(row, row['node_generation']), live(setup, row['source_generation'])
        assert x['schema'] == d['schema'] == encoded('ll' if name == 'L' else name)
        assert x.get('value') == d.get('value') and row['rc'] == (3 if STOP.get(case) == i else 0)
        if name == 'c' and case in ('create', 'parent', 'child'):
            assert d['table']['size'] == 16 and not x['first'] and not x['table']['present']
            assert x['metadata'] == [encoded('tag')]
        if name == 'l':
            assert d['table']['size'] == 8 and not x['table']['present']
            assert children(row, x) == [x['first']] and live(row, x['first'])['key']
        if name == 'a':
            assert x['first'] != d['first'] and live(row, x['first'])['table']['used'] == 4
        if name == 'u' and case == 'remote':
            assert x['parent'] == handles(setup)[1]


def hooks(case, rows, setup):
    action = [r for r in rows if r['operation'] == 2]
    selected = lambda name: [r for r in action if r['event'] == 'edit.'+name]
    # Resolve each expected match through the original trees. Handles are
    # stable across allocation modes. Generations need not agree.
    roots = handles(setup)

    def at(path):
        if not path:
            return 0
        g = roots[int(path[0])]
        for offset in path[1:]:
            g = children(setup, live(setup, g))[int(offset)]
        return g

    # Preparation only generates flat changes. Match terms by schema
    # and ordered instances by their typed values in both passes.
    prepare = []
    if CASES[case][0] in ('apply', 'reverse', 'compose'):
        a, b = roots.get(1), roots[2]
        if a:
            prepare.append((b, a))
            for src, dst in ((a, b), (b, a)):
                for g in children(setup, live(setup, src)):
                    x = live(setup, g)
                    candidates = [i for i in children(setup, live(setup, dst))
                                  if live(setup, i)['schema_identity'] == x['schema_identity']]
                    if x['schema'] in (encoded('ll'), encoded('u')):
                        candidates = [i for i in candidates if live(setup, i)['value'] == x['value']]
                    prepare.append((next(iter(candidates), 0), g))
            prepare.append((a, b))
        else:
            prepare = [(0, b)] * (2 if CASES[case][0] == 'compose' else 1)
    assert prepare == [(r['node_generation'], r['source_generation']) for r in rows
                       if r['operation'] == 1 and r['event'] == 'edit.match'], case

    expected_matches = {
        'empty':'1/3','stationary':'2/1 20/10 10/20 1/2','tag':'2/1 1/2','keylessdrop':'3/4 30/40',
        'keys': '1/3', 'payload': '1/3', 'position': '1/3', 'remote': '4/3', 'partial': '4/3',
        'anchor': '1/3 12/30', 'delete': '1/3 10/30 12/31',
        'generate': '2/1 24/10 241/101 101/241 /20 /21 /22 /23 10/24 1/2',
        'metadata': '2/1 21/10 20/11 11/20 10/21 1/2',
        'same': '2/1 20/10 21/11 22/12 23/13 10/20 11/21 12/22 13/23 1/2',
        'compose': '3/4 30/40 31/41 32/42 33/43',
    }
    want = [tuple(at(path) for path in pair.split('/')) for pair in expected_matches.get(case, '').split()]
    got = [(r['node_generation'], r['source_generation']) for r in selected('match')]
    assert got == want, (case, got, want)
    if case in ('reverse', 'collision'):
        boundary, = selected('reverse')
        g = boundary['node_generation']
        p = live(boundary, live(boundary, g)['parent'])
        assert children(boundary, p) == [g] and p['table']['size'] == 8
        src = live(setup, handles(setup)[3])
        assert src['table']['size'] == 16 and live(boundary, g)['source'] == src['tail']
        copied = {n['source']: n['generation'] for n in boundary['nodes'] if n['creation_operation'] == 2}
        group = [copied[c] for c in children(setup, src)]
        assert all(not live(boundary, c)['parent'] for c in group[:-1])
        unlinks = [r['node_generation'] for r in action[:action.index(boundary)] if r['event']=='lyd_unlink_hash.before']
        arrivals = [r['node_generation'] for r in action[action.index(boundary):] if r['event']=='lyd_insert_hash.after']
        assert unlinks == group[:-1] and arrivals == group[-2::-1]
    if case == 'metadata':
        row, = selected('metadata')
        a, b = (live(setup, handles(setup)[h]) for h in (1, 2))
        left, right = live(setup, a['tail']), live(setup, b['first'])
        assert (row['node_generation'], row['source_generation']) == (left['first'], right['first'])
        assert [r['node_generation'] for r in selected('run')] == children(setup, a)
    if case == 'compose':
        src = handles(setup)[4]
        assert [(r['node_generation'], r['source_generation'], r['rc']) for r in selected('presence')] == [
            (g, src, 0) for g in children(setup, live(setup, handles(setup)[3]))]
    if case == 'pending':
        assert [r['rc'] for r in selected('merge')] == [0, 0, 0, 1, 1, 1, 0]
        assert [bool(r['node_generation']) for r in selected('merge')] == [True]*3 + [False]*4
    if case == 'nested':
        a, b = children(setup, live(setup, handles(setup)[1]))[-2:]
        assert [r['node_generation'] for r in selected('merge')] == [
            handles(setup)[1], a, live(setup, a)['tail'], b, live(setup, b)['tail']]


def check(case, rows, role, events):
    action, prep_count, run_count = CASES[case]
    private = role and events
    lines = [[], [encoded(case)], [encoded(action)], [encoded('probe')]]
    counts = [0]*4
    step, stack, public, known, projections = 0, [], [], {}, []
    history = History(case,action,role,private)
    for r in rows:
        event = r['event']
        assert step < 4
        assert r['operation'] == step and r['request'] == lines[step]
        shape(r, False, False, edits=True)
        if event.endswith('address-reuse'):
            history.reuse(r)
            continue
        counts[step] += 1
        if event == 'public.result':
            assert step == 3 and not r['rc'] and text(r['json']) == expected(case)
            public.append(r['json'])
            continue
        if event == 'read.compare':
            assert private and step == 2 and action == 'collect'
            continue
        history.snapshot(r,stack)
        assert r['allocation_scope'] == ('every-allocation' if role else 'survivors-and-observed-frees')
        assert r['node_count'] == len(r['nodes']) <= 64 and r['table_count'] == len(r['tables'])
        for i, n in enumerate(r['nodes'], 1):
            assert n['generation'] == i and n['creation_operation'] <= step and 0 <= n['source'] < i
            if n['alive']:
                schema = r['schemas'][n['schema_identity']-1]
                assert schema['name'] == n['schema'] and schema['nodetype'] == n['nodetype']
                assert n['context_generation'] == schema['context'] == 1
                if 'table' in n:
                    storage(n['table'])
        if 'table' in r:
            storage(r['table'])
        if event.endswith('.before'):
            stack.append((event[:-7], r['node_generation'],r['source_generation']))
        if event.endswith('.after'):
            assert stack.pop() == (event[:-6], r['node_generation'],r['source_generation'])
        if event in EDIT_STEPS or event == READY:
            assert not stack and event == [READY, 'edit.prepare', 'edit.action', 'edit.probe'][step]
            assert not any(r[k] for k in ('node_generation','source_generation'))
            assert r['rc'] == (3 if step == 2 and (case in STOP or case == 'partial') else 0)
            if step:
                assert r['visits'] == (list(CASES).index(case)+1 if step == 1 else 1)
                diag, logs = [], []
                if case == 'partial' and step < 3:
                    diag = logs = [6 if step == 1 else 3]
                if case == 'collision' and step == 2:
                    diag, logs = [6]*6, [6]+[3,6]*5
                assert [d['code'] for d in r['diagnostics']] == diag and [d['code'] for d in r['logs']] == logs
                for d in r['diagnostics']+r['logs']:
                    assert 'msg' in d and 'path' not in d and 'apptag' not in d and 'schema_path' not in d
                for d in messages(r['diagnostics']+r['logs']):
                    msg = 'Internal error.'
                    if d['code'] == 3:
                        msg = ('Invalid argument hash (lyht_remove_with_resize_cb()).' if case == 'collision'
                               else 'Node "ll" instance to insert next to not found.')
                    assert text(d['msg']) == msg
                projections.append((image(r,known), messages(r['diagnostics']),messages(r['logs'])))
            if step == 1:
                setup = r
            if step == 2:
                completed = r
            step += 1
        elif event in ('edit.member','edit.used','edit.callback','edit.lookup'):
            assert step == (3 if event == 'edit.lookup' else 2)
        else:
            assert private and step in (1,2)
            if event in EDIT_EVENTS:
                assert event not in EDIT_STEPS
    assert step == 4 and len(public) == 1 and projections[1][0] == projections[2][0]
    assert counts[1:3] == ([prep_count,run_count] if private else
                          [1,1+len(CALLS.get(case,''))+5*(action=='collect')]), (case, counts)
    assert not history.pending and not history.retiring and not history.storage.expected
    assert [r['event'] for r in rows if r['operation']==3]==(
        ([] if case in ('parent','same','compose','keylessdrop','tag') else ['edit.lookup'])+['public.result','edit.probe'])
    decisions(case,action,rows,setup,completed,private)
    callbacks(case, rows, setup)
    if action == 'collect':
        check_collect(case, rows, setup, private)
    if private:
        hooks(case, rows, setup)
    lookups = [r for r in rows if r['event'] == 'edit.lookup']
    assert len(lookups) == int(case not in ('parent','compose','same','tag','keylessdrop'))
    if lookups:
        row, = lookups
        lookup(case,action,row)
        target = live(completed,row['source_generation'])
        winner = live(completed,row['node_generation'])
        assert not row['rc'] and winner['schema_identity'] == target['schema_identity']
        assert live(completed,target['parent'])['tail'] == target['generation']
        projections.append((known[target['generation']],known[winner['generation']]))
    return projections+[seed(rows[0]),public]


def sensitivity(case, rows):
    # Corrupt each distinct decision at its first observation. A valid
    # record count alone cannot detect an operand or status substitution.
    fields = {'edit.prepare': 'visits', 'edit.action': 'rc', 'edit.probe': 'visits',
              'edit.lookup': 'node_generation', 'edit.callback': 'source_generation',
              'edit.reverse': 'node_generation', 'edit.member': 'node_generation',
              'edit.used': 'source_generation', 'edit.match': 'source_generation',
              'read.compare': 'options'}
    for i, row in enumerate(rows):
        key = fields.pop(row['event'], None)
        if key is None:
            continue
        changed = rows.copy()
        changed[i] = {**row, key: row[key]+1 if key in ('rc', 'visits', 'options') else 0}
        try:
            check(case, changed, True, True)
        except AssertionError:
            continue
        raise AssertionError(('accepted altered edit evidence', case, row['event'], key))


def boundaries(rows,out):
    lines = out.splitlines(keepends=True)
    assert len(lines)==len(rows)
    ends, offset = [], 0
    for line,row in zip(lines,rows,strict=True):
        offset += len(line)
        if row['event'] in EDIT_STEPS or row['event']==READY:
            ends.append(offset)
    assert len(ends)==4 and ends[-1]==len(out)
    return ends


def refusals(case,action,script):
    for i,prefix in enumerate(('',case+'\n',case+'\n'+action+'\n',script)):
        yield i,prefix,('dump\n', 'probe\n' if i!=2 else action+'\n',
                        case+'\n' if i and (i!=1 or case!=action) else 'apply extra\n','probe\x00\n','x'*1024+'\n')


def exact_prefix(want, before, after):
    return ((before.returncode, after.returncode) == (0, 4)
            and before.stdout == want == after.stdout)


def verify(binary, plain):
    from edit_api_test import verify_calls
    verify_pair(binary, plain)
    verify_calls()
    root = Path(__file__).parent / 'cases' / 'edits'
    assert set(CASES) == {p.stem for p in root.glob('*.calls')}
    for case, (action, _, _) in CASES.items():
        script = read_script(root / (case+'.calls'))
        assert script == f'{case}\n{action}\nprobe\n'
        peer = None
        for mode in ('--quiet','--events'):
            for driver, role in ((binary,True),(plain,False)):
                cmd = [str(driver),mode,'--edits']
                full = run(cmd,input=script)
                assert full.returncode == 0, (case,full.returncode)
                rows = replay_rows(full.stdout,role)
                current = check(case,rows,role,mode=='--events')
                if role and mode == '--events':
                    sensitivity(case, rows)
                assert peer is None or peer == current, (case,mode,role)
                peer = current
                for name,bad in mutations(case,rows,role and mode=='--events'):
                    try:
                        check(case,bad,role,mode=='--events')
                    except (AssertionError, KeyError, ValueError, IndexError, StopIteration):
                        continue
                    raise AssertionError(('accepted mutation',case,role,mode,name))
                ends = boundaries(rows,full.stdout)
                for i,prefix,invalid in refusals(case,action,script):
                    want=full.stdout[:ends[i]]
                    before=full if prefix==script else run(cmd,input=prefix)
                    assert before.returncode==0 and before.stdout==want
                    for line in invalid:
                        after=run(cmd,input=prefix+line)
                        assert exact_prefix(want,before,after), (case,mode,role,i)
                    # Matching truncations used to pass the startswith check.
                    short = full.stdout[:ends[i-1]] if i else b''
                    assert not exact_prefix(want, SimpleNamespace(stdout=short,returncode=0),
                                            SimpleNamespace(stdout=short,returncode=4))
    print(json.dumps(dict(edit_cases=len(CASES),refusals=20*len(CASES),builds=2,modes=2)))


if __name__=='__main__':
    # The Go bridge passes the original bounded bytes before decoding any
    # typed image. Return only the normalized cross-build projection.
    import sys
    from transport import MAX_STDOUT
    case, role, mode = sys.argv[1:]
    assert role in ('0','1') and mode in ('--events','--quiet')
    raw=sys.stdin.buffer.read(MAX_STDOUT+1)
    result=check(case,replay_rows(raw,role=='0'),role=='0',mode=='--events')
    def stable(value):
        if isinstance(value,dict):
            return [(k,stable(v)) for k,v in sorted(value.items())]
        if isinstance(value,(tuple,list)):
            return [stable(x) for x in value]
        return value
    print(json.dumps(stable(result),ensure_ascii=True))
