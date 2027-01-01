// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/diff.c and src/tree_data.c (BSD-3-Clause, © CESNET).

package data

import (
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// The fixed profile has one annotation, one string key and typed primitive
// anchors. Results retain values, never the source nodes supplying them.
type editAnchor struct {
	pos   int
	value types.Value
	hash  uint32
}

type editNote struct {
	explicit      bool
	op            diffOp
	orig          types.Value
	dflt          Flags
	prev, old     editAnchor
	tag, from, to string
}

func (e *editUnit) annotate(x *nativeChild, n editNote) error {
	if err := e.check(x); err != nil {
		return err
	}
	old, exists := e.notes[x]
	if !exists && len(e.notes) >= 64 {
		return errInProgress
	}
	if err := e.h.alloc(uint64(unsafe.Sizeof(old)), 1); err != nil {
		return err
	}
	a, err := e.rb.touchParse()
	if err != nil {
		return err
	}
	a.restore = func() {
		if exists {
			e.notes[x] = old
		} else {
			delete(e.notes, x)
		}
	}
	e.notes[x] = n
	return nil
}

// Rewind the supplied first node, then use its schema for the lookup.
// The array key belongs to the calling pass and can be a different pointer.
type editRun struct {
	key        *schema.Node
	inst       [64]*nativeChild
	count, pos int
	next       *editRun
}

func (e *editUnit) order(first *nativeChild, key *schema.Node, runs **editRun) (*editRun, error) {
	for r := *runs; r != nil; r = r.next {
		if err := e.h.pay(1); err != nil {
			return nil, err
		}
		if r.key == key {
			return r, nil
		}
	}
	if err := e.h.alloc(uint64(unsafe.Sizeof(editRun{})), 64); err != nil {
		return nil, err
	}
	r := &editRun{key: key, next: *runs}
	if first != nil {
		if err := e.check(first); err != nil {
			return nil, err
		}
		p := first.parent
		if err := e.check(p); err != nil {
			return nil, err
		}
		s := first.node.schema
		x, err := e.selectSchema(&p.binding.table, p, s, e.bindings)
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
			if r.count == len(r.inst) {
				return nil, e.h.refuse("order page")
			}
			r.inst[r.count] = x
			r.count++
			e.trace("run", x, first)
		}
	}
	if err := e.h.pay(1); err != nil {
		return nil, err
	}
	*runs = r
	return r, nil
}

func (r *editRun) anchor(i int) editAnchor {
	if i == 0 {
		return editAnchor{}
	}
	x := r.inst[i-1]
	if isDupInstList(x.node.schema) {
		return editAnchor{pos: i}
	}
	v := x.node.value
	if x.node.schema.Kind == schema.List {
		v = x.first.node.value
	}
	return editAnchor{value: v, hash: x.node.hash}
}

func (e *editUnit) attrs(r *editRun, a, b *nativeChild) (editNote, error) {
	var n editNote
	if err := e.h.pay(1); err != nil {
		return n, err
	}
	bad := func(reason string) (editNote, error) {
		return editNote{}, &opError{"LY_EINVAL", "D-0121 (lyd_diff()) " + reason}
	}
	i, j := 0, r.pos
	if a != nil {
		for i < r.count {
			if err := e.h.pay(1); err != nil {
				return n, err
			}
			if r.inst[i] == a {
				break
			}
			i++
		}
		if i == r.count {
			return bad("first instance missing")
		}
	}
	switch {
	case b == nil:
		n.op = diffDelete
	case a == nil:
		if j > r.count {
			return bad("insertion past the sequence")
		}
		if r.count == len(r.inst) {
			return n, e.h.refuse("order page")
		}
		n.op = diffCreate
	default:
		if j >= r.count {
			return bad("comparison index")
		}
		same, err := e.equal(b, r.inst[j], isDupInstList(b.node.schema))
		if err != nil {
			return n, err
		}
		if same && e.notes[a].tag == e.notes[b].tag {
			r.pos++
			return n, nil
		}
		n.op = diffNone
		if !same {
			if i < j {
				return bad("move-length underflow")
			}
			n.op = diffReplace
		}
		n.dflt = a.node.flags & FlagDefault
	}
	n.explicit = true
	if a != nil {
		n.old = r.anchor(i)
	}
	if b != nil {
		n.prev = r.anchor(j)
	}
	// At most one bounded page. Pay for every moved reference before writing.
	lo, hi := i, r.count
	if n.op == diffCreate {
		lo = j
	}
	if n.op == diffReplace {
		lo, hi = j, i
	}
	for k := lo; k <= hi; k++ {
		if err := e.h.pay(1); err != nil {
			return editNote{}, err
		}
	}
	r.pos++
	switch n.op {
	case diffCreate:
		copy(r.inst[j+1:r.count+1], r.inst[j:r.count])
		r.inst[j] = b
		r.count++
	case diffDelete:
		copy(r.inst[i:r.count-1], r.inst[i+1:r.count])
		r.count--
		r.inst[r.count] = nil
	case diffReplace:
		copy(r.inst[j+1:i+1], r.inst[j:i])
		r.inst[j] = a
	}
	return n, nil
}

