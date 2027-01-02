// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_common.c, src/tree_data_hash.c, src/hash_table.c and src/diff.c (BSD-3-Clause, © CESNET).

package data

import (
	"errors"
	"unsafe"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// A fixed replay supplies direct schemas and pre-enrolled inputs. New copies
// share the G1 owner. The G7 frame couples the G4 forest and G5 undo marks.
type editUnit struct {
	*moveUnit
	defaults bool
	notes    map[*nativeChild]editNote
	compare  func(*nativeChild, *nativeChild, bool)
	phase    func(string, *nativeChild, *nativeChild)
}

func (e *editUnit) trace(phase string, x, y *nativeChild) {
	if e.phase != nil {
		e.phase(phase, x, y)
	}
}

// A callback or native argument refusal leaves earlier actions visible.
// Guard, budget and panic paths unwind every committed child frame.
func (e *editUnit) mutate(f func() error) error {
	_, err := e.commitPrefix(f)
	return err
}

func (e *editUnit) commitPrefix(f func() error) (bool, error) {
	var ordinary error
	if err := e.apply(func() error {
		err := f()
		if isGuardRefusal(err) || errors.Is(err, yang.ErrBudget) {
			return err
		}
		ordinary = err
		return nil
	}); err != nil {
		return false, err
	}
	return true, ordinary
}

func (e *editUnit) check(x *nativeChild) error {
	if err := e.h.pay(1); err != nil {
		return err
	}
	if !e.bound(x) {
		return errInProgress
	}
	return nil
}

// Visit each newly constructed node once. Bounded control dictionaries
// are reserved at setup. Journal additions even while the root is detached.
func (e *editUnit) enroll(x *nativeChild) error {
	if err := e.check(x); err != nil {
		return err
	}
	if len(e.bindings) >= 64 || e.bindings[x.node] != nil {
		return errInProgress
	}
	a, err := e.rb.touchParse()
	if err != nil {
		return err
	}
	a.restore = func() { delete(e.bindings, x.node) }
	e.bindings[x.node] = x
	for c := x.first; c != nil; c = c.next {
		if err := e.enroll(c); err != nil {
			return err
		}
	}
	return nil
}

// Drop only the retired subtree. The journal and any already collected
// member keep their references until the surrounding action completes.
func (e *editUnit) release(x *nativeChild) error {
	if err := e.check(x); err != nil {
		return err
	}
	if e.bindings[x.node] != x {
		return errInProgress
	}
	for c := x.first; c != nil; c = c.next {
		if err := e.release(c); err != nil {
			return err
		}
	}
	old, exists := e.notes[x]
	a, err := e.rb.touchParse()
	if err != nil {
		return err
	}
	a.restore = func() {
		e.bindings[x.node] = x
		if exists {
			e.notes[x] = old
		}
	}
	delete(e.bindings, x.node)
	delete(e.notes, x)
	return nil
}

func (e *editUnit) copy(src *nativeChild, opts dupOpts) (*nativeChild, error) {
	return e.duplicateEdit(src, opts, false)
}

func (e *editUnit) duplicateEdit(src *nativeChild, opts dupOpts, mark bool) (*nativeChild, error) {
	if err := e.check(src); err != nil {
		return nil, err
	}
	x, rc, err := e.copyOne(src, src.binding.ctx, opts, nil, 0)
	if err != nil {
		return nil, err
	}
	if rc != nativeOK || x == nil {
		return nil, errInProgress
	}
	if err = e.copyNotes(src, x, opts, mark); err != nil {
		return nil, err
	}
	if err = e.enroll(x); err != nil {
		return nil, err
	}
	return x, nil
}

// Any payloads are duplicated separately with recursive metadata, even
// when the surrounding operation suppresses annotations.
func (e *editUnit) copyNotes(src, x *nativeChild, opts dupOpts, mark bool) error {
	if err := e.check(src); err != nil {
		return err
	}
	if err := e.check(x); err != nil {
		return err
	}
	if opts&dupNoMeta == 0 {
		if n, ok := e.notes[src]; ok {
			if err := e.annotate(x, n); err != nil {
				return err
			}
		}
	}
	if mark && x.node.flags&FlagNew == 0 {
		if err := e.touch(nil, nil, x.node); err != nil {
			return err
		}
		x.node.flags |= FlagNew
	}
	if isAny(src.node.schema) {
		opts = dupRecursive
		mark = false
	}
	c := src.first
	for d := x.first; d != nil; d = d.next {
		if err := e.copyNotes(c, d, opts, mark); err != nil {
			return err
		}
		c = c.next
	}
	return nil
}

func (e *editUnit) equal(a, b *nativeChild, full bool) (bool, error) {
	if err := e.check(a); err != nil {
		return false, err
	}
	if err := e.check(b); err != nil {
		return false, err
	}
	if a.binding.ctx != b.binding.ctx {
		return false, errInProgress
	}
	if e.compare != nil {
		e.compare(a, b, full)
	}
	s := a.node.schema
	if a.node.hash != b.node.hash || s != b.node.schema {
		return false, nil
	}
	if s == nil {
		r, err := nativePrefixPay(e.h.pay).compare(&a.binding.prefix, &b.binding.prefix)
		if err != nil || r.rc != nativeOK || !full {
			return r.rc == nativeOK, err
		}
		return e.equalChildren(a, b, true)
	}
	if s.Kind == schema.Leaf || s.Kind == schema.LeafList {
		bound := max(types.HashLYBWorkBound(a.node.value), types.HashLYBWorkBound(b.node.value))
		if bound > 256 {
			return false, e.h.refuse("edit term")
		}
		if err := e.h.pay(bound); err != nil {
			return false, err
		}
		return types.Equal(a.node.value, b.node.value), nil
	}
	if isAny(s) && (a.binding.text != nil || b.binding.text != nil) {
		return false, errInProgress
	}
	return e.equalChildren(a, b, full || isAny(s))
}

// lyd_compare_siblings_ advances both physical cursors even when a
// system-ordered instance is selected elsewhere in the second run.
func (e *editUnit) equalChildren(a, b *nativeChild, full bool) (bool, error) {
	s := a.node.schema
	x, y := a.first, b.first
	for i := 0; ; i++ {
		if !full && !isAny(s) && (s.Kind != schema.List || i == len(s.Keys)) {
			return true, nil
		}
		if x == nil || y == nil {
			return x == y, nil
		}
		if err := e.check(x); err != nil {
			return false, err
		}
		if err := e.check(y); err != nil {
			return false, err
		}
		if x.node.schema != y.node.schema {
			return false, nil
		}
		other := y
		if full && sortedSupported(x.node) && !isDupInstList(x.node.schema) {
			var err error
			other, err = e.instance(y, x)
			if err != nil || other == nil {
				return false, err
			}
		}
		ok, err := e.equal(x, other, full)
		if err != nil || !ok {
			return false, err
		}
		x, y = x.next, y.next
	}
}

// bucket implements the modification re-find followed by target-first
// comparison. The iterator's current hash can differ from its recorded one.
func (e *editUnit) bucket(t *nativeTable, target *nativeChild, next bool) (*nativeChild, error) {
	if target.node.schema == nil || !t.present || t.owner != e.h {
		return nil, errInProgress
	}
	hash := target.node.hash
	b, err := t.buckets.read(e.h, hash&(t.size-1))
	if err != nil {
		return nil, err
	}
	for i := b.first; i != nativeNoRecord; {
		r, err := t.records.read(e.h, i)
		if err != nil {
			return nil, err
		}
		slot := i
		i = r.next
		if r.hash != hash {
			continue
		}
		if next {
			next = r.node != target.node
			continue
		}
		x := e.bindings[r.node]
		if x == nil {
			x, err = t.descriptors.read(e.h, slot)
			if err != nil {
				return nil, err
			}
			if x == nil || x.node != r.node {
				return nil, errInProgress
			}
		}
		if err := e.check(x); err != nil {
			return nil, err
		}
		if target.list() {
			ok, err := e.equal(target, x, false)
			if err != nil {
				return nil, err
			}
			if ok {
				return x, nil
			}
		} else if x.node.schema == target.node.schema {
			return x, nil
		}
	}
	if next {
		e.trace("find-next-internal", target, nil)
	}
	return nil, nil
}

// These controls have a single top-level root per forest.
func editSiblings(start *nativeChild) (*nativeChild, *nativeTable) {
	if start.parent == nil {
		return start, nil
	}
	p := start.parent
	if p.binding.table.present {
		return p.first, &p.binding.table
	}
	return p.first, nil
}

func (e *editUnit) instance(start, target *nativeChild) (*nativeChild, error) {
	if err := e.h.pay(1); err != nil || start == nil {
		return nil, err
	}
	if err := e.check(start); err != nil {
		return nil, err
	}
	if err := e.check(target); err != nil {
		return nil, err
	}
	if start.binding.ctx != target.binding.ctx {
		return nil, errInProgress
	}
	s := target.node.schema
	if sn := start.node.schema; sn != nil && s != nil && sn.Parent != s.Parent {
		return nil, nil
	}
	if start.parent != nil {
		if err := e.check(start.parent); err != nil {
			return nil, err
		}
	}
	x, t := editSiblings(start)
	dup := isDupInstList(s)
	if t != nil && s != nil {
		if !dup {
			return e.bucket(t, target, false)
		}
		var err error
		x, err = e.selectSchema(t, start.parent, s, e.bindings)
		if err != nil {
			return nil, err
		}
		for ; x != nil; x = x.next {
			if err = e.check(x); err != nil {
				return nil, err
			}
			if x.node.schema != s {
				break
			}
			ok, err := e.equal(target, x, true)
			if err != nil {
				return nil, err
			}
			if ok {
				return x, nil
			}
		}
		return nil, nil
	}
	for ; x != nil; x = x.next {
		ok, err := e.equal(x, target, dup)
		if err != nil {
			return nil, err
		}
		if ok {
			return x, nil
		}
	}
	return nil, nil
}

type editMember struct {
	x    *nativeChild
	next *editMember
}

// Distinguish the first sibling read from membership filtering. A repeated
// pointer need not advance. Never publish a partial set on exhaustion.
func (e *editUnit) collect(start, target *nativeChild) (*editMember, error) {
	if err := e.h.pay(1); err != nil || start == nil {
		return nil, err
	}
	if err := e.check(start); err != nil {
		return nil, err
	}
	if err := e.check(target); err != nil {
		return nil, err
	}
	if start.binding.ctx != target.binding.ctx {
		return nil, errInProgress
	}
	if s, t := start.node.schema, target.node.schema; s != nil && t != nil && s.Parent != t.Parent {
		return nil, nil
	}
	if start.parent != nil {
		if err := e.check(start.parent); err != nil {
			return nil, err
		}
	}
	var head *editMember
	tail := &head
	add := func(x *nativeChild) error {
		if err := e.h.alloc(uint64(unsafe.Sizeof(editMember{})), 1); err != nil {
			return err
		}
		*tail = &editMember{x: x}
		tail = &(*tail).next
		return nil
	}
	full := isDupInstList(target.node.schema)
	x, t := editSiblings(start)
	if t == nil {
		for ; x != nil; x = x.next {
			ok, err := e.equal(target, x, full)
			if err != nil {
				return nil, err
			}
			if ok {
				if err = add(x); err != nil {
					return nil, err
				}
			}
		}
		return head, nil
	}
	first, err := e.instance(x, target)
	if err != nil || first == nil {
		return nil, err
	}
	if err = add(first); err != nil {
		return nil, err
	}
	x, err = e.bucket(t, target, false)
	for err == nil && x != nil {
		if x != first {
			ok, ex := e.equal(x, target, full)
			if ex != nil {
				return nil, ex
			}
			if ok {
				if ex = add(x); ex != nil {
					return nil, ex
				}
			}
		}
		x, err = e.bucket(t, x, true)
	}
	if err != nil {
		return nil, err
	}
	return head, nil
}

type editEntry struct {
	first     *nativeChild
	hash      uint32
	remaining *editMember
	next      *editEntry
}
type editCache [16]*editEntry

// Cache lifetime is one sibling pass. Touch both bucket publication and
// the consumed cursor. A child commit remains restorable by the parent.
func (e *editUnit) consume(cache *editCache, x *nativeChild) (*nativeChild, error) {
	if x == nil {
		return nil, e.h.pay(1)
	}
	if err := e.check(x); err != nil {
		return nil, err
	}
	hash := x.node.hash
	slot := &cache[hash%uint32(len(cache))]
	item := *slot
	for ; item != nil; item = item.next {
		if err := e.h.pay(1); err != nil {
			return nil, err
		}
		if item.first == x && item.hash == hash {
			break
		}
	}
	if item == nil {
		members, err := e.collect(x, x)
		if err != nil {
			return nil, err
		}
		if err = e.h.alloc(uint64(unsafe.Sizeof(editEntry{})), 1); err != nil {
			return nil, err
		}
		if members == nil {
			return nil, errInProgress
		}
		// Release compares the query against the saved set's first
		// member, even if rewinding found an earlier equal sibling.
		old := *slot
		item = &editEntry{first: members.x, hash: hash, remaining: members, next: old}
		a, err := e.rb.touchParse()
		if err != nil {
			return nil, err
		}
		a.restore = func() { *slot = old }
		*slot = item
	}
	m := item.remaining
	if m == nil {
		if isDupInstList(x.node.schema) || isUserOrdered(x.node.schema) {
			return nil, nil
		}
		return x, nil
	}
	if err := e.check(m.x); err != nil {
		return nil, err
	}
	a, err := e.rb.touchParse()
	if err != nil {
		return nil, err
	}
	a.restore = func() { item.remaining = m }
	item.remaining = m.next
	return m.x, nil
}

func (e *editUnit) lookup(p, target *nativeChild) (*nativeChild, error) {
	if err := e.check(target); err != nil {
		return nil, err
	}
	if p == nil {
		return nil, nil
	}
	if err := e.check(p); err != nil {
		return nil, err
	}
	if p.binding.ctx != target.binding.ctx {
		return nil, errInProgress
	}
	if target.node.schema == nil {
		// In the direct schema profile opaque children form the trailing block.
		if target.node.opaq == nil {
			return nil, errInProgress
		}
		for x := p.first; x != nil; x = x.next {
			if err := e.check(x); err != nil {
				return nil, err
			}
			if x.node.schema == nil && x.node.opaq != nil {
				n := max(len(x.node.opaq.Name), len(target.node.opaq.Name))
				if n > 256 {
					return nil, errInProgress
				}
				if err := e.h.pay(uint64(n)); err != nil {
					return nil, err
				}
				if x.node.opaq.Name == target.node.opaq.Name {
					return x, nil
				}
			}
		}
		return nil, nil
	}
	if target.list() {
		return e.instance(p.first, target)
	}
	return e.selectSchema(&p.binding.table, p, target.node.schema, e.bindings)
}

func (e *editUnit) match(p, target *nativeChild, cache *editCache) (*nativeChild, error) {
	x, err := e.lookup(p, target)
	if err != nil {
		return nil, err
	}
	return e.consume(cache, x)
}

func (e *editUnit) place(p, x *nativeChild) error {
	t := &p.binding.table
	if sortedSupported(x.node) && x.node.schema.Kind == schema.LeafList {
		leader, err := e.selectSchema(t, p, x.node.schema, e.bindings)
		if err != nil {
			return err
		}
		if leader != nil {
			r := moveRun{e.moveUnit, parseDestination(p, t), leader, moveTree(leader)}
			if err = r.prepare(); err != nil {
				return err
			}
			return r.place(x, false)
		}
	}
	before, err := e.anchor(t, p, x, e.bindings)
	if err != nil {
		return err
	}
	dst := p
	if before != nil {
		if err := e.check(before); err != nil {
			return err
		}
		dst = before.parent
		if !e.bound(dst) || dst.binding.ctx != p.binding.ctx || dst.node.schema != p.node.schema || !e.member(dst, before) {
			return errInProgress
		}
	}
	if err = e.link(&dst.binding.table, dst, x, before); err != nil {
		return err
	}
	var outer *nativeTable
	if p.parent != nil {
		outer = &p.parent.binding.table
	}
	return e.completeKey(outer, p, x)
}

func (e *editUnit) children(p *nativeChild) (*nativeChild, error) {
	if p == nil {
		return nil, nil
	}
	if err := e.check(p); err != nil {
		return nil, err
	}
	if isAny(p.node.schema) {
		return nil, nil
	}
	x := p.first
	for ; x != nil && x.node.schema != nil; x = x.next {
		key, err := e.key(x.node.schema)
		if err != nil {
			return nil, err
		}
		if !key {
			break
		}
	}
	return x, nil
}

func (e *editUnit) replace(x, src *nativeChild) error {
	return e.changeEdit(x, src, false)
}

func (e *editUnit) changeEdit(x, src *nativeChild, applying bool) error {
	rc, err := e.change(&x.parent.binding.table, x, src.node.value, nil)
	if err != nil {
		return err
	}
	if applying && rc != nativeOK && rc != nativeExists {
		return e.pathError(x, `Unexpected value of node "%s" in data.`)
	}
	if rc != nativeOK && rc != nativeExists && rc != 11 {
		return errInProgress
	}
	return nil
}

// Native nondestructive merge. Publish each arrival before selecting
// the next sibling. Only a genuine first miss consumes the new copy.
func (e *editUnit) merge(dst, src *nativeChild) error {
	if err := e.check(dst); err != nil {
		return err
	}
	if err := e.check(src); err != nil {
		return err
	}
	if dst == src || dst.binding.ctx != src.binding.ctx || dst.node.schema != src.node.schema {
		return errInProgress
	}
	if dst.parent == nil && src.parent == nil {
		e.trace("merge", dst, src)
	}
	var cache editCache
	child, err := e.children(src)
	if err != nil {
		return err
	}
	for ; child != nil; child = child.next {
		first, err := e.lookup(dst, child)
		if err != nil {
			return err
		}
		x, err := e.consume(&cache, first)
		if err != nil {
			return err
		}
		if first == nil {
			e.trace("miss", nil, child)
		} else {
			e.trace("merge", x, child)
		}
		if x == nil {
			x, err = e.duplicateEdit(child, dupRecursive|dupWithFlags, true)
			if err != nil {
				return err
			}
			if err = e.place(dst, x); err != nil {
				return err
			}
			if first == nil {
				if _, err = e.consume(&cache, x); err != nil {
					return err
				}
			}
			continue
		}
		switch s := x.node.schema; {
		case s == nil:
			if _, err = e.replacePrefix(x, child); err != nil {
				return err
			}
		case s.Kind == schema.Leaf:
			if child.node.flags&FlagDefault == 0 {
				if err = e.replace(x, child); err != nil {
					return err
				}
			}
		case isAny(s):
			same, err := e.equal(child, x, false)
			if err != nil {
				return err
			}
			if !same {
				for c := x.first; c != nil; c = c.next {
					if err = e.release(c); err != nil {
						return err
					}
				}
				rc, err := e.copyPayload(x, child, nil, 0)
				if err != nil {
					return err
				}
				if rc != nativeOK {
					return errInProgress
				}
				source := child.first
				for c := x.first; c != nil; c = c.next {
					if err = e.copyNotes(source, c, dupRecursive, false); err != nil {
						return err
					}
					source = source.next
					if err = e.enroll(c); err != nil {
						return err
					}
				}
				if err = e.touch(nil, nil, x.node); err != nil {
					return err
				}
				x.node.flags = child.node.flags | FlagNew
			}
		}
		if err = e.merge(x, child); err != nil {
			return err
		}
	}
	return nil
}
