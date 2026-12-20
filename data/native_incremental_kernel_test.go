// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_hash.c, src/tree_schema_common.c and src/hash_table.c (BSD-3-Clause, © CESNET).

package data

import (
	"fmt"
	"unsafe"
)

const (
	compareFull     = 1
	compareDefaults = 2
	compareOpaque   = 4
)

type nativeXMLCompare func(*nativeHarness, nativeCursorRow, nativeCursorRow) (nativePrefixResult, error)

// Only scalar identities survive a read. A direct-mapped collision costs a
// miss, never an approximate match. Both page roots use the G1 undo boundary.
type nativePair struct {
	left, right, options  int
	leftStamp, rightStamp int
}
type nativeProof struct {
	pair  nativePair
	equal bool
}
type nativeMemo struct {
	versions    nativeArray[int]
	proofs      nativeArray[nativeProof]
	hits, pairs int
}

type nativeComparison struct {
	nativeCursorView
	memo       nativeMemo
	remote     int
	xml        nativeXMLCompare
	calls      []any
	used       int
	diagnostic bool
	typedHash  any
	values     []any
}

// Start with a private copy of the roots. Publish only after the final
// cancellation check. A failed operation cannot advance either index.
func (m *nativeMemo) touch(v nativeCursorView, fn func(*nativeComparison) error) error {
	h := v.h
	if h.active || h.epoch == ^uint64(0) {
		return errInProgress
	}
	if err := h.pay(1); err != nil {
		return err
	}
	h.epoch++
	h.active = true
	defer func() { h.active = false }()
	c := nativeComparison{nativeCursorView: v, memo: *m}
	c.memo.versions.size = 65536
	c.memo.proofs.size = 4096
	if err := fn(&c); err != nil {
		return err
	}
	if err := h.pay(1); err != nil {
		return err
	}
	*m = c.memo
	return nil
}

// The common snapshot validator supplies generation numbers, including
// both old and new ancestor paths. It never supplies comparison outcomes.
func (m *nativeMemo) invalidate(v nativeCursorView, op int, dirty []int) error {
	if len(dirty) == 0 {
		return nil
	}
	return m.touch(v, func(c *nativeComparison) error {
		for _, g := range dirty {
			if g <= 0 || g >= 65536 {
				return fmt.Errorf("invalid dirty generation %d", g)
			}
			stamp, err := c.memo.versions.touch(v.h, uint32(g))
			if err != nil {
				return err
			}
			*stamp = op
		}
		return nil
	})
}

func (p nativePair) slot() uint32 {
	// Mix the two ordered generations. Test the complete key on every hit.
	x := uint32(p.left)<<16 | uint32(p.right) //nolint:gosec // two positive 16-bit generations
	x ^= uint32(p.options) * 0x9e3779b9       //nolint:gosec // validated comparison mask
	return (x * 0x85ebca6b) >> 20
}

func (c *nativeComparison) probe(left, right, options int) (nativePair, bool, bool, error) {
	p := nativePair{left: left, right: right, options: options}
	if left < 0 || right < 0 {
		return p, false, false, nil
	} // temporary typed target
	var err error
	p.leftStamp, err = c.memo.versions.lookup(c.h, uint32(left), true) //nolint:gosec // live allocation generation
	if err != nil {
		return p, false, false, err
	}
	p.rightStamp, err = c.memo.versions.lookup(c.h, uint32(right), true) //nolint:gosec // live allocation generation
	if err != nil {
		return p, false, false, err
	}
	proof, err := c.memo.proofs.lookup(c.h, p.slot(), true)
	if err != nil {
		return p, false, false, err
	}
	// A recursive proof does not retain the ordered candidate callbacks.
	// Revisit its children when a selection must check those callbacks.
	if proof.pair == p && (c.calls == nil || options&compareFull == 0) {
		c.memo.hits++
		return p, true, proof.equal, nil
	}
	return p, false, false, nil
}

func (c *nativeComparison) save(p nativePair, equal bool, remote int) error {
	// A nonlocal candidate, even one rejected in a collision chain, can
	// change without changing this parent. Reprobe that path on each call.
	if p.left < 0 || p.right < 0 || c.remote != remote || c.diagnostic {
		return nil
	}
	dst, err := c.memo.proofs.touch(c.h, p.slot())
	if err != nil {
		return err
	}
	*dst = nativeProof{p, equal}
	return nil
}

type compareOperand struct {
	row                                             nativeCursorRow
	generation, schema, kind, dispatch, first, next int
	hash, value                                     any
}

