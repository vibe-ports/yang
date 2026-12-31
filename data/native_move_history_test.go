// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data_hash.c and src/hash_table.c (BSD-3-Clause, © CESNET).

package data

import (
	"encoding/hex"
	"maps"
	"slices"

	"github.com/vibe-ports/yang/internal/types"
)

// Opaque separators can force a schema replacement. Derive slots from the
// arrival list and each reinsertion from ascending old buckets. No G1
// mutation, observed chain or native continuation supplies an expectation.
type moveRecord struct {
	id   int
	hash uint32
	slot uint32
}

type moveHistory struct {
	p        *moveProbe
	size     uint32
	released uint32
	records  []moveRecord
	pending  []moveStorage
	tree     *dirtyOrder
	leader   int
	shape    []int
	original moveStorage
	source   []int
}

func (m *moveHistory) check(s moveStorage) {
	t := m.p.t
	t.Helper()
	used := uint32(len(m.records)) //nolint:gosec // at most eight fixture records
	mode := uint8(0)
	if m.size != 0 {
		mode = 1
		if used >= 4 || m.size == 16 {
			mode = 2
		}
	}
	free := used
	if m.released != 0 {
		free = m.released - 1
	}
	if s.root.present != (m.size > 0) || s.root.size != m.size || s.root.mode != mode || s.root.used != used || s.root.free != free {
		t.Fatalf("D-0062 table descriptor %+v want %d/%d mode %d", s.root, m.size, used, mode)
	}
	buckets := make([]nativeBucket, m.size)
	records := make([]nativeOccurrence, m.size)
	for i := range m.size {
		buckets[i] = nativeBucket{nativeNoRecord, nativeNoRecord}
		records[i].next = i + 1
	}
	if m.released != 0 {
		records[free].next = used + 1
	}
	for _, r := range m.records {
		i := r.slot
		b := &buckets[r.hash%m.size]
		if b.first == nativeNoRecord {
			b.first = i
		} else {
			records[b.last].next = i
		}
		b.last = i
		records[i] = nativeOccurrence{m.p.node(r.id).node, r.hash, nativeNoRecord}
	}
	if !slices.Equal(s.buckets, buckets) || !slices.Equal(s.records, records) {
		t.Fatalf("D-0062 slots differ for %+v", m.records)
	}
}

func (m *moveHistory) push(r moveRecord, initial bool) {
	r.slot = uint32(len(m.records)) //nolint:gosec // bounded by eight fixture records
	if m.released != 0 {
		r.slot = m.released - 1
		m.released = 0
	}
	m.records = append(m.records, r)
	if !initial {
		if len(m.pending) == 0 {
			m.p.t.Fatal("missing registration")
		}
		m.check(m.pending[0])
		m.pending = m.pending[1:]
		m.p.t.Logf("I(%d,%08x) size=%d slots=%+v", r.id, r.hash, m.size, m.records)
	}
	if m.size == 8 && len(m.records) == 6 {
		old := m.records
		m.records = nil
		m.size = 16
		for b := range uint32(8) {
			for _, item := range old {
				if item.hash%8 == b {
					m.push(item, initial)
				}
			}
		}
	}
}

func (m *moveHistory) register(order []int, arrival int) {
	q := m.p.sets[1]
	build := m.size == 0
	count := 0
	for _, id := range order {
		if m.p.node(id).node.schema != nil {
			count++
		}
	}
	if build && count >= 4 {
		m.size = 8
	}
	if m.size > 0 {
		for i, id := range order {
			n := m.p.node(id).node
			if n.schema == nil || !build && id != arrival {
				continue
			}
			key := types.HashMulti32(0, []byte("m"+n.Name()))
			instance := key
			if n.Name() == "v" {
				instance = types.HashMulti32(key, []byte{n.Value()[0] - '0'})
			}
			m.push(moveRecord{id: id, hash: types.FinishHash32(instance)}, arrival == 0)
			if n.Name() == "v" && (i == 0 || m.p.node(order[i-1]).node.schema != n.schema) {
				hash := types.FinishHash32(key)
				if !build && i+1 < len(order) && m.p.node(order[i+1]).node.schema == n.schema {
					index := slices.IndexFunc(m.records, func(r moveRecord) bool { return r.hash == hash && r.id == order[i+1] })
					if index < 0 || len(m.pending) == 0 {
						m.p.t.Fatal("missing schema promotion")
					}
					m.released = m.records[index].slot + 1
					m.records = slices.Delete(m.records, index, index+1)
					m.check(m.pending[0])
					m.pending = m.pending[1:]
					m.p.t.Logf("U(%d,%08x) free=%d", order[i+1], hash, m.released-1)
				}
				m.push(moveRecord{id: id, hash: hash}, arrival == 0)
			}
		}
	}
	if len(m.pending) != 0 || m.p.childRC != nativeOK || m.p.parentRC != nativeOK {
		m.p.t.Fatal("extra registration or helper status")
	}
	m.check(captureStorage(q.table))
	m.p.t.Log("frontier", order, nativeObserve(m.p.t, q.table, q.nodes, m.p.childRC))
}

