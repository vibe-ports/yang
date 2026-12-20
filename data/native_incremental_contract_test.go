// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNativeIncrementalRefusals(t *testing.T) {
	for i, script := range []string{
		"opaque 1 0 u x\nequal 1 1 4\n",
		"root 1 c\nopaque 2 1 u x\nequal 1 1 0\nequal 1 1 5\n",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { nativePreconditionRequest(t, script) })
	}
}

func TestNativeIncrementalOperands(t *testing.T) {
	const list = "root 1 c\nlist 2 1 i x\n"
	for _, tc := range []struct{ name, script string }{
		{"keys", list + "opaque 3 2 u x\nequal 2 2 0\nroot 4 c\nlist 5 4 i x\nequal 2 5 0\nequal 5 2 0\nread-instance 2 5 1\nread-instance 5 2 4\nread-value 2 2 1 [k='x']\nterm 6 1 p a\nterm 7 1 q b\nterm 8 1 ll c\nread-value 2 2 1 [k='x']\n"},
		{"invalid", "opaque-invalid-xml 1 0\nread-instance 1 1\n"},
		{"unresolved", "parse-xml 1 <u xmlns=\"urn:m\" xmlns:p=\"urn:missing\">p:a</u>\nread-instance 1 1\n"},
		{"nested", list + "parse-xml 3 <p:u xmlns:p=\"urn:m\">plain</p:u>\nattach 3 1\nequal 3 3 1\n"},
		{"descendant", "root 1 c\nopaque-invalid-xml 2 1\nequal 1 1 1\n"},
		{"continue", "root 1 c\nopaque-invalid-xml 2 1\nparse-xml 3 <u xmlns=\"urn:m\">plain</u>\nattach 1 3\nread-instance 2 3 1\n"},
		{"diagnostic", "root 1 c\nopaque 2 1 u x\nparse-xml 3 <u xmlns=\"urn:m\">:x</u>\nattach 1 3\nread-instance 2 3 1\nread-instance 2 3 1\n"},
		{"dispatch", "root 1 c\nread-schema 1 1\n"},
		{"typed", list + "read-value 2 2 1 [k='x']\nread-value 2 2 1 [k='y']\nread-value 2 2 1 [bad='x']\n"},
	} {
		for _, verbose := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/events=%t", tc.name, verbose), func(t *testing.T) {
				a := nativeDriverReplay(t, tc.script, "", verbose)
				b := nativeDriverReplayPath(t, tc.script, "", verbose, nativeComparisonDriver())
				if err := nativeG2CompareEvidence(tc.script, a, b); err != nil {
					t.Fatal(err)
				}
				reject := func(name string, edit func(map[string]any)) {
					t.Run(name, func(t *testing.T) {
						x, y := nativeG2CloneRows(t, a, edit), nativeG2CloneRows(t, b, edit)
						if err := nativeG2CompareEvidence(tc.script, x, y); err == nil {
							t.Fatal("accepted altered evidence")
						}
					})
				}
				switch tc.name {
				case "keys":
					for _, r := range a {
						if r.raw["rc"] != nil && r.RC != nativeOK {
							t.Fatalf("unexpected status %s %d", r.Event, r.RC)
						}
					}
				case "diagnostic":
					for _, field := range []string{"logs", "diagnostics"} {
						reject(field, func(r map[string]any) {
							if r["event"] == "read-instance" && r["operation"] == float64(6) {
								r[field] = []any{}
							}
						})
					}
				case "dispatch":
					for _, bad := range []int{-1, 512} {
						reject(fmt.Sprint(bad), func(r map[string]any) {
							for _, s := range nativeEvidenceArray(r["schemas"]) {
								d := s.(map[string]any)
								if d["nodetype"] == float64(8) {
									if bad < 0 {
										delete(d, "dispatch")
									} else {
										d["dispatch"] = float64(bad)
									}
								}
							}
						})
					}
				case "typed":
					for _, field := range []string{"comparisons", "observed", "temporary", "order"} {
						reject(field, func(r map[string]any) {
							if r["operation"] != float64(3) || r["comparisons"] == nil {
								return
							}
							switch field {
							case "order":
								call := r["comparisons"].([]any)[0].([]any)
								call[0], call[1] = call[1], call[0]
							case "comparisons":
								r[field] = []any{}
							default:
								delete(r, field)
							}
						})
					}

					for _, status := range []int{1, 6, 13, 14, 15, 128, 129, 134, 141, 255} {
						reject(fmt.Sprint(status), func(r map[string]any) {
							if r["operation"] == float64(5) && r["rc"] != nil {
								r["rc"] = float64(status)
								if typed, ok := r["typed"].(map[string]any); ok {
									typed["rc"] = float64(status)
								}
							}
						})
					}
					reject("miss-as-failure", func(r map[string]any) {
						if r["operation"] == float64(4) && r["typed"] != nil {
							r["typed"] = map[string]any{"rc": float64(5)}
						}
					})
					reject("hit-hash", func(r map[string]any) {
						if r["operation"] == float64(3) && r["typed"] != nil {
							r["typed"].(map[string]any)["hash"] = float64(1)
						}
					})
					reject("miss-key", func(r map[string]any) {
						if r["operation"] == float64(4) && r["typed"] != nil {
							r["typed"].(map[string]any)["values"] = []any{"7a"}
						}
					})
					reject("failure-as-miss", func(r map[string]any) {
						if r["operation"] == float64(5) && r["typed"] != nil {
							r["typed"] = map[string]any{"rc": float64(0), "values": []any{"79"}, "hash": float64(1416762240)}
						}
					})
					if verbose {
						reject("temporary", func(r map[string]any) {
							if r["operation"] != float64(4) {
								return
							}
							for _, item := range nativeEvidenceArray(r["nodes"]) {
								n := item.(map[string]any)
								if n["creation_operation"] == float64(4) {
									if n["value"] == "79" {
										n["value"] = "7a"
									}
									if n["hash"] == float64(1416762240) {
										n["hash"] = float64(1782071052)
									}
								}
							}
						})
					}
				case "nested", "descendant":
					reject("verdict", func(r map[string]any) {
						if r["event"] == "equal" || r["event"] == "read.equal" {
							r["rc"] = float64(11) - r["rc"].(float64)
						}
					})
					if tc.name == "nested" {
						for i, row := range a {
							if row.Event == "read.compare" && row.raw["options"] == float64(0) {
								if err := nativeG2CompareEvidence(tc.script, append(a[:i:i], a[i+1:]...), b); err == nil {
									t.Fatal("accepted missing nested callback")
								}
								return
							}
						}
						t.Fatal("missing callback control")
					}
				case "continue":
					if a[len(a)-1].RC != nativeOK {
						t.Fatal("did not find later sibling")
					}
				default:
					reject("false-hit", func(r map[string]any) {
						if r["operation"] == float64(2) && r["rc"] != nil {
							r["rc"] = float64(0)
							if r["winner"] != nil {
								r["winner"] = r["target_generation"]
								r["winner_script"] = float64(1)
							}
						}
					})
				}
			})
		}
	}
}

