// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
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
		t.Run(strconv.Itoa(i), func(t *testing.T) { nativeRefusalProfile(t, s+"\n", nativeRefusalPrefix(s), 0, "move-prefix") })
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
			nativeRefusalProfile(t, prefix+tc[1]+"\n", prefix, 0, "move-prefix", "--fixed-move")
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
			// Native LYD_DUP_NO_LYDS is 64. The private Go option uses
			// a different bit. LYD_DUP_NO_META is 2 on both sides.
			if f[4] != "64" && f[4] != "66" {
				p.t.Fatal("unsupported move duplication", f)
			}
			x := p.term(moveArg(p.t, f, 3), id, 3, src.node.Value(), true)
			if f[4] == "64" {
				p.must(func() error { return p.copySlots(src, x) })
			}
			return
		}
		i := slices.Index([]string{"p", "q", "ll", "v", "z"}, f[3])
		if i < 0 {
			p.t.Fatal(f)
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
	gens := map[*nativeChild]int{nil: 0}
	for i, n := range p.sets[1].nodes {
		if n != nil {
			g := cursorNumber(live[i+1], "generation")
			if g == 0 || ids[g] != nil {
				p.t.Fatal("missing or duplicate binding")
			}
			ids[g], gens[p.node(i+1)] = n, g
		}
	}
	for i := 1; i < len(p.sets); i++ {
		if live[i] == nil {
			continue
		}
		q := p.sets[i]
		g := cursorNumber(live[i], "generation")
		gens[q.parent] = g
		checkParseImage(p.t, q, row, g, ids)
	}
	// Link comparisons cover every detached member and the isolated
	// node between unlink and insertion, including the cyclic tail.
	seen := map[*nativeChild]bool{}
	for x := p.first; x != nil; x = x.next {
		if seen[x] || x.parent != nil || x.prev == nil || x == p.first && x.prev.next != nil || x != p.first && x.prev.next != x {
			p.t.Fatal("broken detached component")
		}
		seen[x] = true
	}
	for i, n := range p.sets[1].nodes {
		if n == nil {
			continue
		}
		x, item := p.node(i+1), live[i+1]
		if x.parent == nil && !seen[x] && (final || x.prev != x || x.next != nil) {
			p.t.Fatal("missing source member")
		}
		if item["hash"] != float64(n.hash) || item["flags"] != float64(n.flags) ||
			item["schema"] != hex.EncodeToString([]byte(n.Name())) || item["value"] != hex.EncodeToString([]byte(n.Value())) ||
			cursorNumber(item, "prev") != gens[x.prev] || cursorNumber(item, "next") != gens[x.next] || cursorNumber(item, "parent") != gens[x.parent] {
			p.t.Fatalf("operation %d %s: node %d differs", row.Operation, row.Event, i+1)
		}
		if final {
			p.slots(item, n, ids)
		}
	}
}

// Intermediate publication is validated by move_contract before projection.
// The D-0062 continuation has its own, earlier metadata publication.
func (p *moveProbe) slots(item map[string]any, n *Node, ids map[int]*Node) {
	names := nativeEvidenceArray(item["metadata"])
	if len(names) != len(n.carriedRB) {
		p.t.Fatal("annotation count")
	}
	slots := []any{item}
	if len(names) > 1 {
		slots = nativeEvidenceArray(item["rb_slots"])
	}
	for i, slot := range n.carriedRB {
		if names[i] != hex.EncodeToString([]byte("lyds_tree")) {
			p.t.Fatal("annotation order")
		}
		raw := slots[i].(map[string]any)
		tree := slot.order
		root := cursorNumber(raw, "rb_root")
		rb := nativeEvidenceArray(raw["rb"])
		if tree == nil || cursorNumber(raw, "rb_stored_root") != root || len(rb) != len(tree.nodes) ||
			(tree.root == nil) != (root == 0) || root != 0 && ids[root] != tree.root.node {
			p.t.Fatal("wrong retained root or size")
		}
		seen := map[*dirtyOrderNode]bool{}
		for _, v := range rb {
			edge := v.(map[string]any)
			x := tree.nodes[ids[cursorNumber(edge, "node")]]
			color := cursorNumber(edge, "color")
			if x == nil || !x.active || seen[x] || edge["owner"] != item["generation"] || (color != 0 && color != 1) || x.red != (color == 1) {
				p.t.Fatal("wrong RB member, owner or colour")
			}
			seen[x] = true
			for field, y := range map[string]*dirtyOrderNode{"left": x.left, "right": x.right, "parent": x.parent} {
				g := cursorNumber(edge, field)
				if (y == nil) != (g == 0) || y != nil && y.node != ids[g] {
					p.t.Fatal("wrong retained RB edge", field)
				}
			}
		}
	}
}

