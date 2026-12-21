// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vibe-ports/yang/internal/schema"
)

func nativeProducerInput(t *testing.T, name string) string {
	t.Helper()
	cases := os.DirFS(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "producer"))
	data, err := fs.ReadFile(cases, name+".calls")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestNativeProducerRefusals(t *testing.T) {
	requests := strings.Split(strings.TrimSuffix(nativeProducerInput(t, "refuse"), "\n"), "\n\n")
	if len(requests) != 17 {
		t.Fatal("incomplete producer refusal inventory")
	}
	for i, request := range requests {
		t.Run(fmt.Sprint(i+1), func(t *testing.T) { nativePreconditionRequest(t, request+"\n") })
	}
}

// Use script handles for equality across builds. Generation numbers, table
// identities and occurrence serials belong to a single native execution.
func (p *producerProbe) check(row nativeDriverResult, rc nativeStatus) {
	t := p.t
	t.Helper()
	idx := -1
	for i, n := range row.Nodes {
		if n.ID == 1 {
			idx = i
			break
		}
	}
	if idx < 0 || !row.Nodes[idx].Alive || row.RC != rc {
		t.Fatalf("operation %d: missing parent or rc %d, want %d", row.Operation, row.RC, rc)
	}
	tab := row.Nodes[idx].Table
	if tab.Present != p.table.present {
		t.Fatalf("operation %d: table presence %v", row.Operation, tab.Present)
	}
	if tab.Present {
		want := nativeObserve(t, p.table, p.nodes, nativeOK)
		if !reflect.DeepEqual(tab.nativeImage, want) {
			t.Fatalf("operation %d: native %+v Go %+v", row.Operation, tab.nativeImage, want)
		}
	}
	live := nativeCandidateNodes(row)
	var ids []int
	for _, n := range p.order() {
		id := slices.Index(p.nodes, n) + 1
		if id == 0 || live[id] == nil || live[id]["hash"] != float64(n.hash) {
			t.Fatalf("operation %d: child %d hash or liveness", row.Operation, id)
		}
		ids = append(ids, id)
	}
	gen := func(id int) int {
		if id == 0 {
			return 0
		}
		return cursorNumber(live[id], "generation")
	}
	first, last := 0, 0
	if len(ids) > 0 {
		first, last = gen(ids[0]), gen(ids[len(ids)-1])
	}
	if cursorNumber(live[1], "first") != first || cursorNumber(live[1], "tail") != last {
		t.Fatalf("operation %d: native head/tail do not match %v", row.Operation, ids)
	}
	prev := last
	for i, id := range ids {
		next := 0
		if i+1 < len(ids) {
			next = gen(ids[i+1])
		}
		if cursorNumber(live[id], "parent") != gen(1) || cursorNumber(live[id], "prev") != prev || cursorNumber(live[id], "next") != next {
			t.Fatalf("operation %d: link mismatch at %d, expected order %v", row.Operation, id, ids)
		}
		prev = gen(id)
	}
}

func (p *producerProbe) update(term *nativeChild, text string, before *nativeChild) nativeStatus {
	p.t.Helper()
	v := nativeModelNode(p.t, p.h, term.node.schema, text).node.value
	var rc nativeStatus
	if err := p.run(func() error {
		var err error
		rc, err = p.change(p.table, term, v, func(x *nativeChild) error { return p.link(p.table, p.parent, x, before) })
		return err
	}); err != nil {
		p.t.Fatal(err)
	}
	if term.node.Value() != text || term.node.flags&FlagDefault != 0 {
		p.t.Fatal("wrong term", text)
	}
	return rc
}

func (p *producerProbe) sortNext(id int, sn *schema.Node, text string, d *dirtyOrder) *dirtyOrder {
	p.t.Helper()
	next, err := p.sorted(p.table, p.parent, p.makeNode(id, sn, text), p.bindings, d)
	if err != nil {
		p.t.Fatal(err)
	}
	return next
}

