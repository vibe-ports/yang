// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
)

type producerProbe struct {
	producerUnit
	t      *testing.T
	parent *nativeChild
	table  *nativeTable
	nodes  []*Node
}

func newProducerProbe(t *testing.T, sn *schema.Node, n int) *producerProbe {
	t.Helper()
	h := newNativeHarness(&workCounter{visits: true})
	return &producerProbe{producerUnit: producerUnit{h: h, bindings: make(producerBindings, n)}, t: t, parent: &nativeChild{owner: h, node: &Node{schema: sn, flags: FlagNew | FlagDefault}}, table: &nativeTable{owner: h}, nodes: make([]*Node, n)}
}

func (p *producerProbe) makeNode(id int, sn *schema.Node, text string) *nativeChild {
	p.t.Helper()
	c := nativeModelNode(p.t, p.h, sn, text)
	if sn != nil {
		c.node.flags = FlagNew
		if sn.Kind == schema.Container && !sn.Presence {
			c.node.flags |= FlagDefault
		}
	}
	p.nodes[id-1], p.bindings[c.node] = c.node, c
	return c
}

func (p *producerProbe) add(id int, sn *schema.Node, text string) *nativeChild {
	p.t.Helper()
	c := p.makeNode(id, sn, text)
	if err := p.run(func() error {
		before, err := p.anchor(p.table, p.parent, c, p.bindings)
		if err != nil {
			return err
		}
		return p.insert(p.table, nil, p.parent, c, before)
	}); err != nil {
		p.t.Fatal(err)
	}
	return c
}

func (p *producerProbe) order() []*Node {
	var nodes []*Node
	var prev *nativeChild
	for x := p.parent.first; x != nil; x = x.next {
		if x.parent != p.parent || prev != nil && x.prev != prev || len(nodes) >= len(p.nodes) {
			p.t.Fatal("invalid link")
		}
		nodes = append(nodes, x.node)
		prev = x
	}
	if prev != nil && p.parent.first.prev != prev {
		p.t.Fatal("wrong cyclic tail")
	}
	return nodes
}

func producerCleanup(t *testing.T) (*nativeHarness, *nativeTable, []*Node) {
	t.Helper()
	h, table := nativeFresh(t, 16, 1)
	nodes := []*Node{{}, {}, {}, {}, {}, {}, {}}
	for _, i := range []uint32{1, 2, 2, 3, 4, 5, 6, 7} {
		if nativePut(t, h, table, nodes[i-1], 16+i, false) != nativeOK {
			t.Fatal("cleanup setup")
		}
	}
	for i := uint32(4); i <= 7; i++ {
		if nativeRemove(t, h, table, nodes[i-1], 16+i) != nativeOK {
			t.Fatal("cleanup setup removal")
		}
	}
	if table.used != 4 || table.size != 16 || table.mode != 2 {
		t.Fatal("missing shrink boundary")
	}
	return h, table, nodes
}

func TestNativeProducerCleanup(t *testing.T) {
	h, table, nodes := producerCleanup(t)
	old := *table
	if err := h.cleanOperationChild(table, nodes[0], 18); err != nil || old != *table {
		t.Fatal("wrong-hash cleanup", err)
	}
	before := h.work.hashUsed
	if err := h.cleanOperationChild(table, nodes[0], 17); err != nil {
		t.Fatal(err)
	}
	if table.used != 2 || table.size != 8 || table.mode != 2 {
		t.Fatal("missing checked shrink")
	}
	cost := h.work.hashUsed - before
	restored := old
	h.work.hashLimit = h.work.hashUsed + cost - 1
	if err := h.cleanOperationChild(&restored, nodes[0], 17); !errors.Is(err, yang.ErrBudget) || restored != old {
		t.Fatal("cleanup refusal", err)
	}
	h, table = nativeFresh(t, 8, 2)
	for _, hash := range []uint32{17, 17, 18, 17} {
		if nativePut(t, h, table, nodes[0], hash, false) != nativeOK {
			t.Fatal("repeated cleanup setup")
		}
	}
	if err := h.cleanOperationChild(table, nodes[0], 17); err != nil {
		t.Fatal(err)
	}
	image := nativeObserve(t, table, nodes, nativeOK)
	if image.Used != 1 || image.Chains[0].Hash != 18 {
		t.Fatal("cleanup purged other hashes", image)
	}
}

