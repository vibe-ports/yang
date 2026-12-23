// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Check the admitted singleton updates and the exact prefix of each refusal.
func TestNativeDriverCandidateInputs(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "candidates", "*.calls"))
	if err != nil || len(files) != 29 {
		t.Fatalf("candidate case inventory: %d, %v", len(files), err)
	}
	for _, file := range files {
		script, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		name := filepath.Base(file)
		t.Run(name, func(t *testing.T) {
			input := string(script)
			prefix := input[:strings.LastIndex(strings.TrimSuffix(input, "\n"), "\n")+1]
			switch name {
			case "change-remote-last.calls", "change-key-singleton.calls":
				nativeCandidateReplay(t, input, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
					checkCandidateSingleton(t, name, rows, hooks)
				})
				return
			case "change-two-instances.calls", "change-key-leader.calls", "unlink-sorted-leader.calls",
				"detach-siblings-sorted-leader.calls", "free-sorted-leader.calls", "attach-source-leader.calls",
				"unlink-linear-leader.calls", "change-detached-leader.calls":
				nativeCandidateReplay(t, prefix, func(t *testing.T, rows []nativeDriverResult, _ bool) {
					checkCandidateSelection(t, name, rows)
				})
				if name == "change-two-instances.calls" {
					nativeRefusedPrefixRequest(t, input, prefix) // The RPC belongs to the default schema.
					return
				}
			}
			nativePreconditionRequest(t, input)
		})
	}
}

func checkCandidateSingleton(t *testing.T, name string, rows []nativeDriverResult, hooks bool) {
	t.Helper()
	last := rows[len(rows)-1]
	if last.Event != "change" || last.RC != nativeOK {
		t.Fatal("missing successful singleton change")
	}
	target, term, from, to := 14, 14, "32", "34"
	if name == "change-key-singleton.calls" {
		target, term, from, to = 4, 6, "43", "44"
	}
	i := len(rows) - 1
	var removed, inserted bool
	for i > 0 && rows[i].Operation == last.Operation {
		switch rows[i].Event {
		case "lyd_unlink_hash.before":
			removed = true
		case "lyd_insert_hash.after":
			inserted = true
		case "lyd_unlink_ignore_lyds.before":
			t.Fatal("singleton change unlinked the physical node")
		}
		i--
	}
	if hooks && (!removed || !inserted) {
		t.Fatal("missing singleton hash update events")
	}
	before, after := nativeCandidateNodes(rows[i]), nativeCandidateNodes(last)
	if before[term]["value"] != from || after[term]["value"] != to || before[target]["hash"] == after[target]["hash"] {
		t.Fatal("singleton change did not update the value and target hash")
	}
	for _, field := range []string{"generation", "parent", "prev", "next"} {
		if before[target][field] != after[target][field] {
			t.Fatalf("singleton change altered %s", field)
		}
	}
}

// Resolve child aliases by binding. A list key has no creation handle of its own.
func nativeCandidateNodes(row nativeDriverResult) map[int]map[string]any {
	live := make(map[any]map[string]any)
	for _, item := range nativeEvidenceArray(row.raw["nodes"]) {
		node := item.(map[string]any)
		if node["alive"] == true {
			live[node["generation"]] = node
		}
	}
	nodes := make(map[int]map[string]any)
	for _, item := range nativeEvidenceArray(row.raw["bindings"]) {
		binding := item.(map[string]any)
		nodes[int(binding["handle"].(float64))] = live[binding["generation"]]
	}
	return nodes
}

