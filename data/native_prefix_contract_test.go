// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/vibe-ports/yang"
)

const nativePrefixParent = "parse-xml 1 <v xmlns=\"urn:m\" xmlns:p=\"urn:m\"><u>p:x</u><u xmlns:p=\"urn:other\">p:x</u></v>\n"
const nativePrefixLeaf = "parse-xml 1 <u xmlns=\"urn:m\" xmlns:p=\"urn:m\">p:value</u>\n"

func TestNativePrefixOptions(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	for build, path := range map[string]string{"instrumented": os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), "unmodified": nativeComparisonDriver()} {
		for _, mode := range []string{"--quiet", "--events", "--abi", "--read-schema", "--value-prefix"} {
			for _, args := range [][]string{{mode, "--value-prefix", "AB"}, {"--value-prefix", "00", mode}} {
				t.Run(build+"/"+strings.Join(args, "_"), func(t *testing.T) {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer cancel()
					//nolint:gosec // Configured observer with fixed scanner controls.
					cmd := exec.CommandContext(ctx, path, args...)
					cmd.Stdin = strings.NewReader("root 1 c\n")
					out, err := nativeCommandOutput(cmd)
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 4 || len(out) != 0 {
						t.Fatalf("scanner conflict returned %v, %d output bytes", err, len(out))
					}
				})
			}
		}
	}
}

func TestNativePrefixRetiredOptions(t *testing.T) {
	for _, cmd := range []string{"equal 1 1 8", "dup 2 1 0 128", "dup-to-context 2 1 0 128"} {
		t.Run(cmd, func(t *testing.T) { nativePreconditionRequest(t, "root 1 c\nfree 1\n"+cmd+"\n") })
	}
}

func TestNativePrefixActualOrder(t *testing.T) {
	script := nativePrefixLeaf + "opaque 2 0 u m:value\nequal 1 2 0\nequal 2 1 2\n"
	rows := nativeDriver(t, script)
	calls := 0
	for _, row := range rows {
		if row.Event == "read.compare" {
			calls++
		}
	}
	if calls != 2 {
		t.Fatalf("ordered native entry observations=%d", calls)
	}
	nativeG2Unmodified(t, script, rows)
}

func TestNativePrefixDispatch(t *testing.T) {
	for name, script := range map[string]string{
		"compiled":       "context module m {yang-version 1.1;namespace urn:m;prefix m;leaf u {type string;}}\nparse-xml 1 <u xmlns=\"urn:m\">plain</u>\nequal 1 1 1\n",
		"compiled-child": "parse-xml 1 <v xmlns=\"urn:m\"/>\nroot 2 c\nattach 1 2\nequal 1 1 1\n",
		"recursive":      nativePrefixParent + "dup 2 1 0 1\nequal 1 2 1\n",
		"parents":        nativePrefixParent + "child 2 1 0\ndup 3 2 0 4\nequal 2 3 2\n",
		"parented":       nativePrefixLeaf + "opaque 2 0 v x\ndup 3 1 2 2\nequal 1 3 0\n",
	} {
		t.Run(name, func(t *testing.T) {
			for _, verbose := range []bool{false, true} {
				left := nativeDriverReplay(t, script, "", verbose)
				right := nativeDriverReplayPath(t, script, "", verbose, nativeComparisonDriver())
				wantCalls := map[string]int{"compiled": 0, "compiled-child": 1, "recursive": 3, "parents": 1, "parented": 1}
				if err := nativeG2CompareEvidence(script, left, right, wantCalls[name]); err != nil {
					t.Fatal(err)
				}
				if name == "compiled" && left[len(left)-1].raw["nodes"].([]any)[5].(map[string]any)["schema"] != "75" {
					t.Fatal("missing compiled leaf")
				}
			}
		})
	}
}

func TestNativePrefixChildSelection(t *testing.T) {
	for _, setup := range []string{nativePrefixParent, "parse-xml 1 <c xmlns=\"urn:m\"><p>x</p><q>y</q></c>\n"} {
		script := "context\n" + setup + "child 2 1 0\n"
		for _, path := range []string{os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), nativeComparisonDriver()} {
			rows := nativeDriverReplayPath(t, script, "", false, path)
			bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
				if r["event"] != "child" {
					return
				}
				nodes := r["nodes"].([]any)
				parent, a, b := nodes[5].(map[string]any), nodes[6].(map[string]any), nodes[7].(map[string]any)
				parent["first"], parent["tail"] = b["generation"], a["generation"]
				b["next"], a["next"] = a["generation"], float64(0)
				r["output_generation"] = b["generation"]
				r["bindings"].([]any)[1].(map[string]any)["generation"] = b["generation"]
			})
			if _, err := nativeCompletedCommandEvidence(script, bad); err == nil {
				t.Error("accepted post-command child selection")
			}
		}
	}
}

