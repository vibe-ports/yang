// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c (BSD-3-Clause, © CESNET).

package data

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"testing"
	"weak"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
)

// Two continuously tracked sibling sets in a shared lifecycle A owner.
// Constructors, including out-of-order terms, start before the move.
type moveProbe struct {
	*moveUnit
	t    *testing.T
	sets [3]*producerProbe
}

func newMoveProbe(t *testing.T, sn *schema.Node, n int) *moveProbe {
	t.Helper()
	q := newProducerProbe(t, sn, n)
	p := &moveProbe{moveUnit: &moveUnit{producerUnit: &q.producerUnit}, t: t}
	p.sets[1] = q
	p.sets[2] = &producerProbe{producerUnit: producerUnit{h: q.h, bindings: q.bindings}, t: t, nodes: q.nodes,
		parent: &nativeChild{owner: q.h, node: &Node{schema: sn, flags: FlagNew | FlagDefault}}, table: &nativeTable{owner: q.h}}
	return p
}

func (p *moveProbe) set(i int) parseSet {
	q := p.sets[i]
	return parseDestination(q.parent, q.table)
}

func (p *moveProbe) node(i int) *nativeChild { return p.bindings[p.sets[1].nodes[i-1]] }

func (p *moveProbe) must(fn func() error) {
	p.t.Helper()
	if err := p.apply(fn); err != nil {
		p.t.Fatal(err)
	}
}

func (p *moveProbe) term(set, id, index int, text string, cold bool) *nativeChild {
	p.t.Helper()
	q := p.sets[set]
	sn := q.parent.node.schema.Children[index]
	x := q.makeNode(id, sn, text)
	p.must(func() error {
		if !cold && sortedSupported(x.node) {
			leader, err := p.selectSchema(q.table, q.parent, sn, p.bindings)
			if err != nil {
				return err
			}
			if leader != nil {
				r := moveRun{p.moveUnit, p.set(set), leader, moveTree(leader)}
				if err := r.prepare(); err != nil {
					return err
				}
				return r.place(x, false)
			}
		}
		a, err := p.anchor(q.table, q.parent, x, p.bindings)
		if err != nil {
			return err
		}
		return p.link(q.table, q.parent, x, a)
	})
	return x
}

// The live setup uses lyd_unlink_siblings from the first instance. Keep
// its exact linked removals and descendant ownership. Parentless L/I has
// no registration effect. These nodes retain their metadata in transit.
func (p *moveProbe) source() {
	q := p.sets[2]
	p.must(func() error {
		var tail *nativeChild
		for q.parent.first != nil {
			x := q.parent.first
			if err := p.unlink(q.table, x); err != nil {
				return err
			}
			if tail == nil {
				p.first = x
			} else {
				if err := p.touch(tail, nil, nil); err != nil {
					return err
				}
				if err := p.touch(p.first, nil, nil); err != nil {
					return err
				}
				tail.next, x.prev, p.first.prev = x, tail, x
			}
			tail = x
		}
		return nil
	})
}

func moveNumbers(q *producerProbe) []int {
	var ids []int
	for _, n := range q.order() {
		ids = append(ids, slices.Index(q.nodes, n)+1)
	}
	return ids
}

func moveUnsorted(t *testing.T, sn *schema.Node, existing, opaque bool) *moveProbe {
	p := newMoveProbe(t, sn, 12)
	if existing {
		p.term(1, 5, 0, "P", false)
		p.term(1, 6, 1, "Q", false)
	}
	p.term(1, 4, 3, "4", true)
	if opaque {
		x := p.sets[1].makeNode(7, nil, "")
		p.must(func() error { return p.link(p.set(1).table, p.set(1).owner, x, nil) })
		d1 := p.sets[1].makeNode(1, sn.Children[3], "1")
		p.must(func() error { return p.link(p.set(1).table, p.set(1).owner, d1, nil) })
	} else {
		p.term(1, 1, 3, "1", true)
	}
	p.term(2, 2, 3, "2", false)
	p.term(2, 3, 3, "3", false)
	p.source()
	return p
}

