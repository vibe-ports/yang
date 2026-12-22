// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vibe-ports/yang/internal/schema"
)

func nativeParsingInput(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", "parsing", name+".calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNativeParsingRefusal(t *testing.T) {
	scripts := strings.Split(strings.TrimSpace(nativeParsingInput(t, "refuse")), "\n\n")
	if len(scripts) != 17 {
		t.Fatal("refusal inventory")
	}
	for i, script := range scripts {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			var opts []string
			if strings.Contains(script, "context ") {
				opts = []string{"--read-schema"}
			}
			nativeRefusalContract(t, script+"\n", nativeRefusalPrefix(script), 0, false, opts...)
		})
	}
}

// Resolve children without handles by the physical chain, including ties.
// Verify every occupied slot by allocation identity, plus the free chain.
func checkParseImage(t *testing.T, q *producerProbe, row nativeDriverResult, root int, ids map[int]*Node) {
	t.Helper()
	raw := nativeEvidenceArray(row.raw["nodes"])
	parent := raw[root-1].(map[string]any)
	g := cursorNumber(parent, "first")
	last := cursorNumber(parent, "tail")
	prev := last
	for _, n := range q.order() {
		if g <= 0 || g > len(raw) {
			t.Fatal("truncated native chain")
		}
		item := raw[g-1].(map[string]any)
		if ids[g] != nil && ids[g] != n || cursorNumber(item, "prev") != prev || cursorNumber(item, "parent") != root ||
			item["hash"] != float64(n.hash) || cursorNumber(item, "flags") != int(n.flags) {
			t.Fatalf("generation %d: different neighbours, identity, hash or flags", g)
		}
		if n.schema != nil && (item["schema"] != hex.EncodeToString([]byte(n.Name())) || n.schema.Kind != schema.List && item["value"] != hex.EncodeToString([]byte(n.Value()))) {
			t.Fatalf("generation %d: term mismatch", g)
		}
		ids[g] = n
		prev, g = g, cursorNumber(item, "next")
	}
	if g != 0 || prev != last || cursorNumber(parent, "flags") != int(q.parent.node.flags) {
		t.Fatalf("native head, tail or parent flags at %s", row.Event)
	}
	if d := q.parent.retained; d != nil {
		var leader *Node
		for _, n := range q.order() {
			if d.nodes[n] != nil {
				leader = n
				break
			}
		}
		owner := false
		for _, item := range raw {
			n := item.(map[string]any)
			if cursorNumber(n, "parent") != root {
				continue
			}
			generation := cursorNumber(n, "generation")
			if rb, ok := n["rb_root"].(float64); ok {
				if owner || ids[generation] != leader || ids[int(rb)] != d.root.node {
					t.Fatal("different sorting metadata owner or root")
				}
				owner = true
			}
		}
		if !owner {
			t.Fatal("missing sorting metadata")
		}
	}
	table := row.Nodes[root-1].Table
	if table.Present != q.table.present {
		t.Fatal("different table presence")
	}
	if !table.Present {
		return
	}
	chains := nativeEvidenceArray(parent["table"].(map[string]any)["chains"])
	table.Chains = slices.Clone(table.Chains)
	for i, c := range chains {
		generation := cursorNumber(c.(map[string]any), "generation")
		if ids[generation] == nil {
			t.Fatalf("unbound table record %d", generation)
		}
		table.Chains[i].Node = slices.Index(q.nodes, ids[generation]) + 1
	}
	want := nativeObserve(t, q.table, q.nodes, nativeOK)
	if !reflect.DeepEqual(want, table.nativeImage) {
		t.Fatalf("%s native %+v Go %+v", row.Event, table.nativeImage, want)
	}
}

const parsingModule = `module m {yang-version 1.1; namespace urn:m; prefix m;
rpc r {input {leaf a {type string;} leaf a2 {type string;} leaf-list v {type uint32;}} output {leaf o {type string;}}}}`

