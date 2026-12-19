// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.c (BSD-3-Clause, © CESNET).

//go:build oracle

package data

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func nativePrefixRequest(t *testing.T, name string) string {
	t.Helper()
	//nolint:gosec // Only the four fixed request names in this file reach this helper.
	b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "read", name+".calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNativePrefixRequiredEvidence(t *testing.T) {
	for _, tc := range []struct{ script, channel, module, field string }{
		{"read-empty-prefix", "logs", "", "msg"},
		{"read-empty-prefix", "diagnostics", "", "msg"},
		{"read-prefix", "modules", "m", "namespace"},
		{"read-prefix", "modules", "ietf-yang-types", "namespace"},
		{"read-prefix", "modules", "ietf-yang-types", "revision"},
		{"read-prefix-binding", "modules", "other", "revision"},
	} {
		script := nativePrefixRequest(t, tc.script)
		a := nativeDriver(t, script)
		b := nativeG2Unmodified(t, script, a)
		for _, action := range []string{"delete", "corrupt"} {
			t.Run(strings.Join([]string{tc.channel + tc.module, tc.field, action}, "/"), func(t *testing.T) {
				change := func(rows []nativeDriverResult) []nativeDriverResult {
					changed := 0
					bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
						if tc.module == "" && r["event"] != "equal" {
							return
						}
						for _, item := range nativeEvidenceArray(r[tc.channel]) {
							m := item.(map[string]any)
							if tc.module != "" && nativeByteText(t, m["name"]) != tc.module {
								continue
							}
							if _, ok := m[tc.field]; !ok {
								t.Fatalf("missing original %s", tc.field)
							}
							changed++
							if action == "delete" {
								delete(m, tc.field)
							} else {
								m[tc.field] = hex.EncodeToString([]byte("changed"))
							}
						}
					})
					if changed == 0 {
						t.Fatal("no evidence mutated")
					}
					return bad
				}
				left, right := change(a), change(b)
				if err := nativeG2CompareEvidence(script, left, right); err == nil {
					t.Error("accepted matching prefix evidence defects")
				}
				if err := nativeG2CompareEvidence(script, left, b); err == nil {
					t.Error("accepted left prefix evidence defect")
				}
				if err := nativeG2CompareEvidence(script, a, right); err == nil {
					t.Error("accepted right prefix evidence defect")
				}
			})
		}
	}
}

// nativePrefixEvidence receives closed, already validated snapshots. Retain
// each operand's module view across context switches, keyed by context
// generation. Aliases, copies and reused handles all use the generation
// bound by read.equal, never the node's original script label.
type nativePrefixEvidence struct {
	current int
	modules map[int][]nativePrefixModule
	work    workCounter
	calls   int
}

func (e *nativePrefixEvidence) observe(row nativeDriverResult) error {
	if row.Event == "context" || row.Event == "context-keyless" {
		e.current++
	}
	if row.raw["modules"] == nil || e.modules[e.current] != nil {
		return fmt.Errorf("invalid prefix inventory for context %d", e.current)
	}
	modules := make([]nativePrefixModule, 0, len(row.Modules))
	for _, module := range row.Modules {
		name, err := hex.DecodeString(module.Name)
		if err != nil {
			return err
		}
		namespace, err := hex.DecodeString(module.Namespace)
		if err != nil {
			return err
		}
		revision, err := hex.DecodeString(module.Revision)
		if err != nil {
			return err
		}
		m := nativePrefixModule{name: string(name), namespace: string(namespace), revision: string(revision),
			implemented: module.Implemented, latest: module.Latest&1 != 0}
		modules = append(modules, m)
	}
	e.modules[e.current] = modules
	return nil
}

