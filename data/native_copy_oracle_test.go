// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/vibe-ports/yang/internal/schema"
)

func nativeCopyInput(t *testing.T, name string) string {
	t.Helper()
	dir := os.DirFS(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "copy"))
	b, err := fs.ReadFile(dir, name+".calls")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func nativeRefusalParagraphs(script string) []string {
	return strings.Split(strings.TrimSuffix(script, "\n"), "\n\n")
}

func TestNativeCopyRefusals(t *testing.T) {
	// Each copy test has private driver processes and reads immutable fixtures.
	// Keep the four replays of a request serial for projection comparison.
	t.Parallel()
	requests := nativeRefusalParagraphs(nativeCopyInput(t, "refuse"))
	if len(requests) != 17 {
		t.Fatal("missing copy refusals")
	}
	for i, request := range requests {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) {
			nativeRefusalContract(t, request+"\n", nativeRefusalPrefix(request+"\n"), 0, "copy/refuse-"+strconv.Itoa(i+1), "--read-schema")
		})
	}
}

// Physical position normalizes internal generations with no script handle.
// Compare both next links and all free slots, including retained empty tables.
func checkCopyImage(t *testing.T, row nativeDriverResult, p *nativeChild, n map[string]any) {
	t.Helper()
	checkCopyBindings(t, row, p, n, nil, nil)
}

// A retained schema occurrence may reference a live node in another forest.
func checkCopyBindings(t *testing.T, row nativeDriverResult, p *nativeChild, n map[string]any, remote *nativeChild, generation any) {
	t.Helper()
	all := nativeEvidenceArray(row.raw["nodes"])
	if n["hash"] != float64(p.node.hash) || n["flags"] != float64(p.node.flags) || n["context_generation"] != float64(p.binding.ctx.id) {
		t.Fatalf("operation %d: hash/flags/context %v %v %v want %v %v %v", row.Operation, n["hash"], n["flags"], n["context_generation"], p.node.hash, p.node.flags, p.binding.ctx.id)
	}
	if p.node.schema == nil {
		v := p.binding.prefix
		if (n["prefix_format"] == float64(3)) != v.xml {
			t.Fatal("wrong prefix format")
		}
		if v.namespaces != nil {
			entries := nativeEvidenceArray(n["prefixes"])
			if len(entries) != len(v.namespaces) {
				t.Fatal("wrong namespace count")
			}
			for i, ns := range v.namespaces {
				entry := entries[i].(map[string]any)
				var key any
				if ns.prefix != "" {
					key = hex.EncodeToString([]byte(ns.prefix))
				}
				if entry["prefix"] != key || entry["uri"] != hex.EncodeToString([]byte(ns.uri)) {
					t.Fatal("wrong prefix entry")
				}
			}
		}
		if n["opaque_value"] != hex.EncodeToString([]byte(v.text)) || n["prefix_bound"] != (v.namespaces != nil) || n["hints"] != float64(p.binding.hints) {
			t.Fatalf("operation %d: opaque value or capture", row.Operation)
		}
	} else if isAny(p.node.schema) {
		var want any
		if p.binding.text != nil {
			want = hex.EncodeToString([]byte(*p.binding.text))
		}
		if value, ok := n["value"]; !ok || value != want || n["hints"] != float64(p.binding.hints) || n["table"] != nil {
			t.Fatal("any text, hints or table")
		}
	} else if p.node.schema.Kind == schema.Leaf || p.node.schema.Kind == schema.LeafList {
		if n["value"] != hex.EncodeToString([]byte(p.node.value.Canonical())) {
			t.Fatalf("operation %d: copied value %v", row.Operation, n["value"])
		}
		return
	}
	position := map[any]int{}
	var nodes []*Node
	first := n["first"]
	previous := n["tail"]
	var prior *nativeChild
	if p.first == nil && previous != float64(0) {
		t.Fatal("unexpected tail")
	}
	for c := p.first; c != nil; c = c.next {
		if first == nil || first == float64(0) || position[first] != 0 || c.parent != p || c.prev == nil || prior != nil && c.prev != prior || c.next == nil && p.first.prev != c {
			t.Fatal("broken copied links")
		}
		id, ok := first.(float64)
		if !ok || id < 1 || id > float64(len(all)) || id != float64(int(id)) {
			t.Fatal("invalid child generation")
		}
		child := all[int(id)-1].(map[string]any)
		prior = c
		if child["parent"] != n["generation"] || child["prev"] != previous || c.next == nil && first != n["tail"] {
			t.Fatal("wrong native parent, previous or tail link")
		}
		previous = first
		nodes = append(nodes, c.node)
		position[first] = len(nodes)
		checkCopyImage(t, row, c, child)
		first = child["next"]
	}
	if first != float64(0) {
		t.Fatal("extra copied children")
	}
	table := row.Nodes[int(n["generation"].(float64))-1].Table
	if table.Present != p.binding.table.present {
		t.Fatal("table presence")
	}
	if !table.Present {
		return
	}
	if remote != nil {
		nodes = append(nodes, remote.node)
		position[generation] = len(nodes)
	}
	expected := table.nativeImage
	expected.Chains = slices.Clone(expected.Chains)
	raw := nativeEvidenceArray(n["table"].(map[string]any)["chains"])
	for i, item := range raw {
		expected.Chains[i].Node = position[item.(map[string]any)["generation"]]
	}
	actual := nativeObserve(t, &p.binding.table, nodes, nativeOK)
	if !reflect.DeepEqual(expected, actual) {
		t.Fatalf("operation %d: got %+v want %+v", row.Operation, actual, expected)
	}
}

