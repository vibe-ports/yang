// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c and src/tree_data_sorted.c (BSD-3-Clause, © CESNET).

package data

import (
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// The G7 controls use G4 links and table roots and G5's bounded RB journal.
// first is the current parentless source. An observer can inspect completed
// private steps. It cannot supply an anchor, a comparison or a placement.
type moveUnit struct {
	*producerUnit
	rb      parseTicket
	first   *nativeChild
	observe func(string, *nativeChild)
}

func (m *moveUnit) note(phase string, x *nativeChild) {
	if m.observe != nil {
		m.observe(phase, x)
	}
}

// Keep committed child frames until the enclosing operation ends. In
// particular, rollback never runs a compensating registration.
func (m *moveUnit) frame(body func() error) error {
	mark, trees, first := m.undo, m.rb.undoParse, m.first
	child, parent := m.childRC, m.parentRC
	committed := false
	defer func() {
		if !committed {
			m.restoreTo(mark)
			m.first, m.childRC, m.parentRC = first, child, parent
			for m.rb.undoParse != trees {
				a := m.rb.undoParse
				m.rb.undoParse = a.prev
				if a.restore != nil {
					a.restore()
				}
			}
		}
	}()
	if err := m.h.pay(1); err != nil {
		return err
	}
	if err := body(); err != nil {
		return err
	}
	if err := m.h.pay(1); err != nil {
		return err
	}
	committed = true
	return nil
}

func (m *moveUnit) apply(body func() error) error {
	if m.running || m.rb.undoParse != nil {
		return errInProgress
	}
	if err := m.h.pay(1); err != nil {
		return err
	}
	m.rb.producerUnit = m.producerUnit
	first := m.first
	committed := false
	defer func() {
		if !committed {
			m.first = first
			for a := m.rb.undoParse; a != nil; a = a.prev {
				if a.restore != nil {
					a.restore()
				}
			}
		}
		m.rb.undoParse = nil
	}()
	if err := m.run(body); err != nil {
		return err
	}
	committed = true
	return nil
}

// In this private model the ordered annotations travel on the data node.
// Read only the first one for dispatch. A null tree still occupies a slot.
func moveTree(x *nativeChild) *dirtyOrder {
	if len(x.node.carriedRB) == 0 {
		return nil
	}
	d := x.node.carriedRB[0].order
	if d == nil || d.root == nil {
		return nil
	}
	return d
}

func (m *moveUnit) metadata(x *nativeChild, slots []rbCarry) error {
	if !m.owned(x) {
		return errInProgress
	}
	if err := m.touch(nil, nil, x.node); err != nil {
		return err
	}
	a, err := m.rb.touchParse()
	if err != nil {
		return err
	}
	old := x.node.carriedRB
	a.restore = func() { x.node.carriedRB = old }
	x.node.carriedRB = slots
	return nil
}

// Transfer exactly the passed item, even if an earlier empty item belongs
// to the new minimum. A nil destination releases that one item.
func (m *moveUnit) transfer(from, to *nativeChild, d *dirtyOrder) error {
	item := rbCarry{order: d}
	if from != nil {
		old := from.node.carriedRB
		if len(old) == 0 || len(old) > 64 {
			return errInProgress
		}
		if err := m.h.alloc(uint64(len(old))*uint64(unsafe.Sizeof(item)), uint64(len(old))); err != nil {
			return err
		}
		i := 0
		for i < len(old) && old[i].order != d {
			i++
		}
		if i == len(old) {
			return errInProgress
		}
		item = old[i]
		rest := make([]rbCarry, len(old)-1)
		copy(rest, old[:i])
		copy(rest[i:], old[i+1:])
		if err := m.metadata(from, rest); err != nil {
			return err
		}
	}
	if to == nil {
		return nil
	}
	old := to.node.carriedRB
	if len(old) >= 64 {
		return m.h.refuse("move metadata")
	}
	n := uint64(len(old) + 1)
	if err := m.h.alloc(n*uint64(unsafe.Sizeof(item)), n); err != nil {
		return err
	}
	slots := make([]rbCarry, len(old)+1)
	copy(slots, old)
	slots[len(old)] = item
	return m.metadata(to, slots)
}

// Unlink a parentless node without losing the source iterator. Its U is
// ineligible. The current head's prev is the tail even for a singleton.
func (m *moveUnit) detach(x *nativeChild) error {
	if err := m.h.pay(1); err != nil {
		return err
	}
	f := m.first
	if !m.owned(f) || !m.owned(x) || x.parent != nil || x.prev == nil || f.prev == nil ||
		f.prev.next != nil || x != f && x.prev.next != x || x.next != nil && x.next.prev != x || x.next == nil && f.prev != x {
		return errInProgress
	}
	for _, y := range [...]*nativeChild{f, x, x.prev, x.next} {
		if y != nil {
			if y.parent != nil {
				return errInProgress
			}
			if err := m.touch(y, nil, nil); err != nil {
				return err
			}
		}
	}
	if x.next != nil {
		x.next.prev = x.prev
	} else {
		f.prev = x.prev
	}
	if x == f {
		m.first = x.next
	} else {
		x.prev.next = x.next
	}
	x.prev, x.next = x, nil
	m.note("detach", x)
	return nil
}

func (m *moveUnit) attach(dst parseSet, x, before *nativeChild) error {
	if err := m.link(dst.table, dst.owner, x, before); err != nil {
		return err
	}
	m.note("insert", x)
	return nil
}

func (m *moveUnit) movable(x *nativeChild) error {
	if x.node.schema == nil {
		return nil
	}
	key, err := m.key(x.node.schema)
	if err != nil {
		return err
	}
	if key {
		return errInProgress
	}
	return nil
}

// An explicit anchor is a user-order operation. For ordinary relocation
// choose the destination after the linked removal, including same-set moves.
func (m *moveUnit) relocate(src, dst parseSet, x, before *nativeChild) error {
	return m.frame(func() error {
		if !m.member(src.owner, x) || !m.owned(dst.owner) || src.table == nil || dst.table == nil ||
			src.table.owner != m.h || dst.table.owner != m.h || src != parseDestination(src.owner, src.table) || dst != parseDestination(dst.owner, dst.table) ||
			(src.owner == dst.owner) != (src.table == dst.table) || x == before ||
			!producerChildOf(x.node.schema, dst.sn) {
			return errInProgress
		}
		if err := m.movable(x); err != nil {
			return err
		}
		if before != nil && (!m.member(dst.owner, before) || before.node.schema != x.node.schema || x.node.schema != nil && (!x.list() || sortedSupported(x.node))) {
			return errInProgress
		}
		if err := m.ancestry(dst.owner, x); err != nil {
			return err
		}
		if sortedSupported(x.node) {
			leader := x
			if x.prev.next != nil && x.prev.node.schema == x.node.schema {
				var err error
				leader, err = m.selectSchema(src.table, src.owner, x.node.schema, m.bindings)
				if err != nil {
					return err
				}
			}
			if !m.member(src.owner, leader) {
				return errInProgress
			}
			alone := leader.prev == leader || (leader.prev.node.schema != leader.node.schema && (leader.next == nil || leader.next.node.schema != leader.node.schema))
			if slots := leader.node.carriedRB; len(slots) != 0 && !alone {
				// lyds_unlink transfers the selected slot even when
				// rb_remove_node will have nothing to remove.
				d := slots[0].order
				if d == nil || d.work != m.h.work || (d.root == nil) != (len(d.nodes) == 0) || d.narrow != nil || d.undo != nil {
					return errInProgress
				}
				if x == leader {
					if x.next == nil || x.next.node.schema != x.node.schema {
						return errInProgress
					}
					if err := m.transfer(x, x.next, d); err != nil {
						return err
					}
				}
				if d.nodes[x.node] != nil {
					if err := m.h.alloc(d.removalBound()*128, d.removalBound()); err != nil {
						return err
					}
					a, err := m.rb.touchParse()
					if err != nil {
						return err
					}
					a.restore = d.armRemovalUndo(x.node, m.h.work)
					d.remove(x.node)
				}
			}
		}
		if err := m.unlink(src.table, x); err != nil {
			return err
		}
		m.note("unlink", x)
		if before == nil {
			if sortedSupported(x.node) {
				leader, err := m.selectSchema(dst.table, dst.owner, x.node.schema, m.bindings)
				if err != nil {
					return err
				}
				if leader != nil {
					if slots := x.node.carriedRB; len(slots) != 0 {
						if d := moveTree(x); d != nil && (d.root.node != x.node || len(d.nodes) != 1) {
							return errInProgress
						}
						if err := m.transfer(x, nil, slots[0].order); err != nil {
							return err
						}
					}
					run := moveRun{m, dst, leader, moveTree(leader)}
					if err := run.prepare(); err != nil {
						return err
					}
					return run.place(x, false)
				}
			}
			a, err := m.anchor(dst.table, dst.owner, x, m.bindings)
			if err != nil {
				return err
			}
			before = a
		}
		return m.attach(dst, x, before)
	})
}

// lyd_move_nodes. Check the source ownership and the whole ancestry before
// any unlink. The empty branch never repositions an already ordered run.
func (m *moveUnit) whole(dst parseSet) error {
	return m.frame(func() error {
		if !m.owned(dst.owner) || dst.table == nil || dst.table.owner != m.h || dst != parseDestination(dst.owner, dst.table) || m.first == nil {
			return errInProgress
		}
		var last *nativeChild
		for x := m.first; x != nil; x = x.next {
			if err := m.h.pay(1); err != nil {
				return err
			}
			if !m.owned(x) || x.parent != nil || last != nil && x.prev != last || !producerChildOf(x.node.schema, dst.sn) {
				return errInProgress
			}
			if err := m.movable(x); err != nil {
				return err
			}
			if err := m.ancestry(dst.owner, x); err != nil {
				return err
			}
			last = x
		}
		if m.first.prev != last {
			return errInProgress
		}
		empty := dst.owner.first == nil
		for m.first != nil {
			x := m.first
			if err := m.h.pay(1); err != nil {
				return err
			}
			sn := x.node.schema
			var anchor *nativeChild
			if !empty {
				if sortedSupported(x.node) {
					leader, err := m.selectSchema(dst.table, dst.owner, sn, m.bindings)
					if err != nil {
						return err
					}
					if leader != nil {
						run := moveRun{m, dst, leader, moveTree(leader)}
						if err := run.merge(x); err != nil {
							return err
						}
						continue
					}
				}
				a, err := m.anchor(dst.table, dst.owner, x, m.bindings)
				if err != nil {
					return err
				}
				anchor = a
			}
			for m.first != nil && (empty || m.first.node.schema == sn) {
				x = m.first
				if err := m.detach(x); err != nil {
					return err
				}
				if err := m.attach(dst, x, anchor); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type moveRun struct {
	*moveUnit
	dst    parseSet
	leader *nativeChild
	tree   *dirtyOrder
}

// rb_insert_node compares current,incoming. Pay for every visited node
// before comparing, then reserve the height bound and journal rotations.
func (r *moveRun) add(x *nativeChild) (*nativeChild, error) {
	d := r.tree
	if !r.owned(x) || d == nil || d.work != r.h.work || d.nodes[x.node] != nil ||
		x.node.schema == nil || x.node.schema != r.leader.node.schema || x.node.schema.Kind != schema.LeafList ||
		x.node.schema.Type.Base != schema.Uint32 {
		return nil, errInProgress
	}
	var stopped error
	parent, left, pred, ok := d.search(x.node, func(cur, in *Node) (int, bool) {
		stopped = r.h.pay(1)
		if stopped == nil && (cur.schema != x.node.schema || in != x.node) {
			stopped = errInProgress
		}
		if stopped != nil {
			return 0, false
		}
		return types.Compare(cur.value, in.value), true
	})
	if !ok {
		return nil, stopped
	}
	if err := r.h.pay(rbStructBound(len(d.nodes))); err != nil {
		return nil, err
	}
	if err := r.h.alloc(uint64(unsafe.Sizeof(dirtyOrderNode{}))+128, 2); err != nil {
		return nil, err
	}
	if err := r.rb.place(d, x.node, parent, left); err != nil {
		return nil, err
	}
	if pred == nil {
		return nil, nil
	}
	y := r.bindings[pred]
	if !r.owned(y) || y.node != pred {
		return nil, errInProgress
	}
	return y, nil
}

func (r *moveRun) linkAt(x, pred *nativeChild) error {
	anchor := r.leader
	if pred == nil {
		if err := r.placeLink(r.dst.table, r.dst.owner, x, anchor); err != nil {
			return err
		}
		if err := r.transfer(r.leader, x, r.tree); err != nil {
			return err
		}
		r.leader = x
		rc, err := r.h.event(r.dst.table, x, false)
		if err != nil {
			return err
		}
		r.childRC = rc
		r.note("insert", x)
		return nil
	}
	if !r.member(r.dst.owner, pred) {
		return errInProgress
	}
	return r.attach(r.dst, x, pred.next)
}

func (r *moveRun) prepare() error {
	if !r.member(r.dst.owner, r.leader) {
		return errInProgress
	}
	if r.tree != nil {
		if r.tree.work != r.h.work || r.tree.nodes[r.leader.node] == nil {
			return errInProgress
		}
		return nil
	}
	if slots := r.leader.node.carriedRB; len(slots) != 0 {
		r.tree = slots[0].order
		if r.tree == nil || r.tree.work != r.h.work || len(r.tree.nodes) != 0 {
			return errInProgress
		}
	} else {
		if err := r.h.alloc(uint64(unsafe.Sizeof(dirtyOrder{})), 1); err != nil {
			return err
		}
		r.tree = &dirtyOrder{work: r.h.work}
		if err := r.transfer(nil, r.leader, r.tree); err != nil {
			return err
		}
	}
	var maxNode *nativeChild
	for x := r.leader; x != nil && x.node.schema == r.leader.node.schema; {
		next := x.next
		pred, err := r.add(x)
		if err != nil {
			return err
		}
		if pred == maxNode {
			maxNode = x
		} else {
			if err := r.unlink(r.dst.table, x); err != nil {
				return err
			}
			r.note("unlink", x)
			if err := r.linkAt(x, pred); err != nil {
				return err
			}
		}
		x = next
	}
	return nil
}

func (r *moveRun) place(x *nativeChild, detach bool) error {
	pred, err := r.add(x)
	if err != nil {
		return err
	}
	if detach {
		if err := r.detach(x); err != nil {
			return err
		}
	}
	return r.linkAt(x, pred)
}

// A bounded structural traversal. Never enumerate the membership map or
// obtain an input-sized slice from postOrder/ordered before the first debit.
func (r *moveRun) visit(d *dirtyOrder, x *dirtyOrderNode, depth int, post bool, fn func(*nativeChild) error) error {
	if x == nil {
		return nil
	}
	if err := r.h.pay(1); err != nil {
		return err
	}
	n := r.bindings[x.node]
	if depth >= 64 || !r.owned(n) || n.node != x.node || !x.active || d.nodes[x.node] != x ||
		x.left != nil && x.left.parent != x || x.right != nil && x.right.parent != x {
		return errInProgress
	}
	if err := r.visit(d, x.left, depth+1, post, fn); err != nil {
		return err
	}
	if !post {
		if err := fn(n); err != nil {
			return err
		}
	}
	if err := r.visit(d, x.right, depth+1, post, fn); err != nil {
		return err
	}
	if post {
		return fn(n)
	}
	return nil
}

func (r *moveRun) merge(src *nativeChild) error {
	if !r.member(r.dst.owner, r.leader) {
		return errInProgress
	}
	d := moveTree(src)
	if d != nil {
		if d.work != r.h.work || d.root.parent != nil || d.nodes[src.node] == nil || d == r.tree {
			return errInProgress
		}
		// The source RB members must form a prefix. A LAST suffix has no
		// membership and is consumed by nodes1 after either sorted branch.
		x := src
		err := r.visit(d, d.root, 0, false, func(n *nativeChild) error {
			if n != x || n.node.schema != src.node.schema {
				return errInProgress
			}
			x = x.next
			return nil
		})
		if err != nil {
			return err
		}
		if r.tree == nil {
			if err := r.permute(src, d); err != nil {
				return err
			}
		} else {
			if err := r.prepare(); err != nil {
				return err
			}
			if err := r.transfer(src, nil, d); err != nil {
				return err
			}
			r.note("release", src)
			if err := r.visit(d, d.root, 0, true, func(n *nativeChild) error { return r.place(n, true) }); err != nil {
				return err
			}
		}
	} else {
		if items := src.node.carriedRB; len(items) > 0 {
			if err := r.transfer(src, nil, items[0].order); err != nil {
				return err
			}
		}
		if err := r.prepare(); err != nil {
			return err
		}
	}
	for r.first != nil && r.first.node.schema == src.node.schema {
		if err := r.place(r.first, true); err != nil {
			return err
		}
	}
	return nil
}

// D-0062. Build the final extent once. Remove arrivals in reverse replay
// order to save the next visible neighbour for each insertion. This avoids
// rescanning the run or registering nodes that have not arrived yet.
type moveSlot struct {
	x                   *nativeChild
	prev, next, arrival *moveSlot
}

func (r *moveRun) permute(src *nativeChild, d *dirtyOrder) error {
	r.tree = d
	original := r.leader
	p := r.dst.owner
	var end *nativeChild
	for x := original; x != nil; x = x.next {
		if err := r.h.pay(1); err != nil {
			return err
		}
		if !r.member(p, x) {
			return errInProgress
		}
		if x.node.schema == nil {
			continue
		}
		if x.node.schema != original.node.schema {
			break
		}
		if _, err := r.add(x); err != nil {
			return err
		}
		end = x
	}
	if end == nil {
		return errInProgress
	}
	after := end.next
	var head, tail, front, frontFirst, back *moveSlot
	push := func(x *nativeChild) error {
		if err := r.h.alloc(uint64(unsafe.Sizeof(moveSlot{})), 1); err != nil {
			return err
		}
		s := &moveSlot{x: x, prev: tail}
		if tail == nil {
			head = s
		} else {
			tail.next = s
		}
		tail = s
		return nil
	}
	pos := original
	passed := false
	if err := r.visit(d, d.root, 0, false, func(x *nativeChild) error {
		for pos != after && pos.node.schema == nil {
			if err := push(pos); err != nil {
				return err
			}
			pos = pos.next
		}
		if pos != after {
			pos = pos.next
		}
		if err := push(x); err != nil {
			return err
		}
		if x == original {
			passed = true
		}
		if x.parent == p {
			return nil
		}
		if x.parent != nil {
			return errInProgress
		}
		if passed {
			tail.arrival = back
			back = tail
		} else {
			if front == nil {
				frontFirst = tail
			} else {
				front.arrival = tail
			}
			front = tail
		}
		return nil
	}); err != nil {
		return err
	}
	if !passed || pos != after {
		return errInProgress
	}
	// Before d0 the reverse replay walks forward. After d0 it walks back.
	r.leader = head.x
	var arrivals *moveSlot
	for _, start := range [...]*moveSlot{back, frontFirst} {
		for s := start; s != nil; {
			if err := r.h.pay(1); err != nil {
				return err
			}
			next := s.arrival
			if s.prev != nil {
				s.prev.next = s.next
			} else {
				head = s.next
			}
			if s.next != nil {
				s.next.prev = s.prev
			}
			s.arrival, arrivals = arrivals, s
			s = next
		}
	}
	if head == nil {
		return errInProgress
	}
	// Republish only the destination and opaque slots. Keep both cyclic
	// boundary links. No U, H or I occurs for this permutation.
	oldHead := p.first
	prev := original.prev
	if original == oldHead {
		prev = nil
	}
	for _, x := range [...]*nativeChild{p, prev, oldHead, after} {
		if x != nil {
			if err := r.touch(x, nil, nil); err != nil {
				return err
			}
		}
	}
	for s := head; s != nil; s = s.next {
		if err := r.touch(s.x, nil, nil); err != nil {
			return err
		}
		if prev == nil {
			p.first = s.x
			s.x.prev = oldHead.prev
		} else {
			prev.next = s.x
			s.x.prev = prev
		}
		prev = s.x
	}
	prev.next = after
	if after != nil {
		after.prev = prev
	} else {
		p.first.prev = prev
	}
	if err := r.transfer(src, r.leader, d); err != nil {
		return err
	}
	r.note("permutation", r.leader)
	for s := arrivals; s != nil; s = s.arrival {
		if err := r.detach(s.x); err != nil {
			return err
		}
		anchor := after
		if s.next != nil {
			anchor = s.next.x
		}
		if err := r.attach(r.dst, s.x, anchor); err != nil {
			return err
		}
	}
	return nil
}

// LYD_DUP_NO_LYDS preserves each sorting annotation unless NO_META is
// also set. The lyds_tree plugin clears the copied tree pointer.
func (m *moveUnit) copySlots(src, x *nativeChild) error {
	if !m.owned(src) || !m.owned(x) || src == x || len(src.node.carriedRB) > 64 || len(x.node.carriedRB) != 0 {
		return errInProgress
	}
	n := len(src.node.carriedRB)
	if n == 0 {
		return nil
	}
	bytes := uint64(unsafe.Sizeof(dirtyOrder{}) + unsafe.Sizeof(rbCarry{}))
	if err := m.h.alloc(uint64(n)*bytes, uint64(n)*2); err != nil {
		return err
	}
	slots := make([]rbCarry, n)
	for i := range slots {
		slots[i].order = &dirtyOrder{work: m.h.work}
	}
	return m.metadata(x, slots)
}
