// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c, src/tree_data_common.c, src/tree_data.h and src/hash_table.c (BSD-3-Clause, © CESNET).

package data

import (
	"encoding/hex"
	"fmt"

	"github.com/vibe-ports/yang/internal/types"
)

// The driver emits dense registries in generation order. Borrow a validated
// entry snapshot for one operation. A position never retains a snapshot,
// sibling rank, pointer into a bucket, or mutable request handle.
type nativeCursorView struct {
	h              *nativeHarness
	nodes, schemas []any
}

type nativeCursor struct {
	selection, current, saved, schema int
	safe                              bool
}

type nativeCursorRow = map[string]any

func cursorNumber(r nativeCursorRow, field string) int {
	// Optional links and schema_identity on opaque nodes are zero.
	n, _ := r[field].(float64)
	return int(n)
}

func (v nativeCursorView) entry(registry []any, index int, field string) (nativeCursorRow, error) {
	if err := v.h.pay(1); err != nil {
		return nil, err
	}
	if index <= 0 || index > len(registry) {
		return nil, fmt.Errorf("cursor %s out of range: %d", field, index)
	}
	r := registry[index-1].(nativeCursorRow)
	if cursorNumber(r, field) != index || r["alive"] == false {
		return nil, fmt.Errorf("cursor %s unavailable: %d", field, index)
	}
	return r, nil
}

func (v nativeCursorView) node(g int) (nativeCursorRow, error) {
	return v.entry(v.nodes, g, "generation")
}

// lyd_first_sibling. Only the detached case walks predecessors. The
// compiled-start opaque search always uses that walk, even with a parent.
func (v nativeCursorView) first(n nativeCursorRow, physical bool) (int, int, error) {
	if parent := cursorNumber(n, "parent"); !physical && parent != 0 {
		p, err := v.node(parent)
		if err != nil {
			return 0, 0, err
		}
		if _, ok := p["table"]; !ok {
			return 0, 0, fmt.Errorf("non-inner cursor parent")
		}
		return cursorNumber(p, "first"), 1, nil
	}
	for visits := 1; visits <= 4096; visits++ {
		prev, err := v.node(cursorNumber(n, "prev"))
		if err != nil {
			return 0, 0, err
		}
		if cursorNumber(prev, "next") == 0 {
			return cursorNumber(n, "generation"), visits, nil
		}
		n = prev
	}
	return 0, 0, v.h.refuse("cursor rewind")
}

// Consult only the chosen reference. LYD_LIST_FOR_INST_SAFE may enter the
// next iteration after current has been freed. Return the new value only
// after paying for its links, so cancellation cannot advance the caller.
func (c nativeCursor) step(v nativeCursorView, action string) (nativeCursor, int, int, error) {
	from := c.current
	if action == "saved" {
		from = c.saved
	}
	if err := v.h.pay(1); err != nil {
		return c, 0, 0, err
	}
	if c.selection == 0 || action == "run" && c.schema == 0 {
		return c, 0, 0, fmt.Errorf("invalid cursor seed")
	}
	switch action {
	case "stay", "saved", "next", "prev", "first", "run":
	default:
		return c, 0, 0, fmt.Errorf("unknown cursor action %q", action)
	}
	var visits, result int
	if from != 0 {
		n, err := v.node(from)
		if err != nil {
			return c, 0, 0, err
		}
		visits = 1
		switch action {
		case "stay", "saved":
			result = from
		case "next", "run":
			result = cursorNumber(n, "next")
		case "prev":
			prev, err := v.node(cursorNumber(n, "prev"))
			if err != nil {
				return c, 0, 0, err
			}
			if cursorNumber(prev, "next") != 0 {
				result = cursorNumber(prev, "generation")
			}
		case "first":
			result, visits, err = v.first(n, false)
			if err != nil {
				return c, 0, 0, err
			}
		}
	}
	saved := 0
	if result != 0 {
		n, err := v.node(result)
		if err != nil {
			return c, 0, 0, err
		}
		if (action == "run" || action == "saved" && c.safe) && cursorNumber(n, "schema_identity") != c.schema {
			result = 0
		} else {
			saved = cursorNumber(n, "next")
		}
	}
	c.current, c.saved = result, saved
	return c, from, visits, nil
}

// Compare canonical byte pairs directly, including invalid UTF-8. Stop
// charging at the first differing byte.
func (v nativeCursorView) same(a, b string) (bool, error) {
	for i := 0; i < len(a) && i < len(b); i += 2 {
		if err := v.h.pay(2); err != nil {
			return false, err
		}
		if a[i:i+2] != b[i:i+2] {
			return false, nil
		}
	}
	return len(a) == len(b), nil
}

// Same context always uses pointer identity. Only the table callback
// compares kind and the entire compiled ancestry across contexts.
func (v nativeCursorView) matches(left, right int, indexed bool) (bool, error) {
	for left != 0 && right != 0 {
		a, err := v.entry(v.schemas, left, "identity")
		if err != nil {
			return false, err
		}
		b, err := v.entry(v.schemas, right, "identity")
		if err != nil {
			return false, err
		}
		if a["context"] == b["context"] {
			return left == right, nil
		}
		if indexed && a["nodetype"] != b["nodetype"] {
			return false, nil
		}
		for _, k := range [...]string{"name", "module"} {
			ok, err := v.same(a[k].(string), b[k].(string))
			if !ok || err != nil {
				return false, err
			}
		}
		if !indexed {
			return true, nil
		}
		left, right = cursorNumber(a, "parent"), cursorNumber(b, "parent")
	}
	return left == right, nil
}

