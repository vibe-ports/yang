// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func moveInput(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "conformance", "oracle", "native_registration", "cases", name+".calls"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestNativeMoveRefusals(t *testing.T) {
	scripts := parsingScripts(moveInput(t, "move/refuse"))
	if len(scripts) != 3 {
		t.Fatal("missing move refusal")
	}
	for i, s := range scripts {
		t.Run(strconv.Itoa(i), func(t *testing.T) { nativeRefusalProfile(t, s+"\n", nativeRefusalPrefix(s), 0, "refusal") })
	}
}

func TestNativeMoveFixedRefusals(t *testing.T) {
	t.Parallel()
	script := moveInput(t, "move/defined")
	for i, tc := range [][2]string{
		{"term 31", "term 31 3 v 4"}, {"term 32", "term 32 3 v 1"}, {"dup 12", "dup 12 32 1 2"},
		{"term 23", "term 23 2 v 2"}, {"detach-siblings", "detach-siblings 22"}, {"attach", "term 19 1 z Z"},
		{"attach", "attach 1 22"}, {"attach", "attach 1 21 "}, {"print", "print 2"}, {"", "dump"},
	} {
		prefix := script
		if tc[0] != "" {
			var ok bool
			prefix, _, ok = strings.Cut(script, tc[0])
			if !ok {
				t.Fatal("missing fixed control")
			}
		}
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			nativeRefusalProfile(t, prefix+tc[1]+"\n", prefix, 0, "refusal", "--fixed-move")
		})
	}
}

func moveArg(t *testing.T, f []string, i int) int {
	t.Helper()
	n, err := strconv.Atoi(f[i])
	if err != nil || n < 1 || n > 40 {
		t.Fatal(f)
	}
	return n
}

// Bind every handle before the first move. The native evidence never
// supplies the Go placement, topology, table contents or attachment order.
func (p *moveProbe) setup(f []string) {
	switch f[0] {
	case "term", "dup":
		id := moveArg(p.t, f, 1)
		if f[0] == "dup" {
			src := p.node(moveArg(p.t, f, 2))
			p.term(moveArg(p.t, f, 3), id, 3, src.node.Value(), true)
			return
		}
		i := slices.Index([]string{"p", "q", "ll", "v", "z"}, f[3])
		if i < 0 {
			p.t.Fatal(f)
		}
		if f[2] == "3" {
			p.sets[1].makeNode(id, p.set(1).sn.Children[i], f[4])
			return
		}
		p.term(moveArg(p.t, f, 2), id, i, f[4], false)
	case "root", "dump":
	case "detach-siblings":
		p.source()
		if p.first != p.node(moveArg(p.t, f, 1)) {
			p.t.Fatal("wrong detached first")
		}
	default:
		p.t.Fatal(f)
	}
}

func (p *moveProbe) image(row nativeDriverResult, final bool) {
	live := nativeCandidateNodes(row)
	ids := map[int]*Node{}
	for i, n := range p.sets[1].nodes {
		if n != nil {
			ids[cursorNumber(live[i+1], "generation")] = n
		}
	}
	for i := 1; i <= 2; i++ {
		q := p.sets[i]
		g := cursorNumber(live[i], "generation")
		checkParseImage(p.t, q, row, g, ids)
	}
	if !final {
		return
	}
	for i, n := range p.sets[1].nodes {
		if n == nil || i >= 30 {
			continue
		}
		item := live[i+1]
		root := cursorNumber(item, "rb_root")
		tree := moveTree(p.node(i + 1))
		if (root != 0) != (tree != nil) {
			p.t.Fatalf("op %d: different metadata owner at %d", row.Operation, i+1)
		}
		if tree == nil {
			continue
		}
		rb := nativeEvidenceArray(item["rb"])
		if ids[root] != tree.root.node || cursorNumber(item, "rb_stored_root") != root || len(rb) != len(tree.nodes) {
			p.t.Fatal("wrong retained root or size")
		}
		for _, v := range rb {
			edge := v.(map[string]any)
			x := tree.nodes[ids[cursorNumber(edge, "node")]]
			if x == nil || x.red != (cursorNumber(edge, "color") == 1) {
				p.t.Fatal("wrong RB member or colour")
			}
			for field, y := range map[string]*dirtyOrderNode{"left": x.left, "right": x.right, "parent": x.parent} {
				g := cursorNumber(edge, field)
				if (y == nil) != (g == 0) || y != nil && y.node != ids[g] {
					p.t.Fatal("wrong retained RB edge", field)
				}
			}
		}
	}
}

