// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/hex"
	"encoding/json"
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

// Reproduce the parsed list's two removals so that even the order of the
// retained free slots is independent of the native snapshots. The replacement
// starts linked but unhashed, just like lyd_create_inner + lyd_insert_after_node.
func twoKeyFrontier(t *testing.T, root *schema.Node, a, b string) (*producerProbe, *nativeChild) {
	t.Helper()
	p := newProducerProbe(t, root, 4)
	s := root.Children
	first := p.add(1, s[0], "P")
	middle := p.add(2, s[1], "Q")
	tail := p.add(3, s[2], "R")
	source := &nativeChild{owner: p.h, node: &Node{schema: s[3], flags: FlagNew}}
	nativeModelLink(source, nativeModelNode(t, p.h, s[3].Keys[0], a), nativeModelNode(t, p.h, s[3].Keys[1], b),
		nativeModelNode(t, p.h, s[3].Children[2], "gap"))
	list := &nativeChild{owner: p.h, node: &Node{schema: s[3], flags: FlagNew}}
	p.nodes[3] = list.node
	if err := p.run(func() error {
		if err := p.rehash(source); err != nil {
			return err
		}
		if err := p.insert(p.table, nil, p.parent, source, nil); err != nil {
			return err
		}
		if err := p.unlink(p.table, source); err != nil {
			return err
		}
		for _, x := range []*nativeChild{p.parent, first, middle, tail, list} {
			if err := p.touch(x, nil, nil); err != nil {
				return err
			}
		}
		nativeModelLink(p.parent, first, middle, tail, list)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return p, list
}

func TestNativeProducerTwoKeys(t *testing.T) {
	for _, tc := range []struct{ name, a, b, order string }{
		{"missing", "amber", "blue", "b"},
		{"opaque", "coral", "denim", "aub"},
		{"nonkey", "ebony", "fawn", "axb"},
		{"complete", "green", "hazel", "ab"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := nativeProducerInput(t, "two-key-"+tc.name)
			_, text, _ := strings.Cut(script, "\ncontext ")
			module, _, _ := strings.Cut(text, "\n")
			root := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
			var expected []any
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				command, err := nativeCompletedCommandEvidence(script, rows)
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, command.projection) {
					t.Fatal("two-key evidence differs across builds or modes")
				}
				expected = command.projection
				p, list := twoKeyFrontier(t, root, tc.a, tc.b)
				inner := &nativeTable{owner: p.h}
				s := list.node.schema
				names := map[byte]*schema.Node{'a': s.Keys[0], 'b': s.Keys[1], 'x': s.Children[2]}
				values := map[byte]string{'a': tc.a, 'b': tc.b, 'x': "gap", 'u': "gap"}
				steps := 0
				for _, row := range rows {
					if row.Event != "key-step" {
						continue
					}
					if row.RC != nativeOK || row.Operation != steps+3 || steps > len(tc.order) {
						t.Fatalf("unexpected key step %d, rc %d", row.Operation, row.RC)
					}
					live := nativeCandidateNodes(row)
					if steps > 0 {
						name := tc.order[steps-1]
						child := nativeModelNode(t, p.h, names[name], values[name])
						if err := p.run(func() error { return p.insert(inner, p.table, list, child, nil) }); err != nil {
							t.Fatal(err)
						}
						n := live[4+steps]
						key, value := "schema", "value"
						if name == 'u' {
							key, value = "opaque_name", "opaque_value"
						}
						if n[key] != hex.EncodeToString([]byte{name}) || n[value] != hex.EncodeToString([]byte(values[name])) ||
							n["parent"] != live[4]["generation"] || live[4]["tail"] != n["generation"] {
							t.Fatalf("step %d: wrong appended child %c", steps, name)
						}
					}
					want := nativeObserve(t, p.table, p.nodes, nativeOK)
					for i := range want.Chains {
						if want.Chains[i].Node != 4 {
							want.Chains[i].Node = 0 // Parsed sibling leaves have no creation handles.
						}
					}
					got := row.Nodes[cursorNumber(live[1], "generation")-1].Table
					if live[4]["hash"] != float64(list.node.hash) || !got.Present || !reflect.DeepEqual(got.nativeImage, want) {
						t.Fatalf("after %q: native hash %v table %+v, Go hash %d table %+v", tc.order[:steps], live[4]["hash"], got.nativeImage, list.node.hash, want)
					}
					t.Logf("after %q: hash=%d list records=%d", tc.order[:steps], list.node.hash, want.Used-3)
					steps++
				}
				if steps != len(tc.order)+1 {
					t.Fatalf("incomplete replay: %d steps", steps)
				}
			})
		})
	}
}