func (e *nativePrefixEvidence) operand(n map[string]any) (nativePrefixValue, error) {
	ctx := int(n["context_generation"].(float64))
	v := nativePrefixValue{xml: n["prefix_format"] == float64(3), context: ctx, modules: e.modules[ctx]}
	if v.modules == nil {
		return v, fmt.Errorf("missing prefix context %d", ctx)
	}
	wire, ok := n["opaque_value"].(string)
	if !ok {
		return v, fmt.Errorf("missing opaque value")
	}
	text, err := hex.DecodeString(wire)
	if err != nil {
		return v, err
	}
	v.text = string(text)
	if n["prefix_bound"] == true {
		entries := n["prefixes"].([]any)
		v.namespaces = make([]nativePrefixNamespace, len(entries))
		for i, item := range entries {
			ns := item.(map[string]any)
			uri, err := hex.DecodeString(ns["uri"].(string))
			if err != nil {
				return v, err
			}
			v.namespaces[i].uri = string(uri)
			if ns["prefix"] != nil {
				prefix, err := hex.DecodeString(ns["prefix"].(string))
				if err != nil {
					return v, err
				}
				v.namespaces[i].prefix = string(prefix)
			}
		}
	}
	return v, nil
}

func (e *nativePrefixEvidence) equal(raw, snapshot map[string]any, nodes map[float64]map[string]any) error {
	x, y := raw["left_generation"].(float64), raw["right_generation"].(float64)
	options := int(raw["options"].(float64))
	// Native NULL, compiled schema and LYD_COMPARE_OPAQ schema resolution
	// have separate contracts. Neither a child link nor a missing value
	// determines whether a pair reaches the opaque XML branch.
	if x == 0 || y == 0 || options&4 != 0 {
		return nil
	}
	a, b := nodes[x], nodes[y]
	if a["schema"] != nil || b["schema"] != nil {
		return nil
	}
	if a["prefix_format"] != float64(3) && b["prefix_format"] != float64(3) {
		return nil
	}
	walk := nativePrefixWalk{remaining: 4096}
	result, err := e.compareNodes(a, b, nodes, options&1 != 0, &walk)
	if err != nil {
		return err
	}
	if walk.compiled {
		// All preceding opaque values matched. The remaining compiled
		// subtree verdict and its diagnostics stay in the peer projection.
		return nil
	}
	diagnostics, logs := []any{}, []any{}
	if result.code != nativeOK {
		msg := hex.EncodeToString([]byte(result.message))
		diagnostics = append(diagnostics, map[string]any{"msg": msg, "code": float64(result.code), "context_generation": float64(result.context)})
		logs = append(logs, map[string]any{"msg": msg, "code": float64(result.code), "level": float64(0), "line": float64(0)})
	}
	if raw["rc"] != float64(result.rc) || !reflect.DeepEqual(snapshot["diagnostics"], diagnostics) || !reflect.DeepEqual(snapshot["logs"], logs) {
		return fmt.Errorf("prefix comparison %v: Go %+v, native rc=%v diagnostics=%v logs=%v", raw["operation"], result, raw["rc"], snapshot["diagnostics"], snapshot["logs"])
	}
	return nil
}

type nativePrefixWalk struct {
	remaining int
	compiled  bool
}

// Compare opaque descendants in sibling order after the parent value.
// Each link consumes the shared allowance, including empty child values.
func (e *nativePrefixEvidence) compareNodes(a, b map[string]any, nodes map[float64]map[string]any, recursive bool, walk *nativePrefixWalk) (nativePrefixResult, error) {
	if walk.remaining == 0 {
		return nativePrefixResult{}, newNativeHarness(&e.work).refuse("comparison traversal limit")
	}
	walk.remaining--
	pay := nativePrefixPay(newNativeHarness(&e.work).pay)
	unequal := nativePrefixResult{rc: nativeUnequal}
	if a["hash"] != b["hash"] {
		return unequal, nil
	}
	left, err := e.operand(a)
	if err != nil {
		return nativePrefixResult{}, err
	}
	right, err := e.operand(b)
	if err != nil {
		return nativePrefixResult{}, err
	}
	e.calls++
	result, err := pay.compare(&left, &right)
	if err != nil || result.rc != nativeOK || !recursive {
		return result, err
	}
	x, y := a["first"].(float64), b["first"].(float64)
	for x != 0 && y != 0 {
		if err := pay(1); err != nil {
			return nativePrefixResult{}, err
		}
		a, b = nodes[x], nodes[y]
		if a["schema"] != nil || b["schema"] != nil {
			if a["schema"] == nil || b["schema"] == nil {
				return unequal, nil
			}
			walk.compiled = true
			return result, nil
		}
		result, err = e.compareNodes(a, b, nodes, true, walk)
		if err != nil || result.rc != nativeOK || walk.compiled {
			return result, err
		}
		x, y = a["next"].(float64), b["next"].(float64)
	}
	if x != y {
		return unequal, nil
	}
	return result, nil
}

