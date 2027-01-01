// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func editReplay(t *testing.T, path, mode, script string, refuse bool) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	//nolint:gosec // Configured isolated test binary, fixed request language.
	cmd := exec.CommandContext(ctx, path, mode, "--edits")
	cmd.Stdin = strings.NewReader(script)
	out, err := nativeCommandOutput(cmd)
	if refuse {
		var status *exec.ExitError
		if !errors.As(err, &status) || status.ExitCode() != 4 {
			t.Fatalf("expected refusal, got %v", err)
		}
	} else if err != nil {
		t.Fatal(err)
	}
	return out
}

func editRows(t *testing.T, out []byte, script string) []nativeDriverResult {
	t.Helper()
	lines, err := nativeJSONLines(out)
	if err != nil {
		t.Fatal(err)
	}
	commands := strings.Split(strings.TrimSpace(script), "\n")
	var rows []nativeDriverResult
	index := 0
	for _, line := range lines {
		var r nativeDriverResult
		if err = json.Unmarshal(line, &r); err != nil {
			t.Fatal(err)
		}
		if r.Operation != index || index > 3 {
			t.Fatal("unexpected operation", r.Operation)
		}
		args := nativeEvidenceArray(r.raw["request"])
		if index == 0 && len(args) != 0 || index > 0 && (len(args) != 1 || args[0] != hex.EncodeToString([]byte(commands[index-1]))) {
			t.Fatal("request binding")
		}
		if r.Event == [...]string{"driver.ready.actual-children-callback", "edit.prepare", "edit.action", "edit.probe"}[index] {
			index++
		}
		for j := range r.Nodes {
			table := &r.Nodes[j].Table
			for i := range table.Chains {
				item := &table.Chains[i]
				if uint64(item.Slot) >= uint64(len(table.Slots)) {
					t.Fatal("missing slot")
				}
				item.Next = table.Slots[item.Slot].Next
			}
		}
		rows = append(rows, r)
	}
	if index != 4 {
		t.Fatal("missing edit command")
	}
	return rows
}