func TestNativeProducerKeyStepGuards(t *testing.T) {
	complete := nativeProducerInput(t, "two-key-complete")
	first := nativeRefusalPrefix(complete)
	empty := nativeRefusalPrefix(first)
	parsed := nativeRefusalPrefix(empty)
	for _, tc := range []struct{ name, prefix, suffix string }{
		{"one-key", strings.Replace(parsed, `key "a b"`, "key a", 1), "key-step 4 1 0"},
		{"alias", parsed, "key-step 1 1 0"},
		{"wrong-owner", empty, "key-step 5 1 1"},
		{"early-gap", empty, "key-step 5 4 3"},
		{"repeat", first, "key-step 6 4 1"},
		{"extra-gap", first + "key-step 6 4 4\n", "key-step 7 4 3"},
		{"ordinary", first, "term 6 4 x X"},
		{"terminal", complete, "key-step 7 4 2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nativePreconditionRequest(t, tc.prefix+tc.suffix+"\n")
		})
	}
}

func TestNativeProducerRefusals(t *testing.T) {
	requests := strings.Split(strings.TrimSuffix(nativeProducerInput(t, "refuse"), "\n"), "\n\n")
	if len(requests) != 17 {
		t.Fatal("incomplete producer refusal inventory")
	}
	for i, request := range requests {
		t.Run(fmt.Sprint(i+1), func(t *testing.T) {
			nativeRefusalContract(t, request+"\n", nativeRefusalPrefix(request+"\n"), 0, "refusal", "--read-schema")
		})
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
	if cursorNumber(live[1], "flags") != int(p.parent.node.flags) {
		t.Fatalf("operation %d: parent flags", row.Operation)
	}
	var ids []int
	for _, n := range p.order() {
		id := slices.Index(p.nodes, n) + 1
		if id == 0 || live[id] == nil || live[id]["hash"] != float64(n.hash) {
			t.Fatalf("operation %d: child %d hash or liveness", row.Operation, id)
		}
		if cursorNumber(live[id], "flags") != int(n.flags) {
			t.Fatalf("op %d flags for %d", row.Operation, id)
		}
		if n.schema != nil && (n.schema.Kind == schema.LeafList || n.schema.Kind == schema.Leaf) && live[id]["value"] != hex.EncodeToString([]byte(n.Value())) {
			t.Fatalf("op %d value for %d", row.Operation, id)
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
	for name, extra := range map[string]int{"anchor": 0, "sort": 0, "remove": 3, "cleanup": 0, "path": 0, "keys": 2, "repeat": 4, "repeat-before": 4, "value": 16, "flags": 0, "key-change": 19} {
		t.Run(name, func(t *testing.T) {
			script := nativeProducerInput(t, name)
			module := nativeBuildModule
			if _, s, ok := strings.Cut(script, "\ncontext "); ok {
				module, _, _ = strings.Cut(s, "\n")
			}
			root := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
			s := root.Children
			var expected []any
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
				raw := []json.RawMessage{rows[0].bootstrap}
				for _, r := range rows {
					raw = append(raw, r.Evidence)
				}
				result, err := nativeIdentityEvidenceRunMode(script, raw, true, nil, rows[0].mode, name)
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, result.States) {
					t.Fatal("producer evidence differs across builds or modes")
				}
				expected = result.States
				cmd := make(map[int]nativeDriverResult)
				count := 0
				for _, row := range rows {
					if !strings.Contains(row.Event, ".") {
						cmd[row.Operation] = row
					}
					if strings.HasPrefix(row.Event, "producer.") {
						count++
						if strings.HasPrefix(row.Event, "producer.hash.") {
							checkProducerHash(t, row, cmd[row.Operation-1])
						}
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
							row := cmd[[]int{8, 9, 11, 12, 13, 14}[i]]
							p.check(row, nativeOK)
							n := nativeCandidateNodes(row)[id]
							if row.Event == "free" {
								if n != nil {
									t.Fatal("freed allocation retained")
								}
							} else if n == nil || cursorNumber(n, "parent") != 0 || cursorNumber(n, "next") != 0 || n["prev"] != n["generation"] {
								t.Fatal("not detached")
							}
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
					p.validated(m.node)
					p.check(cmd[5], nativeOK)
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
					checkProducerChildren(t, cmd[9], 2, "k", "C")
					p.check(cmd[10], p.update(keys[2], "C", nil))
					checkProducerChildren(t, cmd[10], 4, "k", "C")
					k := p.makeNode(8, s[0].Keys[0], "C")
					p.check(cmd[14], p.update(k, "D", nil))
					if nativeCandidateNodes(cmd[14])[8]["value"] != "44" {
						t.Fatal("detached key not replaced")
					}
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
						nested := p.add(5, s[2], "")
						inner := &nativeTable{owner: p.h}
						addLeaf := func(i int, value string) {
							leaf := p.makeNode(6+i, s[2].Children[i], value)
							if err := p.run(func() error { return p.insert(inner, p.table, nested, leaf, nil) }); err != nil {
								t.Fatal(err)
							}
						}
						addLeaf(0, "42")
						p.check(cmd[8], nativeOK)
						checkProducerChildren(t, cmd[8], 5, "n", "42")
						checkProducerChildren(t, cmd[9], 5, "n", "42")
						checkProducerChildren(t, cmd[10], 5, "n", "42", "other", "44")
						p.check(cmd[9], nativeExists)
						addLeaf(1, "44")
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
					if name == "repeat" || name == "repeat-before" {
						op := 8
						want := []string{"k", "A", "k", "B"}
						if name == "repeat-before" {
							add(7, s[2].Children[1], "X")
							checkProducerChildren(t, cmd[op], 5, "k", "A", "x", "X")
							want = append(want, "x", "X")
							op++
						}
						key := p.makeNode(6, s[2].Keys[0], "B")
						if err := p.run(func() error {
							before, err := p.anchor(inner, list, key, p.bindings)
							if err != nil {
								return err
							}
							return p.insert(inner, p.table, list, key, before)
						}); err != nil {
							t.Fatal(err)
						}
						if p.parentRC != nativeInternal {
							t.Fatal("lost semantic stop", p.parentRC)
						}
						p.check(cmd[op], nativeOK)
						checkProducerChildren(t, cmd[op], 5, want...)
						return
					}
					for i, v := range []string{"one", "two", "three"} {
						add(i+6, s[2].Children[i+1], v)
						p.check(cmd[i+7], nativeOK)
					}
					p.validated(nil)
					add(9, nil, "")
					p.check(cmd[11], nativeOK)
					innerNodes := append([]*Node(nil), p.nodes...)
					innerNodes = append(innerNodes, list.first.node)
					want := nativeObserve(t, inner, innerNodes, nativeOK)
					// The internal key has no public handle.
					for i := range want.Chains {
						if want.Chains[i].Node == len(innerNodes) {
							want.Chains[i].Node = 0
						}
					}
					if inner.used != 4 || !reflect.DeepEqual(want, cmd[11].Nodes[9].Table.nativeImage) {
						t.Fatal("missing inner table")
					}
				}
			})
		})
	}
}

func TestNativeProducerReuse(t *testing.T) {
	t.Setenv("GLIBC_TUNABLES", "glibc.malloc.tcache_count=7")
	script := nativeProducerInput(t, "reuse")
	t.Run("self", func(t *testing.T) {
		nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
			last := rows[len(rows)-1]
			if last.Operation != 4 || last.Event != "term" || last.RC != nativeOK {
				t.Fatal("missing positional reuse")
			}
			checkProducerChildren(t, last, 1, "q", "B")
		})
	})
	t.Run("unarmed", func(t *testing.T) {
		unarmed := strings.Replace(script, "# reuse-free 2 self\n", "", 1)
		nativeRefusalContract(t, unarmed, nativeRefusalPrefix(unarmed), 0, "refusal")
	})
}