// Signed preorder with explicit nil edges. Negative entries are red.
// Check both the pointer graph and the independent membership index.
func (m *moveHistory) topology(leader int, want []int) {
	d := m.tree
	var got []int
	active := map[*dirtyOrderNode]bool{}
	var walk func(*dirtyOrderNode, *dirtyOrderNode)
	walk = func(x, parent *dirtyOrderNode) {
		if x == nil {
			got = append(got, 0)
			return
		}
		if active[x] || !x.active || d.nodes[x.node] != x || x.parent != parent {
			m.p.t.Fatal("RB edge or membership")
		}
		active[x] = true
		id := slices.Index(m.p.sets[1].nodes, x.node) + 1
		if id == 0 {
			m.p.t.Fatal("foreign RB member")
		}
		if x.red {
			id = -id
		}
		got = append(got, id)
		walk(x.left, x)
		walk(x.right, x)
	}
	walk(d.root, nil)
	if len(active) != len(d.nodes) || !slices.Equal(got, want) {
		m.p.t.Fatalf("RB %v want %v", got, want)
	}
	for _, x := range m.p.bindings {
		if x.parent == m.p.set(3).owner {
			continue
		} // independent duplication inputs
		var slots []rbCarry
		if x == m.p.node(leader) {
			slots = []rbCarry{{order: d}}
		}
		if !slices.Equal(slots, x.node.carriedRB) {
			m.p.t.Fatal("ordered annotation ownership")
		}
	}
	m.p.t.Log("metadata", leader, "RB", got)
}

func (p *moveProbe) history(initial, source []int, leader int, shape []int) *moveHistory {
	q := p.sets[1]
	m := &moveHistory{p: p, tree: moveTree(p.first), leader: leader, shape: shape, original: captureStorage(q.table), source: slices.Clone(source)}
	if m.tree == nil || !slices.Equal(moveNumbers(q), initial) {
		p.t.Fatal("initial frontier")
	}
	m.register(initial, 0)
	if len(source) == 2 {
		m.topology(source[0], []int{source[0], 0, -source[1], 0, 0})
	} else {
		m.topology(source[0], []int{source[1], -source[0], 0, 0, -source[2], 0, 0})
	}
	p.h.recordChange = func(table *nativeTable) {
		if table != q.table || len(m.pending) >= 16 {
			p.t.Fatal("unexpected registration owner/count")
		}
		m.pending = append(m.pending, captureStorage(table))
	}
	return m
}

func (m *moveHistory) frontier(order []int, arrival int) {
	p := m.p
	if arrival == 0 {
		if !m.original.matches(p.set(1).table) || len(m.pending) != 0 {
			p.t.Fatal("permutation changed registration history")
		}
		m.check(m.original)
	} else {
		i := slices.Index(m.source, arrival)
		if i < 0 {
			p.t.Fatal("unexpected arrival")
		}
		m.source = slices.Delete(m.source, i, i+1)
		m.register(order, arrival)
	}
	if !slices.Equal(moveNumbers(p.sets[1]), order) {
		p.t.Fatal("wrong filtered arrival order")
	}
	x := p.first
	for i, id := range m.source {
		if x != p.node(id) || x.parent != nil || x.prev != p.node(m.source[(i+len(m.source)-1)%len(m.source)]) {
			p.t.Fatal("wrong source frontier")
		}
		x = x.next
	}
	if x != nil {
		p.t.Fatal("extra source member")
	}
	m.topology(m.leader, m.shape)
}

// Exercise G2 instance selection using a distinct equal operand in both
// directions. A checked G1 duplicate must leave each original slot intact.
func (m *moveHistory) consumers() {
	p := m.p
	p.h.recordChange = nil
	q := p.sets[1]
	if len(m.source) != 0 || len(m.pending) != 0 {
		p.t.Fatal("missing arrival")
	}
	image := nativeObserve(p.t, q.table, q.nodes, p.childRC)
	var chains []any
	for _, r := range image.Chains {
		chains = append(chains, nativeCursorRow{"hash": float64(r.Hash), "bucket": float64(r.Bucket), "generation": float64(r.Node)})
	}
	parent := len(q.nodes) + 1
	view := nativeCursorView{h: p.h, nodes: make([]any, parent+1), schemas: []any{nativeCursorRow{"identity": float64(1), "dispatch": float64(129)}}}
	view.nodes[parent-1] = nativeCursorRow{"generation": float64(parent), "table": nativeCursorRow{"present": true, "size": float64(image.Size), "chains": chains}}
	for i, n := range q.nodes {
		if n == nil || n.schema == nil || n.Name() != "v" || p.node(i+1).parent != q.parent {
			continue
		}
		view.nodes[i] = nativeCursorRow{"generation": float64(i + 1), "parent": float64(parent), "schema_identity": float64(1), "nodetype": float64(8), "value": hex.EncodeToString([]byte(n.Value())), "hash": float64(n.hash)}
	}
	old := captureStorage(q.table)
	for i, v := range view.nodes[:parent-1] {
		if v == nil {
			continue
		}
		target := maps.Clone(v.(nativeCursorRow))
		target["generation"] = float64(parent + 1)
		target["parent"] = float64(0)
		view.nodes[parent] = target
		var memo nativeMemo
		err := memo.touch(view, func(c *nativeComparison) error {
			got, err := c.find(i+1, parent+1)
			if err != nil {
				return err
			}
			if got != i+1 {
				return errInProgress
			}
			equal, err := c.single(i+1, parent+1, 0)
			if err != nil {
				return err
			}
			if !equal {
				return errInProgress
			}
			return nil
		})
		if err != nil {
			p.t.Fatal("instance lookup", i+1, err)
		}
		n := q.nodes[i]
		rc, err := p.h.primitive(q.table, n, n.hash, true, false)
		nativeRequire(p.t, rc, err, nativeExists)
		if !old.matches(q.table) {
			p.t.Fatal("duplicate changed history")
		}
	}
}
