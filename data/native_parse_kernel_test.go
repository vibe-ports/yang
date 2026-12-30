// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/parser_common.c, src/parser_json.c, src/tree_data_free.c and src/tree_data.c (BSD-3-Clause, © CESNET).

package data

import (
	"context"
	"errors"
	"io"
	"unsafe"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
)

// A ticket belongs to one existing G1 sibling set. The controlled streams
// supply typed nodes, opaque anchors, XML closing tags and JSON member
// boundaries. Links are the native frontier. A pending run has a separate
// append-order slot for each instance until a reader requests publication.
type parseTicket struct {
	*producerUnit
	parent       *nativeChild
	table, outer *nativeTable
	// Enrolled allocations are fixed when the sibling sets are supplied.
	destination, enclosing parseSet
	parsed                 *parsedEntry
	current                parsedEntry
	opaque                 map[*nativeChild]*parsedEntry
	subtrees               map[*nativeTable]*nativeChild
	undoParse              *parseUndo
	run                    parseRun
	refused, published     int
}

type parseSet struct {
	owner *nativeChild
	table *nativeTable
	node  *Node
	sn    *schema.Node
}

func parseDestination(owner *nativeChild, table *nativeTable) parseSet {
	set := parseSet{owner: owner, table: table}
	if owner != nil && owner.node != nil {
		set.node, set.sn = owner.node, owner.node.schema
	}
	return set
}

// The fixture owns one root set. An attached list has its own empty
// child table, while its parent registration stays in the root set.
func newParseTicket(q *producerProbe, parent *nativeChild) *parseTicket {
	dst := parseDestination(q.parent, q.table)
	var outer parseSet
	if parent != q.parent {
		outer = dst
		dst = parseDestination(parent, &nativeTable{owner: q.h})
	}
	return &parseTicket{producerUnit: &q.producerUnit, parent: parent, table: dst.table, outer: outer.table,
		destination: dst, enclosing: outer}
}

func (p *parseTicket) enroll() error {
	if err := p.ancestry(p.parent, nil); err != nil {
		return err
	}
	if p.destination != parseDestination(p.parent, p.table) || p.enclosing != parseDestination(p.parent.parent, p.outer) ||
		p.table == p.outer || (p.parent.parent == nil) != (p.outer == nil) {
		return errInProgress
	}
	for n := p.parent; n != nil; n = n.parent {
		if err := p.h.pay(1); err != nil {
			return err
		}
		sn := n.node.schema
		if sn == nil || sn.Kind != schema.Container && sn.Kind != schema.List && sn.Kind != schema.RPC ||
			n.parent == nil && sn.Parent != nil || sn.Kind == schema.RPC && n != p.parent {
			return errInProgress
		}
		if n.first != nil && (!p.member(n, n.first) || !p.member(n, n.first.prev)) {
			return errInProgress
		}
	}
	return nil
}

type parsedEntry struct {
	prev    *parsedEntry
	child   *nativeChild
	subtree *nativeTable
}

type parseUndo struct {
	prev    *parseUndo
	restore func()
}

type parseSlot struct {
	next  *parseSlot
	child *nativeChild
}

type parseRun struct {
	published   bool
	leader      *nativeChild
	first, last *parseSlot
	count       uint32
	dirty       bool
}

// This journal owns metadata and the topology changes made by the
// existing RB primitives. Link and table undo remains with producerUnit.
func (p *parseTicket) touchParse() (*parseUndo, error) {
	if !p.running {
		return nil, errInProgress
	}
	if err := p.h.alloc(uint64(unsafe.Sizeof(parseUndo{}))+128, 2); err != nil {
		return nil, err
	}
	a := &parseUndo{prev: p.undoParse}
	p.undoParse = a
	return a, nil
}

