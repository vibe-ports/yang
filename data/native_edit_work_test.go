// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// Use the unchanged G4 selector from main as a paired baseline on the
// identical index. Measure construction, cursor reuse and ordering separately.
func TestNativeEditWork(t *testing.T) {
	for _, duplicates := range []bool{false, true} {
		for _, n := range []int{16, 64, 256} {
			f := edits(t)
			var input strings.Builder
			for i := n; i > 0; i-- {
				if duplicates {
					input.WriteString(" ua")
				} else {
					fmt.Fprintf(&input, " u%03d", i)
				}
			}
			p := f.data(input.String())
			x := p.first
			w := f.h.work
			measure := func(label string, fn func() error) {
				v, c := w.Load(), w.hashUsed
				f.must(fn())
				visits, cost := w.Load()-v, w.hashUsed-c
				allocations := testing.AllocsPerRun(3, func() { f.must(fn()) })
				t.Logf("duplicates=%t n=%d %s visits=%d units=%d allocations=%.0f", duplicates, n, label, visits, cost, allocations)
				if visits == 0 || cost == 0 || allocations > float64(10*n+20) {
					t.Fatal("work accounting", label)
				}
				switch label {
				case "main", "cached":
					if visits > 32 || label == "main" && allocations > 0 {
						t.Fatal("repeated scan", label)
					}
				case "set":
					if duplicates && visits < int64(n*n/2) || visits > int64(4*n*n+64*n) {
						t.Fatal("unpaid re-find", visits)
					}
				case "run":
					if visits < int64(n) || visits > int64(n+32) {
						t.Fatal("run traversal", visits)
					}
				}
			}
			measure("main", func() error {
				hit, err := f.selectSchema(&p.binding.table, p, x.node.schema, f.bindings)
				if hit != x {
					t.Fatal("selector", err)
				}
				return err
			})
			measure("set", func() error {
				var cache editCache
				return f.apply(func() error {
					hit, err := f.consume(&cache, x)
					if hit != x {
						t.Fatal("first", err)
					}
					return err
				})
			})
			var cache editCache
			f.must(f.apply(func() error { _, err := f.consume(&cache, x); return err }))
			measure("cached", func() error {
				return f.apply(func() error {
					hit, err := f.consume(&cache, x)
					if (hit != nil) != duplicates {
						t.Fatal("reuse", err)
					}
					return err
				})
			})
			if n <= 64 {
				measure("run", func() error {
					var runs *editRun
					r, err := f.order(x, x.node.schema, &runs)
					if r == nil || r.count != n {
						t.Fatal("run", err)
					}
					return err
				})
			}
		}
	}
}

// Compare complete edit bodies against G6 recursive duplication. All five
// bodies start from the same trees and pay for the same outer undo frame.
func TestNativeEditActionWork(t *testing.T) {
	for _, duplicates := range []bool{false, true} {
		for _, n := range []int{8, 24} {
			f := edits(t)
			var input strings.Builder
			for i := n; i > 0; i-- {
				if duplicates {
					input.WriteString(" ua")
				} else {
					fmt.Fprintf(&input, " u%03d", i)
				}
			}
			src, dst := f.data(input.String()), f.data("")
			f.must(f.apply(func() error {
				if err := f.annotate(src, editNote{explicit: true, op: diffCreate}); err != nil {
					return err
				}
				return f.nestedAnchors(src)
			}))
			w := f.h.work
			stop := fmt.Errorf("end of measurement")
			var base int64
			var units uint64
			var alloc float64
			for _, action := range []string{"main-copy", "merge", "apply", "generate", "reverse"} {
				run := func() {
					err := f.apply(func() error {
						switch action {
						case "main-copy":
							d, rc, err := f.copyOne(src, src.binding.ctx, dupRecursive, nil, 0)
							if err != nil || rc != nativeOK || d == nil {
								t.Fatal(rc, err)
							}
						case "merge":
							f.must(f.merge(dst, src))
						case "apply":
							f.must(f.applyChildren(dst, src, diffCreate, nil))
						case "generate":
							var root *nativeChild
							f.must(f.generateLevel(&root, dst, src))
							if root == nil {
								t.Fatal("empty result")
							}
						case "reverse":
							d, err := f.copy(src, dupRecursive)
							f.must(err)
							f.must(f.reverseLevel(src, d, diffNone))
						}
						return stop
					})
					if !errors.Is(err, stop) || dst.first != nil {
						t.Fatal("bad measurement", err)
					}
				}
				v, u := w.Load(), w.hashUsed
				run()
				visits, cost := w.Load()-v, w.hashUsed-u
				allocations := testing.AllocsPerRun(3, run)
				t.Logf("duplicates=%t n=%d %s visits=%d units=%d allocations=%.0f", duplicates, n, action, visits, cost, allocations)
				if action == "main-copy" {
					base, units, alloc = visits, cost, allocations
				}
				if visits < int64(n) || visits > 12*base || cost < 1 || cost > 12*units || allocations > 12*alloc {
					t.Fatal("edit work outside bounds")
				}
			}
		}
	}
}
