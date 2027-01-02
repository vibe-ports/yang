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
	"slices"
	"strconv"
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

// Use the closed wire contract on the original byte stream before Go
// converts a number or indexes a generation. The Go replay below checks
// native choices against its own model, including allocations and notes.
func editProjection(out []byte, name string, role int, mode string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	//nolint:gosec // Fixed interpreter and repository-owned evidence decoder.
	cmd := exec.CommandContext(ctx, "python3", "-B", "../conformance/oracle/native_registration/edit_test.py", name, strconv.Itoa(role), mode)
	cmd.Stdin = bytes.NewReader(out)
	return nativeCommandOutput(cmd)
}

func editAnnotations(n editNote) []string {
	var out []string
	add := func(key, value string) { out = append(out, key+"="+value) }
	if n.hasTag {
		add("tag", n.tag)
	}
	if n.explicit {
		add("operation", n.op.String())
	}
	if n.hasDefault {
		add("orig-default", strconv.FormatBool(n.dflt != 0))
	}
	if n.orig.Type() != nil {
		add("orig-value", n.orig.Canonical())
	}
	if n.old.kind == "value" {
		add("orig-value", n.old.canonical)
	}
	if n.prev.kind != "" {
		add(n.prev.kind, n.prev.canonical)
	}
	if n.old.kind != "" && n.old.kind != "value" {
		add("orig-"+n.old.kind, n.old.canonical)
	}
	switch {
	case n.hasFrom && n.hasTo:
		add("meta-replace", "m:tag="+n.to)
		add("meta-orig", "m:tag="+n.from)
	case n.hasFrom:
		add("meta-delete", "m:tag="+n.from)
	case n.hasTo:
		add("meta-create", "m:tag="+n.to)
	}
	return out
}

type editIDs struct {
	current map[*nativeChild]int
	byID    map[int]*nativeChild
}

func (ids editIDs) bind(t *testing.T, x *nativeChild, g int) {
	t.Helper()
	if x == nil || g <= 0 || ids.current[x] != 0 && ids.current[x] != g || ids.byID[g] != nil && ids.byID[g] != x {
		t.Fatalf("inconsistent allocation %d", g)
	}
	ids.current[x], ids.byID[g] = g, x
}

func editNode(t *testing.T, row nativeDriverResult, g int) map[string]any {
	t.Helper()
	all := nativeEvidenceArray(row.raw["nodes"])
	if g <= 0 || g > len(all) {
		t.Fatal("invalid edit generation", g)
	}
	n, ok := all[g-1].(map[string]any)
	if !ok || n["alive"] != true {
		t.Fatal("invalid edit node", g)
	}
	return n
}