func TestNativeMovePermutation(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	for _, existing := range []bool{false, true} {
		for _, opaque := range []bool{false, true} {
			t.Run(fmt.Sprintf("existing=%t/opaque=%t", existing, opaque), func(t *testing.T) {
				p := moveUnsorted(t, root.node.schema, existing, opaque)
				q := p.sets[1]
				old, d := *q.table, moveTree(p.first)
				if old.present != existing || d == nil || moveTree(p.node(4)) != nil {
					t.Fatal("nodes2 preconditions")
				}
				steps := 0
				p.observe = func(phase string, x *nativeChild) {
					if phase == "detach" {
						return
					}
					if moveTree(p.node(1)) != d || len(d.nodes) != 4 || d.root.node != p.node(3).node {
						t.Fatal("topology or transfer timing")
					}
					want := []int{1}
					if opaque {
						want = append(want, 7)
					}
					if existing {
						want = append([]int{5, 6}, want...)
					}
					if steps == 2 {
						want = append(want, 2)
					}
					if steps >= 1 {
						want = append(want, 3)
					}
					want = append(want, 4)
					if got := moveNumbers(q); !slices.Equal(got, want) {
						t.Fatalf("step %d: %v want %v", steps, got, want)
					}
					switch steps {
					case 0:
						if phase != "permutation" || x != p.node(1) || *q.table != old {
							t.Fatal("destination permutation registered or relocated a member")
						}
					case 1, 2:
						prev := p.node(1)
						if opaque {
							prev = p.node(7)
						}
						if phase != "insert" || x != p.node(4-steps) || x.prev != prev || x.next != p.node(5-steps) {
							t.Fatal("arrival order or frontier")
						}
						if !existing && steps == 1 {
							if q.table.present {
								t.Fatal("early threshold")
							}
						} else {
							size, used := uint32(8), uint32(5)
							if existing {
								size, used = 16, []uint32{0, 6, 7}[steps]
							}
							if opaque {
								size = 16
								used++
							}
							if q.table.size != size || q.table.used != used || q.table.mode != 2 {
								t.Fatalf("step %d: %d/%d", steps, q.table.size, q.table.used)
							}
						}
					default:
						t.Fatal("unexpected step")
					}
					t.Log(phase, want, nativeObserve(t, q.table, q.nodes, nativeOK))
					steps++
				}
				p.must(func() error { return p.whole(p.set(1)) })
				winner, err := p.selectSchema(q.table, q.parent, p.node(4).node.schema, p.bindings)
				want := p.node(1)
				if existing && !opaque {
					want = p.node(4)
				}
				if err != nil || winner != want || p.first != nil || steps != 3 {
					t.Fatal("historical winner", err)
				}
				// A selected-run consumer starts at that winner, not at physical D1.
				count := 0
				for x := winner; x != nil && x.node.schema == winner.node.schema; x = x.next {
					count++
				}
				if (count == 4) != (!existing && !opaque) || count != 1 && count != 4 {
					t.Fatal("wrong continuation", count)
				}
			})
		}
	}
}

func TestNativeMoveTail(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprint(both), func(t *testing.T) {
			p := newMoveProbe(t, root.node.schema, 10)
			first := p.term(1, 1, 3, "1", false)
			var empty *dirtyOrder
			if both {
				p.term(1, 2, 3, "4", false)
			} else {
				empty = &dirtyOrder{work: p.h.work}
				p.must(func() error { return p.transfer(nil, first, empty) })
			}
			src := p.term(2, 3, 3, "3", false)
			p.term(2, 4, 3, "5", false)
			d := moveTree(src)
			p.term(2, 5, 3, "2", true)
			p.term(2, 6, 3, "3", true)
			p.source()
			var arrivals []int
			p.observe = func(phase string, x *nativeChild) {
				if phase == "insert" {
					arrivals = append(arrivals, slices.Index(p.sets[1].nodes, x.node)+1)
				}
				if both && moveTree(src) != nil {
					t.Fatal("source metadata survived release")
				}
			}
			p.must(func() error { return p.whole(p.set(1)) })
			want, order := []int{3, 4, 5, 6}, []int{1, 5, 3, 6, 4}
			if both {
				want, order = []int{4, 3, 5, 6}, []int{1, 5, 3, 6, 2, 4}
			} else {
				slots := first.node.carriedRB
				if len(slots) != 2 || slots[0].order != empty || slots[1].order != d || moveTree(first) != nil {
					t.Fatal("ordered empty selection")
				}
			}
			if !slices.Equal(arrivals, want) || !slices.Equal(moveNumbers(p.sets[1]), order) {
				t.Fatal(arrivals, moveNumbers(p.sets[1]))
			}
		})
	}
}