func (p *moveProbe) watch(rows []nativeDriverResult, hooks bool) func() {
	var steps []nativeDriverResult
	for _, row := range rows {
		switch row.Event {
		case "lyd_unlink_ignore_lyds.after", "lyd_insert_hash.after", "move.released":
			steps = append(steps, row)
		}
	}
	p.observe = func(phase string, x *nativeChild) {
		if phase == "permutation" {
			return
		}
		if phase == "insert" || phase == "unlink" {
			if p.childRC != nativeOK {
				p.t.Fatalf("%s status %d", phase, p.childRC)
			}
		}
		if !hooks {
			return
		}
		if len(steps) == 0 {
			p.t.Fatal("missing step", phase)
		}
		s := steps[0]
		steps = steps[1:]
		live := nativeCandidateNodes(s)
		id := slices.Index(p.sets[1].nodes, x.node) + 1
		want := "lyd_unlink_ignore_lyds.after"
		if phase == "release" {
			want = "move.released"
			if len(x.node.carriedRB) != 0 || s.raw["source_generation"] != live[12]["generation"] {
				p.t.Fatal("wrong release operands")
			}
		} else if phase == "insert" || phase == "join" {
			want = "lyd_insert_hash.after"
		}
		if s.Event != want || s.raw["node_generation"] != live[id]["generation"] || s.RC != nativeOK {
			p.t.Fatalf("wrong %s at %d", phase, id)
		}
		p.image(s, false)
	}
	return func() {
		p.observe = nil
		if len(steps) != 0 {
			p.t.Fatal("incomplete move")
		}
	}
}

func (p *moveProbe) replay(f []string, rows []nativeDriverResult, hooks bool) {
	final := rows[len(rows)-1]
	if final.Event != f[0] || final.RC != nativeOK {
		p.t.Fatal("wrong move completion", f)
	}
	finish := p.watch(rows, hooks)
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
	finish()
	if p.first != nil {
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
			p.observe = func(phase string, child *nativeChild) {
				if child != x || p.childRC != nativeOK {
					t.Fatal("descendant helper", phase, p.childRC)
				}
			}
			p.must(func() error { return p.relocate(p.set(1), p.set(2), x, nil) })
		}
		if p.childRC != nativeOK {
			t.Fatal("descendant helper status")
		}
		for _, h := range []int{1, 2} {
			q := p.sets[h]
			g := cursorNumber(live[h], "generation")
			checkParseImage(t, q, r, g, ids)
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

func checkMove(t *testing.T, script string, rows []nativeDriverResult, hooks bool) *moveProbe {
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
			finish := p.watch(rows[:end], hooks && f[0] == "detach-siblings")
			p.setup(f)
			if f[0] == "detach-siblings" {
				finish()
			} else {
				p.observe = nil
			}
			if p.childRC != nativeOK {
				t.Fatal("setup helper status", p.childRC)
			}

		}
		p.image(rows[end-1], true)
		rows = rows[end:]
	}
	if len(rows) != 0 {
		t.Fatal("unconsumed move evidence")
	}
	return p
}

func TestNativeMoveLive(t *testing.T) {
	t.Parallel()
	for _, name := range strings.Fields("empty-slot two-slots cold-origin empty schema relocate single alone descendant cold retained postorder mixed defined") {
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
						prefix, _, ok := strings.Cut(script, "attach ")
						if !ok {
							t.Fatal("missing merge2 request")
						}
						p := checkMove(t, prefix, rows[:len(rows)-1], verbose && build == "instrumented")
						final := rows[len(rows)-1]
						p.image(final, true)
						live := nativeCandidateNodes(final)
						tree := moveTree(p.first)
						if tree == nil || moveTree(p.node(11)) != nil || p.first != p.node(21) || live[21]["parent"] != float64(0) || final.Operation != tc.stop || final.RC != nativeOK || final.Event != terminal {
							t.Fatal("wrong nodes2 preconditions")
						}
						initial := []int{11, 12}
						source := []int{21, 22, 23}
						shape := []int{22, 21, 0, -11, 0, 0, 23, -12, 0, 0, 0}
						if tc.name == "successor" {
							initial = append(initial, 19)
						}
						if len(tc.arrivals) == 2 {
							source = source[:2]
							shape = []int{22, 21, 0, 0, 11, 0, -12, 0, 0}
							if tc.name == "unsorted" {
								shape = []int{22, 21, -12, 0, 0, 0, 11, 0, 0}
							}
						}
						history := p.history(initial, source, tc.order[0], shape)
						var order []int
						p.observe = func(phase string, x *nativeChild) {
							if phase == "detach" {
								return
							}
							id := 0
							if phase == "insert" {
								id = slices.Index(p.sets[1].nodes, x.node) + 1
								order = append(order, id)
							} else if phase != "permutation" {
								t.Fatal(phase)
							}
							var frontier []int
							for _, h := range tc.order {
								if slices.Contains(initial, h) || slices.Contains(order, h) {
									frontier = append(frontier, h)
								}
							}
							history.frontier(frontier, id)
						}
						p.must(func() error { return p.whole(p.set(1)) })
						history.consumers()
						winner, err := p.selectSchema(p.set(1).table, p.set(1).owner, p.node(11).node.schema, p.bindings)
						if err != nil || winner != p.node(tc.order[0]) {
							t.Fatal("future schema", err)
						}
						if !slices.Equal(order, tc.arrivals) || !slices.Equal(moveNumbers(p.sets[1]), tc.order) || moveTree(p.node(tc.order[0])) != tree {
							t.Fatal("D-0062 attachment order", order, moveNumbers(p.sets[1]))
						}
					})
				}
			}
		})
	}
}

func TestNativeMoveEvidence(t *testing.T) {
	nativeVerifyConfiguredDriverRoles(t)
	cmd := exec.CommandContext(t.Context(), "python3", "-B", "../conformance/oracle/native_registration/move_mutations.py")
	out, err := nativeCommandOutput(cmd)
	if err != nil {
		t.Fatalf("move evidence %v: %s", err, out)
	}
	t.Log(string(out))
}