func checkCandidateSelection(t *testing.T, name string, rows []nativeDriverResult) {
	t.Helper()
	nodes := nativeCandidateNodes(rows[len(rows)-1])
	first, second := 4, 5
	parent := nodes[1]["generation"]
	if name == "change-two-instances.calls" {
		first, second = 13, 14
	} else if name == "change-detached-leader.calls" {
		parent = float64(0)
	}
	a, b := nodes[first], nodes[second]
	if a["parent"] != parent || b["parent"] != parent || a["schema_identity"] != b["schema_identity"] ||
		a["next"] != b["generation"] || b["prev"] != a["generation"] || len(nativeEvidenceArray(a["rb"])) != 2 {
		t.Fatalf("expected a sorted pair with handle %d first and %d second", first, second)
	}
	// The native lookup result precedes the final completed schema command.
	lookup := rows[len(rows)-2]
	table := lookup.raw["before"].(map[string]any)
	if name == "unlink-linear-leader.calls" || name == "change-detached-leader.calls" {
		if nodes[6]["next"] != a["generation"] || nodes[6]["schema"] != nil || table["present"] != false ||
			lookup.Event != "read.selection.schema" || lookup.RC != nativeNotFound || lookup.raw["winner"] != float64(0) {
			t.Fatal("expected linear schema lookup to stop at the opaque sibling")
		}
		return
	}
	if table["present"] != true || lookup.RC != nativeOK || lookup.raw["queried_parent"] != parent || lookup.raw["current_parent"] != parent {
		t.Fatal("expected a local schema winner from the parent table")
	}
	if name == "change-two-instances.calls" {
		if lookup.Event != "read.schema" || lookup.raw["winner"] != a["generation"] {
			t.Fatal("expected the first physical v to win the schema lookup")
		}
		return
	}
	if lookup.Event != "read.selection.schema" || lookup.raw["winner"] != b["generation"] {
		t.Fatal("expected the second physical instance to win the schema lookup")
	}
	if name == "change-key-leader.calls" {
		if nodes[6]["value"] != "41" || nodes[7]["value"] != "42" || nodes[7]["parent"] != b["generation"] {
			t.Fatal("expected keys A, B with handle 7 on the second list")
		}
		for _, row := range rows {
			if row.Event != "read.schema" || row.RC != nativeOK || row.raw["winner"] != a["generation"] || row.raw["schema_hash"] == b["hash"] {
				continue
			}
			for _, item := range nativeEvidenceArray(table["chains"]) {
				record := item.(map[string]any)
				if record["hash"] == row.raw["schema_hash"] && record["generation"] == b["generation"] {
					return
				}
			}
		}
		t.Fatal("U 4 did not move the schema-hash record from handle 4 to 5")
	}
}

func nativeCandidateReplay(t *testing.T, input string, check func(*testing.T, []nativeDriverResult, bool)) {
	t.Helper()
	for build, path := range map[string]string{"instrumented": os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), "unmodified": nativeComparisonDriver()} {
		for _, verbose := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/verbose=%t", build, verbose), func(t *testing.T) {
				check(t, nativeDriverReplayPath(t, input, "", verbose, path), build == "instrumented" && verbose)
			})
		}
	}
}

func TestNativeEmptyParserResults(t *testing.T) {
	script, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "read", "read-empty-parser.calls"))
	if err != nil {
		t.Fatal(err)
	}
	for build, path := range map[string]string{"instrumented": os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), "unmodified": nativeComparisonDriver()} {
		for _, verbose := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/verbose=%t", build, verbose), func(t *testing.T) {
				rows := nativeDriverReplayPath(t, string(script), "", verbose, path)
				if _, err := nativeG2Evidence(string(script), rows); err != nil {
					t.Fatal(err)
				}
				nativeG2Unmodified(t, string(script), rows)
				empty := 0
				for _, row := range rows {
					if row.Event == "parse" || row.Event == "parse-xml" {
						if row.RC != nativeOK || row.raw["output_generation"] != float64(0) {
							t.Fatalf("empty parser result: %v", row.raw)
						}
						empty++
					}
				}
				if empty != 4 {
					t.Fatalf("empty parser results=%d, want 4", empty)
				}
			})
		}
	}
}

