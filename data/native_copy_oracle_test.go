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

func TestNativeCopyRefusals(t *testing.T) {
	requests := strings.Split(strings.TrimSpace(nativeCopyInput(t, "refuse")), "\n\n")
	if len(requests) != 17 {
		t.Fatal("missing copy refusals")
	}
	for i, request := range requests {
		t.Run(strconv.Itoa(i+1), func(t *testing.T) { nativePreconditionRequest(t, request+"\n") })
	}
}

// Physical position normalizes internal generations with no script handle.
// Compare both next links and all free slots, including retained empty tables.
func checkCopyImage(t *testing.T, row nativeDriverResult, p *nativeChild, n map[string]any) {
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
		if n["hints"] != float64(p.binding.hints) || n["table"] != nil {
			t.Fatal("any hints or table")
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
	for c := p.first; c != nil; c = c.next {
		if first == nil || first == float64(0) || position[first] != 0 || c.parent != p || c.prev == nil || c.next == nil && p.first.prev != c {
			t.Fatal("broken copied links")
		}
		child := all[int(first.(float64))-1].(map[string]any)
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
			check(3, 2, p.dup(outer, nil, p.ctx, 0))
			return
		}
		if name == "adopt" {
			dst, value := p.node(p.top[1], "old"), p.node(p.top[1], "json")
			dst.binding.hints = 17
			opaque := p.node(nil, "U")
			opaque.binding.hints = 17
			c.prev, c.next, opaque.prev = opaque, opaque, c
			p.must(func() error {
				rc, err := p.copyPayload(dst, value, func(*copyContext, string) (*nativeChild, error) { return c, nil }, 0)
				if rc != nativeOK {
					t.Fatal(rc)
				}
				return err
			})
			check(3, 1, dst)
			return
		}
		opaque := p.node(nil, "p:x")
		opaque.binding.prefix.xml = true
		opaque.binding.prefix.namespaces = []nativePrefixNamespace{{"", "urn:m"}, {"p", "urn:m"}}
		opaque.binding.hints = 1
		nativeModelLink(src, c, opaque)
		check(3, 2, p.dup(src, nil, p.ctx, 0))
		target := opIndexModule(t, reviewDiffSet(t, copyModule)).Top[0]
		ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{s: target}}
		check(5, 3, p.dup(src, nil, ctx, dupNoMeta))
		dst := p.node(target, "")
		dst.binding.ctx = ctx
		p.must(func() error {
			rc, err := p.copyPayload(dst, src, nil, 0)
			if rc != nativeOK {
				t.Fatal(rc)
			}
			return err
		})
		check(7, 4, dst)
		p.must(func() error { return p.clearPayload(dst) })
		check(12, 4, dst)
	case "late":
		if states[8].RC != nativeOK || nativeCandidateNodes(states[9])[4]["first"] != nativeCandidateNodes(states[9])[6]["generation"] {
			t.Fatal("missing successful prefix before late refusal")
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
	default:
		t.Fatal("uncovered copy script")
	}
}

func TestNativeCopyLive(t *testing.T) {
	for _, name := range []string{"capacity", "partial", "suffix", "keys", "order", "parents", "late", "payload", "nested", "adopt", "prefix"} {
		t.Run(name, func(t *testing.T) {
			script := nativeCopyInput(t, name)
			var expected []any
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				command, err := nativeCompletedCommandEvidence(script, rows)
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
	for _, n := range []int{4, 8, 16} {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			values := make([]string, n)
			for i := range values {
				values[i] = strconv.Itoa((n - 1 - i) % 7)
			}
			input := fmt.Sprintf("context module m {yang-version 1.1;namespace urn:m;prefix m;anydata a;container c {leaf-list ll {type uint32;ordered-by user;}}}\nparse 1 {\"m:a\":{\"m:c\":{\"ll\":[%s]}}}\nparse 2 {\"m:a\":{}}\nany-copy 2 1\n", strings.Join(values, ","))
			nativeCandidateReplay(t, input, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				last := rows[len(rows)-1]
				if last.Event != "any-copy" || last.RC != nativeOK || last.raw["visits"] != float64(5+2*n) || len(last.Nodes) != 9+2*n {
					t.Fatalf("n=%d admission visits=%v nodes=%d", n, last.raw["visits"], len(last.Nodes))
				}
			})
		})
	}
}