// Negative generations borrow only the validated handle's compiled key
// layout. Values come from the temporary JSON constructor in key order.
func (c *nativeComparison) operand(g, index int) (compareOperand, error) {
	var o compareOperand
	id := g
	if id < 0 {
		id = -id
	}
	n, err := c.node(id)
	if err != nil {
		return o, err
	}
	o = compareOperand{row: n, generation: g, schema: cursorNumber(n, "schema_identity"), kind: cursorNumber(n, "nodetype"),
		first: cursorNumber(n, "first"), next: cursorNumber(n, "next"), hash: n["hash"], value: n["value"]}
	if o.kind == 8 || o.kind == 16 {
		s, err := c.entry(c.schemas, o.schema, "identity")
		if err != nil {
			return o, err
		}
		flags, ok := s["dispatch"].(float64)
		if !ok || (flags != 0 && flags != 1 && flags != 128 && flags != 129 && !(o.kind == 16 && flags == 512)) {
			return o, fmt.Errorf("invalid schema dispatch for %d", o.schema)
		}
		o.dispatch = int(flags)
	}
	if g < 0 {
		if err := c.h.pay(1); err != nil {
			return o, err
		}
		o.next = 0
		if o.kind == 16 {
			o.hash = c.typedHash
			o.first = 0
			if len(c.values) != 0 {
				o.first = -cursorNumber(n, "first")
			}
		} else {
			if index >= len(c.values) {
				return o, fmt.Errorf("missing typed value")
			}
			o.value = c.values[index]
			if o.kind == 8 {
				o.hash = c.typedHash
			} else if index+1 < len(c.values) {
				o.next = -cursorNumber(n, "next")
			}
		}
	}
	return o, nil
}
func (o compareOperand) duplicate() bool {
	return o.kind == 16 && o.dispatch&512 != 0 || o.kind == 8 && o.dispatch&1 == 0
}
func (o compareOperand) system() bool {
	return (o.kind == 16 || o.kind == 8) && !o.duplicate() && o.dispatch&128 != 0
}

func (c *nativeComparison) parent(s int) (int, error) {
	for s != 0 {
		n, err := c.entry(c.schemas, s, "identity")
		if err != nil {
			return 0, err
		}
		s = cursorNumber(n, "parent")
		if s != 0 {
			p, err := c.entry(c.schemas, s, "identity")
			if err != nil {
				return 0, err
			}
			if cursorNumber(p, "nodetype")&0x077d != 0 {
				return s, nil
			}
		}
	}
	return 0, nil
}

// Without lineage, foreign comparison still checks immediate parent parity.
func (c *nativeComparison) schemaMatch(a, b int, parents bool) (bool, error) {
	if parents || a == 0 || b == 0 {
		return c.matches(a, b, true)
	}
	x, err := c.entry(c.schemas, a, "identity")
	if err != nil {
		return false, err
	}
	y, err := c.entry(c.schemas, b, "identity")
	if err != nil {
		return false, err
	}
	if x["context"] == y["context"] {
		return a == b, nil
	}
	if x["nodetype"] != y["nodetype"] {
		return false, nil
	}
	for _, k := range [...]string{"name", "module"} {
		same, err := c.same(x[k].(string), y[k].(string))
		if err != nil || !same {
			return false, err
		}
	}
	return (cursorNumber(x, "parent") == 0) == (cursorNumber(y, "parent") == 0), nil
}

func (c *nativeComparison) shallow(a, b compareOperand, options int) (bool, error) {
	if options&compareOpaque == 0 && a.hash != b.hash {
		return false, nil
	}
	switch a.kind {
	case 0:
		if a.row["prefix_format"] == float64(3) || b.row["prefix_format"] == float64(3) {
			if c.xml == nil {
				return false, fmt.Errorf("missing XML comparison context")
			}
			result, err := c.xml(c.h, a.row, b.row)
			c.diagnostic = c.diagnostic || result.code != nativeOK
			return result.rc == nativeOK, err
		}
		return c.same(a.row["opaque_value"].(string), b.row["opaque_value"].(string))
	case 4, 8:
		if options&compareDefaults != 0 && (cursorNumber(a.row, "flags")^cursorNumber(b.row, "flags"))&1 != 0 {
			return false, nil
		}
		return c.same(a.value.(string), b.value.(string))
	case 1, 16, 32, 96, 256, 512, 1024:
		return true, nil // any payloads passed the empty representation guard
	default:
		return false, fmt.Errorf("unsupported comparison kind %d", a.kind)
	}
}

type nativeCompareFrame struct {
	outer               *nativeCompareFrame
	pair                nativePair
	x, y, index, remote int
}

