// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data.h and src/tree_data_common.c (BSD-3-Clause, © CESNET).

//go:build oracle

package data

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The driver emits bindings in ascending handle order. An explicit
// observation parent must resolve independently of the lookup start.
func (v nativeCursorView) observer(before, row nativeCursorRow) error {
	request := row["request"].([]any)
	handle := 0
	if len(request) > 3 {
		wire := request[3].(string)
		var token [1023]byte
		if len(wire) > len(token)*2 {
			return fmt.Errorf("oversized observer handle")
		}
		if err := v.h.pay(uint64(len(wire) / 2)); err != nil {
			return err
		}
		n, err := hex.Decode(token[:], []byte(wire))
		if err != nil {
			return err
		}
		handle, err = strconv.Atoi(string(token[:n]))
		if err != nil || handle < 0 || handle >= 4096 {
			return fmt.Errorf("invalid observer handle")
		}
	}
	owner := cursorNumber(row, "queried_parent")
	if handle == 0 {
		parent := 0
		if start := cursorNumber(row, "start_generation"); start != 0 {
			node, err := v.node(start)
			if err != nil {
				return err
			}
			parent = cursorNumber(node, "parent")
		}
		if owner != parent {
			return fmt.Errorf("incorrect implicit observer")
		}
		return nil
	}
	bindings := before["bindings"].([]any)
	lo, hi := 0, len(bindings)
	for lo < hi {
		if err := v.h.pay(1); err != nil {
			return err
		}
		mid := lo + (hi-lo)/2
		binding := bindings[mid].(nativeCursorRow)
		switch h := cursorNumber(binding, "handle"); {
		case h < handle:
			lo = mid + 1
		case h > handle:
			hi = mid
		default:
			if cursorNumber(binding, "generation") != owner {
				return fmt.Errorf("wrong observer generation")
			}
			node, err := v.node(owner)
			if err != nil {
				return err
			}
			if cursorNumber(node, "nodetype")&0x0711 == 0 { // LYD_NODE_INNER
				return fmt.Errorf("non-inner selection observer")
			}
			return nil
		}
	}
	return fmt.Errorf("unbound selection observer")
}

func (c nativeCursor) observe(h *nativeHarness, before nativeCursorRow, row nativeDriverResult) (nativeCursor, error) {
	return c.observeWith(h, before, row, &nativeMemo{}, nil)
}

func (c nativeCursor) observeWith(h *nativeHarness, before nativeCursorRow, row nativeDriverResult, memo *nativeMemo, prefixes *nativePrefixEvidence) (nativeCursor, error) {
	v := nativeCursorView{h, nativeEvidenceArray(before["nodes"]), nativeEvidenceArray(before["schemas"])}
	raw := row.raw
	if row.Event != "read.cursor" {
		if err := v.observer(before, raw); err != nil {
			return c, err
		}
	}
	winner := cursorNumber(raw, "winner")
	rc := nativeNotFound
	var result nativeCursor
	var err error
	switch row.Event {
	case "read.cursor":
		action, decodeErr := hex.DecodeString(raw["request"].([]any)[1].(string))
		if decodeErr != nil {
			return c, decodeErr
		}
		var from, visits int
		result, from, visits, err = c.step(v, string(action))
		if err != nil {
			return c, err
		}
		if cursorNumber(raw, "from_generation") != from || cursorNumber(raw, "visits") != visits || cursorNumber(raw, "selection_operation") != c.selection {
			return c, fmt.Errorf("wrong cursor origin or visits")
		}
	case "read.selection.run", "read.selection.schema":
		target, err := v.node(cursorNumber(raw, "target_generation"))
		if err != nil {
			return c, err
		}
		result.schema = cursorNumber(target, "schema_identity")
		result.safe = row.Event == "read.selection.run"
		result.current, err = v.selectSchema(cursorNumber(raw, "start_generation"), result.schema)
		if err != nil {
			return c, err
		}
		if result.safe && result.current != 0 {
			n, err := v.node(result.current)
			if err != nil {
				return c, err
			}
			if cursorNumber(n, "schema_identity") != result.schema {
				result.current = 0
			}
		}
	case "read.selection.opaque":
		result.current, err = v.opaque(cursorNumber(raw, "start_generation"), raw["name"].(string))
		if err != nil {
			return c, err
		}
	case "read.selection.instance", "read.selection.value":
		err = memo.touch(v, func(probe *nativeComparison) error {
			probe.xml = prefixes.compare
			probe.calls, _ = raw["comparisons"].([]any)
			wantCalls := before["allocation_scope"] == "every-allocation" && (row.Event == "read.selection.instance" || raw["typed"] != nil)
			if wantCalls != (probe.calls != nil) {
				return fmt.Errorf("wrong public comparison lane")
			}
			var e error
			result.current, rc, e = probe.selection(raw)
			if e != nil {
				return e
			}
			if probe.used != len(probe.calls) {
				return fmt.Errorf("extra selection callback")
			}
			if rc != row.RC || result.current != winner {
				return fmt.Errorf("wrong instance selection %d, want %d", winner, result.current)
			}
			return nil
		})
		if err != nil {
			return c, err
		}
	default:
		return c, fmt.Errorf("unknown cursor event %s", row.Event)
	}
	var parent, prev, next int
	if result.current != 0 {
		n, err := v.node(result.current)
		if err != nil {
			return c, err
		}
		rc = nativeOK
		parent, prev, next = cursorNumber(n, "parent"), cursorNumber(n, "prev"), cursorNumber(n, "next")
	}
	if row.Event != "read.cursor" {
		result.selection, result.saved = row.Operation, next
	} else if cursorNumber(raw, "prev_generation") != prev || result.saved != next {
		return c, fmt.Errorf("wrong cursor predecessor or saved successor")
	}
	if result.current != winner || rc != row.RC || cursorNumber(raw, "current_parent") != parent || cursorNumber(raw, "next_generation") != next {
		return c, fmt.Errorf("wrong cursor position: want generation %d parent %d next %d rc %d", result.current, parent, next, rc)
	}
	return result, nil
}