func replayCopyModel(t *testing.T, name, script string, rows []nativeDriverResult) {
	t.Helper()
	_, text, _ := strings.Cut(script, "\ncontext ")
	module, _, _ := strings.Cut(text, "\n")
	if name == "prefix" {
		module = copyModule
	}
	p := newCopyProbe(t, module)

	states := map[int]nativeDriverResult{}
	for _, row := range rows {
		states[row.Operation] = row
	}
	check := func(op, id int, c *nativeChild) {
		t.Helper()

		row := states[op]
		checkCopyImage(t, row, c, nativeCandidateNodes(row)[id])
	}
	s := p.top[0]
	switch name {
	case "capacity", "partial", "suffix":
		if name == "partial" {
			src := p.build(s, "P", "Q", "KpfzBg==", "QQ==")
			check(6, 1, src)
			if p.childRC != nativeInternal {
				t.Fatal("lost partial-build diagnostic")
			}
			check(8, 6, p.dup(src, nil, p.ctx, dupRecursive))
			if states[7].RC != nativeNotFound || states[10].RC != nativeOK || states[11].RC != nativeNotFound {
				t.Fatal("wrong lookup after partial registration")
			}
			return
		}
		src := p.build(s, "P", "Q", "QQ==", "Qg==", "Qw==")
		if name == "suffix" {
			anyNode := p.node(opIndexModule(t, reviewDiffSet(t, copyModule)).Top[0], "")
			first := src.first.next.next
			p.must(func() error { return p.adoptPayload(anyNode, first) })
			if anyNode.first != first || first.prev == nil || first.prev != first.next.next || anyNode.binding.table.present {
				t.Fatal("partial adoption lost suffix")
			}
			check(10, 1, src)
			return
		}
		remove := func() { p.must(func() error { return p.unlink(&src.binding.table, src.first.prev) }) }
		remove()
		remove()
		check(9, 1, src)
		check(10, 10, p.dup(src, nil, p.ctx, dupRecursive))
		check(12, 11, p.dup(src, nil, p.ctx, 0))
		remove()
		check(14, 12, p.dup(src, nil, p.ctx, dupRecursive))
		remove()
		remove()
		d := p.dup(src, nil, p.ctx, dupRecursive)
		check(18, 13, d)
		if states[19].RC != nativeNotFound {
			t.Fatal("empty copy lookup")
		}
		p.must(func() error { return p.insert(&d.binding.table, nil, d, p.node(s.Children[1], "R"), nil) })
		check(21, 13, d)
	case "keys":
		src := p.build(s, "A", "B", "D", "E", "Q", "Z")
		d := p.dup(src, nil, p.ctx, 0)
		check(3, 2, d)
		table := d.binding.table
		if p.dup(src.first.next.next, d, p.ctx, 0) != d.first.next.next || d.binding.table != table {
			t.Fatal("existing key reinserted")
		}
		check(5, 2, d)
		check(7, 5, p.dup(src, nil, p.ctx, dupRecursive))
	case "order":
		src := p.build(s, "4", "1")
		dst := p.node(s, "")
		for c := src.first; c != nil; c = c.next {
			p.dup(c, dst, p.ctx, dupNoMeta|dupNoLyds)
		}
		check(7, 4, dst)
		check(8, 7, p.dup(dst, nil, p.ctx, dupRecursive))
	case "parents":
		list := p.build(s.Children[0], "K", "Q")
		nativeModelLink(p.node(s, ""), list)
		key := p.dup(list.first, nil, p.ctx, dupWithParents)
		if key.parent.first != key || key.next != nil || key.parent.parent == nil {
			t.Fatal("new parent key reuse")
		}
		check(6, 5, key)
		check(7, 6, p.dup(list.first.next, nil, p.ctx, dupWithParents))
		sn := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
		l := sn.Children[0]
		ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{s: sn, list.node.schema: l, list.first.node.schema: l.Children[0], list.first.next.node.schema: l.Children[1]}}
		dst := p.node(sn, "")
		dst.binding.ctx = ctx
		p.dup(list.first.next, dst, ctx, dupWithParents)
		check(10, 7, dst)
		if p.dup(list.first, dst.first, ctx, 0) != dst.first.first {
			t.Fatal("wrong mapped key")
		}
		check(12, 7, dst)
	case "payload", "nested", "adopt":
		src := p.node(s, "")
		c := p.build(p.top[2], "P", "Q", "R", "S")
		if name == "nested" {
			outer := p.node(p.top[1], "")
			nativeModelLink(outer, src)
			nativeModelLink(src, c)
			d := p.dup(outer, nil, p.ctx, 0)
			for _, op := range []int{3, 4, 5} {
				check(op, 2, d)
			}
			p.must(func() error { return p.clearPayload(d) })
			check(6, 2, d)
			return
		}
		if name == "adopt" {
			sn := p.top[1]
			dst := p.anyValue(sn, new("old"), 17)
			check(2, 1, dst)
			opaque := p.node(nil, "U")
			opaque.binding.hints = 17
			c.prev, c.next, opaque.prev = opaque, opaque, c
			fallback := p.parse
			p.parse = func(ctx *copyContext, text string) (*nativeChild, error) {
				if text == `{"m:c":{"p":"P","q":"Q","r":"R","s":"S"},"m:u":"U"}` && ctx == p.ctx {
					return c, nil
				}
				return fallback(ctx, text)
			}
			copyValue := func(to, from *nativeChild) {
				p.must(func() error {
					rc, err := p.copyPayload(to, from, p.parse, 0)
					if rc != nativeOK {
						t.Fatal(rc)
					}
					return err
				})
			}
			copyValue(dst, p.anyValue(sn, new(`{"m:c":{"p":"P","q":"Q","r":"R","s":"S"},"m:u":"U"}`), 0))
			check(3, 1, dst)
			check(4, 1, dst)
			copyValue(dst, p.anyValue(sn, new("plain"), 0))
			check(5, 1, dst)
			d := p.dup(dst, nil, p.ctx, 0)
			check(6, 2, d)
			p.must(func() error { return p.clearPayload(dst) })
			check(7, 1, dst)
			copyValue(dst, d)
			for _, op := range []int{8, 9, 10} {
				check(op, 1, dst)
			}
			hinted := p.anyValue(sn, new("hinted"), 17)
			check(11, 3, hinted)
			p.must(func() error { return p.clearPayload(hinted) })
			check(12, 3, hinted)
			copyValue(dst, hinted)
			check(13, 1, dst)
			for i, x := range []*nativeChild{p.anyValue(sn, new(""), 17), p.anyValue(sn, nil, 64)} {
				op, id := 14+4*i, 4+2*i
				check(op, id, x)
				d = p.dup(x, nil, p.ctx, 0)
				for k := 1; k <= 3; k++ {
					check(op+k, id+1, d)
				}
			}
			return
		}
		opaque := p.node(nil, "p:x")
		opaque.binding.prefix.xml = true
		opaque.binding.prefix.namespaces = []nativePrefixNamespace{{"", "urn:m"}, {"p", "urn:m"}}
		opaque.binding.hints = 1
		nativeModelLink(src, c, opaque)
		local := p.dup(src, nil, p.ctx, 0)
		check(3, 2, local)
		target := opIndexModule(t, reviewDiffSet(t, copyModule)).Top[0]
		ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{s: target}}
		mapped := p.dup(src, nil, ctx, dupNoMeta)
		check(5, 3, mapped)
		dst := p.node(target, "")
		dst.binding.ctx = ctx
		p.must(func() error {
			rc, err := p.copyPayload(dst, src, nil, 0)
			if rc != nativeOK {
				t.Fatal(rc)
			}
			return err
		})
		for op := 7; op <= 11; op++ {
			check(op, 2, local)
			check(op, 3, mapped)
			check(op, 4, dst)
		}
		p.must(func() error { return p.clearPayload(dst) })
		check(12, 4, dst)
		check(13, 2, local)
		check(13, 4, dst)
	case "late":
		src := p.node(s, "")
		nativeModelLink(src, p.node(s.Children[0], "A"), p.node(s.Children[2], "B"))
		second, _, _ := strings.Cut(strings.Split(script, "\ncontext ")[2], "\n")
		target := opIndexModule(t, reviewDiffSet(t, second)).Top[0]
		ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{s: target, s.Children[0]: target.Children[0]}}
		dst, z := p.node(target, ""), p.node(target.Children[1], "Z")
		dst.binding.ctx, z.binding.ctx = ctx, ctx
		nativeModelLink(dst, z)
		p.dup(src.first, dst, ctx, 0)
		for _, op := range []int{8, 9} {
			check(op, 4, dst)
			check(op, 1, src)
		}
	case "prefix":
		xml := func(k, v string) *nativeChild {
			x := p.node(nil, v)
			x.binding.prefix.xml = true
			x.binding.prefix.namespaces = []nativePrefixNamespace{{"", "urn:m"}, {k, "urn:m"}}
			x.binding.hints = 1
			return x
		}
		a, b := xml("p", "p:x"), xml("q", "q:y")
		replace := func(op, id int, dst, src *nativeChild) {
			p.must(func() error {
				result, err := p.replacePrefix(dst, src)
				if err == nil && (result.rc == nativeOK) != (op == 5) {
					t.Fatalf("operation %d: wrong replacement decision", op)
				}
				return err
			})
			check(op, id, dst)
		}
		replace(4, 1, a, b)
		replace(5, 1, a, b)
		d := p.dup(a, nil, p.ctx, 0)
		check(7, 3, d)
		z := p.node(nil, "m:z")
		replace(12, 1, a, z)
		replace(13, 5, z, d)
		empty := xml("m", "plain")
		empty.binding.prefix.namespaces = []nativePrefixNamespace{}
		replace(17, 1, a, empty)
		check(19, 7, p.dup(a, nil, p.ctx, 0))
		wide := xml("p0", "p0:x/p1:x/p2:x/p3:x/p4:x/p5:x/p6:x/p7:x/p8:x/p9:x")
		for i := 1; i < 10; i++ {
			wide.binding.prefix.namespaces = append(wide.binding.prefix.namespaces, nativePrefixNamespace{"p" + strconv.Itoa(i), "urn:m"})
		}
		check(25, 9, p.dup(wide, nil, &copyContext{id: 3, modules: p.ctx.modules}, 0))
		left, right := xml("p", "p:a"), xml("p", "p:a")
		for _, n := range []*nativeChild{left, right} {
			n.binding.ctx = &copyContext{id: 3, modules: p.ctx.modules}
			n.binding.prefix.context = 3
			n.binding.prefix.namespaces[1].uri = "urn:missing"
		}
		right.binding.ctx = left.binding.ctx
		replace(28, 10, left, right)
		replace(29, 11, right, left)
	default:
		t.Fatal("uncovered copy script")
	}
}