func editEvidence(t *testing.T, in editInput, rows []nativeDriverResult, private bool) {
	t.Helper()
	var setup, action, probe nativeDriverResult
	var callbacks, comparisons []nativeDriverResult
	for _, r := range rows {
		switch r.Event {
		case "read.compare":
			comparisons = append(comparisons, r)
		case "edit.prepare":
			setup = r
		case "edit.action":
			action = r
		case "edit.probe":
			probe = r
		case "edit.callback", "edit.member", "edit.used", "edit.reverse":
			callbacks = append(callbacks, r)
		}
	}
	f := edits(t)
	f.prepare(in)
	check := func(row nativeDriverResult) {
		t.Helper()
		actual := nativeCandidateNodes(row)
		for i, root := range f.roots {
			if root == nil {
				if actual[i] != nil {
					t.Fatal("unexpected root", i)
				}
				continue
			}
			n := actual[i]
			if n == nil {
				t.Fatalf("missing root %d in %s", i, row.Event)
			}
			if in.name == "remote" && i == 4 {
				// One live record names the first u under the other root.
				remote := actual[1]["first"]
				checkCopyBindings(t, row, root, n, f.roots[1].first, remote)
				table := n["table"].(map[string]any)
				found := false
				for _, chain := range nativeEvidenceArray(table["chains"]) {
					if chain.(map[string]any)["generation"] == remote {
						found = true
					}
				}
				if !found || table["used"] != float64(5) {
					t.Fatal("missing remote record")
				}
				continue
			}
			checkCopyImage(t, row, root, n)
		}
	}
	check(setup)
	if private && in.action == "collect" {
		generation := make(map[*nativeChild]int)
		g := cursorNumber(nativeCandidateNodes(setup)[1], "first")
		all := nativeEvidenceArray(setup.raw["nodes"])
		for x := f.roots[1].first; x != nil; x = x.next {
			generation[x] = g
			g = cursorNumber(all[g-1].(map[string]any), "next")
		}
		f.compare = func(a, b *nativeChild, full bool) {
			if generation[a] == 0 && generation[b] == 0 {
				return
			} // recursive key or descendant
			if len(comparisons) == 0 {
				t.Fatal("unobserved set comparison")
			}
			c := comparisons[0]
			comparisons = comparisons[1:]
			opts := 0
			if full {
				opts = 1
			}
			if cursorNumber(c.raw, "left") != generation[a] || cursorNumber(c.raw, "right") != generation[b] || cursorNumber(c.raw, "options") != opts {
				t.Fatal("wrong set comparison", generation[a], generation[b], opts, c.raw)
			}
		}
	}
	f.phase = func(phase string, x, p *nativeChild) {
		if phase != "callback" && phase != "member" && phase != "used" && phase != "reverse" {
			return
		}
		if phase == "reverse" && !private {
			return
		}
		if len(callbacks) == 0 || callbacks[0].Event != "edit."+phase {
			t.Fatalf("missing %s event", phase)
		}
		row := callbacks[0]
		callbacks = callbacks[1:]
		g := cursorNumber(row.raw, "node_generation")
		if x == nil {
			if g != 0 {
				t.Fatal("exhausted set returned an instance")
			}
			return
		}
		all := nativeEvidenceArray(row.raw["nodes"])
		if g <= 0 || g > len(all) {
			t.Fatal("invalid observed generation")
		}
		node := all[g-1].(map[string]any)
		if phase == "reverse" {
			g = cursorNumber(node, "parent")
			if g <= 0 || g > len(all) {
				t.Fatal("missing reverse owner")
			}
			checkCopyImage(t, row, p, all[g-1].(map[string]any))
		} else if in.name == "remote" && x == f.roots[4] {
			checkCopyBindings(t, row, x, node, f.roots[1].first, nativeCandidateNodes(row)[1]["first"])
		} else {
			checkCopyImage(t, row, x, node)
		}
	}
	id := f.execute(in)
	if len(comparisons) != 0 {
		t.Fatal("extra native comparisons", len(comparisons))
	}
	if len(callbacks) != 0 {
		t.Fatal("extra callback")
	}
	var rc nativeStatus
	if in.stop > 0 || in.name == "partial" {
		rc = 3
	}
	if action.RC != rc || setup.RC != nativeOK || probe.RC != nativeOK {
		t.Fatal("wrong status", action.RC)
	}
	check(action)
	check(probe)
	root := f.roots[id]
	if root != nil && root.first != nil {
		hit, err := f.selectSchema(&root.binding.table, root, root.first.prev.node.schema, f.bindings)
		f.must(err)
		g := cursorNumber(nativeCandidateNodes(probe)[id], "first")
		all := nativeEvidenceArray(probe.raw["nodes"])
		for x := root.first; x != hit; x = x.next {
			if x == nil || g < 1 || g > len(all) {
				t.Fatal("lookup outside result")
			}
			g = cursorNumber(all[g-1].(map[string]any), "next")
		}
		lookup := rows[len(rows)-3]
		if lookup.Event != "edit.lookup" || cursorNumber(lookup.raw, "node_generation") != g {
			t.Fatal("wrong later selection")
		}
	}
}

func TestNativeEditLive(t *testing.T) {
	driver := os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")
	if driver == "" {
		t.Skip("set native drivers")
	}
	nativeVerifyConfiguredDriverRoles(t)
	for _, in := range editInputs() {
		script := moveInput(t, "edits/"+in.name)
		if script != in.name+"\n"+in.action+"\nprobe\n" {
			t.Fatal("wrong input", in)
		}
		for i, path := range []string{driver, nativeComparisonDriver()} {
			for _, mode := range []string{"--quiet", "--events"} {
				t.Run(fmt.Sprintf("%s/%d/%s", in.name, i, mode), func(t *testing.T) {
					out := editReplay(t, path, mode, script, false)
					rows := editRows(t, out, script)
					editEvidence(t, in, rows, i == 0 && mode == "--events")
					refused := editReplay(t, path, mode, script+"dump\n", true)
					if !bytes.Equal(refused, out) {
						t.Fatal("refusal changed accepted prefix")
					}
				})
			}
		}
	}
}

func TestNativeEditRefusal(t *testing.T) {
	driver := os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")
	if driver == "" {
		t.Skip("set native drivers")
	}
	nativeVerifyConfiguredDriverRoles(t)
	for i, path := range []string{driver, nativeComparisonDriver()} {
		for _, mode := range []string{"--quiet", "--events"} {
			t.Run(fmt.Sprintf("%d/%s", i, mode), func(t *testing.T) {
				prefix := editReplay(t, path, mode, "", false)
				if len(prefix) == 0 || !bytes.Equal(prefix, editReplay(t, path, mode, "dump\n", true)) {
					t.Fatal("altered initial evidence")
				}
			})
		}
	}
}