func (p *parseTicket) place(d *dirtyOrder, n *Node, parent *dirtyOrderNode, left bool) error {
	// A previous flush spent the original slots' credits. Pay again
	// only on the next inversion, before changing the retained tree.
	if p.run.published && (left || p.bindings[parent.node] != p.run.last.child) {
		if err := p.h.pay(uint64(p.run.count)); err != nil {
			return err
		}
	}
	if d.narrow != nil || d.undo != nil || d.nodes[n] != nil {
		return errInProgress
	}
	// recordPlace's size, recolour and rotation bound. The driver caps
	// a sibling set at 4096. Never grow the undo slice during placement.
	bound := 4*rbHeight(len(d.nodes)) + 12
	if err := p.h.alloc(uint64(unsafe.Sizeof(hashTransaction{}))+bound*uint64(unsafe.Sizeof(placedNode{})), bound); err != nil {
		return err
	}
	a, err := p.touchParse()
	if err != nil {
		return err
	}
	j := &hashTransaction{placed: make([]placedNode, 0, bound)}
	root := d.root
	a.restore = func() {
		for i := len(j.placed) - 1; i >= 0; i-- {
			r := j.placed[i]
			*r.x = r.old
		}
		d.root = root
		delete(d.nodes, n)
	}
	d.narrow = j
	defer func() { d.narrow = nil }()
	d.place(n, parent, left)
	return nil
}

// Start the physical view once, when appending to a retained tree. Find
// its first physical member via the retained topology, never a table hit.
// Each slot pays its own later publication, including the original run.
func (p *parseTicket) slot(x *nativeChild) (*parseSlot, error) {
	if err := p.h.alloc(uint64(unsafe.Sizeof(parseSlot{})), 2); err != nil {
		return nil, err
	}
	return &parseSlot{child: x}, nil
}

func (p *parseTicket) startRun(d *dirtyOrder, sn *schema.Node) (parseRun, error) {
	if p.run.count >= 4096 {
		return parseRun{}, p.h.refuse("parse run")
	}
	if p.run.count != 0 {
		if p.run.leader.node.schema != sn {
			return parseRun{}, errInProgress
		}
		return p.run, nil
	}
	var r parseRun
	if d.work != p.h.work || d.root == nil {
		return r, errInProgress
	}
	left := d.root
	for left.left != nil {
		if err := p.h.pay(1); err != nil {
			return r, err
		}
		left = left.left
	}
	r.leader = p.bindings[left.node]
	for x := r.leader; x != nil && x.node.schema == sn; x = x.next {
		if err := p.h.pay(1); err != nil {
			return r, err
		}
		if !p.member(p.parent, x) || d.nodes[x.node] == nil || r.count >= 4096 {
			return r, errInProgress
		}
		s, err := p.slot(x)
		if err != nil {
			return r, err
		}
		if r.last == nil {
			r.first = s
		} else {
			r.last.next = s
		}
		r.last = s
		r.count++
	}
	if r.count >= 4096 {
		return r, p.h.refuse("parse run")
	}
	if r.count == 0 || int(r.count) != len(d.nodes) {
		return r, errInProgress
	}
	return r, nil
}

// The sorted links already passed through I, even at the build threshold.
// applyLeaders publishes only the new metadata owner. The first two
// instances take the normal immediate path that creates the tree.
func (p *parseTicket) applyLeaders(r parseRun, slot *parseSlot) {
	n := slot.child
	if n.next == r.leader {
		r.leader = n
	}
	r.dirty = r.dirty || (n.next != nil && n.next.node.schema == n.node.schema)
	if r.dirty {
		r.published = false
	}
	r.last.next = slot
	r.last = slot
	r.count++
	p.run = r
}

// The entire permutation is prepaid. No callback, lookup, I or U can
// intervene. A second flush only tests the dirty bit.
func (p *parseTicket) publishDirty() {
	r := &p.run
	if !r.dirty {
		return
	}
	x := r.leader
	for s := r.first; s != nil; s = s.next {
		p.h.work.Add(1)
		s.child = x
		x = x.next
	}
	r.dirty = false
	r.published = true
	p.published++
}