func TestNativeIncrementalReports(t *testing.T) {
	var buf bytes.Buffer
	buf.WriteString("{\"cursor_cases\":6,\"refusals\":30,\"modes\":2,\"builds\":2}\n")
	for _, size := range []int{16, 64} {
		for _, plain := range []bool{false, true} {
			for _, rev := range []bool{false, true} {
				fmt.Fprintf(&buf, `{"cursor_work":%d,"plain":%t,"reverse":%t,"main":[3,4],"head":[2,4],"step_max":[0,1]}`+"\n", size, plain, rev)
			}
		}
	}
	if _, err := nativeObserverReports(buf.Bytes()); err == nil {
		t.Error("credited missing incremental matrix")
	}
	buf.WriteString("{\"incremental_work\":null}\n")
	if _, err := nativeObserverReports(buf.Bytes()); err == nil {
		t.Error("credited malformed incremental report")
	}
}

func TestNativeIncrementalMeasurements(t *testing.T) {
	if os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER") == "" {
		t.Skip("set native drivers")
	}
	cmd := exec.Command("python3", "-m", "unittest", "incremental_work_test.WorkContract")
	cmd.Dir = filepath.Join("..", "conformance", "oracle", "native_registration")
	if out, err := nativeCommandOutput(cmd); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func nativeProjectionControl(t *testing.T, script string) ([]json.RawMessage, []byte) {
	t.Helper()
	a := nativeDriver(t, script)
	raw := []json.RawMessage{a[0].bootstrap}
	for _, r := range a {
		b, err := json.Marshal(r.raw)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, b)
	}
	p, err := nativeIdentityProjection(script, raw)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	return raw, b
}