// Metadata matching uses instance lookup even for a terminal. In the
// linear case this compares the value too, unlike schema-only lookup.
func (e *editUnit) metadataDiff(a, b, d *nativeChild, keys bool) error {
	if err := e.check(d); err != nil {
		return err
	}
	n := e.notes[d]
	if left, right := e.notes[a].tag, e.notes[b].tag; left != right {
		n.from, n.to = left, right
		if err := e.annotate(d, n); err != nil {
			return err
		}
	}
	if isAny(d.node.schema) {
		return nil
	}
	for c := d.first; c != nil; c = c.next {
		if err := e.check(c); err != nil {
			return err
		}
		if keys {
			key, err := e.key(c.node.schema)
			if err != nil {
				return err
			}
			if !key {
				break
			}
		}
		var l, r *nativeChild
		if a != nil {
			l = a.first
		}
		if b != nil {
			r = b.first
		}
		x, err := e.instance(l, c)
		if err != nil {
			return err
		}
		y, err := e.instance(r, c)
		if err != nil {
			return err
		}
		e.trace("metadata", x, y)
		if err = e.metadataDiff(x, y, c, keys); err != nil {
			return err
		}
	}
	return nil
}

// Shared by generation and the validation producer's individual additions.
// Duplicate the changed node first. Connect shallow missing ancestors from
// the bottom up, including their keys. Reuse earlier result registrations.
func (e *editUnit) addDiff(root **nativeChild, x *nativeChild, n editNote) (*nativeChild, error) {
	var path [16]*nativeChild
	depth := 0
	for a := x; a != nil; a = a.parent {
		if err := e.check(a); err != nil {
			return nil, err
		}
		if depth == len(path) {
			return nil, e.h.refuse("diff path")
		}
		path[depth] = a
		depth++
	}
	var parent *nativeChild
	start := *root
	for depth > 0 && !isDupInstList(path[depth-1].node.schema) {
		hit, err := e.instance(start, path[depth-1])
		if err != nil {
			return nil, err
		}
		if hit == nil {
			break
		}
		parent = hit
		depth--
		start, err = e.children(hit)
		if err != nil {
			return nil, err
		}
	}
	if depth == 0 {
		if isUserOrdered(parent.node.schema) {
			last := parent
			for last.next != nil && last.next.node.schema == parent.node.schema {
				if err := e.h.pay(1); err != nil {
					return nil, err
				}
				last = last.next
			}
			if last != parent {
				if err := e.shift(parent, last, true); err != nil {
					return nil, err
				}
			}
		}
		for c := start; c != nil; c = c.next {
			if err := e.check(c); err != nil {
				return nil, err
			}
			if !e.notes[c].explicit {
				if err := e.annotate(c, editNote{explicit: true, op: diffNone}); err != nil {
					return nil, err
				}
			}
		}
		return parent, e.annotate(parent, n)
	}
	opts := dupNoMeta | dupWithFlags
	if n.op != diffReplace || !isUserOrdered(x.node.schema) || isDupInstList(x.node.schema) {
		opts |= dupRecursive
	}
	d, err := e.copy(x, opts)
	if err != nil {
		return nil, err
	}
	top := d
	for i := 1; i < depth; i++ {
		a, err := e.copy(path[i], dupNoMeta|dupWithFlags)
		if err != nil {
			return nil, err
		}
		if err = e.place(a, top); err != nil {
			return nil, err
		}
		top = a
	}
	if parent != nil {
		if err = e.place(parent, top); err != nil {
			return nil, err
		}
	} else if *root != nil {
		return nil, errInProgress
	}
	if top != d {
		if err = e.annotate(top, editNote{explicit: true, op: diffNone}); err != nil {
			return nil, err
		}
	}
	if err = e.annotate(d, n); err != nil {
		return nil, err
	}
	if n.op == diffCreate {
		if err = e.nestedAnchors(d); err != nil {
			return nil, err
		}
	}
	if parent == nil {
		*root = top
	}
	return d, nil
}