func (p *parseTicket) appendSorted(n *nativeChild, d *dirtyOrder) error {
	var r parseRun
	var slot *parseSlot
	if d != nil {
		var err error
		r, err = p.startRun(d, n.node.schema)
		if err != nil {
			return err
		}
		slot, err = p.slot(n)
		if err != nil {
			return err
		}
	}
	// sortedWith links in native order before invoking the G1 helper. The
	// parser holds the governing mark until cleanup and final publication.
	_, err := p.sortedWith(p.table, p.parent, n, p.bindings, d, p)
	if err != nil {
		return err
	}
	if slot != nil {
		p.applyLeaders(r, slot)
	}
	return nil
}

// lyd_parser_node_insert. The incoming node is already typed. A missing
// list key postpones attachment. An XML anchor identifies a physical opaque
// sibling. jsonEnd completes a JSON member. XML helpers keep ownership
// of the inserted node until they reach its closing tag (xmlClose).
func (p *parseTicket) nodeInsert(n, anchor *nativeChild, ordered, jsonEnd bool, subtree *nativeTable) (err error) {
	if err = p.h.pay(1); err != nil {
		return err
	}
	if n == nil {
		return nil
	}
	if !p.owned(n) || !p.running || subtree != nil && (subtree.owner != p.h || subtree == p.table || subtree == p.outer) {
		return errInProgress
	}
	if n.parent != nil || n.prev != nil && n.prev != n || n == p.parent.first {
		return nil
	}
	sn := n.node.schema
	if sn != nil && sn.Kind == schema.List {
		x := n.first
		for _, k := range sn.Keys {
			if err = p.h.pay(1); err != nil {
				return err
			}
			if x == nil {
				return nil
			}
			if !p.member(n, x) {
				return errInProgress
			}
			if x.node.schema != k {
				return nil
			}
			x = x.next
		}
	}
	if subtree != nil {
		if p.subtrees[subtree] != nil {
			return errInProgress
		}
		if err = p.h.alloc(256, 2); err != nil {
			return err
		}
		if p.subtrees == nil {
			p.subtrees = make(map[*nativeTable]*nativeChild)
		}
		p.subtrees[subtree] = n
	}
	var entry *parsedEntry
	if jsonEnd {
		entry, err = p.newParsedEntry(n, subtree)
		if err != nil {
			return err
		}
		if sn == nil {
			if err = p.h.alloc(256, 2); err != nil {
				return err
			}
			if p.opaque == nil {
				p.opaque = make(map[*nativeChild]*parsedEntry)
			}
			p.opaque[n] = entry
		}
	}
	mark, child, parent := p.undo, p.childRC, p.parentRC
	defer func() {
		switch {
		case err != nil:
			p.restoreTo(mark)
			p.childRC, p.parentRC = child, parent
		case entry != nil:
			p.parsed = entry
			p.current = parsedEntry{}
		default:
			// An XML helper frees this node on failure. In a JSON array
			// each successful conversion replaces the previous instance.
			p.current = parsedEntry{child: n, subtree: subtree}
		}
	}()
	d := p.parent.retained
	if anchor == nil && !ordered && sortedSupported(n.node) {
		leader, e := p.selectSchema(p.table, p.parent, sn, p.bindings)
		if e != nil {
			return e
		}
		if leader != nil {
			if !p.member(p.parent, leader) || leader != p.parent.first && leader.prev.node.schema == sn {
				return errInProgress
			}
			return p.appendSorted(n, d)
		}
		if d != nil {
			return errInProgress
		}
	}
	p.publishDirty()
	var before *nativeChild
	switch {
	case anchor != nil:
		if sn != nil || !p.member(p.parent, anchor) || anchor.node.schema != nil {
			return errInProgress
		}
		// lyd_insert_after first unlinks the detached singleton.
		if _, err = p.h.event(p.table, n, true); err != nil {
			return err
		}
		before = anchor.next
	case !ordered:
		before, err = p.anchor(p.table, p.parent, n, p.bindings)
		if err != nil {
			return err
		}
	case d != nil && sortedSupported(n.node):
		return errInProgress
	}
	if err = p.insert(p.table, p.outer, p.parent, n, before); err != nil {
		return err
	}
	// link captured the parent. A different schema leaves this run intact.
	p.parent.retained = d
	return nil
}

