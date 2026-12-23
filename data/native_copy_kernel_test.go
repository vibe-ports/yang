// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_new.c, src/tree_data_common.c and src/tree_data_free.c (BSD-3-Clause, © CESNET).

package data

import (
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// A controlled forest has one G1 owner. Contexts and the direct schema
// mappings supplied by the fixture are immutable. Payloads may use a
// different context even when their enclosing node was mapped.
type copyContext struct {
	id      int
	modules []nativePrefixModule
	mapped  map[*schema.Node]*schema.Node
}

type copyBinding struct {
	ctx    *copyContext
	table  nativeTable
	prefix nativePrefixValue
	text   *string
	hints  uint32
}

// Capture at the producer. Only immutable strings and the schema's module
// inventory can be shared. A non-nil empty set still belongs to the XML path.
func (u *producerUnit) capture(v nativePrefixValue, ctx *copyContext) (nativePrefixValue, error) {
	if err := u.h.pay(1); err != nil {
		return nativePrefixValue{}, err
	}
	v.context, v.modules = ctx.id, ctx.modules
	if v.namespaces == nil {
		return v, nil
	}
	if len(v.namespaces) > 64 {
		return nativePrefixValue{}, u.h.refuse("private namespace page")
	}
	n := uint64(len(v.namespaces))
	if err := u.h.alloc(max(1, n*uint64(unsafe.Sizeof(nativePrefixNamespace{}))), n); err != nil {
		return nativePrefixValue{}, err
	}
	entries := make([]nativePrefixNamespace, len(v.namespaces))
	for i := range entries {
		if err := u.h.pay(1); err != nil {
			return nativePrefixValue{}, err
		}
		entries[i] = v.namespaces[i]
	}
	v.namespaces = entries
	return v, nil
}

func (u *producerUnit) bound(n *nativeChild) bool {
	return u.owned(n) && n.binding != nil && n.binding.ctx != nil && n.binding.table.owner == u.h
}

// Install one immutable binding. The G4 link image owns the old pointer
// until commit or rollback. There is no registration for this change.
func (u *producerUnit) bind(n *nativeChild, b copyBinding) error {
	if err := u.h.alloc(uint64(unsafe.Sizeof(b)), 1); err != nil {
		return err
	}
	if err := u.touch(n, nil, nil); err != nil {
		return err
	}
	n.binding = &b
	return nil
}

// The caller has already selected the two same-name opaque nodes. Keep
// the comparison diagnostic even if the native nonzero result triggers a copy.
func (u *producerUnit) replacePrefix(dst, src *nativeChild) (nativePrefixResult, error) {
	if !u.bound(dst) || !u.bound(src) || dst == src || src.binding.prefix.xml && src.binding.prefix.namespaces == nil || src.node.schema != nil || dst.node.schema != nil || src.binding.ctx != dst.binding.ctx {
		return nativePrefixResult{}, errInProgress
	}
	result, err := nativePrefixPay(u.h.pay).compare(&src.binding.prefix, &dst.binding.prefix)
	if err != nil || result.rc == nativeOK {
		return result, err
	}
	next := *dst.binding
	next.prefix, err = u.capture(src.binding.prefix, next.ctx)
	if err != nil {
		return nativePrefixResult{}, err
	}
	next.hints = src.binding.hints
	if err = u.bind(dst, next); err != nil {
		return nativePrefixResult{}, err
	}
	return result, nil
}

// Whole payload disposal releases the parent's outgoing edges only. A
// reference into a detached subtree continues to own its table and capture.
func (u *producerUnit) clearPayload(dst *nativeChild) error {
	if !u.bound(dst) || !isAny(dst.node.schema) || dst.binding.table.present {
		return errInProgress
	}
	if err := u.bind(dst, copyBinding{ctx: dst.binding.ctx, hints: dst.binding.hints, table: nativeTable{owner: u.h}}); err != nil {
		return err
	}
	for c := dst.first; c != nil; {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if !u.bound(c) || c.parent != dst {
			return errInProgress
		}
		if err := u.touch(c, nil, nil); err != nil {
			return err
		}
		next := c.next
		c.parent, c.prev, c.next = nil, c, nil
		c = next
	}
	dst.first = nil
	return nil
}

// A fresh parse transfers a complete detached forest. A partial input must
// first record each removal in its old table, from the end of the suffix.
// Neither route inserts a payload root into a children table.
func (u *producerUnit) adoptPayload(dst, first *nativeChild) error {
	if !u.bound(dst) || !isAny(dst.node.schema) || dst.first != nil || dst.binding.table.present || dst.binding.text != nil || !u.bound(first) {
		return errInProgress
	}
	// A detached root must not own the proposed destination.
	root := dst
	for depth := 0; root.parent != nil; depth++ {
		if depth >= 4096 {
			return u.h.refuse("payload depth")
		}
		if err := u.h.pay(1); err != nil {
			return err
		}
		if !u.member(root.parent, root) {
			return errInProgress
		}
		root = root.parent
	}
	if first.parent != nil {
		owner := first.parent
		if !u.bound(owner) || !u.member(owner, first) {
			return errInProgress
		}
		if err := u.ancestry(dst, owner); err != nil {
			return err
		}
		var head, tail *nativeChild
		for {
			c := owner.first.prev
			if err := u.unlink(&owner.binding.table, c); err != nil {
				return err
			}
			if head == nil {
				tail = c
			} else {
				head.prev = c
			}
			c.next, c.prev = head, tail
			head = c
			if c == first {
				break
			}
		}
	}
	if !u.bound(first.prev) || first.prev.next != nil {
		return errInProgress
	}
	prev := first.prev
	for c := first; c != nil; c = c.next {
		if err := u.h.pay(1); err != nil {
			return err
		}
		if !u.bound(c) || c.parent != nil || c.prev != prev || c == root {
			return errInProgress
		}
		if err := u.touch(c, nil, nil); err != nil {
			return err
		}
		c.parent = dst
		prev = c
	}
	if prev != first.prev {
		return errInProgress
	}
	if err := u.touch(dst, nil, nil); err != nil {
		return err
	}
	dst.first = first
	return nil
}

// copyPayload receives the result of the G5 parse boundary, if any. An
// ordinary error after clear is returned separately from journal failure.
// An unsuccessful native parse supplies a nil forest for string fallback.
// The error channel is reserved for failure of the governing work scope.
type copyParse func(*copyContext, string) (*nativeChild, error)

func (u *producerUnit) copyPayload(dst, src *nativeChild, parse copyParse, depth int) (nativeStatus, error) {
	if !u.bound(src) || !isAny(src.node.schema) || dst == src || !u.bound(dst) || dst.node == src.node || src.first != nil && src.binding.text != nil {
		return nativeOK, errInProgress
	}
	if err := u.clearPayload(dst); err != nil {
		return nativeOK, err
	}
	b := src.binding
	if src.first == nil && b.text == nil {
		return nativeOK, nil
	}
	next := *dst.binding
	next.hints = b.hints
	var head *nativeChild
	if b.text != nil {
		if dst.node.schema.Kind == schema.AnyData || b.hints&0xfff == 0 {
			if parse == nil {
				return nativeOK, errInProgress
			}
			if err := u.h.pay(uint64(len(*b.text)) + 1); err != nil {
				return nativeOK, err
			}
			var err error
			head, err = parse(next.ctx, *b.text)
			if err != nil {
				return nativeOK, err
			}
		}
		if head == nil {
			next.text = b.text
		}
	} else {
		for x := src.first; x != nil; x = x.next {
			if err := u.h.pay(1); err != nil {
				return nativeOK, err
			}
			if !u.bound(x) || !u.member(src, x) {
				return nativeOK, errInProgress
			}
			d, rc, err := u.copyOne(x, src.first.binding.ctx, dupRecursive, parse, depth+1)
			if err != nil || rc != nativeOK {
				return rc, err
			}
			if head == nil {
				head = d
				continue
			}
			for _, p := range [...]*nativeChild{head, head.prev, d} {
				if err := u.touch(p, nil, nil); err != nil {
					return nativeOK, err
				}
			}
			d.prev = head.prev
			head.prev.next = d
			head.prev = d
		}
	}
	if head != nil {
		if err := u.adoptPayload(dst, head); err != nil {
			return nativeOK, err
		}
	}
	return nativeOK, u.bind(dst, next)
}

func (u *producerUnit) mappedSchema(src *nativeChild, ctx *copyContext) (*schema.Node, nativeStatus, error) {
	if err := u.h.pay(1); err != nil {
		return nil, nativeOK, err
	}
	if !u.bound(src) || ctx == nil {
		return nil, nativeOK, errInProgress
	}
	s := src.node.schema
	if s == nil || src.binding.ctx == ctx {
		return s, nativeOK, nil
	}
	target := ctx.mapped[s]
	if target == nil {
		return nil, nativeNotFound, nil
	}
	if target.Kind != s.Kind {
		return nil, nativeOK, errInProgress
	}
	return target, nativeOK, nil
}

// lyd_dup_r. Complete the private subtree before linking its root.
// The bounded direct-schema profile uses string keys and primitive values.
func (u *producerUnit) copyOne(src *nativeChild, ctx *copyContext, opts dupOpts, parse copyParse, depth int) (*nativeChild, nativeStatus, error) {
	if depth >= 4096 {
		return nil, nativeOK, u.h.refuse("copy depth")
	}
	sn, rc, err := u.mappedSchema(src, ctx)
	if err != nil || rc != nativeOK {
		return nil, rc, err
	}
	if err = u.h.alloc(uint64(unsafe.Sizeof(nativeChild{})), 1); err != nil {
		return nil, nativeOK, err
	}
	if err = u.h.alloc(uint64(unsafe.Sizeof(Node{})), 1); err != nil {
		return nil, nativeOK, err
	}
	flags := src.node.flags
	if opts&dupWithFlags == 0 {
		flags = flags&FlagDefault | FlagNew
	}
	d := &nativeChild{owner: u.h, node: &Node{schema: sn, flags: flags}}
	b := copyBinding{ctx: ctx, table: nativeTable{owner: u.h}, hints: src.binding.hints}
	if err = u.bind(d, b); err != nil {
		return nil, nativeOK, err
	}
	d.prev = d
	if err = u.touch(nil, nil, d.node); err != nil {
		return nil, nativeOK, err
	}
	switch {
	case isAny(sn):
		d.node.hash = src.node.hash
		rc, err = u.copyPayload(d, src, parse, depth)
		if err != nil || rc != nativeOK {
			return nil, rc, err
		}
	case sn != nil && (sn.Kind == schema.Leaf || sn.Kind == schema.LeafList):
		d.node.hash, d.node.value = src.node.hash, src.node.value
		if sn != src.node.schema {
			text := src.node.value.Canonical()
			if sn.Type.Base != schema.String {
				return nil, nativeOK, errInProgress
			}
			if err = u.h.pay(uint64(len(text))); err != nil {
				return nil, nativeOK, err
			}
			v, diag := types.StoreOnly(sn.Type, text, types.FormatCanon, types.HintData, nil, sn)
			if diag != nil {
				return nil, nativeOK, diag
			}
			d.node.value = v
		}
	default:
		recursive := opts&dupRecursive != 0
		table := &d.binding.table
		if recursive && sn != nil && src.binding.table.present {
			if err = u.touch(nil, table, nil); err != nil {
				return nil, nativeOK, err
			}
			rc, err = u.h.create(table, src.binding.table.size, 1)
			if err != nil || rc != nativeOK {
				return nil, rc, err
			}
		}
		for x := src.first; x != nil; x = x.next {
			if err = u.h.pay(1); err != nil {
				return nil, nativeOK, err
			}
			if !u.bound(x) || !u.member(src, x) {
				return nil, nativeOK, errInProgress
			}
			if !recursive {
				if sn == nil || sn.Kind != schema.List || x.node.schema == nil {
					break
				}
				key, e := u.key(x.node.schema)
				if e != nil {
					return nil, nativeOK, e
				}
				if !key {
					break
				}
			}
			child, status, e := u.copyOne(x, ctx, opts, parse, depth+1)
			if e != nil || status != nativeOK {
				return nil, status, e
			}
			if sn == nil {
				err = u.appendOpaque(d, child)
			} else {
				err = u.insert(table, table, d, child, nil)
			}
			if err != nil {
				return nil, nativeOK, err
			}
		}
		switch {
		case sn == nil:
			b.prefix, err = u.capture(src.binding.prefix, ctx)
			if err == nil {
				err = u.bind(d, b)
			}
		case sn.Kind == schema.List:
			err = u.rehash(d)
		case sn.Kind == schema.Container:
			var hash uint32
			hash, err = u.h.schemaHash(sn)
			if err == nil {
				d.node.hash = hash
				err = u.defaults(d, true)
			}
		default:
			return nil, nativeOK, errInProgress
		}
		if err != nil {
			return nil, nativeOK, err
		}
	}
	return d, nativeOK, nil
}

func (u *producerUnit) appendOpaque(p, c *nativeChild) error {
	if !u.bound(p) || !u.bound(c) || p.node.schema != nil || c.parent != nil {
		return errInProgress
	}
	if err := u.touch(p, nil, nil); err != nil {
		return err
	}
	if err := u.touch(c, nil, nil); err != nil {
		return err
	}
	c.parent = p
	if p.first == nil {
		p.first = c
		return nil
	}
	tail := p.first.prev
	if err := u.touch(p.first, nil, nil); err != nil {
		return err
	}
	if err := u.touch(tail, nil, nil); err != nil {
		return err
	}
	c.prev, tail.next, p.first.prev = tail, c, c
	return nil
}

// The direct-schema profile supplies the mapped schema pointers before
// entry. Parent matching still follows physical ancestry. A matching list
// already contains the key, even when the list is itself a new copy.
func (u *producerUnit) copyLink(parent, d *nativeChild, opts dupOpts) error {
	if parent == nil {
		return nil
	}
	if !u.bound(parent) || !u.bound(d) {
		return errInProgress
	}
	if parent.node.schema == nil {
		return u.appendOpaque(parent, d)
	}
	if sortedSupported(d.node) && parent.first != nil {
		if opts&dupNoLyds == 0 || parent.retained != nil {
			return errInProgress
		}
	}
	t := &parent.binding.table
	before, err := u.anchor(t, parent, d, u.bindings)
	if err != nil {
		return err
	}
	return u.insert(t, nil, parent, d, before)
}

func (u *producerUnit) copyParents(src, parent *nativeChild, ctx *copyContext, opts dupOpts, parse copyParse) (top, local *nativeChild, rc nativeStatus, err error) {
	if err = u.ancestry(src, nil); err != nil {
		return
	}
	for x := src.parent; x != nil; x = x.parent {
		var sn *schema.Node
		sn, rc, err = u.mappedSchema(x, ctx)
		if err != nil || rc != nativeOK {
			return
		}
		if parent != nil && sn == parent.node.schema {
			if local == nil {
				local = parent
			}
			if top != nil {
				err = u.copyLink(parent, top, 0)
			}
			return
		}
		var next *nativeChild
		next, rc, err = u.copyOne(x, ctx, opts&(dupWithFlags|dupNoMeta), parse, 0)
		if err != nil || rc != nativeOK {
			return
		}
		if top != nil {
			if err = u.copyLink(next, top, 0); err != nil {
				return
			}
		}
		if local == nil {
			local = next
		}
		top = next
	}
	if src.parent != nil && parent != nil {
		rc = nativeInvalid
	}
	return
}

func (u *producerUnit) copyKey(p *nativeChild, s *schema.Node) (*nativeChild, nativeStatus, error) {
	// At most four key bindings in this profile. Use the registration
	// winner, never the corresponding source position as the answer.
	if p.node.schema == nil || p.node.schema.Kind != schema.List || len(p.node.schema.Keys) > 4 {
		return nil, nativeOK, errInProgress
	}
	keys := producerBindings{}
	for c, i := p.first, 0; c != nil && i < len(p.node.schema.Keys); c, i = c.next, i+1 {
		if err := u.h.pay(1); err != nil {
			return nil, nativeOK, err
		}
		if !u.member(p, c) || c.node.schema != p.node.schema.Keys[i] {
			return nil, nativeOK, errInProgress
		}
		keys[c.node] = c
	}
	key, err := u.selectSchema(&p.binding.table, p, s, keys)
	if err != nil {
		return nil, nativeOK, err
	}
	if key == nil {
		return nil, nativeNotFound, nil
	}
	return key, nativeOK, nil
}

type copyAddition struct {
	next *copyAddition
	node *nativeChild
}

// Run inside a G4 unit. Native semantic errors commit their cleanup.
// Journal failures instead abort the entire operation through run.
func (u *producerUnit) duplicate(src, parent *nativeChild, ctx *copyContext, opts dupOpts, siblings bool, parse copyParse) (*nativeChild, nativeStatus, error) {
	if !u.running || !u.bound(src) || parent != nil && (!u.bound(parent) || parent.binding.ctx != ctx) {
		return nil, nativeOK, errInProgress
	}
	var top, first *nativeChild
	var rc nativeStatus
	var err error
	local := parent
	if opts&dupWithParents != 0 {
		top, local, rc, err = u.copyParents(src, parent, ctx, opts, parse)
		if err != nil || rc != nativeOK {
			return nil, rc, err
		}
	}
	if siblings && (local == nil || local == src.parent) {
		return nil, nativeOK, errInProgress
	}
	var added *copyAddition
	tail := &added
	for x := src; x != nil; x = x.next {
		sn, status, e := u.mappedSchema(x, ctx)
		if e != nil {
			return nil, nativeOK, e
		}
		if status != nativeOK {
			rc = status
			break
		}
		var key bool
		if sn != nil && local != nil {
			key, err = u.key(sn)
			if err != nil {
				return nil, nativeOK, err
			}
		}
		var d *nativeChild
		if key {
			d, rc, err = u.copyKey(local, sn)
		} else {
			d, rc, err = u.copyOne(x, ctx, opts, parse, 0)
			if err == nil && rc == nativeOK {
				err = u.copyLink(local, d, opts)
				if err == nil && local != nil && top == nil && siblings {
					if err = u.h.alloc(uint64(unsafe.Sizeof(copyAddition{})), 1); err != nil {
						return nil, nativeOK, err
					}
					*tail = &copyAddition{node: d}
					tail = &(*tail).next
				}
			}
		}
		if err != nil {
			return nil, nativeOK, err
		}
		if rc != nativeOK {
			break
		}
		if first == nil {
			first = d
		}
		if !siblings {
			break
		}
	}
	if rc != nativeOK {
		// D-0065. Never include old siblings or a reused key in the cleanup.
		if top != nil && top.parent != nil {
			if err = u.unlink(&top.parent.binding.table, top); err != nil {
				return nil, nativeOK, err
			}
		}
		for a := added; a != nil; a = a.next {
			if err = u.unlink(&local.binding.table, a.node); err != nil {
				return nil, nativeOK, err
			}
		}
		return nil, rc, nil
	}
	return first, nativeOK, nil
}