func TestNativeCopyLive(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"capacity", "partial", "suffix", "keys", "order", "parents", "late", "payload", "nested", "adopt", "prefix"} {
		t.Run(name, func(t *testing.T) {
			script := nativeCopyInput(t, name)
			var expected []any
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				command, err := nativeReplayCommandEvidence(script, rows, "", "copy/"+name)
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, command.projection) {
					t.Fatal("different copy evidence across builds or modes")
				}
				expected = command.projection
				replayCopyModel(t, name, script, rows)
			})
		})
	}
}

func TestNativeCopyAdmission(t *testing.T) {
	t.Parallel()
	for _, n := range []int{4, 8, 16} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			values := make([]string, n)
			for i := range values {
				values[i] = strconv.Itoa((n - 1 - i) % 7)
			}
			input := fmt.Sprintf("context module m {yang-version 1.1;namespace urn:m;prefix m;anydata a;container c {leaf-list ll {type uint32;ordered-by user;}}}\nparse 1 {\"m:a\":{\"m:c\":{\"ll\":[%s]}}}\nparse 2 {\"m:a\":{}}\nany-copy 2 1\n", strings.Join(values, ","))
			var expected []any
			nativeCandidateReplay(t, input, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				command, err := nativeReplayCommandEvidence(input, rows, "", "copy/admission")
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, command.projection) {
					t.Fatal("different admission projections")
				}
				expected = command.projection
				last := rows[len(rows)-1]
				if last.Event != "any-copy" || last.RC != nativeOK || last.raw["visits"] != float64(5+2*n) || len(last.Nodes) != 9+2*n {
					t.Fatalf("n=%d admission visits=%v nodes=%d", n, last.raw["visits"], len(last.Nodes))
				}
			})
		})
	}
}