// In lydxml_subtree_r (parser_xml.c:1107-1139) the subtree helper has
// returned. Failure advancing past the close frees only metadata and
// attributes. The linked node belongs to neither cleanup path.
func (p *parseTicket) xmlClose(nextErr error) error {
	if !p.running || p.current.child == nil {
		return errInProgress
	}
	closed := p.current
	p.current = parsedEntry{}
	if nextErr != nil {
		return nextErr
	}
	entry, err := p.newParsedEntry(closed.child, closed.subtree)
	if err != nil {
		return err
	}
	p.parsed = entry
	return nil
}

func (p *parseTicket) newParsedEntry(n *nativeChild, subtree *nativeTable) (*parsedEntry, error) {
	if err := p.h.alloc(uint64(unsafe.Sizeof(parsedEntry{})), 1); err != nil {
		return nil, err
	}
	return &parsedEntry{prev: p.parsed, child: n, subtree: subtree}, nil
}

// lydjson_parse_attribute and lydjson_metadata_finish select by physical
// instance number, across opaque separators, even with an incomplete table.
func (p *parseTicket) physical(sn *schema.Node, instance int) (*nativeChild, error) {
	if !p.running || sn == nil || instance < 1 {
		return nil, errInProgress
	}
	p.publishDirty()
	for x := p.parent.first; x != nil; x = x.next {
		if err := p.h.pay(1); err != nil {
			return nil, err
		}
		if !p.member(p.parent, x) {
			return nil, errInProgress
		}
		if x.node.schema == sn {
			instance--
			if instance == 0 {
				return x, nil
			}
		}
	}
	return nil, nil
}

// The fixture decoder supplies one already converted annotation per
// instance. Only forward references have an opaque container to release.
func (p *parseTicket) annotate(sn *schema.Node, instance int, tag *meta, placeholder *nativeChild) error {
	ordinal := instance
	if placeholder == nil && instance > 1 {
		ordinal = 1
	}
	x, err := p.physical(sn, ordinal)
	if err != nil {
		return err
	}
	// lydjson_meta_attr advances one physical edge per entry. Only
	// deferred metadata may scan across a separator.
	for ; x != nil && ordinal < instance; ordinal++ {
		if err = p.h.pay(1); err != nil {
			return err
		}
		x = x.next
		if x != nil && !p.member(p.parent, x) {
			return errInProgress
		}
		if x != nil && x.node.schema != sn {
			x = nil
		}
	}
	if x == nil {
		return &opError{"LY_EVALID", "Missing JSON data instance."}
	}
	if tag == nil || len(x.node.meta) != 0 || placeholder != nil && (!p.member(p.parent, placeholder) || placeholder.node.schema != nil) {
		return errInProgress
	}
	if err = p.h.alloc(uint64(unsafe.Sizeof(tag)), 1); err != nil {
		return err
	}
	if err = p.touch(nil, nil, x.node); err != nil {
		return err
	}
	a, err := p.touchParse()
	if err != nil {
		return err
	}
	old := x.node.meta
	a.restore = func() { x.node.meta = old }
	x.node.meta = []*meta{tag}
	if placeholder != nil {
		mark := p.undo
		entry := p.opaque[placeholder]
		if p.current.child == placeholder {
			entry = &p.current
		}
		var subtree *nativeTable
		if entry != nil {
			subtree = entry.subtree
		}
		if err = p.removeParsed(placeholder, subtree); err != nil {
			p.restoreTo(mark)
			x.node.meta = old
			return err
		}
		if entry != nil {
			entry.child, entry.subtree = nil, nil
		}
	}
	return nil
}