func (p *moveProbe) replay(f []string, rows []nativeDriverResult, hooks bool) {
	final := rows[len(rows)-1]
	if final.Event != f[0] || final.RC != nativeOK {
		p.t.Fatal("wrong move completion", f)
	}
	var steps []nativeDriverResult
	for _, row := range rows {
		switch row.Event {
		case "lyd_unlink_ignore_lyds.after", "lyd_insert_hash.after", "move.released":
			steps = append(steps, row)
		}
	}
	p.observe = func(phase string, x *nativeChild) {
		if !hooks || phase == "permutation" {
			return
		}
		if len(steps) == 0 {
			p.t.Fatal("missing move step", phase)
		}
		s := steps[0]
		steps = steps[1:]
		if phase == "release" {
			if s.Event != "move.released" || moveTree(x) != nil || len(nativeEvidenceArray(nativeCandidateNodes(s)[slices.Index(p.sets[1].nodes, x.node)+1]["metadata"])) != 0 {
				p.t.Fatal("release before traversal")
			}
			return
		}
		want := "lyd_unlink_ignore_lyds.after"
		if phase == "insert" {
			want = "lyd_insert_hash.after"
		}
		id := slices.Index(p.sets[1].nodes, x.node) + 1
		if s.Event != want || s.raw["node_generation"] != nativeCandidateNodes(s)[id]["generation"] || s.RC != nativeOK {
			p.t.Fatalf("wrong %s at %d", phase, id)
		}
		p.image(s, false)
	}
	a, b := moveArg(p.t, f, 1), moveArg(p.t, f, 2)
	x := p.node(b)
	if p.first != nil {
		if x != p.first {
			p.t.Fatal("whole-move head")
		}
		p.must(func() error { return p.whole(p.set(a)) })
	} else {
		source := 1
		if x.parent == p.set(2).owner {
			source = 2
		}
		var before *nativeChild
		if f[0] == "before" {
			before = p.node(a)
			a = 1
			if before.parent == p.set(2).owner {
				a = 2
			}
		}
		p.must(func() error { return p.relocate(p.set(source), p.set(a), x, before) })
	}
	p.observe = nil
	if len(steps) != 0 || p.first != nil {
		p.t.Fatal("incomplete move")
	}
	p.image(final, true)
}

func moveDescendant(t *testing.T, script string, rows []nativeDriverResult) {
	_, module, _ := strings.Cut(script, "context ")
	module, _, _ = strings.Cut(module, "\n")
	root := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
	p := newMoveProbe(t, root, 12)
	x := p.term(1, 11, 0, "", false)
	x.binding = &copyBinding{table: nativeTable{owner: p.h}}
	inner := &producerProbe{producerUnit: *p.producerUnit, t: t, parent: x, table: &x.binding.table, nodes: p.sets[1].nodes}
	for i, s := range x.node.schema.Children {
		inner.add(i+1, s, strings.ToUpper(s.Name))
	}
	old := *inner.table
	if !old.present || old.used != 4 {
		t.Fatal("missing descendant table")
	}
	var before any
	seen := 0
	ids := map[int]*Node{}
	for _, r := range rows {
		if r.Event != "root" && r.Event != "attach" {
			continue
		}
		live := nativeCandidateNodes(r)
		owner := 1
		if r.Event == "root" {
			before = live[11]["table"]
		} else {
			owner = 2
			p.must(func() error { return p.relocate(p.set(1), p.set(2), x, nil) })
		}
		if x.parent != p.set(owner).owner || live[11]["parent"] != live[owner]["generation"] || *inner.table != old || !reflect.DeepEqual(before, live[11]["table"]) {
			t.Fatal("moved descendant rebuilt")
		}
		checkParseImage(t, inner, r, cursorNumber(live[11], "generation"), ids)
		seen++
	}
	if seen != 2 {
		t.Fatal("missing descendant snapshots")
	}
}