func (v nativeCursorView) hash(schema int) (uint32, error) {
	s, err := v.entry(v.schemas, schema, "identity")
	if err != nil {
		return 0, err
	}
	var hash uint32
	var buf [256]byte
	for _, k := range [...]string{"module", "name"} {
		raw := s[k].(string)
		for len(raw) > 0 {
			n := min(len(raw)/2, len(buf))
			if err := v.h.pay(uint64(n)); err != nil {
				return 0, err
			}
			if _, err := hex.Decode(buf[:n], []byte(raw[:2*n])); err != nil {
				return 0, err
			}
			hash = types.HashMulti32(hash, buf[:n])
			raw = raw[2*n:]
		}
	}
	return types.FinishHash32(hash), nil
}

// The wire chains are grouped by bucket in native FIFO order. Locate the
// bucket without allocating an index or scanning other buckets' contents.
func (v nativeCursorView) indexed(table nativeCursorRow, schema int) (int, error) {
	hash, err := v.hash(schema)
	if err != nil {
		return 0, err
	}
	bucket, records, err := v.bucketRecords(table, hash)
	if err != nil {
		return 0, err
	}
	for _, item := range records {
		if err := v.h.pay(1); err != nil {
			return 0, err
		}
		r := item.(nativeCursorRow)
		if cursorNumber(r, "bucket") != bucket {
			break
		}
		if r["hash"] != float64(hash) {
			continue
		}
		g := cursorNumber(r, "generation")
		candidate, err := v.node(g)
		if err != nil {
			return 0, err
		}
		match, err := v.matches(schema, cursorNumber(candidate, "schema_identity"), true)
		if err != nil {
			return 0, err
		}
		if match {
			return g, nil
		}
	}
	return 0, nil
}

func (v nativeCursorView) selectSchema(start, schema int) (int, error) {
	if err := v.h.pay(1); err != nil {
		return 0, err
	}
	if start == 0 {
		return 0, nil
	}
	n, err := v.node(start)
	if err != nil {
		return 0, err
	}
	if parent := cursorNumber(n, "parent"); parent != 0 {
		p, err := v.node(parent)
		if err != nil {
			return 0, err
		}
		t, ok := p["table"].(nativeCursorRow)
		if !ok {
			return 0, fmt.Errorf("invalid schema start parent")
		}
		if t["present"] == true {
			return v.indexed(t, schema)
		}
	}
	g, _, err := v.first(n, false)
	if err != nil {
		return 0, err
	}
	for g != 0 {
		candidate, err := v.node(g)
		if err != nil {
			return 0, err
		}
		id := cursorNumber(candidate, "schema_identity")
		if id == 0 {
			break
		}
		match, err := v.matches(schema, id, false)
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

func (v nativeCursorView) opaque(start int, name string) (int, error) {
	if err := v.h.pay(1); err != nil {
		return 0, err
	}
	if start == 0 {
		return 0, nil
	}
	n, err := v.node(start)
	if err != nil {
		return 0, err
	}
	if n["schema"] != nil {
		first, _, err := v.first(n, true)
		if err != nil {
			return 0, err
		}
		head, err := v.node(first)
		if err != nil {
			return 0, err
		}
		n, err = v.node(cursorNumber(head, "prev"))
		if err != nil {
			return 0, err
		}
		if n["schema"] != nil {
			return 0, nil
		}
		for {
			prev, err := v.node(cursorNumber(n, "prev"))
			if err != nil {
				return 0, err
			}
			if prev["schema"] != nil {
				break
			}
			n = prev
		}
	}
	for {
		candidate, ok := n["opaque_name"].(string)
		if !ok {
			return 0, fmt.Errorf("compiled node in opaque suffix")
		}
		match, err := v.same(candidate, name)
		if err != nil {
			return 0, err
		}
		if match {
			return cursorNumber(n, "generation"), nil
		}
		next := cursorNumber(n, "next")
		if next == 0 {
			return 0, nil
		}
		n, err = v.node(next)
		if err != nil {
			return 0, err
		}
	}
}

func (v nativeCursorView) bucketRecords(table nativeCursorRow, hash uint32) (int, []any, error) {
	if err := v.h.pay(1); err != nil {
		return 0, nil, err
	}
	bucket := int(hash & (uint32(cursorNumber(table, "size")) - 1)) //nolint:gosec // bounded table, low bucket bits
	records := table["chains"].([]any)
	lo, hi := 0, len(records)
	for lo < hi {
		if err := v.h.pay(1); err != nil {
			return 0, nil, err
		}
		mid := lo + (hi-lo)/2
		if cursorNumber(records[mid].(nativeCursorRow), "bucket") < bucket {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return bucket, records[lo:], nil
}
