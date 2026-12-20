// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vibe-ports/yang"
)

// Two containers each have an unchanged, wide subtree followed by a
// variable leaf. Duplicate values and descending IDs prevent rank shortcuts.
func incrementalView(n int) nativeCursorView {
	v := nativeCursorView{h: newNativeHarness(&workCounter{visits: true}), nodes: make([]any, 2*(n+3))}
	for i, kind := range []int{1, 1, 4, 8} {
		v.schemas = append(v.schemas, nativeCursorRow{"identity": float64(i + 1), "context": float64(1), "nodetype": float64(kind), "dispatch": float64(1)})
	}
	for _, root := range []int{1, n + 4} {
		for i := 0; i < n+3; i++ {
			g := root + i
			r := nativeCursorRow{"generation": float64(g), "alive": true, "hash": float64(42), "next": float64(0)}
			s := min(i+1, 4)
			r["schema_identity"] = float64(s)
			r["nodetype"] = v.schemas[s-1].(nativeCursorRow)["nodetype"]
			switch i {
			case 0:
				r["first"] = float64(root + 1)
			case 1:
				r["first"] = float64(root + n + 2)
				r["next"] = float64(root + 2)
			case 2:
				r["value"] = "61"
			default:
				r["value"] = "61616161"
				if i > 3 {
					r["next"] = float64(g - 1)
				}
			}
			v.nodes[g-1] = r
		}
	}
	return v
}

func compareIncremental(v nativeCursorView, m *nativeMemo) (bool, error) {
	var result bool
	err := m.touch(v, func(c *nativeComparison) error {
		var err error
		result, err = c.single(1, 1+len(v.nodes)/2, compareFull)
		return err
	})
	return result && err == nil, err
}

// cd815228 rebuilt this index for every equality after validating the
// snapshot. Count those visits separately from new comparison work.
func mainIncrementalRegistry(nodes []any) map[float64]nativeCursorRow {
	registry := map[float64]nativeCursorRow{}
	for _, item := range nodes {
		n := item.(nativeCursorRow)
		g, ok := n["generation"].(float64)
		if !ok || g == 0 || registry[g] != nil {
			return nil
		}
		registry[g] = n
	}
	return registry
}

func TestNativeIncrementalWork(t *testing.T) {
	for _, n := range []int{64, 256, 1024} {
		v := incrementalView(n)
		var memo nativeMemo
		check := func(want bool) {
			got, err := compareIncremental(v, &memo)
			if err != nil || got != want {
				t.Fatalf("n=%d got=%t want=%t err=%v", n, got, want, err)
			}
		}
		mainAllocs := testing.AllocsPerRun(5, func() {
			if len(mainIncrementalRegistry(v.nodes)) != len(v.nodes) {
				t.Fatal("baseline registry")
			}
		})
		check(true)
		cold := v.h.work.Load()
		if memo.pairs != n+3 || cold > int64(55*n+180) {
			t.Fatalf("cold pairs=%d visits=%d", memo.pairs, cold)
		}
		check(true)
		warm := v.h.work.Load() - cold
		if warm > 25 || memo.hits != 1 {
			t.Fatalf("no root reuse hits=%d work=%d", memo.hits, warm)
		}
		allocs := testing.AllocsPerRun(5, func() { check(true) })
		if allocs > 1 || allocs >= mainAllocs {
			t.Fatalf("warm allocations %v vs %v", allocs, mainAllocs)
		}
		root := n + 4
		v.nodes[root+1].(nativeCursorRow)["value"] = "62"
		before, pairs, hits := v.h.work.Load(), memo.pairs, memo.hits
		if err := memo.invalidate(v, 2, []int{root + 2, root}); err != nil {
			t.Fatal(err)
		}
		check(false)
		changed := v.h.work.Load() - before
		if changed > 125 || memo.pairs-pairs != 2 || memo.hits != hits+1 {
			t.Fatalf("changed visits=%d recomputed=%d hits=%d", changed, memo.pairs-pairs, memo.hits-hits)
		}
		t.Logf("n=%d main registry visits=%d allocs=%.0f head cold=%d warm=%d allocs=%.0f changed=%d", n, len(v.nodes), mainAllocs, cold, warm, allocs, changed)
	}
}