func TestNativeIncrementalProjection(t *testing.T) {
	const script = "root 1 c\nterm 2 1 p v\nequal 1 1 1\n"
	raw, b := nativeProjectionControl(t, script)
	reject := func(b []byte) {
		if _, err := nativeDecodeProjection(script, b, raw); err == nil {
			t.Errorf("credited incomplete projection %.70s", b)
		}
	}
	reject([]byte("null"))
	reject([]byte("{}"))
	reject(b[:len(b)-1])
	for _, k := range []string{"dirty", "states", "refs"} {
		for i := 0; i < 4; i++ {
			var obj map[string]any
			if err := json.Unmarshal(b, &obj); err != nil {
				t.Fatal(err)
			}
			switch i {
			case 0:
				if k == "states" {
					obj[k] = obj[k].([]any)[1:]
				} else {
					delete(obj[k].(map[string]any), "2")
				}
			case 1:
				obj[k] = nil
			case 2:
				delete(obj, k)
			case 3:
				switch k {
				case "dirty":
					obj[k].(map[string]any)["2"] = []int{1}
				case "states":
					states := obj[k].([]any)
					states[0], states[1] = states[1], states[0]
				case "refs":
					refs := obj[k].(map[string]any)
					refs["2"] = refs["1"]
				}
			}
			bad, err := json.Marshal(obj)
			if err != nil {
				t.Fatal(err)
			}
			reject(bad)
		}
	}
}

func TestNativeIncrementalStatus(t *testing.T) {
	var c nativeComparison
	for i := -1; i <= 256; i++ {
		rc, err := c.constructor(nil, nativeCursorRow{"rc": float64(i)})
		valid := false
		switch i {
		case 0, 2, 3, 4, 5, 7, 8, 9, 10, 11, 12, 130, 131, 132, 133, 135, 136, 137, 138, 139, 140:
			valid = true
		}
		if valid != (err == nil) || valid && int(rc) != i {
			t.Fatalf("status %d yielded %d, %v", i, rc, err)
		}
	}
}

func TestNativeIncrementalCaptures(t *testing.T) {
	script := nativePrefixRequest(t, "read-prefix-binding")
	a := nativeDriverReplay(t, script, "", true)
	b := nativeDriverReplayPath(t, script, "", true, nativeComparisonDriver())
	if err := nativeG2CompareEvidence(script, a, b); err != nil {
		t.Fatal(err)
	}
	t.Run("removed-transitions", func(t *testing.T) {
		var stripped []nativeDriverResult
		for _, row := range a {
			if !strings.HasSuffix(row.Event, ".before") && !strings.HasSuffix(row.Event, ".after") {
				stripped = append(stripped, row)
			}
		}
		if err := nativeG2CompareEvidence(script, stripped, b); err == nil || !strings.Contains(err.Error(), "missing successful copy transition") {
			t.Fatalf("missing copy transition yielded %v", err)
		}
	})
	for _, tc := range []struct {
		op, gen int
		event   string
	}{{14, 11, "prefix.copy.after"}, {1, 7, "lyd_unlink_hash.after"}} {
		t.Run(tc.event, func(t *testing.T) {
			changed := false
			mutant := nativeG2CloneRows(t, a, func(r map[string]any) {
				if r["operation"] != float64(tc.op) || r["event"] != tc.event || changed {
					return
				}
				for _, item := range nativeEvidenceArray(r["nodes"]) {
					n := item.(map[string]any)
					if n["generation"] != float64(tc.gen) || n["prefix_bound"] != true {
						continue
					}
					changed = true
					if tc.op == 14 {
						n["context_generation"], n["context"] = float64(1), float64(0)
					} else {
						n["prefixes"].([]any)[1].(map[string]any)["uri"] = "78"
					}
				}
			})
			if !changed {
				t.Fatal("capture not reached")
			}
			if err := nativeG2CompareEvidence(script, mutant, b); err == nil {
				t.Fatal("accepted transient capture change")
			}
		})
	}
}

