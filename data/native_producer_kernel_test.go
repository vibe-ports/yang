// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_hash.c, src/tree_data_sorted.c and src/tree_data_new.c (BSD-3-Clause, © CESNET).

package data

import (
	"fmt"
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// A producer unit owns only private G1 frontiers. Capture before each write,
// including repeated writes to the same neighbour. Page roots already have
// copy-on-write semantics. Never build a frontier from a legacy siblings index.
type producerUnit struct {
	h                 *nativeHarness
	bindings          producerBindings
	undo              *producerUndo
	running           bool
	childRC, parentRC nativeStatus
	observeTouch      func()
}

type producerUndo struct {
	previous *producerUndo
	link     *nativeChild
	links    nativeChild
	table    *nativeTable
	root     nativeTable
	node     *Node
	hash     uint32
	value    types.Value
	flags    Flags
}

func (u *producerUnit) touch(c *nativeChild, t *nativeTable, n *Node) error {
	if !u.running || c != nil && !u.h.frontierOwned(c) || t != nil && t.owner != u.h {
		return errInProgress
	}
	if err := u.h.alloc(uint64(unsafe.Sizeof(producerUndo{})), 1); err != nil {
		return err
	}
	if u.observeTouch != nil {
		u.observeTouch()
	}
	a := &producerUndo{previous: u.undo, link: c, table: t, node: n}
	if c != nil {
		a.links = *c
	}
	if t != nil {
		a.root = *t
	}
	if n != nil {
		if err := n.touch(); err != nil {
			return err
		}
		a.hash, a.value, a.flags = n.hash, n.value, n.flags
	}
	u.undo = a
	return nil
}

func (u *producerUnit) run(apply func() error) error {
	if u.running || u.h.active || u.h.unmeteredEqual || u.undo != nil {
		return errInProgress
	}
	committed := false
	childRC, parentRC := u.childRC, u.parentRC
	u.running = true
	defer func() {
		u.running = false
		if !committed {
			u.childRC, u.parentRC = childRC, parentRC
			u.restoreTo(nil)
		}
		u.undo = nil
	}()
	if err := u.h.pay(1); err != nil {
		return err
	}
	if err := apply(); err != nil {
		return err
	}
	if err := u.h.pay(1); err != nil {
		return err
	}
	committed = true
	return nil
}

// A parser can stop during a single insertion. Keep earlier complete
// insertions journalled for forward cleanup or governing rollback.
func (u *producerUnit) restoreTo(mark *producerUndo) {
	for u.undo != mark {
		a := u.undo
		u.undo = a.previous
		if a.link != nil {
			*a.link = a.links
		}
		if a.table != nil {
			*a.table = a.root
		}
		if a.node != nil {
			a.node.hash, a.node.value, a.node.flags = a.hash, a.value, a.flags
		}
	}
}

// The operation fixtures use direct input and output children.
func producerChildOf(child, parent *schema.Node) bool {
	if child == nil || child.Parent == parent {
		return true
	}
	branch := child.Parent
	return parent != nil && parent.Kind == schema.RPC && branch != nil &&
		(branch.Kind == schema.Input || branch.Kind == schema.Output) && branch.Parent == parent
}

func (u *producerUnit) owned(x *nativeChild) bool {
	if !u.h.frontierOwned(x) {
		return false
	}
	if c := u.bindings[x.node]; c != nil && c != x {
		return false
	}
	return true
}

// Only the new producer owns these frontiers. Verify both local edges before
// following an ancestor or writing a neighbour, including the cyclic tail.
func (u *producerUnit) member(p, x *nativeChild) bool {
	if !u.owned(p) || !u.owned(x) || x.parent != p || x.node == p.node ||
		!u.owned(p.first) || p.first.parent != p || !u.owned(x.prev) || x.prev.parent != p {
		return false
	}
	if x == p.first {
		if x.prev.next != nil {
			return false
		}
	} else if x.prev.next != x {
		return false
	}
	if x.next == nil {
		return p.first.prev == x
	}
	return u.owned(x.next) && x.next.node != x.node && x.next.parent == p && x.next.prev == x
}

func (u *producerUnit) ancestry(x, excluded *nativeChild) error {
	for depth := 0; x != nil; depth++ {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if depth >= 4096 || !u.owned(x) || excluded != nil && x.node == excluded.node {
			return errInProgress
		}
		if x.parent != nil && (!u.member(x.parent, x) || !producerChildOf(x.node.schema, x.parent.node.schema)) {
			return errInProgress
		}
		x = x.parent
	}
	return nil
}

// lyd_np_cont_dflt_set and lyd_np_cont_dflt_del (tree_data_common.c:1177-1213).
func (u *producerUnit) defaults(p *nativeChild, set bool) error {
	for ; p != nil; p = p.parent {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if !u.h.frontierOwned(p) {
			return errInProgress
		}
		if (p.node.flags&FlagDefault != 0) == set {
			break
		}
		if set {
			s := p.node.schema
			if s == nil || s.Kind != schema.Container || s.Presence {
				break
			}
			for c := p.first; c != nil; c = c.next {
				if err := u.h.pay(1); err != nil {
					return err
				}
				if !u.member(p, c) {
					return errInProgress
				}
				if c.node.flags&FlagDefault == 0 {
					return nil
				}
			}
		}
		if err := u.touch(nil, nil, p.node); err != nil {
			return err
		}
		p.node.flags ^= FlagDefault
	}
	return nil
}

func (u *producerUnit) link(t *nativeTable, p, c, before *nativeChild) error {
	if err := u.placeLink(t, p, c, before); err != nil {
		return err
	}
	rc, err := u.h.event(t, c, false)
	u.childRC = rc
	return err
}

// Insert before the chosen anchor, or append. A first node's prev is the
// cyclic tail. The actual sibling set must own both ends of a local write.
func (u *producerUnit) placeLink(t *nativeTable, p, c, before *nativeChild) error {
	if t == nil || t.owner != u.h || !u.owned(p) || !u.owned(c) || c.parent != nil || c.next != nil || c.prev != nil && c.prev != c {
		return errInProgress
	}
	if err := u.ancestry(p, c); err != nil {
		return err
	}
	sn := p.node.schema
	if sn == nil || sn.Kind != schema.Container && sn.Kind != schema.List && sn.Kind != schema.RPC || !producerChildOf(c.node.schema, sn) {
		return errInProgress
	}
	first := p.first
	if first != nil && (!u.member(p, first) || !u.member(p, first.prev)) || before != nil && !u.member(p, before) {
		return errInProgress
	}
	var prev *nativeChild
	if before != nil {
		prev = before.prev
	} else if first != nil {
		prev = first.prev
	}
	if first != nil && (prev == nil || prev.parent != p || first.parent != p) {
		return errInProgress
	}
	for _, x := range [...]*nativeChild{p, c, prev, before, first} {
		if x != nil {
			if err := u.touch(x, nil, nil); err != nil {
				return err
			}
		}
	}
	if err := u.touch(nil, t, nil); err != nil {
		return err
	}
	p.retained = nil
	c.parent, c.prev, c.next = p, prev, before
	if first == nil {
		c.prev = c
	}
	if before == first {
		p.first = c
	} else {
		prev.next = c
	}
	if before != nil {
		before.prev = c
	} else if first != nil {
		first.prev = c
	}
	if c.node.flags&FlagDefault == 0 {
		if err := u.defaults(p, false); err != nil {
			return err
		}
	}
	return nil
}

// U must see the still-linked node, even when a previous removal just
// transferred the first-instance registration or shrank the table.
func (u *producerUnit) unlink(t *nativeTable, c *nativeChild) error {
	if !u.h.frontierOwned(c) || c.parent == nil || c.prev == nil {
		return errInProgress
	}
	if t == nil || t.owner != u.h {
		return errInProgress
	}
	if err := u.ancestry(c, nil); err != nil {
		return err
	}
	p, prev, next := c.parent, c.prev, c.next
	if p.first == nil || prev.parent != p || next != nil && next.parent != p {
		return errInProgress
	}
	for _, x := range [...]*nativeChild{p, c, prev, next, p.first} {
		if x != nil {
			if err := u.touch(x, nil, nil); err != nil {
				return err
			}
		}
	}
	if err := u.touch(nil, t, nil); err != nil {
		return err
	}
	rc, err := u.h.event(t, c, true)
	if err != nil {
		return err
	}
	u.childRC = rc
	if next != nil {
		next.prev = prev
	} else {
		p.first.prev = prev
	}
	if p.first == c {
		p.first = next
	} else {
		prev.next = next
	}
	p.retained = nil
	c.prev, c.next, c.parent = c, nil, nil
	return u.defaults(p, true)
}

// Probe operands are compiled primitive terms, bounded by the request token
// size. Reject other representations before calling their LYB printers.
func (u *producerUnit) rehash(c *nativeChild) error {
	sn := c.node.schema
	var hash uint32
	for _, name := range [...]string{sn.Module.Name, sn.Name} {
		if len(name) > 256 {
			return u.h.refuse("producer name")
		}
		if err := u.h.pay(uint64(len(name))); err != nil {
			return err
		}
		hash = types.HashMulti32(hash, []byte(name))
	}
	first := c
	if sn.Kind == schema.List {
		first = c.first
		if sn.Keyless() {
			// lyd_hash finishes the empty key stream before the final mix.
			if err := u.h.pay(1); err != nil {
				return err
			}
			hash = types.FinishHash32(hash)
		}
	}
	for x := first; x != nil; x = x.next {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if !u.h.frontierOwned(x) {
			return errInProgress
		}
		s := x.node.schema
		if sn.Kind == schema.List {
			if s == nil || s.Parent != sn {
				break
			}
			key, err := u.key(s)
			if err != nil {
				return err
			}
			if !key {
				break
			}
		}
		if s.Type == nil || (s.Type.Base != schema.String && s.Type.Base != schema.Uint32 && s.Type.Base != schema.Binary) {
			return fmt.Errorf("unsupported producer term")
		}
		bound := types.HashLYBWorkBound(x.node.value)
		if bound > 256 {
			return u.h.refuse("producer value")
		}
		if err := u.h.pay(bound); err != nil {
			return err
		}
		var ok bool
		hash, ok = types.HashLYB(hash, x.node.value)
		if !ok {
			return fmt.Errorf("unavailable producer hash")
		}
		if sn.Kind != schema.List {
			break
		}
	}
	if err := u.touch(nil, nil, c.node); err != nil {
		return err
	}
	c.node.hash = types.FinishHash32(hash)
	return nil
}

// lyd_insert_node uses the saved parent after the child helper returns,
// including a semantic stop. The prefix test and hash walk have different
// ends: repeated leading keys contribute bytes after the last declared key.
func (u *producerUnit) insert(t, outer *nativeTable, p, c, before *nativeChild) error {
	if err := u.link(t, p, c, before); err != nil {
		return err
	}
	return u.completeKey(outer, p, c)
}

func (u *producerUnit) completeKey(outer *nativeTable, p, c *nativeChild) error {
	sn := p.node.schema
	if sn == nil || sn.Kind != schema.List || c.node.schema == nil || c.node.schema.Parent != sn {
		return nil
	}
	key, err := u.key(c.node.schema)
	if err != nil {
		return err
	}
	if !key {
		return nil
	}
	x := p.first
	for _, key := range sn.Keys {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if x == nil {
			return nil
		}
		if !u.h.frontierOwned(x) {
			return errInProgress
		}
		if x.node.schema != key {
			return nil
		}
		x = x.next
	}
	if err := u.rehash(p); err != nil {
		return err
	}
	if outer == nil {
		return errInProgress
	}
	if err := u.touch(nil, outer, nil); err != nil {
		return err
	}
	rc, err := u.h.event(outer, p, false)
	u.parentRC = rc
	return err
}

// lyd_change_term_val for explicit values in the controlled primitive
// schemas. Equal/flag-only changes bypass the registration adapter.
func (u *producerUnit) change(t *nativeTable, term *nativeChild, v types.Value, place func(*nativeChild) error) (nativeStatus, error) {
	if !u.h.frontierOwned(term) || term.node.schema == nil || v.Type() == nil ||
		(term.node.schema.Kind != schema.Leaf && term.node.schema.Kind != schema.LeafList) ||
		v.Type() != term.node.schema.Type || v.Type() != term.node.value.Type() {
		return nativeOK, errInProgress
	}
	if err := u.ancestry(term, nil); err != nil {
		return nativeOK, err
	}
	if term.parent != nil {
		key, err := u.key(term.node.schema)
		if err != nil {
			return nativeOK, err
		}
		if key {
			// Incomplete construction is a separate setup operation. A
			// subsequent key change needs the exact, complete physical prefix.
			keys := term.parent.node.schema.Keys
			i, found := 0, false
			for x := term.parent.first; x != nil; x = x.next {
				if err := u.h.pay(1); err != nil {
					return nativeOK, err
				}
				if !u.member(term.parent, x) {
					return nativeOK, errInProgress
				}
				if i < len(keys) {
					if x.node.schema != keys[i] {
						return nativeOK, errInProgress
					}
					found = found || x == term
					i++
				} else if x.node.schema != nil {
					late, err := u.key(x.node.schema)
					if err != nil {
						return nativeOK, err
					}
					if late {
						return nativeOK, errInProgress
					}
				}
			}
			if !found || i != len(keys) {
				return nativeOK, errInProgress
			}
		}
	}
	switch v.Type().Base {
	case schema.String, schema.Binary, schema.Uint32:
	default:
		return nativeOK, fmt.Errorf("unsupported producer change")
	}
	bound := max(types.HashLYBWorkBound(term.node.value), types.HashLYBWorkBound(v))
	if bound > 256 {
		return nativeOK, u.h.refuse("producer comparison")
	}
	if err := u.h.pay(bound); err != nil {
		return nativeOK, err
	}
	if types.Equal(term.node.value, v) {
		if term.node.flags&FlagDefault == 0 {
			return 11, nil // LY_ENOT
		}
		if err := u.touch(nil, nil, term.node); err != nil {
			return nativeOK, err
		}
		term.node.flags &^= FlagDefault
		return nativeExists, u.defaults(term.parent, false)
	}
	rc, err := u.changeValue(t, term, v, place)
	if err != nil || rc != nativeOK {
		return rc, err
	}
	// changeValue has captured this term before its value replacement.
	term.node.flags |= FlagNew
	if term.node.flags&FlagDefault != 0 {
		term.node.flags &^= FlagDefault
		return nativeOK, u.defaults(term.parent, false)
	}
	return nativeOK, nil
}

// The sorted placement callback runs only after V/H. A detached key has
// no hash target. Hash-only insertion propagates its own helper status.
func (u *producerUnit) changeValue(t *nativeTable, term *nativeChild, v types.Value, place func(*nativeChild) error) (nativeStatus, error) {
	sn := term.node.schema
	if err := u.h.pay(1); err != nil {
		return nativeOK, err
	}
	var target *nativeChild
	if sn.Kind == schema.LeafList {
		target = term
	} else if term.parent != nil && sn.Parent != nil {
		key, err := u.key(sn)
		if err != nil {
			return nativeOK, err
		}
		if key {
			target = term.parent
		}
	}
	relocate := false
	if target != nil {
		if !u.h.frontierOwned(target) {
			return nativeOK, errInProgress
		}
		if target.prev != nil && target.prev != target && sortedSupported(target.node) {
			relocate = target.prev.node.schema == target.node.schema || target.next != nil && target.next.node.schema == target.node.schema
		}
		if relocate {
			if err := u.unlink(t, target); err != nil {
				return nativeOK, err
			}
		} else {
			if err := u.touch(nil, t, nil); err != nil {
				return nativeOK, err
			}
			rc, err := u.h.event(t, target, true)
			if err != nil {
				return nativeOK, err
			}
			u.childRC = rc
		}
	}
	if err := u.touch(nil, nil, term.node); err != nil {
		return nativeOK, err
	}
	if target != nil && target.parent != nil && target.parent.retained != nil {
		if err := u.touch(target.parent, nil, nil); err != nil {
			return nativeOK, err
		}
		target.parent.retained = nil
	}
	term.node.value = v
	if target == nil {
		return nativeOK, nil
	}
	if err := u.rehash(target); err != nil {
		return nativeOK, err
	}
	if relocate {
		if place == nil {
			return nativeOK, errInProgress
		}
		return nativeOK, place(target)
	}
	return u.h.event(t, target, false)
}

// Go policy D-0117 applies only to deletion of the designated operation
// child. Never issue an absent remove, even after checked shrink deduplicates
// the remaining pairs. One touch restores the entire cleanup on refusal.
func (h *nativeHarness) cleanOperationChild(t *nativeTable, n *Node, hash uint32) error {
	_, err := h.edit(t, func() (nativeStatus, error) {
		for t.present {
			i, _, err := h.pair(t, n, hash)
			if err != nil || i == nativeNoRecord {
				return nativeOK, err
			}
			rc, err := h.remove(t, n, hash)
			if err != nil {
				return nativeOK, err
			}
			if rc != nativeOK {
				return rc, fmt.Errorf("cleanup removal returned %d", rc)
			}
		}
		return nativeOK, nil
	})
	return err
}

func (u *producerUnit) key(sn *schema.Node) (bool, error) {
	if sn.Parent != nil && sn.Parent.Kind == schema.List {
		// Limit the private schema profile before any repeated prefix walk.
		if len(sn.Parent.Keys) > 4 { // Four shallow keys can build a fresh table.
			return false, errInProgress
		}
		for _, k := range sn.Parent.Keys {
			if err := u.h.pay(1); err != nil {
				return false, err
			}
			if sn == k {
				return true, nil
			}
		}
	}
	return false, nil
}

// These controlled forests have one compiled context. Maintain a binding
// from each allocation to its physical links, including detached instances.
type producerBindings map[*Node]*nativeChild

func (u *producerUnit) selectSchema(t *nativeTable, p *nativeChild, sn *schema.Node, b producerBindings) (*nativeChild, error) {
	if err := u.h.pay(1); err != nil {
		return nil, err
	}
	if !u.h.frontierOwned(p) || t.owner != u.h {
		return nil, errInProgress
	}
	if p.first == nil {
		return nil, nil
	}
	if !t.present {
		for x := p.first; x != nil; x = x.next {
			if err := u.h.pay(1); err != nil {
				return nil, err
			}
			if !u.h.frontierOwned(x) {
				return nil, errInProgress
			}
			if x.node.schema == nil {
				break
			}
			if x.node.schema == sn {
				return x, nil
			}
		}
		return nil, nil
	}
	hash, err := u.h.schemaHash(sn)
	if err != nil {
		return nil, err
	}
	bucket, err := t.buckets.read(u.h, hash&(t.size-1))
	if err != nil {
		return nil, err
	}
	for i := bucket.first; i != nativeNoRecord; {
		r, err := t.records.read(u.h, i)
		if err != nil {
			return nil, err
		}
		if r.hash == hash && r.node.schema == sn {
			if err := u.h.pay(1); err != nil {
				return nil, err
			}
			x := b[r.node]
			if x == nil && u.h.keepDescriptors {
				x, err = t.descriptors.read(u.h, i)
				if err != nil {
					return nil, err
				}
			}
			if !u.h.frontierOwned(x) || x.node != r.node {
				return nil, errInProgress
			}
			return x, nil
		}
		i = r.next
	}
	return nil, nil
}

// For an indexed parent, try every following direct schema in declaration
// order. Missing records stay missing even when a physical sibling exists.
func (u *producerUnit) anchor(t *nativeTable, p, c *nativeChild, b producerBindings) (*nativeChild, error) {
	if !u.h.frontierOwned(p) || !u.h.frontierOwned(c) || p.node.schema == nil || t.owner != u.h {
		return nil, errInProgress
	}
	if err := u.h.pay(1); err != nil {
		return nil, err
	}
	if c.node.schema == nil || p.first == nil {
		return nil, nil
	}
	schemas := p.node.schema.Children
	if p.node.schema.Kind == schema.RPC && producerChildOf(c.node.schema, p.node.schema) {
		schemas = c.node.schema.Parent.Children
	}
	if t.present {
		found := false
		for _, s := range schemas {
			if err := u.h.pay(1); err != nil {
				return nil, err
			}
			if found {
				hit, err := u.selectSchema(t, p, s, b)
				if err != nil || hit != nil {
					return hit, err
				}
			} else if s == c.node.schema {
				found = true
			}
		}
		if !found {
			return nil, errInProgress
		}
		// lyd_insert_get_next_anchor missed. Its caller still positions
		// the incoming node before the entire trailing opaque block.
		var before *nativeChild
		for x := p.first.prev; x != nil; x = x.prev {
			if err := u.h.pay(1); err != nil {
				return nil, err
			}
			if !u.h.frontierOwned(x) || x.parent != p {
				return nil, errInProgress
			}
			if x.node.schema != nil {
				break
			}
			before = x
			if x == p.first {
				break
			}
		}
		return before, nil
	}
	// The linear cursor advances the schema only while neither data
	// schema matches it. Stop at the first opaque node.
	i := 0
	for x := p.first; x != nil; x = x.next {
		if err := u.h.pay(1); err != nil {
			return nil, err
		}
		if !u.h.frontierOwned(x) {
			return nil, errInProgress
		}
		if x.node.schema == nil {
			return x, nil
		}
		for i < len(schemas) && schemas[i] != c.node.schema && schemas[i] != x.node.schema {
			if err := u.h.pay(1); err != nil {
				return nil, err
			}
			i++
		}
		if i == len(schemas) {
			return nil, nil
		}
		if schemas[i] == c.node.schema && schemas[i] != x.node.schema {
			return x, nil
		}
	}
	return nil, nil
}

// The sorted producer takes a detached RB construction or a retained search.
// Only uint32 leaf-list controls enter the comparison callback. Publish the
// incoming RB insertion after the data unit succeeds. Failed cold builds own
// no published topology.
func (u *producerUnit) sorted(t *nativeTable, p, in *nativeChild, b producerBindings, retained *dirtyOrder) (*dirtyOrder, error) {
	return u.sortedWith(t, p, in, b, retained, nil)
}

// The parser already holds the enclosing frame. Its retained order needs
// undo through the end of the parse, even after a successful insertion.
func (u *producerUnit) sortedWith(t *nativeTable, p, in *nativeChild, b producerBindings, retained *dirtyOrder,
	ticket *parseTicket) (*dirtyOrder, error) {
	d := retained
	if d == nil {
		if err := u.h.alloc(uint64(unsafe.Sizeof(dirtyOrder{})), 1); err != nil {
			return nil, err
		}
		d = &dirtyOrder{work: u.h.work}
	}
	var parent *dirtyOrderNode
	var left bool
	apply := func() error {
		if !u.h.frontierOwned(in) || in.node.schema == nil || in.node.schema.Kind != schema.LeafList ||
			!sortedSupported(in.node) || in.node.schema.Type.Base != schema.Uint32 {
			return errInProgress
		}
		leader, err := u.selectSchema(t, p, in.node.schema, b)
		if err != nil {
			return err
		}
		if d.work != u.h.work || leader == nil || leader.parent != p || in.parent != nil || d.nodes[in.node] != nil ||
			retained != nil && (p.retained != d || d.nodes[leader.node] == nil) {
			return errInProgress
		}
		search := func(x *nativeChild) (*nativeChild, error) {
			var stopped error
			var pred *Node
			var ok bool
			parent, left, pred, ok = d.search(x.node, func(a, b *Node) (int, bool) {
				stopped = u.h.pay(1)
				if stopped == nil && (a.schema != x.node.schema || b != x.node) {
					stopped = errInProgress
				}
				if stopped != nil {
					return 0, false
				}
				return types.Compare(a.value, b.value), true
			})
			if !ok {
				return nil, stopped
			}
			if err := u.h.pay(rbStructBound(len(d.nodes))); err != nil {
				return nil, err
			}
			if err := u.h.alloc(uint64(unsafe.Sizeof(dirtyOrderNode{}))+128, 2); err != nil {
				return nil, err
			}
			if pred == nil {
				return nil, nil
			}
			prev := b[pred]
			if !u.member(p, prev) || prev.node != pred || prev.node.schema != in.node.schema {
				return nil, errInProgress
			}
			return prev, nil
		}
		place := func(x, prev *nativeChild) error {
			before := leader
			if prev != nil {
				before = prev.next
			} else {
				leader = x
			}
			return u.link(t, p, x, before)
		}
		if retained == nil {
			var maximum *nativeChild
			for x := leader; x != nil && x.node.schema == in.node.schema; {
				if err := u.h.pay(1); err != nil {
					return err
				}
				if !u.h.frontierOwned(x) || x.parent != p {
					return errInProgress
				}
				next := x.next
				prev, err := search(x)
				if err != nil {
					return err
				}
				d.place(x.node, parent, left)
				if maximum == prev {
					maximum = x
				} else {
					if err := u.unlink(t, x); err != nil {
						return err
					}
					if err := place(x, prev); err != nil {
						return err
					}
				}
				x = next
			}
		}
		prev, err := search(in)
		if err != nil {
			return err
		}
		if err := place(in, prev); err != nil {
			return err
		}
		// link has journalled p. Publish only the tree for this exact run.
		p.retained = d
		return nil
	}
	var err error
	if ticket == nil {
		err = u.run(apply)
	} else {
		err = apply()
	}
	if err != nil {
		return retained, err
	}
	if ticket != nil && retained != nil {
		if err := ticket.place(d, in.node, parent, left); err != nil {
			return retained, err
		}
	} else {
		d.place(in.node, parent, left)
	}
	return d, nil
}
