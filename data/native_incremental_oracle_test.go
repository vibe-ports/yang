// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func incrementalRequest(t *testing.T, name string) string {
	t.Helper()
	//nolint:gosec // Fixed names in the incremental comparison inventory.
	b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "incremental", name+".calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Give both peers the same internally consistent lie. Neither peer can
// stand in for the independent expectation from the previous snapshot.
func TestNativeIncrementalCorruption(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"verdict", "root 1 c\nroot 2 c\nterm 3 2 p P\nequal 1 2 1\n"},
		{"instance", "root 1 c\nterm 2 1 ll a\nterm 3 1 ll b\nread-instance 2 3 1\n"},
		{"value", "root 1 c\nterm 2 1 ll a\nterm 3 1 ll b\nread-value 2 2 1 b\n"},
		{"callback", "root 1 c\nlist 2 1 i key\ndup 3 1 0 1\nequal 1 3 1\n"},
	} {
		for _, events := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/events=%t", tc.name, events), func(t *testing.T) {
				a := nativeDriverReplay(t, tc.script, "", events)
				b := nativeDriverReplayPath(t, tc.script, "", events, nativeComparisonDriver())
				if err := nativeG2CompareEvidence(tc.script, a, b); err != nil {
					t.Fatal(err)
				}
				if tc.name == "callback" {
					removed := false
					for i, r := range a {
						if r.Event == "read.compare" && r.raw["options"] == float64(0) {
							a = append(a[:i], a[i+1:]...)
							removed = true
							break
						}
					}
					if !removed {
						t.Fatal("missing nested comparison control")
					}
				} else {
					corrupt := func(rows []nativeDriverResult) []nativeDriverResult {
						return nativeG2CloneRows(t, rows, func(r map[string]any) {
							if r["operation"] != float64(4) || r["rc"] == nil {
								return
							}
							if tc.name == "verdict" {
								r["rc"] = float64(0)
								return
							}
							r["rc"] = float64(5)
							for _, k := range []string{"winner", "winner_script", "current_parent", "parent_script", "next_generation", "next_script"} {
								if r[k] != nil {
									r[k] = float64(0)
								}
							}
						})
					}
					a, b = corrupt(a), corrupt(b)
				}
				if err := nativeG2CompareEvidence(tc.script, a, b); err == nil {
					t.Fatal("accepted incorrect comparison evidence")
				}
			})
		}
	}
}

func TestNativeIncrementalLive(t *testing.T) {
	for _, name := range []string{"changed", "foreign", "nested", "options", "remote", "typed"} {
		script := incrementalRequest(t, name)
		for _, events := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/events=%t", name, events), func(t *testing.T) {
				a := nativeDriverReplay(t, script, "", events)
				b := nativeDriverReplayPath(t, script, "", events, nativeComparisonDriver())
				if err := nativeG2CompareEvidence(script, a, b); err != nil {
					t.Fatal(err)
				}
				for _, rows := range [][]nativeDriverResult{a, b} {
					var outcomes []nativeStatus
					for _, row := range rows {
						if row.Event == "read.equal" || row.Event == "read.selection.instance" || row.Event == "read.selection.value" {
							outcomes = append(outcomes, row.RC)
						}
						if name == "nested" && row.Event == "read.selection.instance" {
							h := 4
							if row.Operation == 11 {
								h = 5
							}
							for _, before := range rows {
								if before.Operation == row.Operation-1 && before.raw["bindings"] != nil {
									if nativeCandidateNodes(before)[h]["generation"] != row.raw["winner"] {
										t.Fatal("wrong equal-key winner")
									}
								}
							}
						}
					}
					want := map[string][]nativeStatus{
						"changed": {0, 0, 11, 11, 11, 0, 0, 11, 0, 11, 0},
						"foreign": {11, 0, 11, 0, 5, 0, 5, 5, 0, 0, 0, 0, 5, 5},
						"nested":  {0, 0, 0, 0, 11, 11, 11, 11, 11, 0},
						"options": {0, 11, 11, 0, 11, 0, 0, 11},
						"remote":  {11, 0, 0, 0, 11, 0, 0, 11},
						"typed":   {0, 5, 5, 5, 0, 5, 0, 0, 0, 0, 7, 0, 7},
					}[name]
					if !slices.Equal(outcomes, want) {
						t.Fatalf("outcomes %v, want %v", outcomes, want)
					}
				}
			})
		}
	}
}