// lyd_compare_single and lyd_compare_siblings_. Descend one pair at a
// time. A nested sibling-first call compares only keys or a leaf-list
// value, so its callbacks cannot add recursive sibling-search depth.
func (c *nativeComparison) single(left, right, options int) (bool, error) {
	if err := c.h.pay(1); err != nil {
		return false, err
	}
	if left == 0 || right == 0 {
		return left == right, nil
	}
	var stack *nativeCompareFrame
	for {
		if err := c.h.pay(1); err != nil {
			return false, err
		}
		index := 0
		if stack != nil {
			index = stack.index
		}
		a, err := c.operand(left, index)
		if err != nil {
			return false, err
		}
		b, err := c.operand(right, index)
		if err != nil {
			return false, err
		}
		if options&compareOpaque != 0 && (a.schema == 0 || b.schema == 0) {
			if (a.schema == 0) != (b.schema == 0) {
				x, y := a, b
				if x.schema != 0 {
					x, y = y, x
				}
				same, err := c.same(x.row["opaque_name"].(string), y.row["schema"].(string))
				if err != nil || !same {
					return false, err
				}
			}
			return false, fmt.Errorf("unsupported opaque schema resolution")
		}
		same, err := c.schemaMatch(a.schema, b.schema, stack == nil)
		if err != nil || !same {
			return false, err
		}
		if stack != nil {
			stack.x, stack.y = a.next, b.next
			stack.index++
			if options&compareFull != 0 && a.system() {
				right, err = c.find(right, left)
				if err != nil || right == 0 {
					return false, err
				}
				b, err = c.operand(right, 0)
				if err != nil {
					return false, err
				}
			}
		}
		p, hit, equal, err := c.probe(left, right, options)
		if err != nil {
			return false, err
		}
		if !hit {
			c.memo.pairs++
			equal, err = c.shallow(a, b, options)
			if err != nil {
				return false, err
			}
			descend := options&compareFull != 0 && (a.kind == 0 || a.kind&0x711 != 0) || a.kind == 16 && !a.duplicate()
			if equal && descend {
				if err := c.h.alloc(uint64(unsafe.Sizeof(nativeCompareFrame{})), 1); err != nil {
					return false, err
				}
				stack = &nativeCompareFrame{outer: stack, pair: p, x: a.first, y: b.first, remote: c.remote}
			} else if err := c.save(p, equal, c.remote); err != nil {
				return false, err
			}
		}
		if !equal {
			return false, nil
		}
		for {
			if stack == nil {
				return true, nil
			}
			if err := c.h.pay(1); err != nil {
				return false, err
			}
			left, right = stack.x, stack.y
			if options&compareFull == 0 {
				// The left operand alone defines the number of key positions.
				if left == 0 {
					right = 0
				} else if left > 0 {
					key, err := c.node(left)
					if err != nil {
						return false, err
					}
					if key["key"] != true {
						left, right = 0, 0
					}
				}
			}
			if left != 0 && right != 0 {
				break
			}
			if left != right {
				return false, nil
			}
			if err := c.save(stack.pair, true, stack.remote); err != nil {
				return false, err
			}
			stack = stack.outer
		}
	}
}

// lyd_find_sibling_first. The starting node determines storage even when
// the request explicitly observes a different table.
func (c *nativeComparison) find(start, target int) (int, error) {
	if err := c.h.pay(1); err != nil {
		return 0, err
	}
	if start == 0 {
		return 0, nil
	}
	n, err := c.node(start)
	if err != nil {
		return 0, err
	}
	t, err := c.operand(target, 0)
	if err != nil {
		return 0, err
	}
	if s := cursorNumber(n, "schema_identity"); s != 0 && t.schema != 0 {
		a, err := c.parent(s)
		if err != nil {
			return 0, err
		}
		b, err := c.parent(t.schema)
		if err != nil {
			return 0, err
		}
		ok, err := c.schemaMatch(a, b, true)
		if err != nil || !ok {
			return 0, err
		}
	}
	var table nativeCursorRow
	var g int
	owner := cursorNumber(n, "parent")
	if owner != 0 {
		parent, err := c.node(owner)
		if err != nil {
			return 0, err
		}
		g = cursorNumber(parent, "first")
		table, _ = parent["table"].(nativeCursorRow)
	} else {
		g, _, err = c.first(n, false)
		if err != nil {
			return 0, err
		}
	}
	indexed := t.schema != 0 && table["present"] == true
	options := 0
	if t.duplicate() {
		options = compareFull
	}
	if indexed {
		if !t.duplicate() {
			return c.bucket(table, owner, t)
		}
		g, err = c.indexed(table, t.schema)
		if err != nil {
			return 0, err
		}
	}
	for g != 0 {
		candidate, err := c.node(g)
		if err != nil {
			return 0, err
		}
		left, right := g, target
		if indexed {
			match, err := c.schemaMatch(cursorNumber(candidate, "schema_identity"), t.schema, false)
			if err != nil || !match {
				return 0, err
			}
			left, right = target, g
		}
		match, err := c.callback(left, right, options)
		if err != nil {
			return 0, err
		}
		if match {
			return g, nil
		}
		g = cursorNumber(candidate, "next")
	}
	return 0, nil
}