func TestNativeProducerIncompleteKeys(t *testing.T) {
	set := reviewDiffSet(t, `module m {yang-version 1.1;namespace urn:m;prefix m;container c {list l {key "a b";leaf a {type string;}leaf b {type string;}leaf x {type string;}}}}`)
	root := opIndexModule(t, set).Top[0]
	list := root.Children[0]
	for _, kind := range []string{"complete", "opaque", "nonkey", "missing"} {
		t.Run(kind, func(t *testing.T) {
			h, outer := nativeFresh(t, 8, 1)
			u := producerUnit{h: h}
			p := &nativeChild{owner: h, node: &Node{schema: root}}
			l := &nativeChild{owner: h, node: &Node{schema: list}}
			nativeModelLink(p, l)
			inner := &nativeTable{owner: h}
			add := func(sn *schema.Node) {
				c := nativeModelNode(t, h, sn, "x")
				if err := u.run(func() error { return u.insert(inner, outer, l, c, nil) }); err != nil {
					t.Fatal(err)
				}
			}
			if kind != "missing" {
				add(list.Keys[0])
			}
			if kind == "opaque" {
				add(nil)
			}
			if kind == "nonkey" {
				add(list.Children[2])
			}
			if outer.used != 0 || l.node.hash != 0 {
				t.Fatal("premature completion")
			}
			add(list.Keys[1])
			if kind != "complete" {
				v := nativeModelNode(t, h, list.Keys[1], "changed").node.value
				if err := u.run(func() error {
					_, err := u.change(outer, l.first.prev, v, nil)
					return err
				}); !errors.Is(err, errInProgress) || l.first.prev.node.Value() != "x" {
					t.Fatal("incomplete key change", err)
				}
			}
			if (outer.used == 2 && l.node.hash != 0) != (kind == "complete") || kind != "complete" && (outer.used != 0 || l.node.hash != 0) {
				t.Fatal("incorrect completion", outer.used, l.node.hash)
			}
		})
	}
}

// Exercise the exact final debit, every poll and a panic after relocation.
// Each attempt starts with the same linked frontier and table roots.
func TestNativeProducerRollback(t *testing.T) {
	_, _, parent, sn := nativeModel(t)
	p := newProducerProbe(t, parent.node.schema, 6)
	p.add(1, sn[0], "p")
	p.add(2, sn[1], "q")
	x := p.add(3, sn[3], "1")
	y := p.add(4, sn[3], "2")
	v := nativeModelNode(t, p.h, sn[3], "3").node.value
	old, links, hash, value := *p.table, p.order(), x.node.hash, x.node.Value()
	run := func() error {
		return p.run(func() error {
			rc, err := p.change(p.table, x, v, func(n *nativeChild) error {
				if n != x || n.parent != nil || n.node.Value() != "3" || n.node.hash == hash {
					t.Fatal("missing detached V/H")
				}
				return p.link(p.table, p.parent, x, nil)
			})
			if rc != nativeOK {
				t.Fatal(rc)
			}
			return err
		})
	}
	verify := func() {
		if p.undo != nil || p.h.active || old != *p.table || x.node.hash != hash || x.node.Value() != value ||
			!reflect.DeepEqual(links, p.order()) || y.prev != x {
			t.Fatal("leaked producer state")
		}
	}
	for stop := 1; ; stop++ {
		p.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop}
		if err := run(); err == nil {
			if x.prev != y || x.node.hash == hash || p.table.used != 5 {
				t.Fatal("missing successful relocation")
			}
			t.Logf("checked %d poll boundaries", stop-1)
			break
		} else if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		verify()
		p.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop, panicAtStop: true}
		func() {
			defer func() {
				if recover() != "native rollback control" {
					t.Fatal("missing rollback panic")
				}
			}()
			if err := run(); err != nil {
				t.Fatal(err)
			}
		}()
		verify()
	}
}