func TestNativePrefixTerminal(t *testing.T) {
	const stop = "boundary.watchdog.find-next-cycle"
	for name, prefix := range map[string]string{
		"generic": nativePrefixLeaf + "equal 1 1 0\n",
		"fixture": nativeTerminalPrefix(nativePrefixRequest(t, "read-prefix"), 3),
	} {
		t.Run(name, func(t *testing.T) {
			script := prefix + "new 8 1\ninsert 20 123 0\nfind-next-loop 20 123 0\n"
			for _, path := range []string{os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), nativeComparisonDriver()} {
				rows := nativeDriverReplayPath(t, script, stop, false, path)
				for _, drop := range []bool{false, true} {
					bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
						if r["event"] == stop {
							n := r["nodes"].([]any)[5].(map[string]any)
							if drop {
								delete(n, "prefixes")
								n["prefix_bound"] = false
							} else {
								p := n["prefixes"].([]any)
								p[0], p[1] = p[1], p[0]
							}
						}
					})
					if _, err := nativeReplayCommandEvidence(script, bad, stop); err == nil {
						t.Error("accepted terminal capture change")
					}
				}
			}
		})
	}
}

func TestNativePrefixCopyHistory(t *testing.T) {
	script := nativePrefixRequest(t, "read-prefix-binding")
	a := nativeDriverReplay(t, script, "", true)
	b := nativeDriverReplayPath(t, script, "", true, nativeComparisonDriver())
	for _, defect := range []string{"source", "event", "both", "before", "after", "missing", "label"} {
		t.Run(defect, func(t *testing.T) {
			changed := 0
			bad := nativeG2CloneRows(t, a, func(r map[string]any) {
				for _, item := range nativeEvidenceArray(r["nodes"]) {
					n := item.(map[string]any)
					if n["generation"] != float64(9) {
						continue
					}
					before, after := r["event"] == "prefix.copy.before", r["event"] == "prefix.copy.after"
					copyEvent := (before || after) && r["node_generation"] == float64(9)
					if defect == "source" || defect == "both" {
						n["source"] = float64(8)
						changed++
					}
					if defect == "label" {
						n["id"] = float64(0)
						changed++
					}
					if !copyEvent {
						continue
					}
					switch {
					case defect == "event" || defect == "both":
						r["source_generation"] = float64(8)
					case defect == "before" && before:
						n["prefix_bound"], n["prefixes"] = true, []any{}
					case defect == "after" && after:
						n["prefixes"].([]any)[1].(map[string]any)["uri"] = "ff"
					case defect == "missing" && after:
						n["prefix_bound"] = false
						delete(n, "prefixes")
					default:
						continue
					}
					changed++
				}
			})
			if changed == 0 {
				t.Fatal("missing copy control")
			}
			if err := nativeG2CompareEvidence(script, bad, b); err == nil {
				t.Error("accepted inconsistent copy history")
			}
		})
	}
}

