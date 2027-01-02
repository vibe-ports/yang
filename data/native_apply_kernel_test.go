// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/diff.c and src/tree_data.c (BSD-3-Clause, © CESNET).

package data

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"

	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

// Build the native path from the private links, including predicates.
// The edit profile has one top-level module and one string key.
func (e *editUnit) pathError(x *nativeChild, format string) error {
	var parts [16]string
	depth := 0
	for ; x != nil; x = x.parent {
		if depth == len(parts) {
			return e.h.refuse("edit path")
		}
		if err := e.check(x); err != nil {
			return err
		}
		if err := e.h.alloc(2048, 1); err != nil {
			return err
		}
		s := x.node.schema
		part := "/" + s.Name
		if x.parent == nil {
			part = "/" + s.Module.Name + ":" + s.Name
		}
		switch {
		case isDupInstList(s):
			pos := 1
			for y := x; y.prev != nil && y.prev.next != nil && y.prev.node.schema == s; y = y.prev {
				if err := e.check(y); err != nil {
					return err
				}
				pos++
			}
			part += "[" + strconv.Itoa(pos) + "]"
		case s.Kind == schema.List:
			if err := e.check(x.first); err != nil {
				return err
			}
			part += "[k=" + quoted(x.first.node.Value()) + "]"
		case s.Kind == schema.LeafList:
			part += "[.=" + quoted(x.node.Value()) + "]"
		}
		depth++
		parts[len(parts)-depth] = part
	}
	return &opError{"LY_EINVAL", fmt.Sprintf(format, strings.Join(parts[:], ""))}
}
func (e *editUnit) missingMeta(x *nativeChild, name string) error {
	return e.pathError(x, `Failed to find metadata "`+name+`" for node "%s".`)
}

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
	if err := e.check(x); err != nil {
		return err
	}
	if len(a.canonical) > 512 {
		return e.h.refuse("edit anchor")
	}
	if err := e.h.pay(1 + uint64(len(a.canonical))); err != nil {
		return err
	}
	if p.binding.ctx != x.binding.ctx {
		return errInProgress
	}
	s := x.node.schema
	name, _ := anchorNames(s)
	if a.kind != name {
		return e.missingMeta(x, "yang:"+name)
	}
	after := a.canonical != ""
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
			if x.parent == nil {
				return e.place(p, x)
			}
			if x == p.first {
				return argErr("sibling != node", "lyd_insert_sibling")
			}
			if !e.bound(x.parent) || !e.member(x.parent, x) {
				return errInProgress
			}
			return e.frame(func() error {
				if err := e.unlink(&x.parent.binding.table, x); err != nil {
					return err
				}
				return e.place(p, x)
			})
		}
		if after {
			pos, parseErr := strconv.Atoi(a.canonical)
			if parseErr != nil || pos < 1 {
				return anchorErr(x.node)
			}
			for i := 1; anchor != nil; i++ {
				if err = e.check(anchor); err != nil {
					return err
				}
				if anchor.node.schema != s {
					return anchorErr(x.node)
				}
				if i == pos {
					break
				}
				anchor = anchor.next
			}
		}
	} else {
		// Parse the serialized annotation. A predicate with an empty key
		// still selects an instance. An empty annotation selects the head.
		if err = e.h.alloc(1024+2*uint64(unsafe.Sizeof(Node{})+unsafe.Sizeof(nativeChild{})), 6); err != nil {
			return err
		}
		target := &nativeChild{owner: e.h, binding: x.binding, node: &Node{schema: s}}
		term, value := target, a.canonical
		if s.Kind == schema.List {
			if len(s.Keys) != 1 || len(value) < 6 || !strings.HasPrefix(value, "[k=") || value[len(value)-1] != ']' || (value[3] != 39 && value[3] != '"') || value[len(value)-2] != value[3] {
				return errInProgress
			}
			if err = e.check(x.first); err != nil {
				return err
			}
			value = value[4 : len(value)-2]
			term = &nativeChild{owner: e.h, binding: x.first.binding, parent: target, node: &Node{schema: s.Keys[0], hash: x.first.node.hash}}
			target.first = term
		}
		sn := term.node.schema
		v, diag := types.StoreOnly(sn.Type, value, types.FormatJSON, types.HintData, nil, sn)
		if diag != nil {
			return anchorErr(x.node)
		}
		term.node.value = v
		if err = e.rehash(target); err != nil {
			return err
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
			e.trace("match", root, src)
			if root == nil {
				return e.pathError(src, `Failed to find node "%s" instance in data.`)
			}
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
	if n.hasFrom || n.hasTo {
		data := e.notes[x]
		if err := e.h.pay(1 + uint64(max(len(data.tag), len(n.from)))); err != nil {
			return err
		}
		if n.hasFrom && (!data.hasTag || data.tag != n.from) {
			return &opError{"LY_EINT", "Internal error."}
		}
		data.tag, data.hasTag = n.to, n.hasTo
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
			if isUserOrdered(d.node.schema) {
				name, _ := anchorNames(d.node.schema)
				if n.prev.kind != name {
					return e.missingMeta(d, "yang:"+name)
				}
			}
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
			e.trace("match", x, d)
			if err != nil {
				return err
			}
			if x == nil {
				return e.pathError(d, `Failed to find node "%s" instance in data.`)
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
					if err = e.changeEdit(x, d, true); err != nil {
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
