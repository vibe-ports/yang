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
	"strconv"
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

func parsingOptions(prefix string) []string {
	for line := range strings.SplitSeq(prefix, "\n") {
		line = strings.TrimLeft(line, " \t\r\v\f")
		if i := strings.IndexAny(line, " \t\r\v\f"); i >= 0 {
			line = line[:i]
		}
		if line == "context" || line == "context-keyless" {
			return []string{"--read-schema"}
		}
	}
	return nil
}

func parsingScripts(input string) []string {
	return strings.Split(strings.TrimSuffix(input, "\n"), "\n\n")
}

func parsingRefusals(t *testing.T, name string, count int) {
	t.Helper()
	scripts := parsingScripts(nativeParsingInput(t, name))
	if len(scripts) != count {
		t.Fatal("refusal inventory")
	}
	for i, script := range scripts {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			prefix := nativeRefusalPrefix(script)
			nativeRefusalProfile(t, script+"\n", prefix, 0, "parsing=refusal", parsingOptions(prefix)...)
		})
	}
}

func TestNativeParsingRefusal(t *testing.T) {
	t.Parallel()
	parsingRefusals(t, "refuse", 17)
}

func TestNativeParsingGuards(t *testing.T) {
	t.Parallel()
	parsingRefusals(t, "guards", 4)
}

func TestNativeParsingComparisonOrder(t *testing.T) {
	t.Parallel()
	guards := parsingScripts(nativeParsingInput(t, "guards"))
	prefix := nativeRefusalPrefix(guards[len(guards)-1])
	for _, operands := range []string{"1 20", "20 1"} {
		t.Run(operands, func(t *testing.T) {
			nativeRefusalProfile(t, prefix+"equal "+operands+" 1\n", prefix, 0, "parsing=refusal", parsingOptions(prefix)...)
		})
	}
}

func TestNativeParsingFailedSetup(t *testing.T) {
	script := "root 1 r\nparse-op 2 1 1 {\"bad\":0}\n"
	nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
		if _, err := nativeCompletedCommandEvidence(script, rows); err != nil {
			t.Fatal(err)
		}
		if rows[len(rows)-1].RC != 7 {
			t.Fatal("expected a completed parse error")
		}
		if _, err := nativeReplayCommandEvidence(script, rows, "", "parsing=refusal"); err == nil || !strings.Contains(err.Error(), "failed setup") {
			t.Fatalf("unsuccessful refusal prefix: %v", err)
		}
	})
}

func TestNativeParsingRequestEvidence(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"json", "key"} {
		t.Run(name, func(t *testing.T) {
			script := nativeParsingInput(t, name)
			rows := nativeDriver(t, script)
			if _, err := nativeCompletedCommandEvidence(script+"# ordinary comment\n", rows); err != nil {
				t.Fatal(err)
			}
			for _, directive := range []string{"# reuse-free 2 self\n", "# reuse-table-next 1\n", "# reuse-next self\n"} {
				bad := script + directive
				if name == "json" {
					bad = strings.Replace(script, "parse-op", directive+"parse-op", 1)
				}
				if _, err := nativeCompletedCommandEvidence(bad, rows); err == nil {
					t.Fatal("accepted invalid reuse directive")
				}
			}
		})
	}
	for _, bad := range []string{"\xff", "\xfe", "\xc0\x80"} {
		t.Run(hex.EncodeToString([]byte(bad)), func(t *testing.T) {
			script := "root 1 r\nparse-op 2 1 1 {\"a\":\"" + bad + "\"}\n"
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if _, err := nativeCompletedCommandEvidence(script, rows); err != nil {
					t.Fatal(err)
				}
				final := rows[len(rows)-1]
				want := hex.EncodeToString([]byte(fmt.Sprintf("Invalid character 0x%02x.", bad[0])))
				if final.RC != 7 || cursorNumber(final.raw, "output_generation") != 0 ||
					!reflect.DeepEqual(final.raw["nodes"], rows[len(rows)-2].raw["nodes"]) {
					t.Fatal("incorrect invalid byte result")
				}
				for _, field := range []string{"logs", "diagnostics"} {
					items := nativeEvidenceArray(final.raw[field])
					if len(items) != 1 || items[0].(map[string]any)["msg"] != want {
						t.Fatalf("wrong invalid byte %s", field)
					}
				}
			})
		})
	}
}

