// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"math/bits"
	"testing"

	"github.com/vibe-ports/yang"
)

// Descending allocation order and duplicate names expose a rank or handle
// scan on every advance. The detached head's prev is the tail.
func cursorWorkView(n int) nativeCursorView {
	nodes := make([]any, n)
	for g := 1; g <= n; g++ {
		nodes[g-1] = nativeCursorRow{"alive": true, "generation": float64(g), "opaque_name": "61",
			"next": float64(g - 1), "prev": float64(g%n + 1)}
	}
	return nativeCursorView{h: newNativeHarness(&workCounter{visits: true}), nodes: nodes}
}

func TestNativeCursorWork(t *testing.T) {
	for _, n := range []int{64, 256, 1024} {
		v := cursorWorkView(n)
		start := nativeCursor{selection: 1, current: n}
		walk := func() {
			c := start
			for i := n; i > 0; i-- {
				next, from, visits, err := c.step(v, "next")
				if err != nil || next.current != i-1 || from != i || visits != 1 {
					t.Fatalf("step %d: %+v from %d visits %d err %v", i, next, from, visits, err)
				}
				c = next
			}
		}
		walk()
		if got := v.h.work.Load(); got != int64(3*n-1) || v.h.work.hashUsed != uint64(got) { //nolint:gosec // positive counts
			t.Fatalf("n=%d walk visits=%d work=%d", n, got, v.h.work.hashUsed)
		}
		allocs := testing.AllocsPerRun(5, walk)
		if allocs != 0 {
			t.Fatalf("walk allocations: %v", allocs)
		}
		v.h = newNativeHarness(&workCounter{visits: true})
		g, err := v.opaque(n, "62")
		if err != nil || g != 0 || v.h.work.Load() != int64(2*n+1) || v.h.work.hashUsed != uint64(3*n+1) { //nolint:gosec // fixed test sizes
			t.Fatalf("opaque miss=%d error=%v visits=%d work=%d", g, err, v.h.work.Load(), v.h.work.hashUsed)
		}
		t.Logf("n=%d walk=%d allocations=%.0f opaque miss visits=%d charges=%d", n, 3*n-1, allocs, v.h.work.Load(), v.h.work.hashUsed)
	}
}

// A full-hash collision at the end of one bucket. The first n-1 records
// have the right bucket and node but the wrong full hash.
func TestNativeCursorBucketWork(t *testing.T) {
	for _, n := range []int{64, 256, 1024} {
		v := cursorWorkView(1)
		v.nodes[0].(nativeCursorRow)["schema_identity"] = float64(1)
		v.schemas = []any{nativeCursorRow{"identity": float64(1), "module": "6d", "name": "6c6c", "context": float64(1)}}
		records := make([]any, n)
		for i := range records {
			hash := float64(2078629038 + 2048)
			if i == n-1 {
				hash = 2078629038
			}
			records[i] = nativeCursorRow{"bucket": float64(2078629038 & 2047), "generation": float64(1), "hash": hash}
		}
		table := nativeCursorRow{"size": float64(2048), "chains": records}
		lookup := func() {
			g, err := v.indexed(table, 1)
			if err != nil || g != 1 {
				t.Fatalf("bucket winner=%d err=%v", g, err)
			}
		}
		lookup()
		want := int64(n + bits.Len(uint(n)) + 7)
		if got := v.h.work.Load(); got != want {
			t.Fatalf("n=%d got %d probes, want %d", n, got, want)
		}
		if allocs := testing.AllocsPerRun(5, lookup); allocs != 0 {
			t.Fatalf("lookup allocations: %v", allocs)
		}
		t.Logf("records=%d visits=%d allocations=0", n, want)
	}
}

func TestNativeCursorBudget(t *testing.T) {
	v := cursorWorkView(64)
	start := nativeCursor{selection: 1, current: 1}
	for limit := uint64(1); limit <= 67; limit++ {
		v.h = newNativeHarness(&workCounter{hashLimit: limit})
		result, _, visits, err := start.step(v, "first")
		if limit == 67 {
			if err != nil || result.current != 64 || visits != 64 {
				t.Fatalf("exact rewind: %+v visits=%d err=%v", result, visits, err)
			}
		} else if !errors.Is(err, yang.ErrBudget) || result != start || v.h.work.hashUsed != limit {
			t.Fatalf("limit %d: %+v err=%v work=%d", limit, result, err, v.h.work.hashUsed)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	v.h = newNativeHarness(&workCounter{})
	v.h.ctx = ctx
	for _, c := range []nativeCursor{start, {selection: 1}} {
		got, _, _, err := c.step(v, "next")
		if !errors.Is(err, context.Canceled) || got != c || v.h.work.hashUsed != 0 {
			t.Fatalf("cancelled step: %+v err=%v", got, err)
		}
	}
	v = cursorWorkView(4097)
	got, _, _, err := start.step(v, "first")
	if !errors.Is(err, yang.ErrBudget) || got != start {
		t.Fatalf("overlong rewind: %+v err=%v", got, err)
	}
}

func TestNativeCursorNullBudget(t *testing.T) {
	v := nativeCursorView{h: newNativeHarness(&workCounter{hashLimit: 1})}
	// A NULL start needs neither a parent nor a target hash.
	if g, err := v.selectSchema(0, 1); g != 0 || err != nil || v.h.work.hashUsed != 1 {
		t.Fatalf("null selection: g=%d err=%v work=%d", g, err, v.h.work.hashUsed)
	}
	if _, err := v.selectSchema(0, 1); !errors.Is(err, yang.ErrBudget) {
		t.Fatalf("null selection bypassed allowance: %v", err)
	}
}