func checkMove(t *testing.T, script string, rows []nativeDriverResult, hooks bool) {
	_, _, root, _ := nativeModel(t)
	p := newMoveProbe(t, root.node.schema, 40)
	var commands [][]string
	for line := range strings.SplitSeq(script, "\n") {
		f := strings.Fields(line)
		if len(f) != 0 && f[0] != "#" {
			commands = append(commands, f)
		}
	}
	for i, f := range commands {
		end := 0
		for end < len(rows) && rows[end].Operation == i+1 {
			end++
		}
		if end == 0 || rows[end-1].RC != nativeOK {
			t.Fatal("failed setup", f)
		}
		switch f[0] {
		case "attach", "before":
			p.replay(f, rows[:end], hooks)
		case "schema":
			q := p.sets[moveArg(t, f, 1)]
			w, err := p.selectSchema(q.table, q.parent, p.node(moveArg(t, f, 2)).node.schema, p.bindings)
			if err != nil || w == nil || end != 2 || rows[0].raw["winner"] != nativeCandidateNodes(rows[1])[slices.Index(q.nodes, w.node)+1]["generation"] {
				t.Fatal("future schema winner", f, err)
			}
		case "print":
		default:
			p.setup(f)
		}
		rows = rows[end:]
	}
}

func TestNativeMoveLive(t *testing.T) {
	t.Parallel()
	for _, name := range strings.Fields("empty schema relocate single alone descendant cold retained postorder mixed defined") {
		t.Run(name, func(t *testing.T) {
			script := moveInput(t, "move/"+name)
			var extra []string
			if name == "defined" {
				extra = []string{"--fixed-move"}
			}
			var expected []any
			for build, path := range map[string]string{"instrumented": os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), "unmodified": nativeComparisonDriver()} {
				for _, verbose := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/verbose=%t", build, verbose), func(t *testing.T) {
						rows := nativeDriverReplayPath(t, script, "", verbose, path, extra...)
						evidence, err := nativeReplayCommandEvidence(script, rows, "", "move/"+name)
						if err != nil {
							t.Fatal(err)
						}
						if expected != nil && !reflect.DeepEqual(expected, evidence.projection) {
							t.Fatal("move projection differs across roles or modes")
						}
						expected = evidence.projection
						if name == "descendant" {
							moveDescendant(t, script, rows)
						} else {
							checkMove(t, script, rows, verbose && build == "instrumented")
						}
					})
				}
			}
		})
	}
}

// These are the original, deliberately stopped replays. Only the private
// policy continues past attach. A printed native result would be a failure.
func TestNativeMovePairs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name            string
		stop            int
		arrivals, order []int
	}{
		{"defined", 12, []int{21, 22, 23}, []int{21, 11, 22, 12, 23}},
		{"successor", 13, []int{21, 22, 23}, []int{21, 11, 22, 12, 23, 19}},
		{"before", 11, []int{22, 21}, []int{21, 22, 11, 12}},
		{"unsorted", 12, []int{22, 21}, []int{12, 21, 22, 11}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := nativeTerminalPrefix(moveInput(t, "merge2-"+tc.name), tc.stop)
			var expected []any
			for build, path := range map[string]string{"instrumented": os.Getenv("YANG_NATIVE_REGISTRATION_DRIVER"), "unmodified": nativeComparisonDriver()} {
				for _, verbose := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/verbose=%t", build, verbose), func(t *testing.T) {
						const terminal = "boundary.merge2-driver-safe-prefix"
						rows := nativeDriverReplayPath(t, script, terminal, verbose, path)
						cmd, err := nativeReplayCommandEvidence(script, rows, terminal)
						if err != nil {
							t.Fatal(err)
						}
						if expected != nil && !reflect.DeepEqual(expected, cmd.projection) {
							t.Fatal("different safe prefix")
						}
						expected = cmd.projection
						_, _, root, _ := nativeModel(t)
						p := newMoveProbe(t, root.node.schema, 40)
						for line := range strings.SplitSeq(script, "\n") {
							f := strings.Fields(line)
							if len(f) > 0 && f[0] != "#" && f[0] != "attach" {
								p.setup(f)
							}
						}
						final := rows[len(rows)-1]
						p.image(final, true)
						live := nativeCandidateNodes(final)
						tree := moveTree(p.first)
						if tree == nil || moveTree(p.node(11)) != nil || p.first != p.node(21) || live[21]["parent"] != float64(0) || final.Operation != tc.stop {
							t.Fatal("wrong nodes2 preconditions")
						}
						var order []int
						p.observe = func(phase string, x *nativeChild) {
							if phase == "insert" {
								order = append(order, slices.Index(p.sets[1].nodes, x.node)+1)
							}
						}
						p.must(func() error { return p.whole(p.set(1)) })
						if !slices.Equal(order, tc.arrivals) || !slices.Equal(moveNumbers(p.sets[1]), tc.order) || moveTree(p.node(tc.order[0])) != tree {
							t.Fatal("D-0062 attachment order", order, moveNumbers(p.sets[1]))
						}
					})
				}
			}
		})
	}
}