func TestNativeParsingLive(t *testing.T) {
	rpc := opIndexModule(t, reviewDiffSet(t, parsingModule)).Top[0]
	for _, tc := range []struct {
		name, existing, incoming string
		fail                     bool
	}{
		{"json", "A", "4826916", false}, {"xml", "AQ48", "26916", false},
		{"rest-json", "A", "48629", false}, {"rest-xml", "A", "48962", false},
		{"netconf", "AQ48", "O", false}, {"fail-rest", "A", "Q48261", true},
		{"fail-json", "A", "Q48261", true}, {"fail-xml", "A", "Q48261", true},
		{"ordered", "", "P4321", false}, {"opaque", "", "AWBP482", false},
		{"forward", "", "@@P246", false}, {"backward", "", "P246", false},
		{"partial", "", "@PQKZ", false}, {"key", "", "B", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := nativeParsingInput(t, tc.name)
			var expected []any
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
				result, err := nativeCompletedCommandEvidence(script, rows)
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, result.projection) {
					t.Fatal("different parse results across modes/builds")
				}
				expected = result.projection
				var final nativeDriverResult
				for _, r := range rows {
					if r.Event == "parse-op" || r.Event == "parse" || r.Event == "parse-xml" {
						final = r
					}
				}
				if final.Event == "" || tc.fail && final.RC != 7 || !tc.fail && final.RC != nativeOK {
					t.Fatalf("parse RC %v", final.RC)
				}
				if tc.name == "key" {
					checkParsingKey(t, final)
					return
				}
				root := cursorNumber(final.raw, "output_generation")
				var q *producerProbe
				var p *parseTicket
				var s []*schema.Node
				if tc.existing != "" {
					root = cursorNumber(nativeCandidateNodes(final)[1], "generation")
					q = newProducerProbe(t, rpc, 12)
					q.parent.node.flags = FlagNew
					p = &parseTicket{producerUnit: &q.producerUnit, parent: q.parent, table: q.table}
					s = rpc.Children[0].Children
				} else {
					q, p, s = parseProbe(t, 12)
				}
				makeChild := func(ch rune) *nativeChild {
					sn, text := s[0], string(ch)
					switch ch {
					case 'Q':
						sn = s[1]
					case 'O':
						sn = rpc.Children[1].Children[0]
					case 'K':
						sn, text = s[2], "KpfzBg=="
					case 'Z':
						sn = s[4]
					case '@', 'W', 'B':
						sn = nil
					case 'A':
						if tc.name == "opaque" {
							sn = nil
						}
					case 'P':
					default:
						if tc.existing == "" {
							sn = s[3]
						} else {
							sn = s[2]
						}
					}
					return q.makeNode(len(p.bindings)+1, sn, text)
				}
				if err := p.parse(nil, func() error {
					for _, ch := range tc.existing {
						if err := p.nodeInsert(makeChild(ch), nil, false, true, nil); err != nil {
							return err
						}
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
				ids := map[int]*Node{}
				var steps []nativeDriverResult
				for _, r := range rows {
					if r.Operation != final.Operation || r.Event != "lyd_insert_hash.after" {
						continue
					}
					g := cursorNumber(r.raw, "node_generation")
					item := nativeEvidenceArray(r.raw["nodes"])[g-1].(map[string]any)
					if cursorNumber(item, "parent") == root {
						steps = append(steps, r)
					}
				}
				if hooks && len(steps) != len(tc.incoming) {
					t.Fatalf("got %d insertions", len(steps))
				}
				late := errors.New("bad member")
				err = p.parse(nil, func() error {
					var placeholders []*nativeChild
					for i, ch := range tc.incoming {
						x := makeChild(ch)
						var anchor *nativeChild
						if ch == 'B' {
							anchor = q.parent.first
						}
						if ch == '@' {
							placeholders = append(placeholders, x)
						}
						end := tc.name == "fail-xml" || ch == 'Q' || i == len(tc.incoming)-1
						ordered := tc.existing == "" && tc.name != "opaque"
						if e := p.nodeInsert(x, anchor, ordered, end, nil); e != nil {
							return e
						}
						if hooks {
							if p.childRC != steps[i].RC {
								t.Fatalf("helper rc %d, want %d", p.childRC, steps[i].RC)
							}
							ids[cursorNumber(steps[i].raw, "node_generation")] = x.node
							checkParseImage(t, q, steps[i], root, ids)
						}
						if !ordered && sortedSupported(x.node) {
							leader, e := p.selectSchema(p.table, p.parent, x.node.schema, p.bindings)
							if e != nil {
								return e
							}
							if leader == nil || leader != p.parent.first && leader.prev.node.schema == x.node.schema {
								t.Fatalf("logical insertion %d lost leader", i)
							}
						}
					}
					if tc.fail {
						return late
					}
					if p.run.dirty {
						checkParseFlush(t, p)
					}
					if tc.name == "forward" || tc.name == "backward" || tc.name == "partial" {
						sn, tags := s[3], []string{"one", "two"}
						if tc.name == "partial" {
							sn, tags = s[4], []string{"end"}
						}
						for i, value := range tags {
							var holder *nativeChild
							if i < len(placeholders) {
								holder = placeholders[i]
							}
							tag := &meta{name: "tag", value: nativeModelNode(t, p.h, s[0], value).node.value}
							if e := p.annotate(sn, i+1, tag, holder); e != nil {
								return e
							}
							target, e := p.physical(sn, i+1)
							if e != nil || target == nil || !slices.Equal(target.node.meta, []*meta{tag}) {
								t.Fatalf("annotation %d: %v", i, e)
							}
						}
					}
					return nil
				})
				if tc.fail && !errors.Is(err, late) || !tc.fail && err != nil {
					t.Fatalf("parse failure %v", err)
				}
				checkParseImage(t, q, final, root, ids)
			})
		})
	}
}

func checkParsingKey(t *testing.T, final nativeDriverResult) {
	t.Helper()
	q, p, s := parseProbe(t, 6)
	q.add(1, s[0], "P")
	q.add(2, s[1], "Q")
	q.add(3, s[4], "Z")
	list := q.add(4, s[5], "A")
	a := q.makeNode(5, s[5].Keys[0], "A")
	nativeModelLink(list, a)
	b := q.makeNode(6, s[5].Keys[0], "B")
	p.outer, p.table, p.parent = q.table, &nativeTable{owner: q.h}, list
	late := errors.New("missing operation")
	err := p.parse(nil, func() error {
		if err := p.nodeInsert(b, nil, false, true, nil); err != nil {
			return err
		}
		return late
	})
	if !errors.Is(err, late) || p.refused != 1 || p.parentRC != nativeInternal || a.next != b || b.parent != list {
		t.Fatalf("attached key cleanup: %v rc %d", err, p.parentRC)
	}
	checkParseImage(t, q, final, cursorNumber(nativeCandidateNodes(final)[1], "generation"), map[int]*Node{})
}