func TestNativeProducerGuards(t *testing.T) {
	requests := strings.Split(strings.TrimSuffix(nativeProducerInput(t, "admission"), "\n"), "\n\n")
	if len(requests) != 9 {
		t.Fatal("missing admission requests")
	}
	for i, request := range requests {
		t.Run(fmt.Sprint(i+1), func(t *testing.T) {
			status := 0
			if i >= 7 {
				status = 100
			} // EOF with an outstanding allocation reservation.
			script := request + "\n"
			nativeRefusalContract(t, script, nativeRefusalPrefix(script), status, "refusal", "--read-schema")
		})
	}
	for name, script := range map[string]string{"identifiers": nativeProducerInput(t, "identifiers"), "comments": nativeProducerInput(t, "repeat") + "# end\n"} {
		t.Run(name, func(t *testing.T) {
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if last := rows[len(rows)-1]; last.Event != "repeat-key" || last.RC != nativeOK {
					t.Fatal("missing repeated key")
				}
			})
		})
	}
}

// Validation clears LYD_NEW. Set up the private fixture independently of
// the corresponding native snapshot.
func (p *producerProbe) validated(implicit *Node) {
	p.t.Helper()
	if err := p.run(func() error {
		for _, n := range append([]*Node{p.parent.node}, p.nodes...) {
			if n == nil {
				continue
			}
			if err := p.touch(nil, nil, n); err != nil {
				return err
			}
			n.flags &^= FlagNew
			if n == implicit {
				n.flags |= FlagDefault
			}
		}
		return nil
	}); err != nil {
		p.t.Fatal(err)
	}
}