func TestNativePrefixLive(t *testing.T) {
	for _, tc := range []struct {
		name         string
		count, calls int
	}{{"read-empty-prefix", 6, 6}, {"read-retained-diagnostics", 3, 2}, {"read-prefix", 16, 16}, {"read-prefix-binding", 10, 10}} {
		t.Run(tc.name, func(t *testing.T) {
			script := nativePrefixRequest(t, tc.name)
			for _, verbose := range []bool{false, true} {
				left := nativeDriverReplay(t, script, "", verbose)
				right := nativeDriverReplayPath(t, script, "", verbose, nativeComparisonDriver())
				if err := nativeG2CompareEvidence(script, left, right, tc.calls); err != nil {
					t.Fatal(err)
				}
				count := 0
				for _, r := range left {
					if r.Event == "equal" {
						count++
					} else if r.RC != nativeOK && !strings.Contains(r.Event, ".") {
						t.Fatalf("setup failed: %s %d", r.Event, r.RC)
					}
				}
				if count != tc.count {
					t.Fatalf("completed %d equality commands, want %d", count, tc.count)
				}
			}
		})
	}
}

func TestNativePrefixBinding(t *testing.T) {
	script := nativePrefixRequest(t, "read-prefix-binding")
	a := nativeDriver(t, script)
	b := nativeG2Unmodified(t, script, a)
	for _, defect := range []string{"exchange", "missing", "drop-binding", "wrong-format", "context", "outcome"} {
		t.Run(defect, func(t *testing.T) {
			mutate := func(rows []nativeDriverResult) []nativeDriverResult {
				changed := 0
				bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
					if defect == "outcome" && r["operation"] == float64(5) {
						r["rc"] = float64(0)
						changed++
					}
					for _, item := range nativeEvidenceArray(r["nodes"]) {
						n := item.(map[string]any)
						if n["alive"] != true || n["opaque_value"] != "703a78" {
							continue
						}
						switch defect {
						case "exchange":
							if n["creation_operation"] != float64(1) {
								continue
							}
							entry := n["prefixes"].([]any)[1].(map[string]any)
							if nativeByteText(t, entry["uri"]) == "urn:m" {
								entry["uri"] = hex.EncodeToString([]byte("urn:other"))
							} else {
								entry["uri"] = hex.EncodeToString([]byte("urn:m"))
							}
						case "missing":
							delete(n, "prefixes")
						case "drop-binding":
							delete(n, "prefixes")
							n["prefix_bound"] = false
						case "wrong-format":
							delete(n, "prefixes")
							n["prefix_bound"], n["prefix_format"] = false, float64(4)
						case "context":
							if n["id"] != float64(6) {
								continue
							}
							n["context_generation"], n["context"] = float64(1), float64(0)
						default:
							continue
						}
						changed++
					}
				})
				if changed == 0 {
					t.Fatal("no prefix defect injected")
				}
				return bad
			}
			if err := nativeG2CompareEvidence(script, mutate(a), mutate(b)); err == nil {
				t.Fatal("accepted matching prefix binding defect")
			}
		})
	}
}

// Keep scanner integers exact. A typed zero alone would also accept a
// missing or null field, so require the exact six non-null wire members.
type nativeScannerRecord struct {
	Input             string
	Begin, RC, Length int
	Prefix            bool
	Next              int
}