// Keep zero output generations specific to APIs that can return empty trees.
// Zero both the returned pointer and binding, so pointer-agreement alone passes.
func TestNativeNonParserZeroBindings(t *testing.T) {
	for _, command := range []string{"root 1 c", "term 1 2 p A", "list 1 2 i A", "opaque 1 0 u A", "opaque-invalid-xml 1 0", "dup 1 2 0 1", "dup-to-context 1 2 0 1", "child 1 2 0", "rewind 2"} {
		t.Run(command, func(t *testing.T) {
			script := "context\nroot 2 c\nterm 3 2 p A\n" + command + "\n"
			rows := nativeDriver(t, script)
			mutated := nativeG2CloneRows(t, rows, func(row map[string]any) {
				if row["operation"] != float64(4) || row["event"] != strings.Fields(command)[0] {
					return
				}
				output := row["output_handle"]
				row["output_generation"] = float64(0)
				for _, item := range nativeEvidenceArray(row["bindings"]) {
					binding := item.(map[string]any)
					if binding["handle"] == output {
						binding["generation"] = float64(0)
						if strings.HasPrefix(command, "rewind") {
							binding["revision"] = binding["revision"].(float64) + 1
							binding["operation"] = float64(4)
						}
					}
				}
				// New allocations can be internal and unbound. Remove their
				// birth labels to reach the returned-binding contract itself.
				for _, item := range nativeEvidenceArray(row["nodes"]) {
					node := item.(map[string]any)
					if node["creation_operation"] == float64(4) {
						node["id"] = float64(0)
					}
				}
			})
			if _, err := nativeG2Evidence(script, mutated); err == nil || !strings.Contains(err.Error(), "invalid returned binding") {
				t.Fatalf("generation-zero non-parser output must reach binding check: %v", err)
			}
		})
	}
}

func TestNativeEmptyParserInputRefusal(t *testing.T) {
	for _, request := range []string{"print 1", "validate 1", "rewind 1", "child 2 1 0", "dup 2 1 0 1", "dup-to-context 2 1 0 1", "free 1", "free-root 1", "instance 0 1", "read-instance 0 1", "equal 1 0 1"} {
		t.Run(request, func(t *testing.T) { nativePreconditionRequest(t, "parse-xml 1 <!--empty-->\n"+request+"\n") })
	}
}

func TestNativeCandidatePythonContracts(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	cmd := exec.Command("python3", "-c", "from candidate_inputs_test import verify; from drivers import comparison_driver; import os; verify(os.environ['YANG_NATIVE_REGISTRATION_DRIVER'], comparison_driver())")
	cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
	out, err := nativeCommandOutput(cmd)
	if err != nil {
		t.Fatalf("candidate Python contracts: %v\n%s", err, out)
	}
	t.Log(string(out))
}

func TestNativeCandidateWork(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	cmd := exec.Command("python3", "candidate_work_test.py")
	cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
	out, err := nativeCommandOutput(cmd)
	if err != nil {
		t.Fatalf("candidate admission work: %v\n%s", err, out)
	}
	if err := candidateMatrix(out); err != nil {
		t.Fatal(err)
	}
	for _, altered := range []string{
		string(out) + string(out),
		strings.Replace(string(out), `"reverse": 0`, `"reverse": 1`, 1),
		strings.Replace(string(out), `"aliases": 0`, `"aliases": false`, 1),
		strings.Replace(string(out), `"allocations":`, `"omitted":`, 1),
	} {
		if candidateMatrix([]byte(altered)) == nil {
			t.Fatal("accepted substituted work report")
		}
	}
	var report map[string][]map[string]any
	if err := json.Unmarshal(out, &report); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range report["candidate_work"] {
		if r["revision"] != "head" || r["nodes"] != float64(16) || r["aliases"] != float64(0) {
			continue
		}
		found = true
		for _, n := range []int{102, 0, 4097} {
			r["destination_visits"], r["path_visits"], r["parse_visits"] = n, min(n+3, 4097), min(n+16, 4097)
			b, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if accepted := candidateMatrix(append(b, '\n')) == nil; accepted != (n == 102) {
				t.Errorf("coordinated visit substitution %d accepted=%v", n, accepted)
			}
		}
		break
	}
	if !found {
		t.Fatal("missing count control")
	}
	t.Log(string(out))
}