// Capture the raw roots plus every original data and topology cell. Rebuilt
// equivalent roots or compensating U/I would fail this check.
func (p *moveProbe) unchanged() func() {
	roots := [2]nativeTable{*p.set(1).table, *p.set(2).table}
	first := p.first
	links := map[*nativeChild]nativeChild{}
	slots := map[*Node][]rbCarry{}
	flags := map[*Node]Flags{}
	trees := map[*dirtyOrder]*dirtyOrderNode{}
	edges := map[*dirtyOrderNode]dirtyOrderNode{}
	counts := map[*dirtyOrder]int{}
	for _, x := range p.bindings {
		links[x] = *x
		slots[x.node] = slices.Clone(x.node.carriedRB)
		for _, slot := range x.node.carriedRB {
			d := slot.order
			trees[d], counts[d] = d.root, len(d.nodes)
			for _, v := range d.nodes {
				edges[v] = *v
			}
		}
	}
	for _, q := range p.sets[1:] {
		links[q.parent] = *q.parent
	}
	for x := range links {
		flags[x.node] = x.node.flags
	}
	return func() {
		if p.first != first || roots != [2]nativeTable{*p.set(1).table, *p.set(2).table} {
			p.t.Fatal("move root history escaped rollback")
		}
		for x, old := range links {
			if *x != old || x.node.flags != flags[x.node] || !slices.Equal(slots[x.node], x.node.carriedRB) {
				p.t.Fatal("link or metadata escaped rollback")
			}
		}
		for d, root := range trees {
			if d.root != root || len(d.nodes) != counts[d] || d.narrow != nil || d.undo != nil {
				p.t.Fatal("RB root escaped rollback")
			}
			for _, v := range d.nodes {
				if edges[v] != *v {
					p.t.Fatal("RB mutation escaped rollback")
				}
			}
		}
	}
}

func TestNativeMoveRollback(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	for _, kind := range []string{"permutation", "postorder", "cold", "relocation"} {
		t.Run(kind, func(t *testing.T) {
			p := moveUnsorted(t, root.node.schema, true, false)
			if kind != "permutation" {
				p = newMoveProbe(t, root.node.schema, 12)
				p.term(1, 5, 0, "P", false)
				p.term(1, 6, 1, "Q", false)
				p.term(1, 4, 3, "4", kind == "cold")
				p.term(1, 1, 3, "1", kind == "cold")
				p.term(2, 2, 3, "2", kind == "cold")
				p.term(2, 3, 3, "3", kind == "cold")
				if kind != "relocation" {
					p.source()
				}
			}
			verify := p.unchanged()
			run := func() error {
				return p.apply(func() error {
					if kind == "relocation" {
						return p.relocate(p.set(1), p.set(2), p.node(1), nil)
					}
					return p.whole(p.set(1))
				})
			}
			start := p.h.work.hashUsed
			for stop := 1; ; stop++ {
				p.h.work.hashUsed = start
				p.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop}
				err := run()
				if err == nil {
					t.Logf("%d cancellation and panic boundaries", stop-1)
					break
				}
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				verify()
				p.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop, panicAtStop: true}
				func() {
					defer func() {
						if recover() != "native rollback control" {
							t.Fatal("lost panic")
						}
					}()
					if err := run(); err != nil {
						t.Fatal(err)
					}
				}()
				verify()
			}
		})
	}
}