// Compare the G1 call sequence on origin/main against the producer's
// evolving frontiers. G1 requires its caller to supply the links. Include
// those writes, without rebuilding a whole child slice on each deletion.
func TestNativeProducerWork(t *testing.T) {
	_, _, parent, sn := nativeModel(t)
	for _, n := range []int{64, 256} {
		for _, duplicates := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/duplicates=%t", n, duplicates), func(t *testing.T) {
				p := newProducerProbe(t, parent.node.schema, n)
				values := make([]*nativeChild, n)
				for i := range values {
					v := n - i
					if duplicates {
						v %= 7
					}
					values[i] = p.makeNode(i+1, sn[3], strconv.Itoa(v))
				}
				nativeModelLink(p.parent, values...)
				if rc, err := p.h.event(p.table, values[n-1], false); rc != nativeOK || err != nil {
					t.Fatal(rc, err)
				}
				old := *p.table
				var mainVisits int64
				var mainCharge uint64
				for _, main := range []bool{true, false} {
					run := func() {
						*p.table = old
						nativeModelLink(p.parent, values...)
						p.parent.node.flags = FlagNew
						p.h.work.hashUsed = 0
						p.h.work.Store(0)
						if main {
							for _, x := range values {
								if rc, err := p.h.event(p.table, x, true); rc != nativeOK || err != nil {
									t.Fatal(rc, err)
								}
								if x.next != nil {
									x.next.prev = x.prev
								}
								p.parent.first = x.next
								x.parent, x.prev, x.next = nil, x, nil
							}
						} else if err := p.run(func() error {
							for _, x := range values {
								if err := p.unlink(p.table, x); err != nil {
									return err
								}
							}
							return nil
						}); err != nil {
							t.Fatal(err)
						}
					}
					allocations := testing.AllocsPerRun(3, run)
					visits, charge := p.h.work.Load(), p.h.work.hashUsed
					t.Logf("main=%v visits=%d charges=%d allocations=%.0f", main, visits, charge, allocations)
					if main {
						mainVisits, mainCharge = visits, charge
					} else if visits != mainVisits+int64(10*n+1) || charge <= mainCharge {
						t.Fatalf("unaccounted undo and link work: delta %d", visits-mainVisits)
					}
					if p.parent.first != nil || p.table.used != 0 || !p.table.present || p.table.size != 8 {
						t.Fatal("lost retained empty table")
					}
				}
			})
		}
	}
}

// A missing schema in an existing table is a handled miss. Only a
// physical trailing opaque block supplies a fallback anchor.
func TestNativeProducerAnchor(t *testing.T) {
	_, _, root, s := nativeModel(t)
	p := newProducerProbe(t, root.node.schema, 8)
	a := p.add(1, s[0], "P")
	opaque := p.add(2, nil, "")
	last := p.makeNode(3, s[4], "Z")
	if got, err := p.anchor(p.table, p.parent, last, p.bindings); err != nil || got != opaque {
		t.Fatal("linear anchor", err)
	}
	p.add(4, s[1], "Q")
	p.add(5, s[3], "9")
	p.add(6, s[2], "QQ==")
	if !p.table.present {
		t.Fatal("no table")
	}
	if got, err := p.anchor(p.table, p.parent, last, p.bindings); err != nil || got != opaque {
		t.Fatal("indexed miss", err)
	}
	if got, err := p.anchor(p.table, p.parent, a, p.bindings); err != nil || got != p.bindings[p.nodes[3]] {
		t.Fatal("indexed hit", err)
	}
}

func TestNativeProducerSortBudget(t *testing.T) {
	_, _, root, s := nativeModel(t)
	setup := func() *producerProbe {
		p := newProducerProbe(t, root.node.schema, 10)
		p.add(1, s[0], "P")
		p.add(2, s[1], "Q")
		for i, v := range []string{"4", "4", "2", "1"} {
			p.add(i+3, s[3], v)
		}
		p.makeNode(7, s[3], "3")
		p.makeNode(8, s[3], "0")
		return p
	}
	var costs [2]uint64
	for _, stop := range []int{-1, 0, 1, 2} {
		p := setup()
		var tree *dirtyOrder
		for i := range costs {
			old, order, used := *p.table, p.order(), p.h.work.hashUsed
			x := p.bindings[p.nodes[6+i]]
			switch stop {
			case i:
				p.h.work.hashLimit = used + costs[i] - 1
			case 2:
				p.h.work.hashLimit = used + costs[i]
			}
			next, err := p.sorted(p.table, p.parent, x, p.bindings, tree)
			if stop == i {
				if !errors.Is(err, yang.ErrBudget) || next != tree || old != *p.table || x.parent != nil ||
					!reflect.DeepEqual(order, p.order()) || tree != nil && !reflect.DeepEqual(tree.ordered(), order[2:]) {
					t.Fatal("published incomplete sort", i, err)
				}
				break
			}
			if err != nil || !reflect.DeepEqual(next.ordered(), p.order()[2:]) || tree != nil && tree != next {
				t.Fatal("sort", i, err)
			}
			if stop == -1 {
				costs[i] = p.h.work.hashUsed - used
			} else if costs[i] != p.h.work.hashUsed-used {
				t.Fatal("sort debit drift")
			}
			tree = next
		}
	}
	t.Logf("cold and retained charges %v", costs)
}