func (ids editIDs) tree(t *testing.T, f *editFixture, r nativeDriverResult, x *nativeChild, g int) {
	t.Helper()
	ids.bind(t, x, g)
	n := editNode(t, r, g)
	if f.bindings[x.node] != x || n["schema"] != hex.EncodeToString([]byte(x.node.Name())) || n["key"] != x.node.schema.IsKey() {
		t.Fatal("missing ownership or wrong schema", g)
	}
	table := x.binding.table
	for i := uint32(0); i < table.size; i++ {
		slot := nativeInspect(table.records, i)
		if nativeInspect(table.descriptors, i) != f.bindings[slot.node] || slot.node != nil && f.bindings[slot.node] == nil {
			t.Fatal("stale descriptor", g, i)
		}
	}
	var got []string
	values := nativeEvidenceArray(n["annotations"])
	for _, k := range nativeEvidenceArray(n["metadata"]) {
		name := nativeByteText(t, k)
		if name == "lyds_tree" {
			continue
		}
		a := values[len(got)].(map[string]any)
		got = append(got, name+"="+nativeByteText(t, a["canonical"]))
	}
	if want := editAnnotations(f.notes[x]); !slices.Equal(got, want) {
		t.Fatalf("%s generation %d annotations %q want %q", r.Event, g, got, want)
	}
	next := cursorNumber(n, "first")
	for c := x.first; c != nil; c = c.next {
		ids.tree(t, f, r, c, next)
		next = cursorNumber(editNode(t, r, next), "next")
	}
	if next != 0 {
		t.Fatal("unowned child")
	}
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
	var callbacks, comparisons, decisions []nativeDriverResult
	for _, r := range rows {
		switch r.Event {
		case "edit.match", "edit.metadata", "edit.run", "edit.presence", "edit.merge", "edit.reverse", "edit.member", "edit.used", "edit.callback":
			decisions = append(decisions, r)
			switch r.Event {
			case "edit.callback", "edit.member", "edit.used", "edit.reverse":
				callbacks = append(callbacks, r)
			}
		case "read.compare":
			comparisons = append(comparisons, r)
		case "edit.prepare":
			setup = r
		case "edit.action":
			action = r
		case "edit.probe":
			probe = r

		}
	}
	f := edits(t)
	ids := editIDs{make(map[*nativeChild]int), make(map[int]*nativeChild)}
	type decision struct {
		kind string
		x, y *nativeChild
	}
	var observed []decision
	record := func(phase string, x, y *nativeChild) {
		switch phase {
		case "match", "metadata", "run", "presence", "merge", "miss", "reverse", "member", "used", "callback":
			observed = append(observed, decision{phase, x, y})
		}
	}
	f.phase = record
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
			ids.tree(t, f, row, root, cursorNumber(n, "generation"))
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
		record(phase, x, p)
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
		ids.bind(t, x, g)
		if phase == "callback" {
			if ids.current[p] != cursorNumber(row.raw, "source_generation") {
				t.Fatal("wrong callback diff source")
			}
			root := x
			for root.parent != nil {
				root = root.parent
			}
			ancestor := node
			for cursorNumber(ancestor, "parent") != 0 {
				ancestor = editNode(t, row, cursorNumber(ancestor, "parent"))
			}
			ids.tree(t, f, row, root, cursorNumber(ancestor, "generation"))
			if in.name != "remote" || root != f.roots[4] {
				checkCopyImage(t, row, root, ancestor)
			}
		}
		if phase == "reverse" {
			g = cursorNumber(node, "parent")
			if g <= 0 || g > len(all) {
				t.Fatal("missing reverse owner")
			}
			ids.bind(t, p, g)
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
	if private {
		if len(observed) != len(decisions) {
			t.Fatalf("decisions %v want %d", observed, len(decisions))
		}
		for i, d := range observed {
			r := decisions[i]
			var rc int
			switch d.kind {
			case "miss":
				d.kind = "merge"
				rc = 1
			case "reverse":
				d.y = nil
			case "callback":
				if in.stop != 0 && r.RC == 3 {
					rc = 3
				}
			}
			a, b := ids.current[d.x], ids.current[d.y]
			if d.x != nil && a == 0 || d.y != nil && b == 0 || r.Event != "edit."+d.kind || a != cursorNumber(r.raw, "node_generation") || b != cursorNumber(r.raw, "source_generation") || int(r.RC) != rc {
				t.Fatalf("decision %d %s %d/%d/%d want %s %v/%v/%v", i, d.kind, a, b, rc, r.Event, r.raw["node_generation"], r.raw["source_generation"], r.RC)
			}
		}
	}
	root := f.roots[id]
	if cursorNumber(action.raw, "output_handle") != id || cursorNumber(action.raw, "output_generation") != ids.current[root] {
		t.Fatal("wrong returned pointer")
	}
	if len(rows) < 2 || rows[len(rows)-2].Event != "public.result" || rows[len(rows)-2].RC != nativeOK {
		t.Fatal("missing public result")
	}
	printed := nativeByteText(t, rows[len(rows)-2].raw["json"])
	if !json.Valid([]byte(printed)) || (root == nil) != (printed == "{}") {
		t.Fatal("invalid result", printed)
	}
	for n, x := range f.bindings {
		if x.node != n || ids.current[x] == 0 || editNode(t, action, ids.current[x])["alive"] != true {
			t.Fatal("unowned result binding")
		}
	}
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
		if lookup.Event != "edit.lookup" || cursorNumber(lookup.raw, "source_generation") != ids.current[root.first.prev] || cursorNumber(lookup.raw, "node_generation") != g {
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
		t.Run(in.name, func(t *testing.T) {
			t.Parallel()
			script := moveInput(t, "edits/"+in.name)
			if script != in.name+"\n"+in.action+"\nprobe\n" {
				t.Fatal("wrong input", in)
			}
			var peer []byte
			for i, path := range []string{driver, nativeComparisonDriver()} {
				for _, mode := range []string{"--quiet", "--events"} {
					t.Run(fmt.Sprintf("%d/%s", i, mode), func(t *testing.T) {
						out := editReplay(t, path, mode, script, false)
						projection, err := editProjection(out, in.name, i, mode)
						if err != nil {
							t.Fatal(err)
						}
						if peer != nil && !bytes.Equal(peer, projection) {
							t.Fatal("inconsistent edit projection")
						}
						peer = projection
						rows := editRows(t, out, script)
						editEvidence(t, in, rows, i == 0 && mode == "--events")
						lines, err := nativeJSONLines(out)
						if err != nil {
							t.Fatal(err)
						}
						offset, idx := 0, 0
						for j, row := range rows {
							offset += len(lines[j]) + 1
							if row.Event != [...]string{"driver.ready.actual-children-callback", "edit.prepare", "edit.action", "edit.probe"}[idx] {
								continue
							}
							prefix := []string{"", in.name + "\n", in.name + "\n" + in.action + "\n", script}[idx]
							want := out[:offset]
							if !bytes.Equal(editReplay(t, path, mode, prefix, false), want) {
								t.Fatal("incomplete accepted prefix", idx)
							}
							wrong := []string{"apply", "probe", in.action, "probe"}[idx]
							for _, suffix := range []string{"dump\n", wrong + "\n", "probe\x00\n", strings.Repeat("x", 1024) + "\n"} {
								if !bytes.Equal(editReplay(t, path, mode, prefix+suffix, true), want) {
									t.Fatal("refusal changed accepted prefix", idx)
								}
							}
							idx++
						}
					})
				}
			}
		})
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

// Exercise the raw boundary, including the public row and fields Go
// would otherwise coerce to zero before the identity walk.
func TestNativeEditWire(t *testing.T) {
	driver := os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER")
	if driver == "" {
		t.Skip("set native drivers")
	}
	nativeVerifyConfiguredDriverRoles(t)
	for role, path := range []string{driver, nativeComparisonDriver()} {
		for _, mode := range []string{"--quiet", "--events"} {
			raw := editReplay(t, path, mode, "same\ngenerate\nprobe\n", false)
			if _, err := editProjection(raw, "same", role, mode); err != nil {
				t.Fatal(err)
			}
			lines := bytes.SplitAfter(raw, []byte{'\n'})
			idx := len(lines) - 3
			var result map[string]any
			if err := json.Unmarshal(lines[idx], &result); err != nil {
				t.Fatal(err)
			}
			if result["event"] != "public.result" {
				t.Fatal("missing public observation")
			}
			reject := func(b []byte) {
				t.Helper()
				if bytes.Equal(raw, b) {
					t.Fatal("ineffective mutation")
				}
				if _, err := editProjection(b, "same", role, mode); err == nil {
					t.Fatal("accepted altered edit evidence")
				}
			}
			reject(bytes.Join(slices.Delete(slices.Clone(lines), idx, idx+1), nil))
			reject(bytes.Join(append(slices.Clone(lines), lines[idx]), nil))
			for key, val := range map[string]any{"json": "GG", "rc": nil, "extra": false, "operation": 1.5} {
				prev := result[key]
				if val == nil {
					delete(result, key)
				} else {
					result[key] = val
				}
				row, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				changed := slices.Clone(lines)
				changed[idx] = append(row, '\n')
				reject(bytes.Join(changed, nil))
				if prev == nil {
					delete(result, key)
				} else {
					result[key] = prev
				}
			}
		}
	}
}