func TestNativeMoveSavepoint(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	p := moveUnsorted(t, root.node.schema, true, false)
	rejected := errors.New("late move refusal")
	verify := p.unchanged()
	p.must(func() error {
		if err := p.frame(func() error {
			if err := p.whole(p.set(1)); err != nil {
				return err
			}
			return rejected
		}); !errors.Is(err, rejected) {
			return errInProgress
		}
		verify()
		return nil
	})
	p.h.work.hashLimit = p.h.work.hashUsed + 1
	if err := p.apply(func() error { return p.whole(p.set(1)) }); !errors.Is(err, yang.ErrBudget) {
		t.Fatal(err)
	}
	verify()
}

func TestNativeMoveLifetime(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	p := newMoveProbe(t, root.node.schema, 5)
	x := p.term(1, 1, 3, "1", false)
	p.term(1, 2, 3, "2", false)
	old := weak.Make(moveTree(x))
	p.must(func() error { return p.relocate(p.set(1), p.set(2), x, nil) })
	// The surviving sibling still holds the old group.
	runtime.GC()
	if old.Value() == nil {
		t.Fatal("released a live metadata group")
	}
	p.must(func() error { return p.relocate(p.set(1), p.set(2), p.node(2), nil) })
	for range 5 {
		runtime.GC()
		if old.Value() == nil {
			break
		}
	}
	if old.Value() != nil || p.undo != nil || p.rb.undoParse != nil {
		t.Fatal("retained retired metadata")
	}
	runtime.KeepAlive(p)
}

func TestNativeMoveBudget(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	run := func(p *moveProbe, limit uint64, trace *[]uint64) error {
		w := p.h.work
		w.hashLimit, w.hashTrace = limit, trace
		defer w.beginHashWork()()
		w.hashUsed = 1
		return p.apply(func() error { return p.whole(p.set(1)) })
	}
	var trace []uint64
	if err := run(moveUnsorted(t, root.node.schema, true, true), 0, &trace); err != nil || len(trace) < 100 {
		t.Fatal(err, len(trace))
	}
	p := moveUnsorted(t, root.node.schema, true, true)
	verify := p.unchanged()
	for i, cost := range trace {
		if cost <= 1 {
			t.Fatal("missing debit")
		}
		err := run(p, cost-1, nil)
		if !errors.Is(err, yang.ErrBudget) || !errors.Is(err, p.h.work.hashErr) || p.undo != nil || p.rb.undoParse != nil {
			t.Fatalf("budget %d/%d: %v", i, len(trace), err)
		}
		verify()
	}
	t.Logf("%d budget boundaries", len(trace))
}

func TestNativeMoveGuards(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	p := moveUnsorted(t, root.node.schema, true, false)
	other := newMoveProbe(t, root.node.schema, 1)
	verify := p.unchanged()
	for _, dst := range []parseSet{other.set(1), parseDestination(p.set(1).owner, other.set(1).table), {}} {
		for _, op := range []func() error{
			func() error { return p.whole(dst) },
			func() error { return p.relocate(p.set(1), dst, p.node(4), nil) },
		} {
			if err := p.apply(op); !errors.Is(err, errInProgress) {
				t.Fatal("foreign owner", err)
			}
			verify()
		}
	}
}

