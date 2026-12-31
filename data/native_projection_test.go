// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// The Python projection has one lane for peers and two local registries.
// Reconstruct coverage from the validated input, including a terminal
// snapshot but excluding instrumented observations between commands.
type nativeProjectionRow struct {
	Event     string
	Operation int
	RC        *int
	Visits    int
	Nodes     []nativeCursorRow
}

func (p *nativeIdentityEvidence) check(script string, rows []json.RawMessage) error {
	if len(p.States) == 0 || p.Refs == nil || p.Dirty == nil {
		return fmt.Errorf("incomplete projection")
	}
	states := p.States
	take := func(op int, event string) ([]any, error) {
		if len(states) > 0 {
			entry, _ := states[0].([]any)
			if len(entry) == 3 && entry[0] == float64(op) && entry[1] == event {
				if value, ok := entry[2].([]any); ok {
					states = states[1:]
					return value, nil
				}
			}
		}
		return nil, fmt.Errorf("missing projection %d %s", op, event)
	}
	var previous []nativeCursorRow
	var refs map[int]any
	snapshots, dirty := 0, 0
	var checking bool
	for _, line := range strings.Split(script, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 0 && (fields[0] == "equal" || fields[0] == "read-instance" || fields[0] == "read-value") {
			checking = true
			break
		}
	}
	for _, raw := range rows {
		var row nativeProjectionRow
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		op, event := row.Operation, row.Event
		if row.Nodes == nil {
			switch event {
			case "allocation.address-reuse", "table.address-reuse", "read.compare":
				continue
			}
			complete, err := take(op, event+".complete")
			if err != nil {
				return err
			}
			if err := row.checkResult(complete, raw); err != nil {
				return err
			}
			switch event {
			case "read.equal", "read.schema", "read.first-sibling", "read.instance", "read.opaque", "read.null":
				record, err := take(op, event)
				if err != nil {
					return err
				}
				if len(record) < 2 || record[0] != float64(op) {
					return fmt.Errorf("wrong projected read operation %d", op)
				}
			}
			continue
		}
		boundary := strings.HasPrefix(event, "boundary.")
		if op != 0 && !boundary && strings.Contains(event, ".") {
			continue
		}
		if event == "new-path" || event == "repeat-key" || event == "key-step" || event == "parse-op" || event == "any-text" || event == "any-copy" || event == "prefix-replace" {
			visits, err := take(op, "producer.visits")
			if err != nil || len(visits) != 1 || visits[0] != float64(row.Visits) || row.Visits < 1 || row.Visits > 4096 {
				return fmt.Errorf("wrong producer visits at %d", op)
			}
		}
		live, err := take(op, "identity.state")
		if err != nil {
			return err
		}
		envelope, err := take(op, "envelope")
		if err != nil {
			return err
		}
		if len(live) != 2 || len(envelope) != 10 || envelope[0] != event || row.RC == nil || envelope[1] != float64(*row.RC) {
			return fmt.Errorf("wrong snapshot projection at %d", op)
		}
		if event == "boundary.retained-dangling-links" {
			if _, err := take(op, "retained.storage"); err != nil {
				return err
			}
		}
		current := p.Refs[op]
		if err := row.checkRefs(refs, current, live[0]); err != nil {
			return err
		}
		refs = current
		snapshots++
		if checking && !boundary && op > 0 && !strings.HasPrefix(event, "read-") && event != "equal" && event != "child" && event != "rewind" {
			if err := row.checkDirty(previous, p.Dirty[op]); err != nil {
				return err
			}
			if len(p.Dirty[op]) != 0 {
				dirty++
			}
		}
		previous = row.Nodes
	}
	if len(states) != 0 || snapshots != len(p.Refs) || dirty != len(p.Dirty) {
		return fmt.Errorf("inconsistent projection coverage")
	}
	return nil
}

// The canonical dictionary is a sequence of unique [field, value] pairs.
func (r nativeProjectionRow) checkResult(complete []any, raw json.RawMessage) error {
	fields := make(map[string]any, len(complete))
	for _, item := range complete {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			return fmt.Errorf("invalid projected result")
		}
		name, ok := pair[0].(string)
		if _, duplicate := fields[name]; !ok || duplicate {
			return fmt.Errorf("invalid projected result field")
		}
		fields[name] = pair[1]
	}
	var original map[string]any
	if err := json.Unmarshal(raw, &original); err != nil {
		return err
	}
	for _, field := range []string{"request", "json", "value", "name"} {
		got, exists := fields[field]
		want, present := original[field]
		if exists != present || !reflect.DeepEqual(got, want) {
			return fmt.Errorf("wrong projected %s", field)
		}
	}
	if fields["operation"] != float64(r.Operation) || fields["event"] != r.Event || fields["request"] == nil {
		return fmt.Errorf("wrong projected result at %d", r.Operation)
	}
	if rc, ok := fields["rc"]; ok != (r.RC != nil) || ok && rc != float64(*r.RC) {
		return fmt.Errorf("wrong projected status at %d", r.Operation)
	}
	return nil
}

