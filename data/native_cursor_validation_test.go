// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/bits"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/vibe-ports/yang"
)

func TestNativeCursorContracts(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	if os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER") == "" {
		t.Skip("set native drivers")
	}
	cmd := exec.Command("python3", "../conformance/oracle/native_registration/cursor_contract_test.py")
	if out, err := nativeCommandOutput(cmd); err != nil {
		t.Fatalf("cursor contracts: %v\n%s", err, out)
	}
}

func TestNativeCursorObserver(t *testing.T) {
	const prefix = "root 1 c\nterm 2 1 p P\n"
	for _, command := range []string{"read-run", "read-schema", "read-instance", "read-value", "read-opaque"} {
		t.Run(command, func(t *testing.T) {
			script := prefix + command + " 2 2 1\n"
			a := nativeDriver(t, script)
			b := nativeG2Unmodified(t, script, a)
			bad := func(rows []nativeDriverResult) []nativeDriverResult {
				return nativeG2CloneRows(t, rows, func(r map[string]any) {
					if r["operation"] == float64(3) {
						r["request"].([]any)[3] = "32"
						if r["target_generation"] != nil {
							r["queried_parent"] = r["target_generation"]
						}
					}
				})
			}
			left, right := bad(a), bad(b)
			for _, rows := range [][]nativeDriverResult{left, right} {
				if _, err := (nativeCursor{}).observe(newNativeHarness(&workCounter{}), rows[1].raw, rows[2]); err == nil {
					t.Error("Go replay accepted explicit leaf parent")
				}
			}
			invalid := prefix + command + " 2 2 2\n"
			if err := nativeG2CompareEvidence(invalid, left, right); err == nil {
				t.Error("comparison accepted two invalid observers")
			}
			nativePreconditionRequest(t, invalid)
		})
	}
}

func TestNativeCursorIntermediate(t *testing.T) {
	const script = "root 1 c\nterm 2 1 p P\nread-schema 2 2\nread-cursor stay\n"
	left := nativeDriver(t, script)
	right := nativeG2Unmodified(t, script, left)
	for _, rows := range [][]nativeDriverResult{left, right} {
		hook := nativeG2CloneRows(t, rows[len(rows)-1:], func(r map[string]any) {
			r["event"] = "prefix.replace.before"
		})
		for _, offset := range []int{1, 2} {
			i := len(rows) - offset
			bad := append(append(rows[:i:i], hook...), rows[i:]...)
			if err := nativeCompletedReplay(script, bad, ""); err == nil {
				t.Error("Go schedule accepted impossible callback")
			}
			if _, err := nativeG2Evidence(script, bad); err == nil {
				t.Error("projection accepted impossible callback")
			}
		}
	}
}

func TestNativeCursorRetained(t *testing.T) {
	const prefix = "root 2 c\nnew 8 0\ninsert 1 7 0\ninsert 1 7 0\nread-schema 2 2\nfree 1\n"
	for _, command := range []string{"read-cursor stay", "read-run 2 2", "read-run 0 1"} {
		terminal := ""
		switch command {
		case "read-run 2 2":
			terminal = "boundary.tombstoned-semantic-probe"
		case "read-run 0 1":
			terminal = "boundary.tombstoned-handle"
		}
		t.Run(command, func(t *testing.T) {
			for _, verbose := range []bool{false, true} {
				script := prefix + command + "\n"
				left := nativeDriverReplay(t, script, terminal, verbose)
				right := nativeDriverReplayPath(t, script, terminal, verbose, nativeComparisonDriver())
				if terminal == "" {
					if err := nativeG2CompareEvidence(script, left, right); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
	for _, suffix := range []string{"\xff", "next\u00a0", "backward \r", strings.Repeat("x", 80)} {
		nativePreconditionRequest(t, prefix+"read-cursor "+suffix+"\n")
	}
}

func TestNativeCursorRefusalComparison(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	const prefix = "root 1 c\n"
	for _, mode := range []string{"--quiet", "--events"} {
		var peer []any
		for i, path := range []string{os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), nativeComparisonDriver()} {
			cmd := exec.Command(path, mode, "--read-schema") //nolint:gosec // Configured native test drivers.
			cmd.Stdin = strings.NewReader(prefix)
			output, err := nativeCommandOutput(cmd)
			if err != nil {
				t.Fatal(err)
			}
			states, err := nativeRefusalEvidence(prefix, output, output, true, i == 0, peer)
			if err != nil {
				t.Fatal(err)
			}
			if i == 0 {
				peer = states
				continue
			}
			// Remove the namespace consistently from both runs of one build.
			rows, err := nativeTranscriptRows(output)
			if err != nil {
				t.Fatal(err)
			}
			var changed bytes.Buffer
			enc := json.NewEncoder(&changed)
			for _, line := range rows {
				var r nativeDriverResult
				if err := json.Unmarshal(line, &r); err != nil {
					t.Fatal(err)
				}
				for _, module := range nativeEvidenceArray(r.raw["modules"]) {
					m := module.(map[string]any)
					if m["name"] == "6d" {
						delete(m, "namespace")
					}
				}
				if err := enc.Encode(r.raw); err != nil {
					t.Fatal(err)
				}
			}
			bad := changed.Bytes()
			if _, err := nativeRefusalEvidence(prefix, bad, bad, true, false, peer); err == nil || !strings.Contains(err.Error(), "differs across") {
				t.Fatalf("one-sided prefix change: %v", err)
			}
		}
	}
}

func TestNativeCursorObserverWork(t *testing.T) {
	// All handles alias the same parent. The first handle is deepest in
	// the sorted registry, independently of allocation order.
	for _, n := range []int{64, 256, 1024} {
		v := cursorWorkView(n)
		v.nodes[n-1].(nativeCursorRow)["nodetype"] = float64(1)
		bindings := make([]any, n)
		for i := n; i > 0; i-- {
			bindings[i-1] = nativeCursorRow{"handle": float64(i), "generation": float64(n)}
		}
		before := nativeCursorRow{"bindings": bindings}
		row := nativeCursorRow{"request": []any{"726561642d72756e", "30", "31", "31"}, "queried_parent": float64(n)}
		check := func() {
			if err := v.observer(before, row); err != nil {
				t.Fatal(err)
			}
		}
		check()
		want := uint64(bits.Len(uint(n)) + 2) //nolint:gosec // Fixed small registry sizes.
		if got := v.h.work.hashUsed; got != want {
			t.Fatalf("n=%d charges=%d want %d", n, got, want)
		}
		if allocs := testing.AllocsPerRun(5, check); allocs != 0 {
			t.Fatalf("observer allocations: %v", allocs)
		}
		v.h = newNativeHarness(&workCounter{hashLimit: want - 1})
		if err := v.observer(before, row); !errors.Is(err, yang.ErrBudget) {
			t.Fatalf("unpaid observation: %v", err)
		}
		t.Logf("bindings=%d charges=%d allocations=0", n, want)
	}
}

func TestNativeCursorEmptyAction(t *testing.T) {
	c := nativeCursor{selection: 1}
	if got, _, _, err := c.step(cursorWorkView(1), "backward"); err == nil || got != c {
		t.Fatalf("unknown action on empty cursor: %+v %v", got, err)
	}
}
