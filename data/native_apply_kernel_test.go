// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/diff.c and src/tree_data.c (BSD-3-Clause, © CESNET).

package data

import (
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
)

// Resolve both the predecessor and the destination from the selected node.
// After unlink its successor may have changed, including an adjacent move.
func (e *editUnit) shift(x, anchor *nativeChild, after bool) error {
	if err := e.check(x); err != nil {
		return err
	}
	if err := e.check(anchor); err != nil {
		return err
	}
	if anchor == x {
		if after {
			return argErr("sibling != node", "lyd_insert_after")
		}
		return argErr("sibling != node", "lyd_insert_before")
	}
	dst := anchor.parent
	if !e.bound(dst) || !e.member(dst, anchor) || x.binding.ctx != anchor.binding.ctx ||
		!isUserOrdered(x.node.schema) || x.node.schema != anchor.node.schema {
		return errInProgress
	}
	return e.frame(func() error {
		if x.parent != nil {
			if err := e.check(x.parent); err != nil {
				return err
			}
			if err := e.unlink(&x.parent.binding.table, x); err != nil {
				return err
			}
		}
		before := anchor
		if after {
			before = anchor.next
		}
		return e.link(&dst.binding.table, dst, x, before)
	})
}

func (e *editUnit) insertDiff(p, x *nativeChild, a editAnchor) error {
	if err := e.check(p); err != nil {
		return err
	}
	if p.binding.ctx != x.binding.ctx {
		return errInProgress
	}
	s := x.node.schema
	after := a.pos != 0 || a.value.Type() != nil
	if p.first == nil {
		if after {
			return anchorErr(x.node)
		}
		return e.place(p, x)
	}
	var anchor *nativeChild
	var err error
	if !after || isDupInstList(s) {
		anchor, err = e.selectSchema(&p.binding.table, p, s, e.bindings)
		if err != nil {
			return err
		}
		if !after && anchor == nil {
			return e.place(p, x)
		}
		if after {
			if a.pos < 1 {
				return anchorErr(x.node)
			}
			for i := 1; anchor != nil; i++ {
				if err = e.check(anchor); err != nil {
					return err
				}
				if anchor.node.schema != s {
					return anchorErr(x.node)
				}
				if i == a.pos {
					break
				}
				anchor = anchor.next
			}
		}
	} else {
		// Use a private typed target. The fixtures supply the canonical
		// value and stored hash at the same boundary as G2's value probes.
		if err = e.h.alloc(2*uint64(unsafe.Sizeof(Node{})+unsafe.Sizeof(nativeChild{})), 4); err != nil {
			return err
		}
		target := &nativeChild{owner: e.h, binding: x.binding, node: &Node{schema: s, hash: a.hash, value: a.value}}
		if s.Kind == schema.List {
			if len(s.Keys) != 1 {
				return errInProgress
			}
			target.first = &nativeChild{owner: e.h, binding: x.first.binding, node: &Node{schema: s.Keys[0], hash: x.first.node.hash, value: a.value}}
		}
		anchor, err = e.instance(p.first, target)
		if err != nil {
			return err
		}
	}
	if anchor == nil {
		return anchorErr(x.node)
	}
	return e.shift(x, anchor, after)
}

type editCallback func(*nativeChild, *nativeChild) error

func (e *editUnit) applyDiff(dst, src *nativeChild, callback editCallback) (*nativeChild, error) {
	root := dst
	committed, err := e.commitPrefix(func() error {
		if err := e.check(src); err != nil {
			return err
		}
		n := e.notes[src]
		if !n.explicit {
			return errInProgress
		}
		if n.op == diffCreate {
			if root != nil {
				return errInProgress
			}
			var err error
			root, err = e.copy(src, dupNoMeta)
			if err != nil {
				return err
			}
		} else {
			if err := e.check(root); err != nil {
				return err
			}
			if root.binding.ctx != src.binding.ctx || root.node.schema != src.node.schema {
				return errInProgress
			}
			if n.op == diffDelete {
				if err := e.release(root); err != nil {
					return err
				}
				root = nil
				return nil
			}
		}
		return e.applyChildren(root, src, n.op, callback)
	})
	if !committed {
		return dst, err
	}
	return root, err
}

func (e *editUnit) applyTag(x, d *nativeChild) error {
	n := e.notes[d]
	if n.from != "" || n.to != "" {
		data := e.notes[x]
		if data.tag != n.from {
			return errInProgress
		}
		data.tag = n.to
		if err := e.annotate(x, data); err != nil {
			return err
		}
	}
	if d.node.schema.Kind == schema.List {
		a, b := x.first, d.first
		for _, k := range d.node.schema.Keys {
			if err := e.check(a); err != nil {
				return err
			}
			if err := e.check(b); err != nil {
				return err
			}
			if a.node.schema != k || b.node.schema != k {
				return errInProgress
			}
			if err := e.applyTag(a, b); err != nil {
				return err
			}
			a, b = a.next, b.next
		}
	}
	return nil
}

// The callback sees the created parent after metadata and before non-key
// actions. A callback error is outside the completed insertion frame.
func (e *editUnit) applyChildren(p, src *nativeChild, op diffOp, callback editCallback) error {
	if err := e.applyTag(p, src); err != nil {
		return err
	}
	if callback != nil {
		if err := callback(src, p); err != nil {
			return err
		}
	}
	var cache editCache
	d, err := e.children(src)
	if err != nil {
		return err
	}
	for ; d != nil; d = d.next {
		if err = e.check(d); err != nil {
			return err
		}
		n := e.notes[d]
		if !n.explicit {
			n.op = op
		}
		var x *nativeChild
		if n.op == diffCreate {
			err = e.frame(func() error {
				var ex error
				x, ex = e.copy(d, dupNoMeta)
				if ex != nil {
					return ex
				}
				if isUserOrdered(d.node.schema) {
					return e.insertDiff(p, x, n.prev)
				}
				return e.place(p, x)
			})
			if err != nil {
				return err
			}
		} else {
			x, err = e.match(p, d, &cache)
			if err != nil {
				return err
			}
			if x == nil {
				return &opError{"LY_EINVAL", "missing diff instance"}
			}
			switch n.op {
			case diffDelete:
				if err = e.unlink(&x.parent.binding.table, x); err != nil {
					return err
				}
				if err = e.release(x); err != nil {
					return err
				}
				continue
			case diffReplace:
				switch {
				case isUserOrdered(d.node.schema):
					if err = e.insertDiff(p, x, n.prev); err != nil {
						return err
					}
				case isAny(d.node.schema):
					return ErrUnsupported
				case d.node.schema.Kind == schema.Leaf:
					if err = e.replace(x, d); err != nil {
						return err
					}
					if err = e.touch(nil, nil, x.node); err != nil {
						return err
					}
					x.node.flags = d.node.flags
				default:
					return errInProgress
				}
			case diffNone:
				if isTermEdit(x) {
					if err = e.touch(nil, nil, x.node); err != nil {
						return err
					}
					x.node.flags = x.node.flags&^FlagDefault | d.node.flags&FlagDefault
				}
			}
		}
		if err = e.applyChildren(x, d, n.op, callback); err != nil {
			return err
		}
	}
	return nil
}