func (r nativeProjectionRow) checkRefs(old, current map[int]any, live any) error {
	entries, ok := live.([]any)
	if current == nil || !ok {
		return fmt.Errorf("missing projected references at %d", r.Operation)
	}
	want := len(old)
	keys := make(map[[2]int]nativeCursorRow, len(entries))
	for i, node := range r.Nodes {
		g := i + 1
		if cursorNumber(node, "generation") != g {
			return fmt.Errorf("wrong projection generation")
		}
		if prior := old[g]; prior != nil {
			if !reflect.DeepEqual(prior, current[g]) {
				return fmt.Errorf("changed reference %d", g)
			}
		} else if node["alive"] == true {
			want++
		}
		if node["alive"] != true {
			continue
		}
		key, ok := current[g].([]any)
		if !ok || len(key) != 2 || key[0] != node["creation_operation"] {
			return fmt.Errorf("wrong reference %d", g)
		}
		n, ok := key[1].(float64)
		if !ok || n < 1 || n > 65535 || n != float64(int(n)) {
			return fmt.Errorf("wrong reference ordinal")
		}
		keys[[2]int{cursorNumber(node, "creation_operation"), int(n)}] = node
	}
	if len(current) != want || len(keys) != len(entries) {
		return fmt.Errorf("incomplete projected references at %d", r.Operation)
	}
	for _, item := range entries {
		pair, ok := item.([]any)
		if !ok || len(pair) != 2 {
			return fmt.Errorf("invalid projected allocation")
		}
		key, _ := pair[0].([]any)
		if len(key) != 2 {
			return fmt.Errorf("missing projection key")
		}
		var id [2]int
		for i, v := range key {
			x, ok := v.(float64)
			if !ok || x != float64(int(x)) {
				return fmt.Errorf("wrong projection key")
			}
			id[i] = int(x)
		}
		if keys[id] == nil {
			return fmt.Errorf("unbound projection key")
		}
		node := keys[id]
		payload, ok := pair[1].([]any)
		if node["current"] == "unsafe-native-links" {
			if !ok || len(payload) != 1 || payload[0] != "unsafe-native-links" {
				return fmt.Errorf("wrong unsafe state")
			}
		} else {
			_, hints := node["hints"]
			if slots, multiple := node["rb_slots"].([]any); multiple {
				if !ok || len(payload) != 24 || !reflect.DeepEqual(payload[23], nativeMoveSlots(slots, current)) {
					return fmt.Errorf("invalid projected sorting slots")
				}
				payload = payload[:23]
			}
			if !ok || !hints && len(payload) != 23 || hints && (len(payload) != 24 || payload[23] != node["hints"]) {
				return fmt.Errorf("invalid projected allocation payload")
			}
			if !nativeProjectionPrefixes(node, payload[11]) {
				return fmt.Errorf("wrong projected prefix array")
			}
			for i, k := range [...]string{"", "module", "schema", "value", "flags", "", "", "nodetype", "key", "prefix_format", "prefix_bound", "", "", "hash", "context", "metadata", "opaque_name", "opaque_module", "opaque_prefix", "opaque_value"} {
				if k != "" && !reflect.DeepEqual(payload[i], node[k]) {
					return fmt.Errorf("wrong projected node %s", k)
				}
			}
		}
		delete(keys, id)
	}
	return nil
}

// Visit each dirty ancestor at most once in each forest. The full input
// already went through the bounded transport and closed snapshot validator.
func (r nativeProjectionRow) checkDirty(old []nativeCursorRow, got []int) error {
	if len(old) > len(r.Nodes) {
		return fmt.Errorf("lost allocation history")
	}
	want := map[int]bool{}
	var changes []int
	for i, node := range old {
		if !reflect.DeepEqual(node, r.Nodes[i]) {
			changes = append(changes, i+1)
		}
	}
	for _, view := range [][]nativeCursorRow{old, r.Nodes} {
		seen := map[int]bool{}
		for _, changed := range changes {
			for g := changed; g != 0 && !seen[g]; g = cursorNumber(view[g-1], "parent") {
				if g < 1 || g > len(view) {
					return fmt.Errorf("invalid dirty ancestor")
				}
				seen[g], want[g] = true, true
			}
		}
	}
	for _, g := range got {
		if !want[g] {
			return fmt.Errorf("unexpected invalidation %d at %d", g, r.Operation)
		}
		delete(want, g)
	}
	if len(want) != 0 {
		return fmt.Errorf("missing invalidations at %d", r.Operation)
	}
	return nil
}

// Integer map keys in encoding/json also accept aliases such as "01".
func projectionKeys(raw json.RawMessage, nested bool) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if fields == nil {
		return fmt.Errorf("null projected registry")
	}
	for name, v := range fields {
		n, err := strconv.Atoi(name)
		if err != nil || n < 0 || strconv.Itoa(n) != name {
			return fmt.Errorf("invalid projection index %q", name)
		}
		if nested {
			if err := projectionKeys(v, false); err != nil {
				return err
			}
		}
	}
	return nil
}

func nativeProjectionPrefixes(node nativeCursorRow, projected any) bool {
	raw, present := node["prefixes"]
	if !present {
		return projected == nil
	}
	want, ok := raw.([]any)
	got, array := projected.([]any)
	if !ok || !array || len(want) != len(got) {
		return false
	}
	for i, entry := range want {
		pair, ok := entry.(map[string]any)
		if !ok || !reflect.DeepEqual(got[i], []any{[]any{"prefix", pair["prefix"]}, []any{"uri", pair["uri"]}}) {
			return false
		}
	}
	return true
}

func nativeMoveSlots(slots []any, refs map[int]any) []any {
	ref := func(row nativeCursorRow, key string) any {
		g := cursorNumber(row, key)
		if g == 0 {
			return float64(0)
		}
		return refs[g]
	}
	out := make([]any, 0, len(slots))
	for _, v := range slots {
		slot := v.(nativeCursorRow)
		edges := []any{}
		for _, raw := range nativeEvidenceArray(slot["rb"]) {
			edge := raw.(nativeCursorRow)
			edges = append(edges, []any{ref(edge, "owner"), ref(edge, "node"), ref(edge, "parent"), ref(edge, "left"), ref(edge, "right"), edge["color"]})
		}
		out = append(out, []any{ref(slot, "origin"), ref(slot, "owner"), ref(slot, "rb_root"), ref(slot, "rb_stored_root"), edges})
	}
	return out
}
