// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"fmt"
	"io"

	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
)

func parseProbe(t *testing.T, n int) (*producerProbe, *parseTicket, []*schema.Node) {
	t.Helper()
	_, _, root, s := nativeModel(t)
	q := newProducerProbe(t, root.node.schema, n)
	return q, newParseTicket(q, q.parent), s
}

func TestNativeParsingImmediate(t *testing.T) {
	q, p, s := parseProbe(t, 5)
	l := q.makeNode(1, s[5], "A")
	a := q.makeNode(2, nil, "")
	b := q.makeNode(3, nil, "")
	z := q.makeNode(4, nil, "")
	if err := p.parse(nil, func() error {
		if err := p.nodeInsert(l, nil, false, false, nil); err != nil {
			return err
		}
		if p.current.child != nil || p.parsed != nil || l.parent != nil || p.parent.node.flags&FlagDefault == 0 {
			t.Fatal("published incomplete key")
		}
		// Supply the detached list with its complete key prefix.
		if err := p.touch(l, nil, nil); err != nil {
			return err
		}
		nativeModelLink(l, nativeModelNode(t, p.h, s[5].Keys[0], "A"))
		// lydxml_subtree_inner retries insertion after each child.
		if err := p.nodeInsert(l, nil, false, false, nil); err != nil {
			return err
		}
		for _, x := range []*nativeChild{l, a, b} {
			if err := p.nodeInsert(x, nil, false, false, nil); err != nil {
				return err
			}
			if err := p.xmlClose(nil); err != nil {
				return err
			}
		}
		if err := p.nodeInsert(z, a, false, false, nil); err != nil {
			return err
		}
		return p.xmlClose(nil)
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(q.order(), []*Node{l.node, a.node, z.node, b.node}) || p.parent.node.flags&FlagDefault != 0 {
		t.Fatal("opaque anchor or default propagation")
	}
}

func parseRunValues(t *testing.T, q *producerProbe, p *parseTicket, sn *schema.Node, values ...int) {
	t.Helper()
	for _, v := range values {
		x := q.makeNode(len(p.bindings)+1, sn, strconv.Itoa(v))
		if err := p.nodeInsert(x, nil, false, true, nil); err != nil {
			t.Fatal(err)
		}
	}
}

func checkParseFlush(t *testing.T, p *parseTicket) {
	t.Helper()
	r := p.run
	if !r.dirty || int(r.count) != len(p.parent.retained.nodes) {
		t.Fatalf("missing deferred run of %d", r.count)
	}
	table, epoch := *p.table, p.h.epoch
	visits := p.h.work.Load()
	p.publishDirty()
	p.publishDirty()
	if *p.table != table || epoch != p.h.epoch || p.h.work.Load()-visits != int64(r.count) {
		t.Fatal("flush re-registered or republished")
	}
	x := r.leader
	for s := r.first; s != nil; s = s.next {
		if s.child != x {
			t.Fatal("physical permutation")
		}
		x = x.next
	}
}

func TestNativeParsingPhysical(t *testing.T) {
	for _, winner := range []string{"missing", "nonfirst", "remote"} {
		t.Run(winner, func(t *testing.T) {
			q, p, s := parseProbe(t, 9)
			v := s[3]
			err := p.parse(nil, func() error {
				parseRunValues(t, q, p, v, 4, 8, 2, 6)
				checkParseFlush(t, p)
				parseRunValues(t, q, p, v, 9, 1, 6)
				if !p.run.dirty || p.run.leader != q.parent.first {
					t.Fatal("lost dirty leader")
				}
				first := q.parent.first
				if err := p.touch(nil, p.table, nil); err != nil {
					return err
				}
				hash, err := p.h.schemaHash(v)
				if err != nil {
					return err
				}
				if rc, e := p.h.primitive(p.table, first.node, hash, false, true); e != nil || rc != nativeOK {
					t.Fatalf("remove leader: %v %v", rc, e)
				}
				var selected *nativeChild
				switch winner {
				case "nonfirst":
					selected = first.next
				case "remote":
					remote := nativeModelNode(t, p.h, q.parent.node.schema, "")
					selected = q.makeNode(8, v, "5")
					nativeModelLink(remote, selected)
				}
				if selected != nil {
					if rc, e := p.h.primitive(p.table, selected.node, hash, false, false); e != nil || rc != nativeOK {
						t.Fatalf("seed: %v %v", rc, e)
					}
				}
				if got, e := p.selectSchema(p.table, p.parent, v, p.bindings); e != nil || got != selected {
					t.Fatalf("winner %p want %p: %v", got, selected, e)
				}
				epoch := p.h.epoch
				tag := &meta{name: "tag"}
				if err := p.annotate(v, 1, tag, nil); err != nil {
					return err
				}
				if p.h.epoch != epoch || !slices.Equal(first.node.meta, []*meta{tag}) || p.run.dirty || p.published != 2 {
					t.Fatal("metadata followed registration or mutated table")
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}

type parseReader func() error

func (r parseReader) Read([]byte) (int, error) { return 0, r() }

func TestNativeParsingCompletion(t *testing.T) {
	for _, failure := range []string{"cancel", "late", "guard", "panic", "hash", "refusal", "cancel-hash", "cancel-guard"} {
		t.Run(failure, func(t *testing.T) {
			q, p, s := parseProbe(t, 10)
			if err := p.parse(nil, func() error {
				parseRunValues(t, q, p, s[3], 4, 8, 6, 9)
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			old := q.order()
			table, tree, topology := *p.table, p.parent.retained, snapshotOrder(p.parent.retained)
			pub := p.published
			ctx := &nativeStopContext{Context: context.Background()}
			p.h.ctx = ctx
			calls := 0
			reader := parseReader(func() error {
				if !p.running || !p.h.work.held() || !errors.Is(p.h.pay(1), errInProgress) || !errors.Is(p.parse(nil, nil), errInProgress) {
					t.Fatal("reader not guarded")
				}
				calls++
				return io.EOF
			})
			late := errors.New("late parse failure")
			var cleanupAt uint64
			var polls int
			var err error
			var recovered any
			subtree := &nativeTable{owner: p.h}
			func() {
				defer func() { recovered = recover() }()
				err = p.parse(reader, func() error {
					if failure == "cancel-guard" {
						// Lose ownership of a parsed subtree. The failure
						// surfaces after the newer entries are removed.
						if e := p.nodeInsert(q.makeNode(5, s[4], "Z"), nil, false, true, subtree); e != nil {
							return e
						}
						if e := p.touch(nil, subtree, nil); e != nil {
							return e
						}
						subtree.owner = nil
					}
					parseRunValues(t, q, p, s[3], 2, 5, 7)
					if !p.run.dirty {
						t.Fatal("need dirty cancellation point")
					}
					switch failure {
					case "panic":
						panic("test")
					case "guard":
						return errInProgress
					case "refusal":
						hash, e := p.h.schemaHash(s[3])
						if e != nil {
							return e
						}
						if e = p.touch(nil, p.table, nil); e != nil {
							return e
						}
						if rc, e := p.h.primitive(p.table, p.parent.first.node, hash, false, true); e != nil || rc != nativeOK {
							t.Fatalf("unregister: %v %v", rc, e)
						}
						// Last parsed node can be removed before the missing
						// leader prevents unlinking the preceding non-first.
						if e = p.nodeInsert(q.makeNode(8, s[4], "Z"), nil, false, true, nil); e != nil {
							return e
						}
					}
					cleanupAt = p.h.work.hashUsed
					polls = ctx.calls
					if failure == "cancel-hash" {
						p.h.work.hashLimit = cleanupAt + 20000
					}
					if strings.HasPrefix(failure, "cancel") {
						ctx.stop = ctx.calls + 1
						return nil
					}
					if failure == "hash" {
						p.h.work.hashLimit = cleanupAt + 20000
					}
					return late
				})
			}()
			if calls != 1 || p.running || p.parsed != nil || p.undo != nil || p.undoParse != nil || p.h.work.held() {
				t.Fatal("leaked parse frame")
			}
			if failure == "cancel" || failure == "late" {
				if failure == "cancel" && (!errors.Is(err, context.Canceled) || ctx.calls != polls+1) || failure == "late" && (!errors.Is(err, late) || ctx.calls != polls) {
					t.Fatalf("lost failure or polled during cleanup: %v", err)
				}
				if p.published != pub+1 || p.h.work.hashUsed <= cleanupAt || *p.table == table || !slices.Equal(q.order(), old) || len(tree.nodes) != len(old) {
					t.Fatal("missing paid forward cleanup")
				}
				return
			}
			if failure == "refusal" {
				if err == nil || !strings.Contains(err.Error(), "D-0121") || len(q.order()) != 7 || q.bindings[q.nodes[7]].parent != nil {
					t.Fatalf("lost completed prefix: %v", err)
				}
				return
			}
			if strings.HasPrefix(failure, "cancel-") && (ctx.calls != polls+1 || subtree.owner != p.h) {
				t.Fatal("completion re-polled or failed to restore ownership")
			}
			if (failure == "guard" || failure == "cancel-guard") && !errors.Is(err, errInProgress) || failure == "panic" && recovered != "test" || (failure == "hash" || failure == "cancel-hash") && !errors.Is(err, yang.ErrBudget) {
				t.Fatalf("failure: %v panic: %v", err, recovered)
			}
			if p.published != pub || *p.table != table || !slices.Equal(q.order(), old) || tree != p.parent.retained || topology != snapshotOrder(tree) || len(tree.nodes) != len(old) {
				t.Fatal("incomplete rollback")
			}
		})
	}
}

// Run the main G4 producer path and the parse ticket over the same typed
// input. Construction, verification and formatting stay outside each sample.
func TestNativeParsingWork(t *testing.T) {
	for _, size := range []uint64{64, 256} {
		n := int(size) //nolint:gosec // Fixed small sample sizes.
		for _, mod := range []int{0, 7} {
			t.Run(fmt.Sprintf("%d/mod=%d", n, mod), func(t *testing.T) {
				type cost struct {
					visits          int64
					charged, allocs uint64
				}
				measure := func(path string) cost {
					q, p, s := parseProbe(t, n)
					nodes := make([]*nativeChild, n)
					for i := range nodes {
						v := n - i
						if mod != 0 {
							v %= mod
						}
						nodes[i] = q.makeNode(i+1, s[3], strconv.Itoa(v))
					}
					w := p.h.work
					run := func() {
						*p.table = nativeTable{owner: p.h}
						p.parent.first, p.parent.retained = nil, nil
						p.parent.node.flags = FlagDefault | FlagNew
						for _, x := range nodes {
							x.parent, x.prev, x.next = nil, nil, nil
						}
						w.Store(0)
						w.hashUsed = 0
						if path != "main" {
							if err := p.parse(nil, func() error {
								for _, x := range nodes {
									if err := p.nodeInsert(x, nil, false, path == "json", nil); err != nil {
										return err
									}
									if path == "xml" {
										if err := p.xmlClose(nil); err != nil {
											return err
										}
									}
								}
								return nil
							}); err != nil {
								t.Fatal(err)
							}
							return
						}
						if err := q.run(func() error { return q.insert(q.table, nil, q.parent, nodes[0], nil) }); err != nil {
							t.Fatal(err)
						}
						for _, x := range nodes[1:] {
							if _, err := q.sorted(q.table, q.parent, x, q.bindings, q.parent.retained); err != nil {
								t.Fatal(err)
							}
						}
					}
					a := testing.AllocsPerRun(3, run)
					if len(q.order()) != n || len(q.parent.retained.nodes) != n {
						t.Fatal("truncated sample")
					}
					return cost{w.Load(), w.hashUsed, uint64(a)}
				}
				main, head, xml := measure("main"), measure("json"), measure("xml")
				t.Logf("G4 %+v G5 JSON %+v XML %+v", main, head, xml)
				// origin/main (4a20f8e), identical input and construction.
				// Keep the unparsed producer path free of per-insert
				// callback allocation. Allow a small batch variation.
				baseline := map[[2]int]uint64{{64, 0}: 1258, {64, 7}: 1235, {256, 0}: 5688, {256, 7}: 4974}
				if main.allocs > baseline[[2]int{n, mod}]+size/2 {
					t.Fatal("producer allocation regression")
				}
				if head.visits > main.visits+int64(40*n) || head.charged > main.charged+size*16384 || head.allocs > main.allocs+15*size || main == head {
					t.Fatal("parse work outside bound")
				}
				if xml.visits != head.visits || xml.charged != head.charged || xml.allocs > head.allocs+size/2 {
					t.Fatal("separate XML enrollment changed work for completed nodes")
				}
			})
		}
	}
}

// Exercise every executed debit of the same ticket, including the final
// check after both removals. A failed operation must be reusable at once.
func TestNativeParsingBudget(t *testing.T) {
	q, p, s := parseProbe(t, 8)
	if err := p.parse(nil, func() error {
		parseRunValues(t, q, p, s[3], 4, 8, 6, 9)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	old := q.order()
	table, d := *q.table, p.parent.retained
	topology := snapshotOrder(d)
	a, b := q.makeNode(5, s[3], "2"), q.makeNode(6, s[3], "7")
	late := errors.New("bad member")
	replay := func(p *parseTicket, a, b *nativeChild, limit uint64, trace *[]uint64) error {
		w := p.h.work
		w.hashTrace = trace
		w.hashLimit = limit
		defer w.beginHashWork()()
		w.hashUsed = 1 // Reserve zero for the default limit. Exercise the first debit too.
		return p.parse(nil, func() error {
			if err := p.nodeInsert(a, nil, false, true, nil); err != nil {
				return err
			}
			if err := p.nodeInsert(b, nil, false, true, nil); err != nil {
				return err
			}
			if err := p.annotate(s[3], 2, &meta{name: "tag"}, nil); err != nil {
				return err
			}
			return late
		})
	}
	// Use an independently built successful run to obtain the debit list.
	var trace []uint64
	// Measure in a separate frame with identical starting membership.
	other := newProducerProbe(t, q.parent.node.schema, 8)
	ticket := newParseTicket(other, other.parent)
	if err := ticket.parse(nil, func() error {
		parseRunValues(t, other, ticket, s[3], 4, 8, 6, 9)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := replay(ticket, other.makeNode(5, s[3], "2"), other.makeNode(6, s[3], "7"), 0, &trace); !errors.Is(err, late) || len(trace) < 100 || len(old[0].meta) != 0 || len(other.parent.first.node.meta) != 1 {
		t.Fatalf("unreached cleanup: %v", err)
	}
	for i, cost := range trace {
		if cost <= 1 {
			t.Fatal("invalid checkpoint")
		}
		err := replay(p, a, b, cost-1, nil)
		if !errors.Is(err, yang.ErrBudget) || !errors.Is(err, p.h.work.hashErr) || table != *p.table || p.parent.retained != d || topology != snapshotOrder(d) ||
			!slices.Equal(old, q.order()) || a.parent != nil || b.parent != nil || len(old[0].meta) != 0 || p.undo != nil || p.undoParse != nil {
			t.Fatalf("debit %d of %d: rollback at %d: %v", i, len(trace), cost, err)
		}
	}
	t.Logf("%d checkpoints including forward cleanup", len(trace))
}

func TestNativeParsingEnrollment(t *testing.T) {
	for _, tc := range []string{"leaf", "aliased", "unrelated", "opaque", "swapped"} {
		t.Run(tc, func(t *testing.T) {
			q, p, s := parseProbe(t, 6)
			switch tc {
			case "leaf":
				p.parent = q.makeNode(1, s[0], "P")
			case "opaque":
				p.parent = q.makeNode(1, nil, "")
			case "unrelated":
				p.table = &nativeTable{owner: p.h}
			default:
				list := q.add(1, s[5], "A")
				nativeModelLink(list, q.makeNode(2, s[5].Keys[0], "A"))
				p.parent, p.outer = list, q.table
				if tc == "swapped" {
					p.outer = &nativeTable{owner: p.h}
				}
			}
			called := false
			err := p.parse(parseReader(func() error { called = true; return io.EOF }), func() error { return nil })
			if !errors.Is(err, errInProgress) || called {
				t.Fatalf("invalid destination enrolled: reader %t err %v", called, err)
			}
		})
	}
}

func TestNativeParsingMemberCleanup(t *testing.T) {
	for _, tc := range []string{"conversion", "lexer", "completed", "xml", "retired"} {
		t.Run(tc, func(t *testing.T) {
			q, p, s := parseProbe(t, 5)
			bad := errors.New("bad member")
			var first, second *nativeChild
			subtree := &nativeTable{owner: q.h, present: true}
			err := p.parse(nil, func() error {
				if tc == "retired" {
					x := q.makeNode(1, nil, "")
					if err := p.nodeInsert(x, nil, true, true, subtree); err != nil {
						return err
					}
					if err := p.nodeInsert(q.makeNode(2, s[0], "P"), nil, true, true, nil); err != nil {
						return err
					}
					if err := p.annotate(s[0], 1, &meta{name: "tag"}, x); err != nil {
						return err
					}
					return bad
				}
				prefix := q.makeNode(1, s[0], "P")
				first, second = q.makeNode(2, s[3], "4"), q.makeNode(3, s[3], "8")
				for _, x := range []*nativeChild{prefix, first, second} {
					jsonEnd := tc != "xml" && (x == prefix || tc == "completed" && x == second)
					if err := p.nodeInsert(x, nil, false, jsonEnd, nil); err != nil {
						return err
					}
					if tc == "xml" {
						if err := p.xmlClose(nil); err != nil {
							return err
						}
					}
				}
				return bad
			})
			if !errors.Is(err, bad) {
				t.Fatal(err)
			}
			if tc == "retired" && subtree.present {
				t.Fatal("retained resolved placeholder table")
			}
			if tc == "xml" || tc == "retired" {
				if q.parent.first != nil {
					t.Fatal("unreleased parsed member")
				}
			} else if q.parent.first != first || first.next != nil || second.parent != nil {
				t.Fatal("current JSON node survived failure")
			}
		})
	}
}

func TestNativeParsingXMLDisposition(t *testing.T) {
	for _, stage := range []string{"helper", "advance", "next-element", "budget"} {
		t.Run(stage, func(t *testing.T) {
			q, p, _ := parseProbe(t, 2)
			first, current := q.makeNode(1, nil, ""), q.makeNode(2, nil, "")
			prior := &nativeTable{owner: q.h, present: true}
			subtree := &nativeTable{owner: q.h, present: true}
			bad := errors.New("XML failure")
			err := p.parse(nil, func() error {
				if err := p.nodeInsert(first, nil, false, false, prior); err != nil {
					return err
				}
				if err := p.xmlClose(nil); err != nil {
					return err
				}
				if err := p.nodeInsert(current, nil, false, false, subtree); err != nil {
					return err
				}
				if p.parsed == nil || p.parsed.child != first || p.current.child != current {
					t.Fatal("premature XML enrollment")
				}
				switch stage {
				case "helper":
					return bad
				case "advance":
					return p.xmlClose(bad)
				case "budget":
					p.h.work.hashLimit = p.h.work.hashUsed
				}
				if err := p.xmlClose(nil); err != nil {
					return err
				}
				return bad
			})
			if p.parsed != nil || p.current.child != nil || p.subtrees != nil || p.opaque != nil || first.parent != nil {
				t.Fatal("retained XML cleanup state")
			}
			if stage == "budget" {
				if !errors.Is(err, yang.ErrBudget) || !prior.present || !subtree.present || q.parent.first != nil || current.parent != nil {
					t.Fatalf("XML enrollment rollback: %v", err)
				}
				return
			}
			if !errors.Is(err, bad) || prior.present || subtree.present != (stage == "advance") {
				t.Fatalf("wrong XML subtree disposal: %v", err)
			}
			if stage == "advance" {
				if !slices.Equal(q.order(), []*Node{current.node}) {
					t.Fatal("lost closed XML node")
				}
			} else if q.parent.first != nil || current.parent != nil {
				t.Fatal("unreleased XML node")
			}
		})
	}
}

func TestNativeParsingSeparator(t *testing.T) {
	for _, forward := range []bool{false, true} {
		for _, missing := range []bool{false, true} {
			q, p, s := parseProbe(t, 6)
			if err := p.parse(nil, func() error {
				var holder *nativeChild
				if forward {
					holder = q.makeNode(1, nil, "")
					if err := p.nodeInsert(holder, nil, true, true, nil); err != nil {
						return err
					}
				}
				for _, x := range []*nativeChild{q.makeNode(2, s[3], "2"), q.makeNode(3, nil, "")} {
					if err := p.nodeInsert(x, nil, true, true, nil); err != nil {
						return err
					}
				}
				if !missing {
					if err := p.nodeInsert(q.makeNode(4, s[3], "4"), nil, true, true, nil); err != nil {
						return err
					}
				}
				err := p.annotate(s[3], 2, &meta{name: "tag"}, holder)
				var ordinary *opError
				if missing || !forward {
					if !errors.As(err, &ordinary) {
						t.Fatalf("backward or missing target accepted: %v", err)
					}
					return nil
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestNativeParsingSubtreeAlias(t *testing.T) {
	q, p, s := parseProbe(t, 3)
	table := &nativeTable{owner: q.h}
	err := p.parse(nil, func() error {
		if err := p.nodeInsert(q.makeNode(1, s[0], "P"), nil, true, true, table); err != nil {
			return err
		}
		return p.nodeInsert(q.makeNode(2, s[1], "Q"), nil, true, true, table)
	})
	if !errors.Is(err, errInProgress) || q.parent.first != nil {
		t.Fatalf("shared subtree table: %v", err)
	}
}
