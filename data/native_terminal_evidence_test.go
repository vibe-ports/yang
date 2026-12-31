// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNativeTerminalSnapshotEvidence(t *testing.T) {
	for _, tc := range []struct{ name, terminal string }{
		{"merge2-before", "boundary.merge2-driver-safe-prefix"},
		{"merge2-defined", "boundary.merge2-driver-safe-prefix"},
		{"merge2-successor", "boundary.merge2-driver-safe-prefix"},
		{"merge2-unsorted", "boundary.merge2-driver-safe-prefix"},
		{"find-next-watchdog", "boundary.watchdog.find-next-cycle"},
		{"free-slot-cap", "boundary.primitive-free-slot-cap"},
		{"dead-occurrence", "boundary.tombstoned-semantic-probe"},
		{"lifetime/retained-links", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", tc.name+".calls"))
			if err != nil {
				t.Fatal(err)
			}
			// The Go completion contract takes a script ending at its expected stop.
			// Later, deliberately unreachable requests are not completed operations.
			script := string(b)
			stop := map[string]int{"merge2-before": 11, "merge2-defined": 12, "merge2-successor": 13, "merge2-unsorted": 12,
				"find-next-watchdog": 4, "free-slot-cap": 13, "dead-occurrence": 5, "lifetime/retained-links": 13}[tc.name]
			script = nativeTerminalPrefix(script, stop)
			left := nativeDriverReplayPath(t, script, tc.terminal, false, os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"))
			right := nativeDriverReplayPath(t, script, tc.terminal, false, nativeComparisonDriver())
			compare := func(t *testing.T, a, b []nativeDriverResult) bool {
				t.Helper()
				x, err := nativeReplayCommandEvidence(script, a, tc.terminal)
				if err != nil {
					t.Fatal(err)
				}
				y, err := nativeReplayCommandEvidence(script, b, tc.terminal)
				if err != nil {
					t.Fatal(err)
				}
				return reflect.DeepEqual(x.projection, y.projection)
			}
			t.Run("coverage", func(t *testing.T) {
				if !compare(t, left, right) {
					t.Fatal("accepted control differs")
				}
			})
			for _, side := range []string{"instrumented", "unmodified"} {
				for _, field := range []string{"rc", "diagnostic", "value"} {
					t.Run(side+"/"+field, func(t *testing.T) {
						source := left
						if side == "unmodified" {
							source = right
						}
						changed := false
						mutant := nativeG2CloneRows(t, source, func(r map[string]any) {
							if r["operation"] != float64(left[len(left)-1].Operation) {
								return
							}
							changed = true
							switch field {
							case "rc":
								r["rc"] = float64(7)
							case "diagnostic":
								r["diagnostics"] = append(r["diagnostics"].([]any), map[string]any{"code": float64(7), "context_generation": float64(1), "msg": hex.EncodeToString([]byte("terminal diagnostic")), "path": hex.EncodeToString([]byte("/m:c")), "apptag": hex.EncodeToString([]byte("terminal"))})
							case "value":
								for _, item := range r["nodes"].([]any) {
									n := item.(map[string]any)
									if n["alive"] == true && n["value"] != nil {
										n["value"] = hex.EncodeToString([]byte("terminal changed"))
										return
									}
								}
								t.Fatal("no live terminal value")
							}
						})
						if !changed {
							t.Fatal("did not reach terminal snapshot")
						}
						a, b := mutant, right
						if side == "unmodified" {
							a, b = left, mutant
						}
						if tc.terminal == "boundary.merge2-driver-safe-prefix" {
							if _, err := nativeReplayCommandEvidence(script, mutant, tc.terminal); err == nil {
								t.Fatal("accepted invalid pre-entry snapshot")
							}
							return
						}
						if compare(t, a, b) {
							t.Fatal("accepted changed terminal snapshot")
						}
					})
				}
			}
		})
	}
}

func nativeTerminalPrefix(script string, stop int) string {
	var lines []string
	commands := 0
	for _, line := range strings.Split(script, "\n") {
		lines = append(lines, line)
		fields := strings.Fields(line)
		if len(fields) > 0 && !strings.HasPrefix(fields[0], "#") {
			commands++
		}
		if commands == stop {
			break
		}
	}
	return strings.Join(lines, "\n") + "\n"
}

func TestNativeTerminalPythonEvidence(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	if os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER") == "" {
		t.Skip("set native drivers")
	}
	cmd := exec.Command("python3", filepath.Join("..", "conformance", "oracle", "native_registration", "terminal_evidence_test.py"))
	out, err := nativeCommandOutput(cmd)
	if err != nil {
		t.Fatalf("terminal evidence controls: %v\n%s", err, out)
	}
	t.Log(string(out))
}

// A fresh table and fresh occurrence IDs must not disappear during comparison.
func TestNativeTerminalTableContinuity(t *testing.T) {
	for _, tc := range []struct {
		name, terminal string
		stop           int
	}{
		{"merge2-before", "boundary.merge2-driver-safe-prefix", 11},
		{"merge2-defined", "boundary.merge2-driver-safe-prefix", 12},
		{"merge2-successor", "boundary.merge2-driver-safe-prefix", 13},
		{"merge2-unsorted", "boundary.merge2-driver-safe-prefix", 12},
		{"find-next-watchdog", "boundary.watchdog.find-next-cycle", 4},
		{"free-slot-cap", "boundary.primitive-free-slot-cap", 13},
		{"dead-occurrence", "boundary.tombstoned-semantic-probe", 5},
		{"lifetime/retained-links", "", 13},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", tc.name+".calls"))
			if err != nil {
				t.Fatal(err)
			}
			script := nativeTerminalPrefix(string(source), tc.stop)
			if !strings.Contains(script, "new 8 ") {
				script = "new 8 0\ninsert 4000 7 0\n" + script
			}
			peers := [][]nativeDriverResult{
				nativeDriverReplayPath(t, script, tc.terminal, false, os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")),
				nativeDriverReplayPath(t, script, tc.terminal, false, nativeComparisonDriver()),
			}
			a, err := nativeReplayCommandEvidence(script, peers[0], tc.terminal)
			if err != nil {
				t.Fatal(err)
			}
			b, err := nativeReplayCommandEvidence(script, peers[1], tc.terminal)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(a.projection, b.projection) {
				t.Fatal("accepted control differs")
			}
			for side, rows := range peers {
				t.Run([]string{"instrumented", "unmodified"}[side], func(t *testing.T) {
					changed := false
					mutant := nativeG2CloneRows(t, rows, func(row map[string]any) {
						if row["operation"] != float64(rows[len(rows)-1].Operation) {
							return
						}
						changed = true
						table := row["table"].(map[string]any)
						oldID := table["identity"]
						newID := row["table_count"].(float64) + 1
						entries := row["tables"].([]any)
						for _, item := range entries {
							entry := item.(map[string]any)
							if entry["identity"] == oldID {
								entry["alive"] = false
								delete(entry, "storage")
							}
						}
						table["identity"] = newID
						for i, item := range table["chains"].([]any) {
							item.(map[string]any)["occurrence"] = float64(100000 + i)
						}
						entry := map[string]any{"identity": newID, "alive": true}
						if tc.terminal == "boundary.retained-dangling-links" {
							entry["storage"] = table
						}
						row["tables"] = append(entries, entry)
						row["table_count"] = newID
					})
					if !changed {
						t.Fatal("did not reach terminal table")
					}
					if _, err := nativeReplayCommandEvidence(script, mutant, tc.terminal); err == nil {
						t.Fatal("accepted terminal table replacement")
					}
				})
			}
		})
	}
}