func TestNativeCopyFraming(t *testing.T) {
	for _, suffix := range []string{"\r", "\u00a0", "\x1c", "\xff"} {
		script := "context\nany-text 1 " + suffix
		if got := nativeRefusalParagraphs("first\n\n" + script + "\n"); len(got) != 2 || got[1] != script {
			t.Fatal("lost request bytes")
		}
	}
}

func TestNativeCopyParsedStrings(t *testing.T) {
	const module = "module m {yang-version 1.1;namespace urn:m;prefix m;leaf p {type string;}anyxml b;}"
	var script strings.Builder
	fmt.Fprintf(&script, "context %s\n", module)
	for i, n := range []int{255, 256} {
		fmt.Fprintf(&script, "parse %d {\"m:p\":\"%s\"}\n", i+1, strings.Repeat("x", n))
	}
	fmt.Fprintf(&script, "context %s\ndup-to-context 3 1 0 0\ndup-to-context 4 2 0 0\nparse 5 {\"m:b\":\"old\"}\nany-text 5 %s\n", module, strings.Repeat("x", 255))
	nativeCandidateReplay(t, script.String(), func(t *testing.T, rows []nativeDriverResult, _ bool) {
		if _, err := nativeCompletedCommandEvidence(script.String(), rows); err != nil {
			t.Fatal(err)
		}
		nodes := nativeCandidateNodes(rows[len(rows)-1])
		for i, n := range []int{255, 256, 255} {
			if nativeByteText(t, nodes[i+3]["value"]) != strings.Repeat("x", n) || nodes[i+3]["context_generation"] != float64(3) {
				t.Fatalf("wrong length or context for %d", i+3)
			}
		}
	})
	nativePreconditionRequest(t, script.String()+"any-text 5 "+strings.Repeat("x", 256)+"\n")
}

func TestNativeCopyEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, event string
		op          int
		alter       func(map[string]any)
	}{
		{"late", "public.result", 9, func(r map[string]any) { r["json"] = "" }},
		{"adopt", "dup", 6, func(r map[string]any) { r["rc"] = float64(11) }},
		{"adopt", "any.adopt", 3, func(r map[string]any) { nativeEvidenceArray(r["nodes"])[5].(map[string]any)["value"] = "6f6c64" }},
		{"payload", "print", 9, func(r map[string]any) { nativeEvidenceArray(r["nodes"])[12].(map[string]any)["first"] = float64(0) }},
		{"partial", "dup", 8, func(r map[string]any) { r["logs"] = []any{} }},
		{"nested", "dup.hash.final", 3, func(r map[string]any) { nativeEvidenceArray(r["nodes"])[15].(map[string]any)["value"] = "51" }},
		{"keys", "producer.hash.before", 3, func(r map[string]any) { nativeEvidenceArray(r["nodes"])[12].(map[string]any)["hash"] = float64(1234) }},
		{"prefix", "prefix.compare", 4, func(r map[string]any) { r["rc"] = float64(0) }},
	} {
		t.Run(tc.name+"/"+tc.event, func(t *testing.T) {
			script := nativeCopyInput(t, tc.name)
			rows := nativeDriverReplayPath(t, script, "", true, os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"))
			profile := "copy/" + tc.name
			if _, err := nativeReplayCommandEvidence(script, rows, "", profile); err != nil {
				t.Fatal(err)
			}
			hits := 0
			changed := nativeG2CloneRows(t, rows, func(r map[string]any) {
				if r["event"] == tc.event && r["operation"] == float64(tc.op) {
					tc.alter(r)
					hits++
				}
			})
			if hits != 1 {
				t.Fatalf("mutated %d records", hits)
			}
			if _, err := nativeReplayCommandEvidence(script, changed, "", profile); err == nil {
				t.Fatal("accepted contradictory copy evidence")
			}
		})
	}
}

func TestNativeCopyProjection(t *testing.T) {
	for _, entries := range [][]any{{}, {map[string]any{"prefix": nil, "uri": "75"}}} {
		node := nativeCursorRow{"alive": true, "generation": float64(1), "creation_operation": float64(1), "prefix_format": float64(3), "prefix_bound": true, "prefixes": entries, "hints": float64(1)}
		row := nativeProjectionRow{Nodes: []nativeCursorRow{node}}
		key := []any{float64(1), float64(1)}
		payload := make([]any, 24)
		capture := []any{}
		if len(entries) != 0 {
			capture = append(capture, []any{[]any{"prefix", nil}, []any{"uri", "75"}})
		}
		payload[9], payload[10], payload[11], payload[23] = float64(3), true, capture, float64(1)
		check := func() error { return row.checkRefs(nil, map[int]any{1: key}, []any{[]any{key, payload}}) }
		if err := check(); err != nil {
			t.Fatal(err)
		}
		for _, i := range []int{9, 10, 11} {
			saved := payload[i]
			payload[i] = nil
			if err := check(); err == nil {
				t.Fatalf("accepted missing prefix field %d", i)
			}
			payload[i] = saved
		}
	}
}