// Compare the per-value path from cd815228 (decode both inputs, then
// charge the scanner) with the whole paid operation on identical bytes.
func TestNativeIncrementalXMLWork(t *testing.T) {
	for _, size := range []int{16, 64, 256} {
		for _, reverse := range []bool{false, true} {
			entries := make([]any, size)
			for i := range entries {
				prefix := "71"
				if i == 0 && !reverse || i == size-1 && reverse {
					prefix = "70"
				}
				entries[i] = nativeCursorRow{"prefix": prefix, "uri": "75"}
			}
			n := nativeCursorRow{"context_generation": float64(1), "prefix_format": float64(3), "prefix_bound": true, "prefixes": entries, "opaque_value": "703a61"}
			e := nativePrefixEvidence{modules: map[int][]nativePrefixModule{1: {{name: "m", namespace: "u", implemented: true}}}}
			var counts [2]uint64
			var allocations [2]float64
			for i := range counts {
				h := newNativeHarness(&workCounter{visits: true})
				allocations[i] = testing.AllocsPerRun(3, func() {
					start := h.work.hashUsed
					var result nativePrefixResult
					var err error
					if i == 0 {
						x, err1 := e.operand(n)
						y, err2 := e.operand(n)
						if err1 != nil || err2 != nil {
							t.Fatal(err1, err2)
						}
						result, err = nativePrefixPay(h.pay).compare(&x, &y)
					} else {
						result, err = e.compare(h, n, n)
					}
					if err != nil || result.rc != nativeOK {
						t.Fatal(result, err)
					}
					counts[i] = h.work.hashUsed - start
				})
			}
			t.Logf("namespaces=%d reverse=%t work=%v allocations=%v", size, reverse, counts, allocations)
			if counts[1] < counts[0]+uint64(len(entries))*2 || counts[1] > counts[0]+uint64(len(entries))*160 || allocations[1] > allocations[0]+2 {
				t.Fatal("unbounded XML comparison")
			}
			if _, err := e.compare(newNativeHarness(&workCounter{hashLimit: counts[1] - 1}), n, n); err == nil {
				t.Fatal("ignored XML work limit")
			}
		}
	}
}

// Compare the projection decoder with the two-field response consumer in
// cd815228. Both receive the same successful projection and snapshot inputs.
func TestNativeIncrementalProjectionWork(t *testing.T) {
	for _, size := range []int{16, 64} {
		for _, reverse := range []bool{false, true} {
			values := make([]string, size)
			for i := range values {
				k := i
				if reverse {
					k = size - 1 - i
				}
				values[i] = fmt.Sprintf("%d", k%7)
			}
			wire, err := json.Marshal(values)
			if err != nil {
				t.Fatal(err)
			}
			script := fmt.Sprintf("parse 1 {\"m:c\":{\"ll\":%s}}\nequal 1 1 1\nequal 1 1 1\n", wire)
			rows, out := nativeProjectionControl(t, script)
			main := testing.AllocsPerRun(3, func() {
				var result struct {
					States []any
					Refs   map[int]map[int]any
				}
				if !utf8.Valid(out) || nativeUniqueJSON(out) != nil || json.Unmarshal(out, &result) != nil || len(result.States) == 0 {
					t.Fatal("baseline projection")
				}
			})
			head := testing.AllocsPerRun(3, func() {
				if _, err := nativeDecodeProjection(script, out, rows); err != nil {
					t.Fatal(err)
				}
			})
			t.Logf("siblings=%d reverse=%t projection allocations main=%.0f head=%.0f", size, reverse, main, head)
			if head > 3*main {
				t.Fatal("projection work exceeded limit")
			}
		}
	}
}