func candidateMatrix(out []byte) error {
	lines, err := nativeJSONLines(out)
	if err != nil || len(lines) != 1 || nativeUniqueJSON(lines[0]) != nil {
		return fmt.Errorf("invalid work report")
	}
	var report map[string][]map[string]json.RawMessage
	if err := json.Unmarshal(lines[0], &report); err != nil || len(report) != 1 {
		return fmt.Errorf("invalid work envelope")
	}
	type coordinate struct {
		revision                string
		nodes, aliases, reverse int
	}
	want := map[coordinate]bool{}
	for _, revision := range []string{"main", "producer-main", "parsing-main", "head"} {
		for _, n := range [][2]int{{16, 0}, {64, 0}, {256, 0}, {16, 32}, {64, 128}, {256, 508}, {256, 509}, {256, 510}, {256, 512}, {252, 516}, {253, 515}, {254, 514}, {256, 637}, {256, 638}, {1024, 0}} {
			for reverse := range 2 {
				want[coordinate{revision, n[0], n[1], reverse}] = true
			}
		}
	}
	fields := strings.Fields(`nodes aliases reverse buckets records path_visits parse_visits
numeric_fields mapped_ok mapped_visits mapped_allocations meta_ok meta_visits
meta_allocations live_checks retired_checks validation_visits promotion_visits key_visits
json_allocations canon_allocations typed_allocations typed_visits visits destination_visits
detached_visits allocations accepted destination_ok duplicate_ok attach_ok
change_ok unlink_ok detach_ok validate_ok`)
	for _, row := range report["candidate_work"] {
		var key coordinate
		if len(row) != len(fields)+1 || json.Unmarshal(row["revision"], &key.revision) != nil {
			return fmt.Errorf("invalid sample")
		}
		counts := map[string]int{}
		for _, field := range fields {
			n, err := strconv.Atoi(string(row[field]))
			if err != nil || n < 0 {
				return fmt.Errorf("invalid sample %s", field)
			}
			counts[field] = n
		}
		key.nodes, key.aliases, key.reverse = counts["nodes"], counts["aliases"], counts["reverse"]
		if !want[key] {
			return fmt.Errorf("unexpected work cell %+v", key)
		}
		delete(want, key)
		records, size := key.nodes+key.aliases+1, 8
		for records*4 >= size*3 {
			size *= 2
		}
		visits, destination := 0, 0
		if key.revision != "main" {
			visits = min(4097, 1+key.nodes+size+2*records)
			destination = min(4097, visits+3+key.nodes)
		}
		if counts["visits"] != visits || counts["accepted"] != 1-visits/4097 ||
			counts["destination_visits"] != destination || counts["destination_ok"] != 1-destination/4097 {
			return fmt.Errorf("invalid admission work %+v", key)
		}
		path := 0
		parse := 0
		if key.revision == "parsing-main" || key.revision == "head" {
			parse = destination
			if key.revision == "head" {
				parse = min(4097, parse+key.nodes)
			}
			path = min(4097, destination+3)
		}
		if counts["buckets"] != size || counts["records"] != records || counts["path_visits"] != path || counts["parse_visits"] != parse || counts["allocations"] != 0 {
			return fmt.Errorf("invalid work cell %+v", key)
		}
	}
	if len(want) != 0 {
		return fmt.Errorf("missing %d work cells", len(want))
	}
	return nil
}

// Keep every retained-link schedule as an admission control. A matching error
// code alone cannot establish that the driver retained the accepted evidence.
func TestNativeRetainedRequestAcceptance(t *testing.T) {
	for name, count := range map[string]int{
		"lifetime/retained-links": 13, "remote-last": 13,
		"remote-last-results": 13, "remote-last-release": 13, "remote-nonlast": 14,
	} {
		t.Run(name, func(t *testing.T) {
			source, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", name+".calls"))
			if err != nil {
				t.Fatal(err)
			}
			nativeRefusedPrefixRequest(t, string(source), nativeTerminalPrefix(string(source), count))
		})
	}
}

// Argument rejection requires a complete positive schedule first.
func TestNativeRetainedSubstitutionEvidence(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	cmd := exec.Command("python3", "-c", "from candidate_inputs_test import verify_retained_substitutions; from drivers import comparison_driver; import os; verify_retained_substitutions(os.environ['YANG_NATIVE_REGISTRATION_DRIVER'], comparison_driver())")
	cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
	out, err := nativeCommandOutput(cmd)
	if err != nil {
		t.Fatalf("request substitution evidence: %v\n%s", err, out)
	}
	t.Log(string(out))
}