func checkProducerChildren(t *testing.T, row nativeDriverResult, owner int, pairs ...string) {
	t.Helper()
	n := nativeCandidateNodes(row)[owner]
	g := cursorNumber(n, "first")
	if len(pairs)%2 != 0 {
		t.Fatal("unpaired producer child")
	}
	for len(pairs) >= 2 {
		if g < 1 || g > len(row.Nodes) {
			t.Fatal("missing producer child")
		}
		child := nativeEvidenceArray(row.raw["nodes"])[g-1].(map[string]any)
		if child["parent"] != n["generation"] || child["schema"] != hex.EncodeToString([]byte(pairs[0])) || child["value"] != hex.EncodeToString([]byte(pairs[1])) {
			t.Fatalf("operation %d: wrong internal child", row.Operation)
		}
		pairs = pairs[2:]
		g = cursorNumber(child, "next")
	}
	if g != 0 {
		t.Fatal("extra producer child")
	}
}

// Resolve the source through the previous completed handles for a change.
// A constructor must hash the key it just allocated, including on setup.
func checkProducerHash(t *testing.T, row, prev nativeDriverResult) {
	t.Helper()
	g, src := cursorNumber(row.raw, "node_generation"), cursorNumber(row.raw, "source_generation")
	nodes := nativeEvidenceArray(row.raw["nodes"])
	if g <= 0 || g > len(nodes) || src <= 0 || src > len(nodes) {
		t.Fatal("unbound hash")
	}
	n := nodes[src-1].(map[string]any)
	fields := nativeEvidenceArray(row.raw["request"])
	token := func(i int) string {
		b, err := hex.DecodeString(fields[i].(string))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	value := fields[len(fields)-1]
	if token(0) == "change" {
		var handle int
		if _, err := fmt.Sscan(token(1), &handle); err != nil {
			t.Fatal(err)
		}
		if nativeCandidateNodes(prev)[handle]["generation"] != n["generation"] {
			t.Fatal("wrong changed hash source")
		}
		value = fields[2]
	} else if cursorNumber(n, "creation_operation") != row.Operation {
		t.Fatal("wrong inserted hash source")
	}
	if n["value"] != value || (n["key"] == true && cursorNumber(n, "parent") != g) || (n["key"] != true && src != g) {
		t.Fatal("wrong hash input")
	}
}