func (c *nativeComparison) bucket(table nativeCursorRow, owner int, t compareOperand) (int, error) {
	hash := t.hash.(float64)
	if hash <= 0 || hash > 4294967295 {
		return 0, fmt.Errorf("invalid indexed instance hash")
	}
	bucket, records, err := c.bucketRecords(table, uint32(hash))
	if err != nil {
		return 0, err
	}
	for _, item := range records {
		if err := c.h.pay(1); err != nil {
			return 0, err
		}
		r := item.(nativeCursorRow)
		if cursorNumber(r, "bucket") != bucket {
			break
		}
		if r["hash"] != hash {
			continue
		}
		g := cursorNumber(r, "generation")
		n, err := c.node(g)
		if err != nil {
			return 0, err
		}
		if cursorNumber(n, "parent") != owner {
			c.remote++
		}
		var ok bool
		if t.kind == 16 || t.kind == 8 {
			ok, err = c.callback(t.generation, g, 0)
		} else {
			ok, err = c.schemaMatch(t.schema, cursorNumber(n, "schema_identity"), true)
		}
		if err != nil {
			return 0, err
		}
		if ok {
			return g, nil
		}
	}
	return 0, nil
}

// A typed target has no persistent generation. -1 identifies either
// operand of a public comparison that uses this temporary.
func (c *nativeComparison) callback(left, right, options int) (bool, error) {
	if c.calls != nil {
		if err := c.h.pay(1); err != nil {
			return false, err
		}
		if c.used >= len(c.calls) {
			return false, fmt.Errorf("missing selection callback")
		}
		call, ok := c.calls[c.used].([]any)
		if !ok || len(call) != 3 || call[0] != float64(max(-1, left)) || call[1] != float64(max(-1, right)) || call[2] != float64(options) {
			return false, fmt.Errorf("wrong selection callback %d", c.used)
		}
		c.used++
	}
	return c.single(left, right, options)
}

func (c *nativeComparison) constructor(row, typed nativeCursorRow) (nativeStatus, error) {
	rc, ok := typed["rc"].(float64)
	code := int(rc) &^ 128
	if !ok || rc != float64(int(rc)) || rc != 0 && (code <= 0 || code > 12 || code == 1 || code == 6) {
		return 0, fmt.Errorf("invalid constructor status %v", rc)
	}
	if c.calls != nil {
		actual, ok := row["observed"].(nativeCursorRow)
		temporary, valid := row["temporary"].(float64)
		if !ok || !valid || actual["rc"] != rc || (temporary == 0) != (rc != 0) || temporary < 0 || temporary >= 65536 || actual["hash"] != typed["hash"] {
			return 0, fmt.Errorf("inconsistent public constructor")
		}
		if rc == 0 {
			values, ok := actual["values"].([]any)
			scratch, valid := typed["values"].([]any)
			if !ok || !valid || len(values) != len(scratch) {
				return 0, fmt.Errorf("invalid public arity")
			}
			for i, item := range values {
				if err := c.h.pay(1); err != nil {
					return 0, err
				}
				a, ok := item.(string)
				b, valid := scratch[i].(string)
				if !ok || !valid {
					return 0, fmt.Errorf("invalid public bytes")
				}
				same, err := c.same(a, b)
				if err != nil {
					return 0, err
				}
				if !same {
					return 0, fmt.Errorf("wrong public key %d", i)
				}
			}
		}
	}
	return nativeStatus(rc), nil
}

func (c *nativeComparison) selection(row nativeCursorRow) (int, nativeStatus, error) {
	start, target := cursorNumber(row, "start_generation"), cursorNumber(row, "target_generation")
	if start == 0 {
		return 0, nativeNotFound, nil
	}
	if row["event"] == "read.selection.value" {
		n, err := c.node(target)
		if err != nil {
			return 0, nativeOK, err
		}
		if row["value"] == nil || cursorNumber(n, "nodetype")&24 == 0 {
			g, err := c.selectSchema(start, cursorNumber(n, "schema_identity"))
			if err != nil || g == 0 {
				return 0, nativeNotFound, err
			}
			return g, nativeOK, nil
		}
		if err := c.h.pay(1); err != nil {
			return 0, nativeOK, err
		}
		typed, ok := row["typed"].(nativeCursorRow)
		if !ok {
			return 0, nativeOK, fmt.Errorf("missing typed target")
		}
		status, err := c.constructor(row, typed)
		if err != nil || status != nativeOK {
			return 0, status, err
		}
		c.values = typed["values"].([]any)
		c.typedHash = typed["hash"]
		target = -target
	}
	g, err := c.find(start, target)
	if err != nil || g == 0 {
		return 0, nativeNotFound, err
	}
	return g, nativeOK, nil
}