func TestNativePrefixMatchingDefects(t *testing.T) {
	retained := strings.ReplaceAll(nativePrefixRequest(t, "read-retained-diagnostics"), "</u>", "</u> ")
	binding := strings.ReplaceAll(nativePrefixRequest(t, "read-prefix-binding"), "01;}", "01;} ")
	cases := map[string]string{"missing": retained, "empty": retained, "null": retained, "default": retained,
		"revision": binding, "retire": binding, "first": binding, "modules": nativePrefixRequest(t, "read-prefix"),
		"flags": nativePrefixLeaf + "dup 2 1 0 2\nopaque 3 0 u m:value\nequal 1 3 1\n",
		"self":  nativePrefixParent + "equal 1 1 0\n"}
	for _, options := range []int{0, 1, 2} {
		cases[fmt.Sprintf("children-%d", options)] = nativePrefixLeaf + "opaque 2 0 u m:value\nopaque 3 2 child x\n" + fmt.Sprintf("equal 1 2 %d\n", options)
	}
	for defect, script := range cases {
		t.Run(defect, func(t *testing.T) {
			a := nativeDriver(t, script)
			b := nativeG2Unmodified(t, script, a)
			mutate := func(rows []nativeDriverResult) []nativeDriverResult {
				count := 0
				bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
					op := r["operation"].(float64)
					if (defect == "self" || strings.HasPrefix(defect, "children-")) && (r["event"] == "equal" || r["event"] == "read.equal") {
						if r["rc"] == float64(0) {
							r["rc"] = float64(11)
						} else {
							r["rc"] = float64(0)
						}
						count++
					}
					for _, item := range nativeEvidenceArray(r["modules"]) {
						m := item.(map[string]any)
						if defect == "modules" && op >= 8 && nativeByteText(t, m["name"]) == "ietf-inet-types" {
							m["namespace"] = hex.EncodeToString([]byte("urn:missing"))
							count++
						}
						if defect == "revision" && nativeByteText(t, m["name"]) == "other" {
							delete(m, "revision")
							count++
						}
					}
					for _, item := range nativeEvidenceArray(r["nodes"]) {
						n := item.(map[string]any)
						if n["prefix_bound"] != true {
							continue
						}
						switch {
						case defect == "missing":
							delete(n, "prefixes")
							n["prefix_bound"] = false
						case defect == "empty":
							n["prefixes"] = []any{}
						case defect == "null":
							n["opaque_value"] = nil
						case defect == "default":
							n["prefixes"].([]any)[0].(map[string]any)["prefix"] = ""
						case defect == "flags" && n["id"] == float64(2):
							n["prefixes"].([]any)[1].(map[string]any)["uri"] = "ff"
						case defect == "first" && op == 21 && n["id"] == float64(5):
							n["first"] = n["generation"]
						case defect == "retire" && op == 21 && n["id"] == float64(5):
							for k := range n {
								switch k {
								case "generation", "id", "creation_operation", "creation_ordinal", "source", "attempt":
								default:
									delete(n, k)
								}
							}
							n["alive"], n["current"] = false, "unavailable"
						default:
							continue
						}
						count++
					}
				})
				if count == 0 {
					t.Fatal("missing corruption target")
				}
				return bad
			}
			if err := nativeG2CompareEvidence(script, mutate(a), mutate(b)); err == nil {
				t.Error("accepted matching evidence defects")
			}
		})
	}
}

func TestNativePrefixWire(t *testing.T) {
	for _, s := range []string{`{"prefixes":[{"prefix":null,"uri":"ff","u\u0072i":"aa"}]}`, `{"input":"FF","input":"00","begin":0,"rc":3,"rc":0,"length":0,"prefix":false,"next":-1}`, `{"prefixes":[],"prefixes":[]}`} {
		if _, err := nativeTranscriptRows([]byte(s + "\n")); err == nil {
			t.Errorf("accepted ambiguous evidence %s", s)
		}
	}
}

func TestNativePrefixScannerNumbers(t *testing.T) {
	const record = `{"input":"703a","begin":0,"rc":0,"length":1,"prefix":true,"next":-1}`
	if _, err := nativeScanRecord([]byte(record)); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"1.00000000000000001", "1e0", "18446744073709551616", "-1", "null", "3", "true", `1,"length":1`} {
		if _, err := nativeScanRecord([]byte(strings.Replace(record, `"length":1`, `"length":`+value, 1))); err == nil {
			t.Errorf("accepted scanner length %s", value)
		}
	}
	for _, member := range strings.Split(strings.Trim(record, "{}"), ",") {
		if _, err := nativeScanRecord([]byte(strings.Replace(record, member, `"unexpected":0`, 1))); err == nil {
			t.Errorf("accepted scanner without %s", member)
		}
	}
}

// The verdict alone cannot distinguish the two orders. Exercise the actual
// evidence call site with one byte left on its hash allowance.
func TestNativePrefixOperandOrder(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		model := nativePrefixEvidence{modules: map[int][]nativePrefixModule{1: {}}, work: workCounter{hashLimit: 1}}
		a, b := "ff", strings.Repeat("61", 255)
		if reverse {
			a, b = b, a
		}
		node := func(value string) map[string]any {
			return map[string]any{"opaque_value": value, "context_generation": float64(1), "prefix_format": float64(3), "first": float64(0)}
		}
		err := model.equal(map[string]any{"left_generation": float64(1), "right_generation": float64(2), "options": float64(0), "rc": float64(11)}, map[string]any{"diagnostics": []any{}, "logs": []any{}}, map[float64]map[string]any{1: node(a), 2: node(b)})
		if (reverse && !errors.Is(err, yang.ErrBudget)) || (!reverse && err != nil) || model.work.hashUsed != 1 || model.calls != 1 {
			t.Fatalf("wrong prefix scan order reverse=%v work=%d calls=%d err=%v", reverse, model.work.hashUsed, model.calls, err)
		}
	}
}