func nativeCursorRequest(t *testing.T, name string) string {
	t.Helper()
	//nolint:gosec // Fixed names in the cursor inventory.
	b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "cursor", name+".calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNativeCursorLive(t *testing.T) {
	for _, name := range []string{"move", "safe", "foreign", "opaque", "remote", "history"} {
		script := nativeCursorRequest(t, name)
		for _, verbose := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/events=%t", name, verbose), func(t *testing.T) {
				left := nativeDriverReplay(t, script, "", verbose)
				right := nativeDriverReplayPath(t, script, "", verbose, nativeComparisonDriver())
				if err := nativeG2CompareEvidence(script, left, right); err != nil {
					t.Fatal(err)
				}
				for _, rows := range [][]nativeDriverResult{left, right} {
					steps := 0
					for _, row := range rows {
						if row.Event == "read.cursor" {
							steps++
						}
						if row.Event == "read.selection.instance" && name == "remote" {
							if row.Operation == 20 && (row.WinnerScript != 12 || row.ParentScript != 10) || row.Operation == 29 && row.RC != nativeNotFound {
								t.Fatalf("wrong remote continuation: %v", row.raw)
							}
						}
					}
					if steps == 0 {
						t.Fatal("missing cursor steps")
					}
				}
			})
		}
	}
}

func TestNativeCursorRefusals(t *testing.T) {
	cases := strings.Split(strings.TrimSuffix(nativeCursorRequest(t, "refuse"), "\n"), "\n\n")
	if len(cases) != 29 {
		t.Fatalf("cursor refusal inventory: %d", len(cases))
	}
	cases = append(cases, nativeRefusalPrefix(cases[len(cases)-1])+"read-cursor \xff")
	for i, script := range cases {
		t.Run(fmt.Sprint(i+1), func(t *testing.T) { nativePreconditionRequest(t, script+"\n") })
	}
}

func TestNativeCursorEvidence(t *testing.T) {
	const script = "root 1 c\nterm 2 1 ll a\nterm 3 1 ll b\nread-run 3 2 1\nread-cursor next\n"
	left := nativeDriver(t, script)
	right := nativeG2Unmodified(t, script, left)
	for _, field := range []string{"selection_operation", "from_generation", "winner", "current_parent", "prev_generation", "next_generation", "visits", "rc"} {
		t.Run(field, func(t *testing.T) {
			change := func(rows []nativeDriverResult) []nativeDriverResult {
				return nativeG2CloneRows(t, rows, func(r map[string]any) {
					if r["event"] == "read.cursor" {
						r[field] = r[field].(float64) + 1
					}
				})
			}
			a, b := change(left), change(right)
			for _, pair := range [][2][]nativeDriverResult{{left, b}, {a, right}, {a, b}} {
				if err := nativeG2CompareEvidence(script, pair[0], pair[1]); err == nil {
					t.Fatalf("accepted corrupted cursor %s", field)
				}
			}
		})
	}
}

func (m *nativeMemo) equality(h *nativeHarness, before, row nativeCursorRow, prefixes *nativePrefixEvidence) error {
	v := nativeCursorView{h, nativeEvidenceArray(before["nodes"]), nativeEvidenceArray(before["schemas"])}
	return m.touch(v, func(c *nativeComparison) error {
		c.xml = prefixes.compare
		equal, err := c.single(cursorNumber(row, "left_generation"), cursorNumber(row, "right_generation"), cursorNumber(row, "options"))
		if err != nil {
			return err
		}
		want := nativeUnequal
		if equal {
			want = nativeOK
		}
		if row["rc"] != float64(want) {
			return fmt.Errorf("wrong incremental equality: want %d", want)
		}
		return nil
	})
}
