# SPDX-License-Identifier: BSD-3-Clause
# Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_sorted.c, src/tree_data_hash.c and src/hash_table.c (BSD-3-Clause, © CESNET).
"""Independent expectations for the bounded move scripts, in script handle space."""
from base64 import b64decode
from contextlib import contextmanager
from functools import lru_cache
from pathlib import Path

from identity import cursor_schema_hash, requests
from producer_contract import storage
from protocol import encoded
from transport import read_script, split_refusal

STOP = 'boundary.merge2-driver-safe-prefix'
SORT = encoded('lyds_tree')
INSERT = '_lyht_insert_with_resize_cb'
REMOVE = 'lyht_remove_with_resize_cb'
ROOT = Path(__file__).parent / 'cases'


def hash_of(name, value=None):
    key = b''
    if value is not None:
        if name == 'v':
            # All the fixture uint32 values have a one-byte LYB representation.
            key = bytes([int(value)])
        if name == 'll':
            key = b64decode(value, validate=True)
    return cursor_schema_hash(dict(module=encoded('m'), name=encoded(name)+key.hex()))


class Table:
    """Independent bucket lists. Serial numbers count even the nested inserts."""
    def __init__(self, model, identity):
        self.model = model
        self.identity = identity
        self.mode = 1
        self.reset(8)

    def reset(self, size):
        self.buckets = [[] for _ in range(size)]
        self.free = list(range(size))

    def image(self):
        return (self.identity, self.mode, tuple(self.free),
                tuple(rec for bucket in self.buckets for rec in bucket))

    def change(self, x, key, remove=False, migration=None):
        with self.model.call(REMOVE if remove else INSERT, table=self):
            size = len(self.buckets)
            chain = self.buckets[key % size]
            if remove:
                item = next(rec for rec in chain if rec[:2] == (x, key))
                chain.remove(item)
                self.free.insert(0, item[2])
            else:
                self.model.serial += 1
                chain.append((x, key, self.free.pop(0), migration or self.model.serial))
            used = size - len(self.free)
            if 2*used >= size:
                self.mode = 2
            if 4*used >= 3*size or (size > 8 and 4*used < size and remove):
                assert not migration
                with self.model.call('lyht_resize', table=self):
                    prior = self.image()[-1]
                    self.reset(size//2 if remove else size*2)
                    for target, h, _, serial in prior:
                        self.change(target, h, migration=serial)


def check_table(t, image, b, observed):
    if image is None:
        assert t == {'present': False}, 'unexpected table'
        return
    identity, mode, free, records = image
    storage(t)
    assert t['continuity'] == ('observed' if observed else 'unknown')
    assert (t['identity'], t['mode'], tuple(t['free_chain'])) == (identity, mode, free)
    assert len(records) == len(t['chains'])
    for (x, key, slot, serial), rec in zip(records, t['chains'], strict=True):
        assert (rec['generation'], rec['hash'], rec['slot']) == (b[x], key, slot), 'registration history'
        if observed:
            assert rec['occurrence'] == serial, 'occurrence lifetime'


class Tree:
    """One selected annotation. The stored pointer can trail the current root."""
    def __init__(self, origin=None):
        self.origin = origin
        self.stored = self.root = 0
        self.child = {}
        self.parent = {}
        self.red = set()

    def rotate(self, x, side):
        y = self.child[x][side]
        p = self.parent[x]
        if p:
            self.child[p][self.child[p].index(x)] = y
        else:
            self.root = y
        self.parent[y] = p
        middle = self.child[y][1-side]
        self.child[x][side] = middle
        if middle:
            self.parent[middle] = x
        self.child[y][1-side] = x
        self.parent[x] = y

    def add(self, x, values):
        y, p = self.root, 0
        while y:
            p = y
            side = int(int(values[x]) >= int(values[p]))
            y = self.child[p][side]
        self.child[x] = [0, 0]
        self.parent[x] = p
        if not p:
            self.root = x
            return
        self.child[p][side] = x
        self.red.add(x)
        while self.parent[x] in self.red:
            p = self.parent[x]
            g = self.parent[p]
            side = self.child[g].index(p)
            uncle = self.child[g][1-side]
            if uncle in self.red:
                self.red.difference_update((p, uncle))
                self.red.add(g)
                x = g
                continue
            if x != self.child[p][side]:
                self.rotate(p, 1-side)
                p, x = x, p
            self.red.remove(p)
            self.red.add(g)
            self.rotate(g, side)
        self.red.discard(self.root)

    def image(self, owner, private):
        # A new item can move before its first completed command.
        if self.origin is None and not private:
            self.origin = owner
        edges = []
        def visit(x):
            if x:
                left, right = self.child[x]
                edges.append((x, self.parent[x], left, right, int(x in self.red)))
                visit(left)
                visit(right)
        if self.stored:
            visit(self.root)
        return self.origin or owner, self.stored, self.root if self.stored else 0, tuple(edges)


def check_slots(n, want, b):
    assert n['metadata'] == [SORT]*len(want), 'sorting annotation count'
    slots = n.get('rb_slots', [n] if want else [])
    for slot, (origin, stored, root, edges) in zip(slots, want, strict=True):
        if len(want) > 1:
            assert slot['origin'] == b[origin] and slot['owner'] == n['generation'], (
                'sorting provenance', slot['origin'], b[origin], slot['owner'], n['generation'])
        assert slot['rb_stored_root'] == b[stored] and slot['rb_root'] == b[root], 'RB publication'
        assert slot['rb'] == [dict(owner=n['generation'], node=b[x], parent=b[p], left=b[l],
                                   right=b[r], color=c) for x, p, l, r, c in edges], 'RB topology'


class Move:
    """Generate the full schedule from the request. Never read a replay to place a node."""
    def __init__(self, case):
        self.case = case
        self.names, self.values, self.slots, self.hashes = {}, {}, {}, {}
        self.forest, self.tables = {}, {}
        self.serial = 5  # bootstrap table, four instances and one schema entry
        self.working = 0
        self.steps = []

    def node(self, x, name, value=None):
        self.names[x], self.values[x] = name, value
        self.hashes[x] = hash_of(name, value)
        self.slots[x] = []
        if value is None:
            self.forest[x] = []

    def emit(self, event, x=0, anchor=0, table=None, output=0, private=True):
        links = {x: (0, x, 0) for x in self.names}
        for parent, items in self.forest.items():
            for i, g in enumerate(items):
                links[g] = (parent, items[i-1], items[i+1] if i+1 < len(items) else 0)
        nodes = {}
        for g, link in links.items():
            kids = self.forest.get(g)
            endpoints = None if kids is None else ((kids[0], kids[-1]) if kids else (0, 0))
            nodes[g] = (link, endpoints, tuple(tree.image(g, private) for tree in self.slots[g]))
        tables = {p: t.image() for p, t in self.tables.items()}
        self.steps.append((self.op, event, private, x, anchor, output, nodes, tables,
                           table.image() if table else None, self.working))

    @contextmanager
    def call(self, name, x=0, anchor=0, table=None):
        self.emit(name+'.before', x, anchor, table)
        yield
        self.emit(name+'.after', x, anchor, table)

    def transfer(self, src, dst):
        with self.call('lyds_move_meta', dst):
            self.slots[dst].append(self.slots[src].pop(0))

    def registration(self, p, x, remove=False):
        name = 'lyd_unlink_hash' if remove else 'lyd_insert_hash'
        self.emit(name+'.before', x)
        t = self.tables.get(p)
        if p:
            run = self.forest[p]
            build = not t and not remove and len(run) == 4
            if build:
                t = Table(self, len(self.tables)+2)
                self.emit('table.allocate', table=t)
                self.tables[p] = t
            if t:
                for g in run if build else [x]:
                    if not remove:
                        self.emit('lyd_insert_hash_add.before', g, table=t)
                    t.change(g, self.hashes[g], remove)
                    i = run.index(g)
                    kind = self.names[g]
                    if kind in ('ll', 'v') and (not i or self.names[run[i-1]] != kind):
                        h = hash_of(kind)
                        successor = i+1 < len(run) and self.names[run[i+1]] == kind
                        if remove:
                            t.change(g, h, True)
                            if successor:
                                t.change(run[i+1], h)
                        else:
                            if successor and not build:
                                t.change(run[i+1], h, True)
                            t.change(g, h)
                    if not remove:
                        self.emit('lyd_insert_hash_add.after', g, table=t)
        self.emit(name+'.after', x, table=None if remove else t)

    def unlink(self, p, x):
        with self.call('lyd_unlink_ignore_lyds', x):
            self.registration(p, x, True)
            self.forest[p].remove(x)

    def link(self, p, x, before=0, after=0, last=False, transfer=0, publish=None):
        if last:
            self.emit('lyd_insert_node_last.before', x, p)
        if p or before or after:
            run = self.forest[p]
            if before:
                name, anchor, pos = 'before_node', before, run.index(before)
            elif run:
                anchor = after or run[-1]
                name, pos = 'after_node', run.index(anchor)+1
            else:
                name, anchor, pos = 'only_child', p, 0
            with self.call('lyd_insert_'+name, x, anchor):
                run.insert(pos, x)
        if last:
            self.emit('lyd_insert_node_last.after', x, p)
        if transfer:
            self.transfer(transfer, x)
        if publish:
            publish.stored = publish.root
        self.registration(p, x)

    def sorted_insert(self, p, x, detach=False):
        run = [y for y in self.forest[p] if self.names[y] == 'v']
        leader = run[0]
        if not self.slots[leader]:
            d = Tree()
            self.slots[leader].append(d)
        d = self.slots[leader][0]
        if not d.root:
            # Cold runs here are already ordered, including equal siblings.
            for y in run:
                d.add(y, self.values)
            d.stored = d.root
        d.add(x, self.values)
        if detach:
            self.unlink(0, x)
        pred = next((y for y in reversed(run) if int(self.values[y]) <= int(self.values[x])), 0)
        self.link(p, x, after=pred, before=0 if pred else leader, transfer=0 if pred else leader,
                  publish=None if detach else d)
        return d

    def relocate(self, p, x, before=0):
        src = next(owner for owner, run in self.forest.items() if x in run)
        sorted_run = self.names[x] == 'v'
        if sorted_run:
            members = [y for y in self.forest[src] if self.names[y] == 'v']
            old = members[0]
            self.emit('producer.rb.select', x, old)
            if len(members) > 1 and self.slots[old]:
                tree = self.slots[old][0]
                if old == x:
                    self.transfer(x, members[1])
                # The single-move controls remove a red leaf, a one-child
                # root or a black two-child root with a red successor.
                if x in tree.child:
                    members.remove(x)
                    root = members[1] if len(members) == 3 else members[0]
                    tree.__init__(tree.origin)
                    for y in [root]+[v for v in members if v != root]:
                        tree.add(y, self.values)
                    if len(members) == 3:
                        tree.red.clear()
                    tree.stored = tree.root
        self.unlink(src, x)
        if sorted_run and any(self.names[y] == 'v' for y in self.forest[p]):
            if self.slots[x]:
                self.slots[x].pop(0)
            self.sorted_insert(p, x)
        else:
            self.link(p, x, before=before, last=not before)

    def whole(self):
        # The schema/ordinary prefixes are fixed independently of the RB run.
        if self.case == 'empty':
            for x in self.forest[0].copy():
                self.unlink(0, x)
                self.link(1, x)
            return
        if self.case == 'schema':
            for x, anchor in [(21, 11), (22, 13), (23, -22), (25, 13), (24, -25)]:
                self.unlink(0, x)
                self.link(1, x, before=max(0, anchor), after=max(0, -anchor))
            return
        if self.case == 'defined':
            d = self.slots[21][0]
            self.emit('lyds_merge_nodes2_front.before', 11)
            d.add(11, self.values)
            self.working = d.root
            self.unlink(0, 21)
            self.link(1, 21, before=11)
            self.emit('lyds_merge_nodes2_front.after', 21)
            self.transfer(21, 21)
            with self.call('lyds_merge_nodes2_among', 21):
                d.add(12, self.values)
                self.unlink(0, 22)
                self.link(1, 22, after=11)
            with self.call('lyds_merge_nodes2_back'):
                self.unlink(0, 23)
                self.link(1, 23, after=12)
            self.working = 0
            return
        if self.case == 'mixed':
            for x in (21, 22):
                self.unlink(0, x)
                self.link(1, x, before=12)
        if self.case == 'cold':
            d = Tree()
            self.slots[11].append(d)
            for x in (11, 12):
                d.add(x, self.values)
            self.unlink(1, 12)
            self.link(1, 12, before=11, transfer=11)
            d.stored = d.root
        leader = self.forest[0][0]
        if self.slots[leader]:
            self.emit('move.nodes3', leader, 12)
            source = self.slots[leader].pop(0)
            self.emit('move.released', leader, 12)
            def postorder(x):
                if x:
                    for child in source.child[x]:
                        yield from postorder(child)
                    yield x
            order = list(postorder(source.root))
        else:
            self.emit('move.nodes1', leader, 12)
            order = [x for x in self.forest[0] if self.names[x] == 'v']
        for x in order:
            d = self.sorted_insert(1, x, True)
        d.stored = d.root
        for x in self.forest[0].copy():
            self.unlink(0, x)
            self.link(1, x)

    def command(self, op, fields):
        self.op = op
        cmd, *args = fields
        output = 0
        if cmd in ('root', 'term', 'dup', 'parse', 'child'):
            output = int(args[0])
        if cmd == 'root':
            self.node(output, 'c')
        elif cmd == 'parse':
            self.node(1, 'c')
            self.link(0, 1, last=True)
            self.node(11, 'i')
            self.link(1, 11, last=True)
            for x, name in enumerate('abcd', 101):
                self.node(x, name, name.upper())
                self.link(11, x, last=True)
        elif cmd in ('term', 'dup'):
            x = output
            if cmd == 'dup':
                src, p, opts = map(int, args[1:])
                assert opts in (64, 66)
                self.node(x, 'v', self.values[src])
                if opts == 64:
                    self.slots[x] = [Tree() for _ in self.slots[src]]
            else:
                p = int(args[1])
                self.node(x, args[2], args[3])
            if cmd == 'term' and args[2] == 'v' and any(self.names[g]=='v' for g in self.forest[p]):
                self.sorted_insert(p, x)
            else:
                self.link(p, x, last=True)
        elif cmd == 'detach-siblings':
            run = self.forest[2].copy()
            assert run[0] == int(args[0])
            self.forest[0] = []
            for x in run:
                self.unlink(2, x)
                if self.forest[0]:
                    self.link(0, x, after=self.forest[0][-1])
                else:
                    self.forest[0].append(x)
        elif cmd in ('attach', 'before'):
            a, x = map(int, args)
            if self.forest.get(0):
                assert a == 1 and x == self.forest[0][0] and len(self.forest[0]) > 1
                if self.case.startswith('merge2-'):
                    assert x == 21 and self.slots[21][0].root and not self.slots[11]
                    cmd = STOP
                else:
                    self.whole()
            elif cmd == 'before':
                self.relocate(next(p for p, run in self.forest.items() if a in run), x, a)
            else:
                self.relocate(a, x, 21 if self.case == "relocate" else 0)
        elif cmd == 'U':
            self.registration(1, int(args[0]), True)
        elif cmd in ('schema', 'print'):
            self.emit('read.schema' if cmd == 'schema' else 'public.result', private=False)
        else:
            assert cmd in ('child', 'dump', 'context')
        self.emit(cmd, output=output, private=False)


@lru_cache(maxsize=1)
def fixtures():
    from move_test import EXPECTED
    profiles = {}
    for case in list(EXPECTED) + ['merge2-'+s for s in ('before','defined','successor','unsorted')]:
        legacy = case.startswith('merge2-')
        cmd = requests(read_script(ROOT / (('' if legacy else 'move/') + case + '.calls')))
        if legacy:
            if cmd[-1] == ['print','1']: cmd.pop()
            assert cmd[-1] == ['attach','1','21']
        for length in (range(1, len(cmd)+1) if case == 'defined' else (len(cmd),)):
            profiles[tuple(map(tuple, cmd[:length]))] = case
    for script in read_script(ROOT / 'move/refuse.calls').rstrip().split('\n\n'):
        prefix, _ = split_refusal(script+'\n')
        profiles[tuple(map(tuple, requests(prefix)))] = 'refusal'
    return profiles


@lru_cache(maxsize=40)
def expected(cmd):
    model = Move(fixtures()[cmd])
    for op, fields in enumerate(cmd, 1):
        model.command(op, fields)
    return model


def profile(req):
    # No caching or simulation of arbitrary requests. Only these bounded
    # fixture schedules have the preconditions for the model above.
    if not req or len(req) > 24:
        return None
    cmd = tuple(map(tuple, req))
    return expected(cmd) if cmd in fixtures() else None


def compare(model, rows, hooks):
    from move_test import EXPECTED
    observed = rows[0]['allocation_scope'] == 'every-allocation'
    assert not hooks or observed
    steps = [step for step in model.steps if hooks or not step[2]]
    assert len(rows) == len(steps)+1, 'incomplete move schedule'
    b = {v['handle']: v['generation'] for v in rows[-1]['bindings']}
    b[0] = 0
    assert all(0 < g <= len(rows[-1]['nodes']) for x, g in b.items() if x)
    if model.case == 'descendant':
        assert 11 in b
        for n in rows[-1]['nodes']:
            if n.get('parent') == b[11]:
                b[101+'abcd'.index(bytes.fromhex(n['schema']).decode())] = n['generation']
    assert set(b) == set(model.names) | {0}
    assert len(set(b.values())) == len(b)
    prints, winners = EXPECTED.get(model.case, ([], []))
    printed, selected = iter(prints), iter(winners)
    bootstrap = rows[0]['nodes']
    assert len(bootstrap) == 5 and not rows[0]['diagnostics'] and not rows[0]['rc']
    if model.case == 'descendant':
        bootstrap = [dict(n, context=0) for n in bootstrap]
    previous = rows[0]
    for r, step in zip(rows[1:], steps, strict=True):
        op, event, private, x, anchor, output, nodes, tables, table, working = step
        assert (r['operation'], r['event'], r['rc']) == (op, event, 0), (model.case, op, event, r['event'])
        if event == 'public.result':
            assert r['json'] == encoded(next(printed))
            continue
        if event == 'read.schema':
            assert r['winner'] == b[next(selected)]
            continue
        assert not r['diagnostics'] and r['logs'] == (rows[0]['logs'] if event == 'context' else [])
        assert (r['node_generation'], r['source_generation']) == (b[x], b[anchor]), (event, x, anchor)
        assert (r['output_handle'], r['output_generation']) == (output, b[output])
        assert r.get('working_rb_root') == (b[working] if working else None)
        assert ('table' in r) == bool(table), ('helper table', event)
        if table:
            check_table(r['table'], table, b, observed)
        count = len(tables)+1+(event == 'table.allocate')
        assert r['tables'] == [dict(identity=i, alive=True) for i in range(1, count+1)], 'table registry'
        assert len(r['nodes']) == 5+len(nodes) and r['nodes'][:5] == bootstrap, 'unexpected allocation'
        if event in ('print', 'schema', 'dump', STOP):
            for field in ('nodes', 'bindings', 'tables', 'schemas'):
                assert r[field] == previous[field], ('nonmutating command', field)
        previous = r
        for g, (links, ends, slots) in nodes.items():
            assert 0 < b[g] <= len(r['nodes'])
            n = r['nodes'][b[g]-1]
            assert n['generation'] == b[g] and n['alive'] and n['context'] == 1
            assert (n['schema'], n['hash']) == (encoded(model.names[g]), model.hashes[g]), (event, g, n['hash'])
            assert n['flags'] == (5 if ends == (0, 0) or (model.case == 'descendant' and
                                   g == 1 and 11 in nodes and nodes[11][1] == (0, 0)) else 4), (op, event, g, 'flags')
            assert tuple(n[k] for k in ('parent','prev','next')) == tuple(b[h] for h in links), (op, event, g, links)
            if ends is not None:
                assert n['nodetype'] == 1 and (n['first'], n['tail']) == tuple(b[h] for h in ends)
                check_table(n['table'], tables.get(g), b, observed)
            else:
                assert n['nodetype'] == (8 if model.names[g] in ('v','ll') else 4)
                assert n['value'] == encoded(model.values[g])
            check_slots(n, slots, b)