// lyd_free_tree refuses an attached key. For a sorted instance, update
// the retained topology before U/X. The table remains present even when
// the last physical child is removed.
func (p *parseTicket) removeParsed(x *nativeChild, subtree *nativeTable) error {
	if err := p.h.pay(1); err != nil {
		return err
	}
	if !p.member(p.parent, x) {
		return errInProgress
	}
	sn := x.node.schema
	if sn != nil {
		key, err := p.key(sn)
		if err != nil {
			return err
		}
		if key {
			p.refused++
			return nil
		}
	}
	d := p.parent.retained
	if d != nil && sortedSupported(x.node) {
		if d.work != p.h.work || d.nodes[x.node] == nil || d.undo != nil || d.narrow != nil {
			return errInProgress
		}
		if x != p.parent.first && x.prev.node.schema == sn {
			leader, err := p.selectSchema(p.table, p.parent, sn, p.bindings)
			if err != nil {
				return err
			}
			if leader == nil || p.member(p.parent, leader) && (d.nodes[leader.node] == nil || leader != p.parent.first && leader.prev.node.schema == sn) {
				return rbUnlinkError(x.node)
			}
			if !p.member(p.parent, leader) {
				return errInProgress
			}
		}
		if err := p.h.alloc(256*d.removalBound(), d.removalBound()); err != nil {
			return err
		}
		a, err := p.touchParse()
		if err != nil {
			return err
		}
		a.restore = d.armRemovalUndo(x.node, p.h.work)
		d.remove(x.node)
		if len(d.nodes) == 0 {
			d = nil
		}
	}
	if err := p.unlink(p.table, x); err != nil {
		return err
	}
	p.parent.retained = d
	if subtree != nil {
		if err := p.touch(nil, subtree, nil); err != nil {
			return err
		}
		*subtree = nativeTable{owner: p.h}
	}
	return nil
}

// A Reader runs only after enrollment. Input and typed events are supplied
// separately so no second JSON/XML implementation is needed in this model.
func (p *parseTicket) parse(reader io.Reader, body func() error) (result error) {
	if p.producerUnit == nil || p.running || p.h == nil || p.h.work == nil || !p.owned(p.parent) || p.table == nil || p.table.owner != p.h || p.outer != nil && p.outer.owner != p.h {
		return errInProgress
	}
	saved := p.h.ctx
	if saved != context.Background() {
		p.h.ctx = suspending(saved, p.h.work)
	}
	refused, published := p.refused, p.published
	committed := false
	defer func() {
		p.h.ctx = saved
		if !committed {
			p.refused, p.published = refused, published
			for a := p.undoParse; a != nil; a = a.prev {
				a.restore()
			}
		}
		p.parsed, p.undoParse, p.run = nil, nil, parseRun{}
		p.current, p.opaque, p.subtrees = parsedEntry{}, nil, nil
	}()
	var sealed error
	err := p.producerUnit.run(func() error {
		if err := p.enroll(); err != nil {
			return err
		}
		if reader != nil {
			if err := p.h.alloc(4096, 1024); err != nil {
				return err
			}
			input, err := readUser(p.h.work, io.LimitReader(reader, 1024))
			if err != nil {
				return err
			}
			if len(input) > 1023 {
				return p.h.refuse("parser input")
			}
		}
		sealed = body()
		if sealed == nil {
			sealed = p.h.pay(1)
		}
		if p.h.work.hashErr != nil {
			return p.h.work.hashErr
		}
		if errors.Is(sealed, errInProgress) || errors.Is(sealed, yang.ErrBudget) {
			return sealed
		}
		// No subsequent user calls, including the enclosing commit check.
		// Leave the original work counter, sticky error and guards in force.
		p.h.ctx = context.WithoutCancel(saved)
		p.publishDirty()
		if sealed != nil {
			// Free a failed JSON member or XML subtree helper's node
			// first, then completed entries in reverse order.
			p.current.prev = p.parsed
			for e := &p.current; e != nil; e = e.prev {
				if e.child == nil {
					continue
				}
				if err := p.removeParsed(e.child, e.subtree); err != nil {
					var ordinary *opError
					if errors.As(err, &ordinary) && !errors.Is(err, errInProgress) {
						sealed = err
						break
					}
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return restoreUser(err)
	}
	committed = true
	return restoreUser(sealed)
}
