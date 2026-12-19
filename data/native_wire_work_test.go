// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"fmt"
	"strings"
	"testing"
)

// Run unchanged against the pinned main and the candidate. Each sibling
// repeats the same keys, alternating narrow objects with a wide first item.
func TestNativeWireWork(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		var small float64
		for _, n := range []int{64, 256} {
			var wire strings.Builder
			wire.WriteString(`{"items":[{"first":0`)
			for i := range n {
				k := i
				if reverse {
					k = n - 1 - i
				}
				fmt.Fprintf(&wire, `,"k%d":%d`, k, i)
			}
			wire.WriteString("}")
			wire.WriteString(strings.Repeat(`,{"prefix":null,"uri":"75726e3a6d"}`, n))
			wire.WriteString("]}\n")
			input := []byte(wire.String())
			allocations := testing.AllocsPerRun(5, func() {
				rows, err := nativeTranscriptRows(input)
				if err != nil || len(rows) != 1 {
					t.Fatalf("wire workload: %v", err)
				}
			})
			if n == 64 {
				small = allocations
			} else if allocations > small*5 {
				t.Fatalf("superlinear native decoding allocations: %g to %g", small, allocations)
			}
			t.Logf("reverse=%t siblings=%d bytes=%d allocations=%.0f", reverse, n, len(input), allocations)
		}
	}
}