func nativeScanRecord(row []byte) (nativeScannerRecord, error) {
	var r nativeScannerRecord
	if err := nativeUniqueJSON(row); err != nil {
		return r, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(row, &fields); err != nil {
		return r, err
	}
	if len(fields) != 6 {
		return r, fmt.Errorf("invalid scanner field count")
	}
	for name, dst := range map[string]any{"input": &r.Input, "begin": &r.Begin, "length": &r.Length, "rc": &r.RC, "prefix": &r.Prefix, "next": &r.Next} {
		v := fields[name]
		if len(v) == 0 || string(v) == "null" {
			return r, fmt.Errorf("missing scanner %s", name)
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return r, err
		}
	}
	n := len(r.Input) / 2
	if n > 511 || len(r.Input)%2 != 0 || strings.Trim(r.Input, "0123456789abcdef") != "" ||
		r.Begin < 0 || r.Begin > n || r.Length < 0 || r.Length > n-r.Begin || r.RC != 0 && r.RC != int(nativeInvalid) ||
		(r.Next != -1 && (r.Next <= r.Begin || r.Next >= n)) {
		return r, fmt.Errorf("invalid scanner bytes or offsets")
	}
	return r, nil
}

// Compare every scanner call, including failures and offsets after a rescan,
// directly with the pinned native symbol in each build.
func TestValuePrefixNativeScanner(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	samples := []string{"", "\x00", "\x00p:x", "p:\x00x", "a\x00", "a:b:c:d", "!p:x/q:y", "p:", "p::x", "a.b-c_d:zz", "a\u0301:b", ":value",
		"\xc0\x80", "\xf0\x81\x80\x80:v", "\xf0\x80\xbf\xbf", "\xed\xa0\x80", "\xf4\x90\x80\x80", "\xe2\x82", "\xf0\x90\x80", "\xffp:v", strings.Repeat("x", 511)}
	for _, c := range []rune{'A', '_', ':', '-', '.', 0xb7, 0xbf, 0xc0, 0xd7, 0xf7, 0x2ff, 0x300, 0x36f, 0x370, 0x37e, 0x1fff, 0x200c, 0x200e, 0x203f, 0x2040, 0x2070, 0x218f, 0x2c00, 0x2ff0, 0x3001, 0xd7ff, 0xf900, 0xfdd0, 0xfffd, 0xfffe, 0x10000, 0xeffff, 0xf0000, 0x10ffff} {
		for _, pattern := range []string{"%c:x", "a%c:x", "!%c:b/q:", "p:%c:q"} {
			samples = append(samples, fmt.Sprintf(pattern, c))
		}
	}
	for _, driver := range []string{os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), nativeComparisonDriver()} {
		calls := 0
		for _, s := range samples {
			input := hex.EncodeToString([]byte(s))
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			//nolint:gosec // Configured native driver and fixed hex-encoded scanner inputs.
			cmd := exec.CommandContext(ctx, driver, "--value-prefix", input)
			output, err := nativeCommandOutput(cmd)
			cancel()
			if err != nil {
				t.Fatalf("native scan %q: %v", input, err)
			}
			rows, err := nativeTranscriptRows(output)
			if err != nil {
				t.Fatal(err)
			}
			pay := nativePrefixPay(newNativeHarness(&workCounter{}).pay)
			begin := 0
			for _, row := range rows {
				if begin < 0 {
					t.Fatalf("extra scanner result for %q", input)
				}
				got, err := pay.scan(s, begin)
				if err != nil {
					t.Fatal(err)
				}
				native, err := nativeScanRecord(row)
				if err != nil {
					t.Fatal(err)
				}
				expected := nativeScannerRecord{input, begin, int(got.rc), got.length, got.prefix, got.next}
				if expected != native {
					t.Fatalf("scanner disagreement: Go %v native %v", expected, native)
				}
				begin = got.next
				calls++
			}
			if begin >= 0 {
				t.Fatalf("incomplete scanner results for %q", input)
			}
		}
		t.Logf("%d scanner inputs, %d calls", len(samples), calls)
	}
}