func TestNativeProducerLive(t *testing.T) {
	for name, extra := range map[string]int{"anchor": 0, "sort": 0, "remove": 3, "cleanup": 0, "path": 0, "keys": 2, "repeat": 4, "value": 16, "flags": 0, "key-change": 19} {
		t.Run(name, func(t *testing.T) {
			script := nativeProducerInput(t, name)
			module := nativeBuildModule
			if _, s, ok := strings.Cut(script, "\ncontext "); ok {
				module, _, _ = strings.Cut(s, "\n")
			}
			root := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
			s := root.Children
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
				cmd := make(map[int]nativeDriverResult)
				count := 0
				for _, row := range rows {
					if !strings.Contains(row.Event, ".") {
						cmd[row.Operation] = row
					}
					if strings.HasPrefix(row.Event, "producer.") {
						count++
					}
				}
				if !hooks && count != 0 || hooks && count != extra {
					t.Fatalf("producer hooks %d, expected %d in instrumented events", count, extra)
				}
				p := newProducerProbe(t, root, 12)
				switch name {
				case "cleanup":
					h, tab, nodes := producerCleanup(t)
					if err := h.cleanOperationChild(tab, nodes[0], 17); err != nil {
						t.Fatal(err)
					}
					if !reflect.DeepEqual(nativeObserve(t, tab, nodes, nativeOK), cmd[14].Table.nativeImage) {
						t.Fatal("checked cleanup differs from live pair removal")
					}
				case "anchor":
					p.add(2, s[0], "P")
					p.add(3, nil, "")
					p.add(4, s[1], "Q")
					p.add(5, s[3], "9")
					p.check(cmd[5], nativeOK)
					p.add(6, s[2], "QQ==")
					p.check(cmd[6], nativeOK)
					p.add(7, s[4], "Z")
					p.check(cmd[7], nativeOK)
				case "sort":
					p.add(3, s[0], "P")
					p.add(4, s[1], "Q")
					for i, v := range []string{"4", "4", "2", "1"} {
						p.add(i+5, s[3], v)
					}
					p.check(cmd[11], nativeOK)
					tree := p.sortNext(9, s[3], "3", nil)
					p.check(cmd[12], nativeOK)
					if p.sortNext(10, s[3], "0", tree) != tree || len(tree.nodes) != 6 {
						t.Fatal("lost retained root")
					}
					p.check(cmd[13], nativeOK)
				case "remove":
					p.add(2, s[0], "P")
					p.add(3, s[1], "Q")
					p.add(4, s[3], "4")
					tree := p.sortNext(5, s[3], "2", nil)
					p.sortNext(6, s[3], "1", tree)
					p.add(7, nil, "")
					p.check(cmd[7], nativeOK)
					if err := p.run(func() error {
						for i, id := range []int{5, 6, 2, 3, 7, 4} {
							if err := p.unlink(p.table, p.bindings[p.nodes[id-1]]); err != nil {
								return err
							}
							p.check(cmd[[]int{8, 9, 11, 12, 13, 14}[i]], nativeOK)
						}
						return nil
					}); err != nil {
						t.Fatal(err)
					}
				case "value":
					a := p.add(2, s[0], "P")
					b := p.add(3, s[2], "QQ==")
					x := p.add(4, s[3], "2")
					p.sortNext(5, s[3], "1", nil)
					p.check(cmd[6], p.update(a, "X", nil))
					p.check(cmd[7], p.update(a, "X", nil))
					p.check(cmd[8], p.update(b, "Qg==", nil))
					p.check(cmd[9], p.update(x, "0", p.bindings[p.nodes[4]]))
					p.check(cmd[10], p.update(x, "3", nil))
				case "flags":
					p.add(2, s[0], "P")
					m := p.add(3, s[1], "D")
					m.node.flags = FlagDefault
					p.check(cmd[6], p.update(m, "D", nil))
					p.check(cmd[7], p.update(m, "D", nil))
				case "key-change":
					var keys [4]*nativeChild
					for i, v := range []string{"A", "B", "A", "B"} {
						l := p.add(i+2, s[i/2], v)
						keys[i] = nativeModelNode(t, p.h, s[i/2].Keys[0], v)
						nativeModelLink(l, keys[i])
					}
					p.check(cmd[9], p.update(keys[0], "C", keys[2].parent))
					p.check(cmd[10], p.update(keys[2], "C", nil))
					k := p.makeNode(8, s[0].Keys[0], "C")
					p.check(cmd[14], p.update(k, "D", nil))
				default:
					p.add(2, s[0], "P")
					p.add(3, s[1], "Q")
					p.add(4, s[3], "Z")
					if name == "path" {
						x := p.add(5, s[2], "")
						if err := p.run(func() error { return p.unlink(p.table, x) }); err != nil {
							t.Fatal(err)
						}
						p.check(cmd[6], 7)
						p.add(5, s[2], "")
						p.check(cmd[8], nativeOK)
						p.check(cmd[9], nativeExists)
						p.check(cmd[10], nativeOK)
						return
					}
					list := p.add(5, s[2], "A")
					inner := &nativeTable{owner: p.h}
					nativeModelLink(list, nativeModelNode(t, p.h, s[2].Keys[0], "A"))
					p.check(cmd[6], nativeOK)
					add := func(id int, sn *schema.Node, v string) {
						x := p.makeNode(id, sn, v)
						if err := p.run(func() error { return p.insert(inner, p.table, list, x, nil) }); err != nil {
							t.Fatal(err)
						}
					}
					if name == "repeat" {
						add(6, s[2].Keys[0], "B")
						if p.parentRC != nativeInternal {
							t.Fatal("lost semantic stop", p.parentRC)
						}
						p.check(cmd[8], nativeOK)
						return
					}
					for i, v := range []string{"one", "two", "three"} {
						add(i+6, s[2].Children[i+1], v)
						p.check(cmd[i+7], nativeOK)
					}
					add(9, nil, "")
					p.check(cmd[11], nativeOK)
					if inner.used != 4 || cursorNumber(nativeCandidateNodes(cmd[11])[5]["table"].(map[string]any), "used") != 4 {
						t.Fatal("missing inner table")
					}
				}
			})
		})
	}
}