func TestNativeProducerAdmission(t *testing.T) {
	_, _, root, s := nativeModel(t)
	for _, kind := range []string{"alias", "schema", "sibling", "membership", "predecessor"} {
		t.Run(kind, func(t *testing.T) {
			p := newProducerProbe(t, root.node.schema, 6)
			if kind == "alias" || kind == "schema" {
				n := p.parent.node
				if kind == "schema" {
					n = &Node{schema: n.schema}
				}
				x := &nativeChild{owner: p.h, node: n}
				if err := p.run(func() error { return p.insert(p.table, nil, p.parent, x, nil) }); !errors.Is(err, errInProgress) || p.parent.first != nil {
					t.Fatal("invalid producer edge accepted", err)
				}
				return
			}
			a := p.add(1, s[3], "1")
			if kind == "sibling" {
				x := &nativeChild{owner: p.h, node: a.node}
				if err := p.run(func() error { return p.insert(p.table, nil, p.parent, x, nil) }); !errors.Is(err, errInProgress) || a.next != nil {
					t.Fatal("sibling alias accepted", err)
				}
				return
			}
			b := p.makeNode(2, s[3], "3")
			tree, err := p.sorted(p.table, p.parent, b, p.bindings, nil)
			if err != nil {
				t.Fatal(err)
			}
			v := "4"
			if kind == "membership" {
				if err := p.run(func() error { return p.unlink(p.table, b) }); err != nil {
					t.Fatal(err)
				}
				v = "2"
			} else {
				p.bindings[b.node] = a
			}
			c := p.makeNode(3, s[3], v)
			old := *p.table
			if _, err := p.sorted(p.table, p.parent, c, p.bindings, tree); !errors.Is(err, errInProgress) || old != *p.table || c.parent != nil || len(tree.nodes) != 2 {
				t.Fatal("stale placement accepted", err)
			}
		})
	}
}

func TestNativeProducerDefaults(t *testing.T) {
	root := opIndexModule(t, reviewDiffSet(t, `module m {yang-version 1.1;namespace urn:m;prefix m;container c {container n {leaf x {type string;default D;}}}}`)).Top[0]
	p := newProducerProbe(t, root, 3)
	n := p.add(1, root.Children[0], "")
	x := p.makeNode(2, n.node.schema.Children[0], "D")
	x.node.flags = FlagDefault
	inner := &nativeTable{owner: p.h}
	if err := p.run(func() error { return p.insert(inner, nil, n, x, nil) }); err != nil {
		t.Fatal(err)
	}
	check := func(want Flags) {
		t.Helper()
		if p.parent.node.flags != want || n.node.flags != want {
			t.Fatalf("ancestor flags %d %d want %d", p.parent.node.flags, n.node.flags, want)
		}
	}
	check(FlagDefault | FlagNew)
	change := func() error {
		rc, err := p.change(inner, x, x.node.value, nil)
		if err == nil && rc != nativeExists {
			t.Fatal(rc)
		}
		return err
	}
	if err := p.run(func() error {
		if err := change(); err != nil {
			return err
		}
		check(FlagNew)
		return errInProgress
	}); !errors.Is(err, errInProgress) || x.node.flags != FlagDefault {
		t.Fatal(err)
	}
	check(FlagDefault | FlagNew)
	if err := p.run(change); err != nil {
		t.Fatal(err)
	}
	check(FlagNew)
	if err := p.run(func() error { return p.unlink(inner, x) }); err != nil {
		t.Fatal(err)
	}
	check(FlagDefault | FlagNew)
}