func (e *editUnit) nestedAnchors(d *nativeChild) error {
	if isAny(d.node.schema) {
		return nil
	}
	r := editRun{}
	for c := d.first; c != nil; c = c.next {
		if err := e.check(c); err != nil {
			return err
		}
		if isUserOrdered(c.node.schema) {
			if r.key != c.node.schema {
				r.key, r.count = c.node.schema, 0
			}
			if r.count == len(r.inst) {
				return e.h.refuse("nested order")
			}
			if err := e.annotate(c, editNote{prev: r.anchor(r.count)}); err != nil {
				return err
			}
			r.inst[r.count] = c
			r.count++
		}
		if err := e.nestedAnchors(c); err != nil {
			return err
		}
	}
	return nil
}

func (e *editUnit) generateLevel(root **nativeChild, a, b *nativeChild) error {
	var runs *editRun
	for pass := 0; pass < 2; pass++ {
		var cache editCache
		p, q := a, b
		if pass == 1 {
			p, q = b, a
			for r := runs; r != nil; r = r.next {
				if err := e.h.pay(1); err != nil {
					return err
				}
				r.pos = 0
			}
		}
		x, err := e.children(p)
		if err != nil {
			return err
		}
		for ; x != nil; x = x.next {
			if err = e.check(x); err != nil {
				return err
			}
			if x.node.schema == nil || x.node.flags&FlagDefault != 0 {
				continue
			}
			y, err := e.match(q, x, &cache)
			if err != nil {
				return err
			}
			if y != nil && y.node.flags&FlagDefault != 0 {
				y = nil
			}
			left, right := x, y
			if pass == 1 {
				left, right = y, x
			}
			var n editNote
			switch {
			case isUserOrdered(x.node.schema):
				r, err := e.order(left, x.node.schema, &runs)
				if err != nil {
					return err
				}
				if pass == 1 || y == nil {
					n, err = e.attrs(r, left, right)
					if err != nil {
						return err
					}
				}
			case y == nil:
				n.explicit, n.op = true, diffDelete
				if pass == 1 {
					n.op = diffCreate
				}
			case pass == 0:
				same, err := e.equal(left, right, false)
				if err != nil {
					return err
				}
				if !same {
					n = editNote{explicit: true, op: diffReplace, orig: left.node.value, dflt: left.node.flags & FlagDefault}
				} else if e.notes[left].tag != e.notes[right].tag {
					n = editNote{explicit: true, op: diffNone}
				}
			}
			if n.explicit {
				src := right
				if src == nil {
					src = left
				}
				d, err := e.addDiff(root, src, n)
				if err != nil {
					return err
				}
				if err = e.metadataDiff(left, right, d, pass == 0 && right != nil); err != nil {
					return err
				}
			}
			if pass == 0 && y != nil {
				if err = e.generateLevel(root, x, y); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// Publish only after the outer frame's final poll. Empty diffs have no
// output owner. The private root slot never escapes a failed operation.
func (e *editUnit) result(build func(**nativeChild) error) (*nativeChild, error) {
	var root *nativeChild
	if err := e.apply(func() error { return build(&root) }); err != nil {
		return nil, err
	}
	return root, nil
}

func (e *editUnit) generate(a, b *nativeChild) (*nativeChild, error) {
	return e.result(func(root **nativeChild) error {
		if a == nil && b == nil {
			return nil
		}
		if a != nil && b != nil {
			if err := e.check(a); err != nil {
				return err
			}
			if err := e.check(b); err != nil {
				return err
			}
			if a.binding.ctx != b.binding.ctx || a.node.schema != b.node.schema {
				return errInProgress
			}
			return e.generateLevel(root, a, b)
		}
		src, op := a, diffDelete
		if a == nil {
			src, op = b, diffCreate
		}
		d, err := e.addDiff(root, src, editNote{explicit: true, op: op})
		if err != nil {
			return err
		}
		return e.metadataDiff(a, b, d, false)
	})
}

// A delete makes inherited operations ambiguous. Look in the incoming
// subtree before recursing, while the old operation is still available.
func (e *editUnit) preserve(d, src *nativeChild, old diffOp) error {
	if isDupInstList(d.node.schema) {
		return nil
	}
	c, err := e.children(d)
	if err != nil {
		return err
	}
	for ; c != nil; c = c.next {
		if err = e.check(c); err != nil {
			return err
		}
		n := e.notes[c]
		if n.explicit {
			continue
		}
		hit, err := e.lookup(src, c)
		if err != nil {
			return err
		}
		e.trace("presence", c, hit)
		if hit != nil {
			n.explicit, n.op = true, old
			if err = e.annotate(c, n); err != nil {
				return err
			}
		}
	}
	return nil
}

// Compose a delete over an earlier create, including recursive elimination
// of redundant changes. The incoming change remains an independent forest.
func (e *editUnit) mergeDelete(d, src *nativeChild) (bool, error) {
	same, err := e.equal(d, src, false)
	if err != nil {
		return false, err
	}
	n := e.notes[d]
	if !same || !n.explicit || n.op != diffCreate {
		return false, errInProgress
	}
	n.op = diffNone
	if err = e.annotate(d, n); err != nil {
		return false, err
	}
	if err = e.preserve(d, src, diffCreate); err != nil {
		return false, err
	}
	var cache editCache
	child, err := e.children(src)
	if err != nil {
		return false, err
	}
	for ; child != nil; child = child.next {
		x, err := e.match(d, child, &cache)
		if err != nil {
			return false, err
		}
		if x == nil {
			return false, errInProgress
		}
		redundant, err := e.mergeDelete(x, child)
		if err != nil {
			return false, err
		}
		if redundant {
			if err = e.unlink(&x.parent.binding.table, x); err != nil {
				return false, err
			}
			if err = e.release(x); err != nil {
				return false, err
			}
		}
	}
	remaining, err := e.children(d)
	return remaining == nil, err
}

// Visit corresponding children before changing their order. Only explicit
// operations and the inherited operation from the original parent are read.
func (e *editUnit) reverseLevel(src, d *nativeChild, inherited diffOp) error {
	if err := e.check(src); err != nil {
		return err
	}
	n := e.notes[src]
	if !n.explicit {
		n.op = inherited
	}
	old := n.op
	switch old {
	case diffCreate:
		n.op, n.explicit = diffDelete, true
	case diffDelete:
		n.op, n.explicit = diffCreate, true
	case diffReplace:
		if d.node.schema.Kind == schema.Leaf {
			if err := e.touch(nil, nil, d.node); err != nil {
				return err
			}
			n.orig, d.node.value = d.node.value, n.orig
		}
	}
	if (old == diffReplace || old == diffNone) && isTermEdit(d) {
		if err := e.touch(nil, nil, d.node); err != nil {
			return err
		}
		n.dflt, d.node.flags = d.node.flags&FlagDefault, d.node.flags&^FlagDefault|n.dflt
	}
	n.from, n.to = n.to, n.from
	n.prev, n.old = n.old, n.prev
	if err := e.annotate(d, n); err != nil {
		return err
	}
	if isAny(d.node.schema) {
		return nil
	}
	var run editRun
	a, b := src.first, d.first
	for ; a != nil; a, b = a.next, b.next {
		if err := e.check(b); err != nil {
			return err
		}
		key, err := e.key(a.node.schema)
		if err != nil {
			return err
		}
		if key {
			continue
		}
		if err = e.reverseLevel(a, b, old); err != nil {
			return err
		}
		if isUserOrdered(b.node.schema) {
			if run.key != b.node.schema && run.count > 0 {
				if err = e.reverseRun(d, &run); err != nil {
					return err
				}
				run.count = 0
			}
			if run.count == len(run.inst) {
				return e.h.refuse("reverse page")
			}
			run.key = b.node.schema
			run.inst[run.count] = b
			run.count++
		}
	}
	if b != nil {
		return errInProgress
	}
	if run.count > 0 {
		return e.reverseRun(d, &run)
	}
	return nil
}

func isTermEdit(x *nativeChild) bool {
	return x.node.schema.Kind == schema.Leaf || x.node.schema.Kind == schema.LeafList
}

func (e *editUnit) reverseRun(p *nativeChild, r *editRun) error {
	t := &p.binding.table
	for i := 0; i < r.count-1; i++ {
		if err := e.unlink(t, r.inst[i]); err != nil {
			return err
		}
	}
	anchor := r.inst[r.count-1]
	e.trace("reverse", anchor, p)
	for i := r.count - 2; i >= 0; i-- {
		if err := e.link(t, p, r.inst[i], anchor.next); err != nil {
			return err
		}
		anchor = r.inst[i]
	}
	return nil
}

func (e *editUnit) reverse(src *nativeChild) (*nativeChild, error) {
	return e.result(func(root **nativeChild) error {
		if src == nil {
			return nil
		}
		d, err := e.copy(src, dupRecursive)
		if err != nil {
			return err
		}
		if err = e.reverseLevel(src, d, diffNone); err != nil {
			return err
		}
		*root = d
		return nil
	})
}