func TestNativeParsingRefusalBytes(t *testing.T) {
	for _, sep := range []string{" ", "\t", "\r", "\v", "\f"} {
		if len(parsingOptions("context"+sep+"module\n")) != 1 || parsingOptions("# context module\nparse 1 context x\n") != nil {
			t.Fatal("context selection")
		}
	}
	key := strings.Replace(nativeParsingInput(t, "key"), "context ", "context\t", 1)
	for i, tail := range []string{"\r", " ", "\u00a0", "\xff"} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			input := strings.TrimSuffix(key, "\n") + tail + "\n"
			scripts := parsingScripts(input)
			if len(scripts) != 1 || scripts[0]+"\n" != input {
				t.Fatal("changed refusal payload")
			}
			script := scripts[0] + "\n"
			prefix := nativeRefusalPrefix(script)
			nativeRefusalProfile(t, script, prefix, 0, "parsing=refusal", parsingOptions(prefix)...)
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
		if n.schema != nil && (item["schema"] != hex.EncodeToString([]byte(n.Name())) || n.schema.Kind != schema.List && n.schema.Kind != schema.Container && item["value"] != hex.EncodeToString([]byte(n.Value()))) {
			t.Fatalf("generation %d: term mismatch", g)
		}
		ids[g] = n
		prev, g = g, cursorNumber(item, "next")
	}
	if g != 0 {
		t.Fatalf("native child generation %d missing from Go at %s", g, row.Event)
	}
	if prev != last || cursorNumber(parent, "flags") != int(q.parent.node.flags) {
		t.Fatalf("native tail or parent flags at %s", row.Event)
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
				edges := nativeEvidenceArray(n["rb"])
				if len(edges) != len(d.nodes) {
					t.Fatal("incomplete RB topology")
				}
				for _, edge := range edges {
					rawEdge := edge.(map[string]any)
					x := d.nodes[ids[cursorNumber(rawEdge, "node")]]
					if x == nil || x.red != (cursorNumber(rawEdge, "color") == 1) {
						t.Fatal("RB node or color")
					}
					for field, ptr := range map[string]*dirtyOrderNode{"left": x.left, "right": x.right, "parent": x.parent} {
						g := cursorNumber(rawEdge, field)
						if (ptr == nil) != (g == 0) || ptr != nil && ids[g] != ptr.node {
							t.Fatalf("RB %s mismatch", field)
						}
					}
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

// A nested failure can produce callbacks for the children of an opaque
// element. Only direct insertions belong to this ticket.
func parseInsertions(t *testing.T, rows []nativeDriverResult, final nativeDriverResult, root int, hooks bool, want int) []nativeDriverResult {
	t.Helper()
	if !hooks {
		return nil
	}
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
	if len(steps) != want {
		t.Fatalf("got %d insertions, want %d", len(steps), want)
	}
	return steps
}

const parsingModule = `module m {yang-version 1.1; namespace urn:m; prefix m;
rpc r {input {leaf a {type string;} leaf a2 {type string;} leaf-list v {type uint32;}} output {leaf o {type string;}}}}`

func TestNativeParsingLive(t *testing.T) {
	t.Parallel()
	nativeVerifyConfiguredDriverRoles(t)
	rpc := opIndexModule(t, reviewDiffSet(t, parsingModule)).Top[0]
	for _, tc := range []struct {
		name, existing, incoming string
		fail                     bool
	}{
		{"json", "A", "4826916", false}, {"xml", "AQ48", "26916", false},
		{"rest-json", "A", "48629", false}, {"rest-xml", "A", "48962", false},
		{"netconf", "AQ48", "O", false}, {"netconf-opaque", "AQ48", "x", false},
		{"netconf-ok", "AQ48", "", false},
		{"netconf-error", "AQ48", "", false}, {"fail-rest", "A", "Q48261", true},
		{"fail-json", "A", "Q48261", true}, {"fail-xml", "A", "Q48261", true},
		{"ordered", "", "P4321", false}, {"opaque", "", "AWBP482", false},
		{"forward", "", "@@P246", false}, {"backward", "", "P246", false},
		{"partial", "", "@PQKZ", false}, {"key", "", "B", true}, {"key-pattern", "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := nativeParsingInput(t, tc.name)
			var expected []any
			count := 0
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
				result, err := nativeReplayCommandEvidence(script, rows, "", "parsing="+tc.name)
				if err != nil {
					t.Fatal(err)
				}
				if expected != nil && !reflect.DeepEqual(expected, result.projection) {
					t.Fatal("different parse results across modes/builds")
				}
				expected = result.projection
				count++
				var final nativeDriverResult
				for _, r := range rows {
					if r.Event == "parse-op" || r.Event == "parse" || r.Event == "parse-xml" {
						final = r
					}
				}
				if final.Event == "" || tc.fail && final.RC != 7 || !tc.fail && final.RC != nativeOK {
					t.Fatalf("parse RC %v", final.RC)
				}
				checkParsingOutcome(t, tc.name, rows, final, hooks)
				if tc.name == "key" || tc.name == "key-pattern" {
					checkParsingKey(t, final, tc.name == "key-pattern")
					return
				}
				root := cursorNumber(final.raw, "output_generation")
				var q *producerProbe
				var p *parseTicket
				var s []*schema.Node
				if tc.existing != "" {
					root = cursorNumber(final.raw, "parse_parent")
					q = newProducerProbe(t, rpc, 12)
					q.parent.node.flags = FlagNew
					p = newParseTicket(q, q.parent)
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
					case '@', 'W', 'B', 'x':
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
				steps := parseInsertions(t, rows, final, root, hooks, len(tc.incoming))
				late := errors.New("bad member")
				err = p.parse(nil, func() error {
					var placeholders []*nativeChild
					xml := final.Event == "parse-xml" || cursorNumber(final.raw, "parse_format") == 1
					for i, ch := range tc.incoming {
						x := makeChild(ch)
						var anchor *nativeChild
						if ch == 'B' {
							anchor = q.parent.first
						}
						if ch == '@' {
							placeholders = append(placeholders, x)
						}
						end := !xml && (ch < '0' || ch > '9' || i == len(tc.incoming)-1 || tc.incoming[i+1] < '0' || tc.incoming[i+1] > '9')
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
						if xml {
							if e := p.xmlClose(nil); e != nil {
								return e
							}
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
					if xml {
						enrolled := 0
						for e := p.parsed; e != nil; e = e.prev {
							enrolled++
						}
						if enrolled != len(tc.incoming) {
							t.Fatal("XML element missing from parsed set")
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
			if count != 4 {
				t.Fatalf("incomplete parsing replay: %d of 4", count)
			}
		})
	}
}

func checkParsingKey(t *testing.T, final nativeDriverResult, rejected bool) {
	t.Helper()
	q, _, s := parseProbe(t, 6)
	q.add(1, s[0], "P")
	q.add(2, s[1], "Q")
	q.add(3, s[4], "Z")
	list := q.add(4, s[5], "A")
	a := q.makeNode(5, s[5].Keys[0], "A")
	nativeModelLink(list, a)
	p := newParseTicket(q, list)
	parent := cursorNumber(final.raw, "parse_parent")
	raw := nativeEvidenceArray(final.raw["nodes"])
	item := raw[parent-1].(map[string]any)
	if rejected {
		// The native parser rejects B before it supplies a typed insertion.
		invalid := errors.New("unsatisfied pattern")
		err := p.parse(nil, func() error { return invalid })
		if !errors.Is(err, invalid) || p.refused != 0 || p.parentRC != nativeOK || a.next != nil {
			t.Fatalf("key validation: %v rc %d", err, p.parentRC)
		}
		key := parsingLink(t, raw, item, "first")
		if item["first"] != item["tail"] || key["key"] != true || key["value"] != "41" || key["parent"] != item["generation"] {
			t.Fatal("expected only the original key A")
		}
		checkParseImage(t, q, final, cursorNumber(item, "parent"), map[int]*Node{})
		return
	}
	b := q.makeNode(6, s[5].Keys[0], "B")
	late := errors.New("missing operation")
	err := p.parse(nil, func() error {
		if err := p.nodeInsert(b, nil, false, false, nil); err != nil {
			return err
		}
		if err := p.xmlClose(nil); err != nil {
			return err
		}
		return late
	})
	if !errors.Is(err, late) || p.refused != 1 || p.parentRC != nativeInternal || a.next != b || b.parent != list {
		t.Fatalf("attached key cleanup: %v rc %d", err, p.parentRC)
	}
	for _, edge := range []string{"first", "tail"} {
		k := raw[cursorNumber(item, edge)-1].(map[string]any)
		want := "41"
		if edge == "tail" {
			want = "42"
		}
		if k["key"] != true || k["value"] != want || cursorNumber(k, "parent") != parent {
			t.Fatal("wrong surviving key")
		}
	}
	checkParseImage(t, q, final, cursorNumber(item, "parent"), map[int]*Node{})
}

func TestNativeParsingEnvelopeReads(t *testing.T) {
	for _, name := range []string{"rest-xml", "netconf", "netconf-opaque", "netconf-ok", "netconf-error"} {
		t.Run(name, func(t *testing.T) {
			script := "context " + strings.Join(strings.Fields(parsingModule), " ") + "\n" + nativeParsingInput(t, name) + "equal 6 6 0\nread-instance 6 6 1\n"
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if _, err := nativeG2Evidence(script, rows); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func parsingLink(t *testing.T, nodes []any, n map[string]any, edge string) map[string]any {
	t.Helper()
	g := cursorNumber(n, edge)
	if g <= 0 || g > len(nodes) {
		t.Fatalf("missing envelope edge %s", edge)
	}
	return nodes[g-1].(map[string]any)
}

// Opaque nodes have no typed Go value. Compare their wire bytes before
// temporary annotation nodes disappear and after XML text is bound.
func checkParsingOpaque(t *testing.T, name string, rows []nativeDriverResult, final nativeDriverResult, hooks bool) {
	t.Helper()
	check := func(n map[string]any, local, module, value string, format int, prefix any, bound bool) {
		t.Helper()
		if n["opaque_name"] != hex.EncodeToString([]byte(local)) || n["opaque_module"] != hex.EncodeToString([]byte(module)) ||
			n["opaque_value"] != hex.EncodeToString([]byte(value)) || cursorNumber(n, "prefix_format") != format ||
			n["opaque_prefix"] != prefix || n["prefix_bound"] != bound {
			t.Fatalf("wrong opaque %s representation", local)
		}
	}
	g := cursorNumber(final.raw, "output_generation")
	raw := nativeEvidenceArray(final.raw["nodes"])
	switch name {
	case "rest-json", "fail-rest", "rest-xml", "netconf", "netconf-opaque", "netconf-ok", "netconf-error":
		if g <= 0 || g > len(raw) {
			t.Fatal("missing returned envelope")
		}
		n := raw[g-1].(map[string]any)
		switch name {
		case "netconf", "netconf-opaque", "netconf-ok", "netconf-error":
			const ns = "urn:ietf:params:xml:ns:netconf:base:1.0"
			check(n, "rpc-reply", ns, "", 3, nil, false)
			// Follow the envelope independently of the RPC insertion ledger.
			follow := func(edge, local, module, value string, bound bool) {
				t.Helper()
				n = parsingLink(t, raw, n, edge)
				check(n, local, module, value, 3, nil, bound)
			}
			switch name {
			case "netconf-opaque":
				rpc := parsingLink(t, raw, final.raw, "parse_parent")
				extra := parsingLink(t, raw, rpc, "tail")
				check(extra, "extra", "urn:m", "x", 3, nil, true)
				if extra["schema_identity"] != nil || extra["parent"] != rpc["generation"] || cursorNumber(extra, "first") != 0 {
					t.Fatal("wrong opaque RPC output")
				}
			case "netconf-ok":
				follow("first", "ok", ns, "", false)
			case "netconf-error":
				follow("first", "rpc-error", ns, "", true)
				follow("first", "error-type", ns, "application", true)
				follow("next", "error-tag", ns, "operation-failed", true)
				follow("next", "error-severity", ns, "error", true)
				follow("next", "error-info", ns, "", true)
				follow("first", "detail", "urn:detail", "reason", true)
			}
			if cursorNumber(n, "first") != 0 || cursorNumber(n, "next") != 0 {
				t.Fatal("unexpected envelope child")
			}
		case "rest-xml":
			check(n, "input", "urn:m", "", 3, nil, false)
		default:
			check(n, "input", "m", "", 4, "6d", false)
		}
	case "opaque":
		i := 0
		child := cursorNumber(raw[g-1].(map[string]any), "first")
		for steps := 0; child != 0; steps++ {
			if child < 1 || child > len(raw) || steps >= len(raw) {
				t.Fatal("invalid opaque chain")
			}
			n := raw[child-1].(map[string]any)
			if n["opaque_name"] != nil {
				if i >= 3 {
					t.Fatal("extra XML opaque child")
				}
				check(n, "uuw"[i:i+1], "urn:m", "ABW"[i:i+1], 3, nil, true)
				i++
			}
			child = cursorNumber(n, "next")
		}
		if i != 3 {
			t.Fatal("missing XML opaque child")
		}
	case "forward", "partial":
		if !hooks {
			return
		}
		holder, tags := "@v", []string{"one", "two"}
		if name == "partial" {
			holder, tags = "@z", []string{"end"}
		}
		for _, r := range rows {
			if r.Operation != final.Operation || r.Event != "lyd_insert_hash.after" {
				continue
			}
			nodes := nativeEvidenceArray(r.raw["nodes"])
			child := nodes[cursorNumber(r.raw, "node_generation")-1].(map[string]any)
			if child["opaque_name"] != "746167" {
				continue
			}
			if len(tags) == 0 {
				t.Fatal("extra temporary annotation")
			}
			check(child, "tag", "m", tags[0], 4, "6d", false)
			check(nodes[cursorNumber(child, "parent")-1].(map[string]any), holder, "m", "", 4, nil, false)
			tags = tags[1:]
		}
		if len(tags) != 0 {
			t.Fatal("missing temporary annotation")
		}
	}
}

func checkParsingOutcome(t *testing.T, name string, rows []nativeDriverResult, final nativeDriverResult, hooks bool) {
	t.Helper()
	checkParsingOpaque(t, name, rows, final, hooks)
	const annotated = "{\"m:c\":{\"p\":\"P\",\"v\":[2,4,6],\"@v\":[{\"m:tag\":\"one\"},{\"m:tag\":\"two\"},null]}}"
	const rest = "{\"m:r\":{\"a\":\"A\",\"v\":[2,4,6,8,9]}}"
	const failure = "{\"m:r\":{\"a\":\"A\",\"v\":[2,4,6,8]}}"
	const unchanged = `{"m:r":{"a":"A","a2":"Q","v":[4,8]}}`
	prints := map[string]string{
		"netconf-ok": unchanged, "netconf-error": unchanged,
		"netconf-opaque": `{"m:r":{"a":"A","a2":"Q","v":[4,8],"extra":"x"}}`,
		"forward":        annotated, "backward": annotated, "rest-json": rest, "rest-xml": rest,
		"fail-json": failure, "fail-rest": failure, "fail-xml": "{\"m:r\":{\"a\":\"A\"}}",
		"json":    "{\"m:r\":{\"a\":\"A\",\"v\":[1,2,4,6,6,8,9]}}",
		"xml":     "{\"m:r\":{\"a\":\"A\",\"a2\":\"Q\",\"v\":[1,2,4,6,6,8,9]}}",
		"netconf": "{\"m:r\":{\"a\":\"A\",\"a2\":\"Q\",\"v\":[4,8],\"o\":\"O\"}}",
		"ordered": "{\"m:c\":{\"p\":\"P\",\"v\":[4,3,2,1]}}",
		"opaque":  "{\"m:c\":{\"p\":\"P\",\"v\":[2,4,8],\"u\":[\"A\",\"B\"],\"w\":\"W\"}}",
		"partial": "{\"m:c\":{\"p\":\"P\",\"q\":\"Q\",\"ll\":[\"KpfzBg==\"],\"z\":\"Z\",\"@z\":{\"m:tag\":\"end\"}}}",
	}
	var removed []string
	printed := false
	for _, r := range rows {
		if r.Operation != final.Operation && r.RC != nativeOK {
			t.Fatalf("unsuccessful %s: %d", r.Event, r.RC)
		}
		switch r.Event {
		case "public.result":
			if r.raw["json"] != hex.EncodeToString([]byte(prints[name])) {
				t.Fatal("different native print")
			}
			printed = true
		case "lyd_unlink_hash.before":
			if r.Operation == final.Operation {
				g := cursorNumber(r.raw, "node_generation")
				n := nativeEvidenceArray(r.raw["nodes"])[g-1].(map[string]any)
				if s, ok := n["value"].(string); ok {
					removed = append(removed, s)
				}
			}
		}
	}
	if _, wantPrint := prints[name]; printed != wantPrint {
		t.Fatal("wrong print count")
	}
	if hooks && strings.HasPrefix(name, "fail-") {
		want := []string{"31", "51"}
		if name == "fail-xml" {
			want = []string{"31", "36", "32", "38", "34", "51"}
		}
		if !slices.Equal(removed, want) {
			t.Fatalf("native removal order %v", removed)
		}
	}
	var codes []int
	switch name {
	case "fail-json", "fail-rest", "fail-xml", "key-pattern":
		codes = []int{7}
	case "key":
		codes = []int{6, 7, 3}
	case "partial":
		codes = []int{6}
	}
	for _, channel := range []string{"logs", "diagnostics"} {
		items := nativeEvidenceArray(final.raw[channel])
		if len(items) != len(codes) {
			t.Fatalf("%s count", channel)
		}
		for i, code := range codes {
			item := items[i].(map[string]any)
			msg, err := hex.DecodeString(item["msg"].(string))
			if err != nil || cursorNumber(item, "code") != code || item["apptag"] != nil {
				t.Fatalf("wrong %s entry %d", channel, i)
			}
			ctx, line := 2, 0
			if code == 7 {
				line = 1
				if name != "key" && name != "key-pattern" {
					ctx = 1
				}
			}
			if channel == "logs" && (cursorNumber(item, "level") != 0 || cursorNumber(item, "line") != line || item["schema_path"] != nil) ||
				channel == "diagnostics" && cursorNumber(item, "context_generation") != ctx ||
				ctx == 2 && name != "key-pattern" && item["path"] != nil {
				t.Fatalf("wrong %s provenance %d", channel, i)
			}
			switch code {
			case 7:
				want := "Missing the operation node."
				if name == "key-pattern" {
					want = `Unsatisfied pattern - "B" does not match "A".`
					if item["path"] != hex.EncodeToString([]byte("/m:c/l[k='A']/k")) {
						t.Fatal("key validation path")
					}
				} else if name != "key" {
					want = "Node \"bad\" not found as a child of \"r\" node."
					if item["path"] != "2f6d3a72" {
						t.Fatal("operation path")
					}
				}
				if string(msg) != want {
					t.Fatalf("wrong failure %q", msg)
				}
			case 6:
				if !strings.HasPrefix(string(msg), "Internal error (") || (!strings.HasSuffix(string(msg), "tree_data_hash.c:160).") && !strings.HasSuffix(string(msg), "tree_data_hash.c:159).")) {
					t.Fatalf("wrong registration failure %q", msg)
				}
			case 3:
				if string(msg) != "Cannot free a list key \"k\", free the list instance instead." {
					t.Fatal("wrong key cleanup")
				}
			}
		}
	}
	for _, v := range nativeEvidenceArray(final.raw["nodes"]) {
		n := v.(map[string]any)
		if !n["alive"].(bool) || cursorNumber(n, "creation_operation") != final.Operation {
			continue
		}
		tags := 0
		for _, m := range nativeEvidenceArray(n["metadata"]) {
			if m == "746167" {
				tags++
			}
		}
		want := (name == "forward" || name == "backward") && (n["value"] == "32" || n["value"] == "34") || name == "partial" && n["value"] == "5a"
		if tags > 1 || want != (tags == 1) {
			t.Fatal("wrong annotation target")
		}
	}
}

func TestNativeParsingXMLCleanup(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"xml", "rest-xml"} {
		t.Run(name, func(t *testing.T) {
			script := nativeParsingInput(t, name)
			end, want := "</v>\nschema", `{"m:r":{"a":"A","a2":"Q","v":[4,8]}}`
			if name == "rest-xml" {
				end, want = "</v></input>", `{"m:r":{"a":"A"}}`
			}
			script = strings.Replace(script, end, `</v><bad xmlns="urn:m"/>`+end[len("</v>"):], 1)
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if _, err := nativeCompletedCommandEvidence(script, rows); err != nil {
					t.Fatal(err)
				}
				for _, r := range rows {
					if r.Event == "parse-op" && r.RC != 7 || r.Event == "public.result" && (r.RC != 0 || r.raw["json"] != hex.EncodeToString([]byte(want))) {
						t.Fatal("late XML failure retained a new element")
					}
				}
			})
		})
	}
}

func TestNativeParsingUnfinishedLive(t *testing.T) {
	for name, payload := range map[string]string{"conversion": "{\"v\":[4,8,-1]}", "lexer": "{\"v\":[4,8,}"} {
		t.Run(name, func(t *testing.T) {
			script := "root 1 r\nparse-op 2 1 1 " + payload + "\nprint 1\n"
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if _, err := nativeCompletedCommandEvidence(script, rows); err != nil {
					t.Fatal(err)
				}
				for _, r := range rows {
					if r.Event == "parse-op" && r.RC != 7 || r.Event == "public.result" && (r.RC != 0 || r.raw["json"] != hex.EncodeToString([]byte("{\"m:r\":{\"v\":[4]}}"))) {
						t.Fatal("wrong native current member cleanup")
					}
				}
			})
		})
	}
}

func TestNativeParsingEvidenceMutations(t *testing.T) {
	for _, name := range []string{"forward", "key", "key-pattern", "fail-rest", "rest-xml", "partial", "json"} {
		t.Run(name, func(t *testing.T) {
			script := nativeParsingInput(t, name)
			rows := nativeDriverReplayPath(t, script, "", true, os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"))
			check := func(r []nativeDriverResult) error {
				_, err := nativeReplayCommandEvidence(script, r, "", "parsing="+name)
				return err
			}
			if err := check(rows); err != nil {
				t.Fatal(err)
			}
			changed := false
			bad := nativeG2CloneRows(t, rows, func(r map[string]any) {
				switch name {
				case "forward":
					if r["event"] == "public.result" || r["event"] == "print" {
						r["rc"] = float64(1)
						changed = true
					}
				case "key":
					if r["event"] == "producer.hash.before" && r["operation"] == float64(7) {
						r["source_generation"] = float64(11)
						changed = true
					}
				case "key-pattern":
					if r["event"] == "parse-op" {
						parent := parsingLink(t, nativeEvidenceArray(r["nodes"]), r, "parse_parent")
						parent["hash"] = float64(807157149) // The hash after inserting B.
						changed = true
					}
				case "partial":
					if r["event"] == "lyd_insert_hash_add.after" && r["rc"] == float64(6) {
						r["rc"] = float64(0)
						changed = true
					}
				case "fail-rest":
					if r["event"] == "parse-op" {
						r["diagnostics"].([]any)[0].(map[string]any)["apptag"] = "00"
						changed = true
					}
				case "rest-xml":
					if !changed && r["event"] == "lyd_insert_hash.after" && r["operation"] == float64(3) {
						r["nodes"].([]any)[7].(map[string]any)["opaque_prefix"] = ""
						changed = true
					}
				case "json":
					if r["event"] == "lyd_insert_hash.after" && r["table"] != nil {
						delete(r, "table")
						changed = true
					}
				}
			})
			if !changed || check(bad) == nil {
				t.Fatal("missing or accepted parsing mutation")
			}
		})
	}
}

func TestNativeParsingXMLComments(t *testing.T) {
	// LF frames requests. CR is an XML line break that travels in the payload.
	const comment = "<!-- <fake:rpc-reply/>\rsecond-line -->"
	const reply = "<!--before\r<rpc-reply/>-->" + `<n:rpc-reply xmlns:n="urn:ietf:params:xml:ns:netconf:base:1.0">` +
		comment + "<n:ok/></n:rpc-reply>"
	for name, payload := range map[string]string{"reply": reply, "only": comment} {
		t.Run(name, func(t *testing.T) {
			prefix := "parse-xml 1 "
			if name == "reply" {
				prefix = "root 1 r\nparse-op 2 1 5 "
			}
			script := prefix + payload + "\n"
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				final := rows[len(rows)-1]
				if final.RC != nativeOK || len(nativeEvidenceArray(final.raw["diagnostics"])) != 0 {
					t.Fatal("comment changed parse outcome")
				}
				if name == "reply" {
					root := nativeCandidateNodes(final)[2]
					ok := parsingLink(t, nativeEvidenceArray(final.raw["nodes"]), root, "first")
					if root["opaque_prefix"] != "6e" || ok["opaque_name"] != "6f6b" {
						t.Fatal("lost reply prefix or ok child")
					}
				} else if cursorNumber(final.raw, "output_generation") != 0 {
					t.Fatal("comment created a data node")
				}

				// Change the comment and its echo together, including callback rows.
				bad := strings.Replace(payload, "second-line", "second--line", 1)
				altered := nativeG2CloneRows(t, rows, func(r map[string]any) {
					if cursorNumber(r, "operation") == final.Operation {
						request := r["request"].([]any)
						request[len(request)-1] = hex.EncodeToString([]byte(bad))
					}
				})
				if _, err := nativeCompletedCommandEvidence(prefix+bad+"\n", altered); err == nil || !strings.Contains(err.Error(), "invalid XML comment") {
					t.Fatalf("expected rejection of -- in comment body, got %v", err)
				}
			})
		})
	}
	const input = `4 <input xmlns="urn:m">`
	const replyData = `5 <rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0"><extra xmlns="urn:m">`
	const commentErr = "Comment not terminated."
	rpc := opIndexModule(t, reviewDiffSet(t, parsingModule)).Top[0]
	for _, tc := range []struct {
		name, request, values, stage, diagnostic string
	}{
		{"late-error", input + "<a>A</a><!--unfinished", "A", "advance", commentErr},
		{"late-table", input + "<a>A</a><a2>Q</a2><v>4</v><v>8</v><v>2</v><!--unfinished", "AQ482", "advance", commentErr},
		{"late-plain", `2 <a xmlns="urn:m">A</a><!--unfinished`, "A", "advance", commentErr},
		{"late-opaque", replyData + "x</extra><!--unfinished", "x", "advance", commentErr},
		{"before-close", input + "<a>A</a2>", "A", "helper", `Opening ("a") and closing ("a2") elements tag mismatch.`},
		{"nested", replyData + "<z/><!--unfinished", "x", "helper", commentErr},
		{"after-enrollment", input + "<a>A</a></input><!--unfinished", "A", "envelope", commentErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "root 1 r\nparse-op 2 1 " + tc.request + "\n"
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, hooks bool) {
				final := rows[len(rows)-1]
				root := cursorNumber(final.raw, "parse_parent")
				parent := nativeCandidateNodes(final)[1]
				envelope := cursorNumber(final.raw, "output_generation") != 0
				if final.Event != "parse-op" || final.RC != 7 || envelope != (tc.name != "late-plain") ||
					root <= 0 || root != cursorNumber(parent, "generation") {
					t.Fatal("wrong XML error, RPC or envelope")
				}
				for _, field := range []string{"diagnostics", "logs"} {
					items := nativeEvidenceArray(final.raw[field])
					if len(items) != 1 || items[0].(map[string]any)["msg"] != hex.EncodeToString([]byte(tc.diagnostic)) {
						t.Fatalf("unexpected XML %s: %v", field, items)
					}
				}
				steps := parseInsertions(t, rows, final, root, hooks, len(tc.values))
				ids := map[int]*Node{}
				q := newProducerProbe(t, rpc, len(tc.values))
				q.parent.node.flags = FlagNew
				p := newParseTicket(q, q.parent)
				s := rpc.Children[0].Children
				failure := errors.New(tc.diagnostic)
				err := p.parse(nil, func() error {
					for i, value := range tc.values {
						sn := s[2]
						switch value {
						case 'A':
							sn = s[0]
						case 'Q':
							sn = s[1]
						case 'x':
							sn = nil
						}
						x := q.makeNode(i+1, sn, string(value))
						if err := p.nodeInsert(x, nil, false, false, nil); err != nil {
							return err
						}
						if hooks {
							ids[cursorNumber(steps[i].raw, "node_generation")] = x.node
							checkParseImage(t, q, steps[i], root, ids)
						}
						if i == len(tc.values)-1 {
							switch tc.stage {
							case "helper":
								return failure
							case "advance":
								return p.xmlClose(failure)
							}
						}
						if err := p.xmlClose(nil); err != nil {
							return err
						}
					}
					return failure // Advancing past the envelope failed.
				})
				if !errors.Is(err, failure) || q.table.present != (tc.name == "late-table") {
					t.Fatalf("XML failure %v, table present %t", err, q.table.present)
				}
				checkParseImage(t, q, final, root, ids)
				if tc.name == "late-opaque" {
					child := parsingLink(t, nativeEvidenceArray(final.raw["nodes"]), parent, "first")
					if child["opaque_name"] != "6578747261" || child["opaque_value"] != "78" || child["prefix_bound"] != true {
						t.Fatal("lost opaque XML child or prefix binding")
					}
				}
			})
		})
	}
}

func TestNativeParsingNeighbors(t *testing.T) {
	t.Parallel()
	guard := strings.Split(strings.TrimSuffix(nativeParsingInput(t, "guards"), "\n"), "\n\n")[0]
	prefix := nativeRefusalPrefix(guard)
	line := "parse-op 2 1 1 {}"
	long := line + strings.Repeat(" ", 1023-len(line))
	// A schema-backed error detail resolves from the module root, even
	// though the operation itself has no such output.
	const fields = "<error-type>rpc</error-type><error-tag>operation-failed</error-tag><error-severity>error</error-severity>"
	const opening = "root 1 r\n" + `parse-op 2 1 5 <rpc-reply xmlns="urn:ietf:params:xml:ns:netconf:base:1.0" message-id="7">`
	const reply = opening + "<rpc-error>" + fields + `<error-info><c xmlns="urn:m"><p>P</p></c></error-info></rpc-error>` +
		"<rpc-error>" + fields + "</rpc-error></rpc-reply>\n"
	t.Run("limit", func(t *testing.T) {
		nativeRefusalProfile(t, "root 1 r\n"+long+" \n", "root 1 r\n", 0, "parsing=refusal")
	})
	for name, script := range map[string]string{
		"multiple-errors": reply,
		"constrained-output": "context module m {yang-version 1.1;namespace urn:m;prefix m;rpc r {output {leaf o {type string {pattern 'A';}}}}}\n" +
			opening + `<o xmlns="urn:m">B</o></rpc-reply>` + "\n",
		"mixed-output":    opening + `<z:extra xmlns:z="urn:m"><c xmlns="urn:m"><p>P</p></c></z:extra><o xmlns="urn:m">O</o></rpc-reply>` + "\n",
		"prefixed":        "root 1 r\nparse-op 2 1 4 <!-- <input/> --><x:input xmlns:x=\"urn:m\"><a xmlns=\"urn:m\">A</a></x:input>\n",
		"limit-ok":        "root 1 r\n" + long + "\n",
		"minima":          strings.Replace(guard, "record 1 5 3096147493 0\n", "", 1) + "\n",
		"full-hash":       strings.Replace(prefix, "3096147493", "292046001", 1) + "parse-op 6 1 1 {\"v\":[2,1]}\n",
		"second":          "root 1 r\nparse-op 2 1 1 {\"v\":[4,8,2]}\nparse-op 3 1 1 {\"v\":[1]}\n",
		"current-context": "context " + strings.Join(strings.Fields(parsingModule), " ") + "\nroot 1 r\nparse-op 2 1 1 {\"a\":\"A\"}\n",
		"choice":          "context module m {yang-version 1.1;namespace urn:m;prefix m;rpc r {input {choice c {case a {leaf a {type string;}}}}}}\nroot 1 r\nparse-op 2 1 1 {\"a\":\"A\"}\n",
		"other-parent":    "root 1 r\nterm 2 1 a A\nroot 3 r\nterm 4 3 a A\nparse-op 6 3 1 {\"v\":[4,8,2]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
				if _, err := nativeCompletedCommandEvidence(script, rows); err != nil {
					t.Fatal(err)
				}
				r := rows[len(rows)-1]
				if r.Event != "parse-op" || r.RC != nativeOK {
					t.Fatal("valid neighbor refused")
				}
				if name == "constrained-output" {
					// lydxml_data_check_opaq falls back to opaque XML for an invalid output term.
					nodes := nativeEvidenceArray(r.raw["nodes"])
					rpc := parsingLink(t, nodes, r.raw, "parse_parent")
					output := parsingLink(t, nodes, rpc, "first")
					if rpc["first"] != rpc["tail"] || output["schema_identity"] != nil || output["opaque_name"] != "6f" ||
						output["opaque_value"] != "42" || output["prefix_bound"] != true || len(nativeEvidenceArray(r.raw["diagnostics"])) != 0 {
						t.Fatal("expected opaque output o with value B")
					}
				}
				if name == "multiple-errors" {
					nodes := nativeEvidenceArray(r.raw["nodes"])
					first := parsingLink(t, nodes, nativeCandidateNodes(r)[2], "first")
					info := parsingLink(t, nodes, first, "tail")
					detail := parsingLink(t, nodes, info, "first")
					if parsingLink(t, nodes, first, "next")["opaque_name"] != first["opaque_name"] ||
						detail["schema"] != "63" || parsingLink(t, nodes, detail, "first")["value"] != "50" {
						t.Fatal("missing second rpc-error or typed detail")
					}
				}
				if name == "mixed-output" {
					nodes := nativeEvidenceArray(r.raw["nodes"])
					rpc := parsingLink(t, nodes, r.raw, "parse_parent")
					output := parsingLink(t, nodes, rpc, "first")
					extra := parsingLink(t, nodes, rpc, "tail")
					detail := parsingLink(t, nodes, extra, "first")
					if output["schema"] != "6f" || output["next"] != extra["generation"] || extra["opaque_prefix"] != "7a" ||
						detail["schema"] != "63" || parsingLink(t, nodes, detail, "first")["value"] != "50" {
						t.Fatal("wrong typed or opaque output subtree")
					}
				}
				if name == "other-parent" {
					bad := strings.Replace(script, "6 3 1", "6 1 1", 1)
					altered := nativeG2CloneRows(t, rows, func(m map[string]any) {
						if cursorNumber(m, "operation") == 5 {
							m["request"].([]any)[2] = "31"
						}
					})
					if _, err := nativeCompletedCommandEvidence(bad, altered); err == nil {
						t.Fatal("accepted parent substitution")
					}
				}
			})
		})
	}
}

func TestNativeParsingSeparatorLive(t *testing.T) {
	prefix := strings.Split(nativeParsingInput(t, "backward"), "parse 1 ")[0]
	script := prefix + "parse 1 {\"m:c\":{\"v\":[2],\"@z\":{\"m:tag\":\"z\"},\"v\":[4],\"@v\":[{\"m:tag\":\"one\"},{\"m:tag\":\"two\"}],\"z\":\"Z\"}}\n"
	nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
		r := rows[len(rows)-1]
		if r.Event != "parse" || r.RC != 7 || cursorNumber(r.raw, "output_generation") != 0 {
			t.Fatal("separator accepted")
		}
		diag := nativeEvidenceArray(r.raw["diagnostics"])
		if len(diag) != 1 || diag[0].(map[string]any)["msg"] != hex.EncodeToString([]byte("Missing JSON data instance #2 of m:v to be coupled with metadata.")) {
			t.Fatal("missing instance diagnostic")
		}
	})
}