// G4 has only a single sorted insertion. Compare the same cold physical
// source against those insertions, then charge the two RB source branches.
// Prepare independent inputs outside AllocsPerRun, including its warmup.
func TestNativeMoveWork(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	sn := root.node.schema
	for _, n := range []int{64, 256} {
		for _, repeated := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/repeated=%t", n, repeated), func(t *testing.T) {
				var base int64
				var costs uint64
				var allocations float64
				var expected []int
				for branch := 0; branch <= 3; branch++ {
					var probes [4]*moveProbe
					for i := range probes {
						p := newMoveProbe(t, sn, n+2)
						probes[i] = p
						p.term(1, 1, 3, "500", false)
						if branch == 3 {
							p.term(1, n+2, 3, "501", false)
						}
						for j := 0; j < n; j++ {
							v := n - j
							if repeated {
								v %= 7
							}
							text := fmt.Sprint(v)
							if branch == 0 {
								p.sets[1].makeNode(j+2, sn.Children[3], text)
							} else {
								p.term(2, j+2, 3, text, branch == 1)
							}
						}
						if branch != 0 {
							p.source()
						}
						p.h.work.Store(0)
						p.h.work.hashUsed = 0
					}
					i := 0
					alloc := testing.AllocsPerRun(3, func() {
						p := probes[i]
						i++
						q := p.sets[1]
						if branch == 0 {
							var d *dirtyOrder
							for j := 0; j < n; j++ {
								var err error
								d, err = p.sorted(q.table, q.parent, p.node(j+2), p.bindings, d)
								if err != nil {
									t.Fatal(err)
								}
							}
						} else {
							p.must(func() error { return p.whole(p.set(1)) })
						}
					})
					p := probes[3]
					v, c := p.h.work.Load(), p.h.work.hashUsed
					got := moveNumbers(p.sets[1])
					want := n + 1
					if branch == 3 {
						want++
					}
					if p.first != nil || len(got) != want {
						t.Fatal("incomplete move")
					}
					t.Logf("branch=%d visits=%d charges=%d allocations=%.0f", branch, v, c, alloc)
					if branch == 0 {
						base, costs, allocations, expected = v, c, alloc, got
						continue
					}
					if branch == 1 && !slices.Equal(got, expected) {
						t.Fatal("different physical insertion order")
					}
					if v <= int64(n) || v > 3*base || c <= costs/2 || c > 3*costs || alloc > allocations+float64(32*n+64) {
						t.Fatal("unbounded merge work")
					}
				}
			})
		}
	}
}

// An empty first annotation is reused for a cold destination. Discard
// only the first empty source annotation, retaining any later slot.
func TestNativeMoveColdMetadata(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	p := newMoveProbe(t, root.node.schema, 4)
	dst := p.term(1, 1, 3, "1", true)
	src := p.term(2, 2, 3, "2", true)
	p.term(2, 3, 3, "3", true)
	d := &dirtyOrder{work: p.h.work}
	extra := &dirtyOrder{work: p.h.work}
	p.must(func() error {
		if err := p.transfer(nil, dst, d); err != nil {
			return err
		}
		if err := p.transfer(nil, src, &dirtyOrder{work: p.h.work}); err != nil {
			return err
		}
		return p.transfer(nil, src, extra)
	})
	p.source()
	p.must(func() error { return p.whole(p.set(1)) })
	if moveTree(dst) != d || len(d.nodes) != 3 || len(dst.node.carriedRB) != 1 || len(src.node.carriedRB) != 1 || src.node.carriedRB[0].order != extra {
		t.Fatal("wrong cold metadata selection")
	}
}

// Synthetic extra occurrence, as in the remote cursor control. A successful
// relocation changes the winner's physical continuation in both directions.
func TestNativeMoveResidual(t *testing.T) {
	_, _, root, _ := nativeModel(t)
	p := newMoveProbe(t, root.node.schema, 8)
	p.term(1, 1, 0, "P", false)
	p.term(1, 2, 1, "Q", false)
	x := p.term(1, 3, 2, "QQ==", false)
	p.term(1, 4, 2, "Qg==", false)
	p.term(1, 5, 4, "Z", false)
	prev := p.term(2, 6, 2, "Qw==", false)
	next := p.term(2, 7, 2, "RA==", false)
	src := p.set(1)
	p.must(func() error {
		hash, err := p.h.schemaHash(x.node.schema)
		if err != nil {
			return err
		}
		if err := p.touch(nil, src.table, nil); err != nil {
			return err
		}
		rc, err := p.h.primitive(src.table, x.node, hash, false, false)
		if err != nil {
			return err
		}
		if rc != nativeOK {
			return errInProgress
		}
		return p.relocate(src, p.set(2), x, next)
	})
	winner, err := p.selectSchema(src.table, src.owner, x.node.schema, p.bindings)
	if err != nil || winner != x || winner.parent != p.set(2).owner || winner.prev != prev || winner.next != next || next.prev != x || prev.next != x {
		t.Fatal("lost residual cursor", err)
	}
}
