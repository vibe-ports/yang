// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Reject each final request before any native result, mutation or binding.
func TestNativeDriverCandidateInputs(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "candidates", "*.calls"))
	if err != nil || len(files) != 17 {
		t.Fatalf("candidate case inventory: %d, %v", len(files), err)
	}
	for _, file := range files {
		script, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(filepath.Base(file), func(t *testing.T) { nativePreconditionRequest(t, string(script)) })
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
	t.Log(string(out))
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