func TestNativeIncrementalRollback(t *testing.T) {
	v := incrementalView(4)
	var memo nativeMemo
	if ok, err := compareIncremental(v, &memo); !ok || err != nil {
		t.Fatal(ok, err)
	}
	before := memo
	// Force a late refusal after the first page was copied.
	trial := incrementalView(4)
	var sample nativeMemo
	if err := sample.invalidate(trial, 2, []int{10, 65535}); err != nil {
		t.Fatal(err)
	}
	v.h.work.hashLimit = v.h.work.hashUsed + trial.h.work.hashUsed - 1
	if err := memo.invalidate(v, 2, []int{10, 65535}); !errors.Is(err, yang.ErrBudget) || before != memo || v.h.active {
		t.Fatalf("dirty rollback: %v", err)
	}
	if ok, err := compareIncremental(v, &memo); ok || !errors.Is(err, yang.ErrBudget) {
		t.Fatal("lost budget failure", err)
	}
	v.h.work = &workCounter{visits: true}
	if err := memo.invalidate(v, 2, []int{10, 8}); err != nil {
		t.Fatal(err)
	}
	before = memo
	v.h.work.hashLimit = v.h.work.hashUsed + 100
	if ok, err := compareIncremental(v, &memo); ok || !errors.Is(err, yang.ErrBudget) || memo != before || v.h.active {
		t.Fatal("comparison rollback", ok, err)
	}
	v.h.work = &workCounter{visits: true}
	if ok, err := compareIncremental(v, &memo); !ok || err != nil {
		t.Fatal(ok, err)
	}
	before = memo
	ctx, cancel := context.WithCancel(context.Background())
	v.h.ctx = ctx
	cancel()
	if ok, err := compareIncremental(v, &memo); ok || !errors.Is(err, context.Canceled) || memo != before {
		t.Fatal("cancelled memo hit", ok, err)
	}
	// Equal has no quota and performs no polls, even on a cold miss.
	v.h.unmeteredEqual = true
	v.h.work = &workCounter{hashLimit: 1}
	var public nativeMemo
	if ok, err := compareIncremental(v, &public); !ok || err != nil || v.h.work.hashUsed != 0 {
		t.Fatal("unmetered Equal", ok, err)
	}
}

func TestNativeIncrementalEarlyMismatch(t *testing.T) {
	v := incrementalView(64)
	// The first child differs at its first byte. Do not fetch the malformed
	// suffix or charge for the remaining value.
	v.nodes[66].(nativeCursorRow)["value"] = "62" + strings.Repeat("61", 1<<16)
	v.nodes[65] = nil
	var m nativeMemo
	if ok, err := compareIncremental(v, &m); ok || err != nil || m.pairs != 3 || v.h.work.Load() > 100 {
		t.Fatal(ok, err, m.pairs, v.h.work.Load())
	}
}

func TestNativeIncrementalCancellation(t *testing.T) {
	v := incrementalView(4)
	var m nativeMemo
	if ok, err := compareIncremental(v, &m); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for stop := 1; stop <= int(v.h.work.Load()); stop++ {
		view := incrementalView(4)
		view.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop}
		var trial nativeMemo
		if ok, err := compareIncremental(view, &trial); ok || !errors.Is(err, context.Canceled) || trial != (nativeMemo{}) || view.h.active {
			t.Fatalf("stop %d returned %t error %v", stop, ok, err)
		}
	}
	// NULL start must short circuit even for invalid typed input. Both
	// boundary polls still apply. The snapshot is intentionally absent.
	row := nativeCursorRow{"event": "read.selection.value", "target_generation": float64(1), "value": "ff"}
	for stop := 1; stop <= 3; stop++ {
		view := nativeCursorView{h: newNativeHarness(&workCounter{})}
		view.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop}
		var trial nativeMemo
		err := trial.touch(view, func(c *nativeComparison) error {
			g, rc, err := c.selection(row)
			if g != 0 || rc != nativeNotFound {
				t.Fatalf("null entry %d/%d", g, rc)
			}
			return err
		})
		if (stop <= 2 && !errors.Is(err, context.Canceled)) || (stop == 3 && err != nil) {
			t.Fatalf("null stop %d error %v", stop, err)
		}
	}
}
