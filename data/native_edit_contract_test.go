// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"errors"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/vibe-ports/yang"
)

func editFailure(t *testing.T, err error, code, msg string) {
	t.Helper()
	var op *opError
	if !errors.As(err, &op) || op.Err != code || !strings.Contains(op.Msg, msg) {
		t.Fatalf("want %s %q, got %v", code, msg, err)
	}
}

func TestNativeEditContracts(t *testing.T) {
	t.Run("keyless", func(t *testing.T) {
		f := edits(t)
		p, q := f.data(editFour), f.data("na")
		f.must(f.mutate(func() error { return f.merge(p, q) }))
		x := p.first.prev
		if x.node.hash != 1206178821 || x.node.hash != q.first.node.hash {
			t.Errorf("instance hash %d", x.node.hash)
		}
		hit, err := f.instance(p.first, q.first)
		f.must(err)
		if hit != x {
			t.Error("indexed copy missing")
		}
		d, err := f.generate(nil, q)
		f.must(err)
		a, err := f.applyDiff(nil, d, nil)
		f.must(err)
		r, err := f.reverse(d)
		f.must(err)
		for _, z := range []*nativeChild{d, a, r} {
			if z.first.node.hash != q.first.node.hash {
				t.Error("lost list hash")
			}
		}
	})
	t.Run("composition", func(t *testing.T) {
		f := edits(t)
		b := f.data("na")
		d, err := f.generate(nil, b)
		f.must(err)
		del, err := f.generate(b, nil)
		f.must(err)
		f.must(f.apply(func() error {
			drop, err := f.mergeDelete(d, del)
			if !drop {
				t.Errorf("retained identity descendants: %v", err)
			}
			return err
		}))
	})
	t.Run("cache", func(t *testing.T) {
		f := edits(t)
		p := f.data("ua ua")
		var cache editCache
		for range 2 {
			f.must(f.apply(func() error {
				got, err := f.consume(&cache, p.first.next)
				if got != p.first {
					t.Error("nonfirst query incorrectly reused cache")
				}
				return err
			}))
		}
	})
	t.Run("remote", func(t *testing.T) {
		f := edits(t)
		local, remote, src := f.data(editFour), f.data("ua ub"), f.data("bQQ==")
		hash, err := f.h.schemaHash(remote.first.node.schema)
		f.must(err)
		rc, err := f.register(&local.binding.table, remote.first, hash, true)
		nativeRequire(t, rc, err, nativeOK)
		before := captureStorage(&local.binding.table)
		f.must(f.mutate(func() error { return f.merge(local, src) }))
		if !before.matches(&local.binding.table) || remote.first.node.Name() != "ll" || remote.first.parent != remote {
			t.Fatal("wrong owner")
		}
	})
	t.Run("fallback", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("bQQ== bQg=="), f.data("bQg== bQQ=="))
		f.must(err)
		p := f.data("pP qQ bQQ== bQg==")
		last := p.first.prev
		hash, err := f.h.schemaHash(last.node.schema)
		f.must(err)
		rc, err := f.h.primitive(&p.binding.table, last.prev.node, hash, true, true)
		nativeRequire(t, rc, err, nativeOK)
		seen := false
		f.h.recordChange = func(*nativeTable) { seen = true }
		out, err := f.applyDiff(p, d, nil)
		f.must(err)
		if out != p || !seen || p.first.prev != last || last.prev.next != last {
			t.Fatal("missing relocation")
		}
	})
	t.Run("empty", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("b"), f.data("b bQQ=="))
		f.must(err)
		p, err := f.applyDiff(f.data("b"), d, nil)
		f.must(err)
		if p.first.node.Value() != "QQ==" {
			t.Fatal("empty serialized predecessor means first")
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("ua"), nil)
		f.must(err)
		r, err := f.reverse(d)
		if r != nil {
			t.Error("published invalid reverse")
		}
		editFailure(t, err, "LY_EINVAL", "orig-position")
	})
	t.Run("apply", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("pold"), f.data("pnew"))
		f.must(err)
		for _, p := range []string{"pnew", ""} {
			count := 0
			_, err = f.applyDiff(f.data(p), d, func(_, _ *nativeChild) error { count++; return nil })
			editFailure(t, err, "LY_EINVAL", "/m:c/p")
			if count != 1 {
				t.Fatal("unexpected leaf callback")
			}
		}
	})
	t.Run("badtag", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("lA lB@old"), f.data("lB@new lA"))
		f.must(err)
		for _, text := range []string{"lA lB@other", "lA lB"} {
			p := f.data(text)
			b := p.first.next
			_, err = f.applyDiff(p, d, nil)
			if p.first != b {
				t.Error("rolled back completed move")
			}
			editFailure(t, err, "LY_EINT", "Internal error")
		}
	})
	t.Run("annotations", func(t *testing.T) {
		f := edits(t)
		for _, pair := range [][2]string{{"lB@old", "lB@new"}, {"", "@"}, {"lB", "lB@"}} {
			d, err := f.generate(f.data(pair[0]), f.data(pair[1]))
			f.must(err)
			if d == nil {
				t.Errorf("omitted metadata %q", pair)
				continue
			}
			if pair[0] != "" && f.notes[d.first].op != diffNone {
				t.Error("unexpected move")
			}
			a, err := f.applyDiff(f.data(pair[0]), d, nil)
			f.must(err)
			if a.first == nil && f.notes[a].tag != "T" {
				t.Fatal("missing root tag")
			}
		}
		d, err := f.generate(f.data("lA lB@old"), f.data("lB@new lA"))
		f.must(err)
		r, err := f.reverse(d)
		f.must(err)
		if f.notes[r.first.first].to != "new" || f.notes[r.first].prev.canonical != "[k='A']" {
			t.Fatal("lost key or anchor")
		}
	})
	t.Run("copy", func(t *testing.T) {
		f := edits(t)
		p, src := f.data(""), f.data("lK@T")
		f.must(f.apply(func() error {
			for _, x := range []*nativeChild{src.first, src.first.first} {
				if err := f.touch(nil, nil, x.node); err != nil {
					return err
				}
				x.node.flags = 0
			}
			return nil
		}))
		f.must(f.mutate(func() error { return f.merge(p, src) }))
		if f.notes[p.first.first].tag != "T" || p.first.node.flags&FlagNew == 0 || p.first.first.node.flags&FlagNew == 0 {
			t.Fatal("lost metadata or flags")
		}
	})
	t.Run("unsupported", func(t *testing.T) {
		f := edits(t)
		d, err := f.generate(f.data("a"), f.data("a4"))
		if d != nil || !errors.Is(err, ErrUnsupported) {
			t.Fatal("anydata replacement", err)
		}
	})
	t.Run("retained", func(t *testing.T) {
		f := edits(t)
		p, q := f.data("a4"), f.data("a")
		old := p.first.first
		f.must(f.mutate(func() error { return f.merge(p, q) }))
		hit, err := f.selectSchema(&old.binding.table, old, old.first.node.schema, f.bindings)
		f.must(err)
		if hit != old.first {
			t.Fatal("unresolvable retained record")
		}
	})
	t.Run("order", func(t *testing.T) {
		f := edits(t)
		a, b := f.data("a"), f.data("a")
		for i, dst := range []*nativeChild{a.first, b.first} {
			p := f.data("")
			sn := p.node.schema.Children[9]
			for _, v := range [][]string{{"1", "2"}, {"2", "1"}}[i] {
				c := f.makeNode(sn, v)
				f.q.must(func() error { return f.link(&p.binding.table, p, c, nil) })
			}
			f.q.must(func() error {
				if err := f.clearPayload(dst); err != nil {
					return err
				}
				return f.adoptPayload(dst, p)
			})
		}
		for _, pair := range [][2]*nativeChild{{a.first, b.first}, {b.first, a.first}} {
			same, err := f.equal(pair[0], pair[1], false)
			f.must(err)
			if !same {
				t.Fatal("payload compared by physical order")
			}
		}
	})
	t.Run("opaque", func(t *testing.T) {
		f := edits(t)
		a, b := f.q.node(nil, "p"), f.q.node(nil, "p")
		f.q.must(func() error { return f.appendOpaque(a, f.q.node(nil, "x")) })
		f.q.must(func() error { return f.appendOpaque(b, f.q.node(nil, "y")) })
		same, err := f.equal(a, b, true)
		f.must(err)
		if same {
			t.Fatal("opaque descendants ignored")
		}
	})
	t.Run("preconditions", func(t *testing.T) {
		f := edits(t)
		p := f.data("bQQ== bQg== ua")
		x, y, z := p.first, p.first.next, p.first.prev
		for _, c := range []struct {
			a, b   *nativeChild
			pos    int
			reason string
		}{{y, nil, 0, "first instance missing"}, {x, y, 1, "comparison index"}, {nil, y, 2, "anchor index"}, {nil, z, 2, "insertion past the sequence"}, {x, x, 1, "move-length underflow"}} {
			r := editRun{count: 1, pos: c.pos}
			r.inst[0] = x
			if c.reason == "move-length underflow" {
				r.count = 2
				r.inst[1] = y
			}
			before := r
			_, err := f.attrs(&r, c.a, c.b)
			sn := c.a
			if sn == nil {
				sn = c.b
			}
			editFailure(t, err, "LY_EINVAL", `bookkeeping of "`+sn.node.Name()+`" fails libyang's array precondition (`+c.reason+") (D-0121) (lyd_diff()).")
			if !reflect.DeepEqual(before, r) {
				t.Fatal("mutated refused run")
			}
		}
	})
}

func TestNativeEditSavedCursor(t *testing.T) {
	f := edits(t)
	p := f.data("lK1 lK2")
	x := p.first
	var c editCache
	f.must(f.apply(func() error { _, err := f.consume(&c, x); return err }))
	next := func() error {
		hit, err := f.consume(&c, x)
		if hit != x.next {
			t.Fatal("cursor not restored")
		}
		return err
	}
	stop := errors.New("stop")
	err := f.apply(func() error {
		if err := f.frame(next); err != nil {
			return err
		}
		if err := f.touch(nil, nil, x.node); err != nil {
			return err
		}
		x.node.hash += uint32(len(c))
		hit, err := f.consume(&c, x)
		if err != nil {
			return err
		}
		if hit != x {
			t.Fatal("ignored full recorded hash")
		}
		return stop
	})
	if !errors.Is(err, stop) {
		t.Fatal(err)
	}
	f.must(f.apply(next))
}

// Exercise the actual pending batch. The live sorted request separately
// observes native publication before the second equal arrival.
func TestNativeEditPending(t *testing.T) {
	set := reviewDiffSet(t, editSchema)
	dst := parseOnlyXML(t, set, `<c xmlns="urn:m"><v>1</v><v>4</v></c>`)
	src := parseOnlyXML(t, set, `<c xmlns="urn:m"><v>2</v><v>2</v><v>3</v></c>`)
	p := dst.top.first()
	run := &p.kids
	leader, tail := run.first(), run.At(1)
	for _, rollback := range []bool{true, false} {
		if !dst.sortedRunBatchable(run, src.top.first().kids.first()) {
			t.Fatal("not eligible for pending merge")
		}
		lv := &mergeLevel{parent: p, cache: &dupCache{}}
		j := beginHashTransaction(dst)
		var first *Node
		for i, want := range []int{1, 1, 2} {
			if err := dst.mergeSibling(lv, src.top.first().kids.At(i)); err != nil {
				t.Fatal(err)
			}
			if len(lv.pend) != want || run.len() != 2 || run.ht != nil {
				t.Fatal("wrong pending frontier", i, len(lv.pend))
			}
			if i == 0 {
				first = lv.pend[0]
			}
			if lv.pend[0] != first || !lv.first[0] {
				t.Fatal("pending identity changed")
			}
		}
		if err := dst.flushMerge(lv); err != nil {
			t.Fatal(err)
		}
		if run.len() != 4 || run.At(1) != first || run.ht == nil || run.runLeader(first.schema) != leader {
			t.Fatal("wrong flushed order or index")
		}
		got, err := dst.findFirstChecked(run, src.top.first().kids.first())
		if err != nil || got != first {
			t.Fatal("missing pending registration", err)
		}
		if rollback {
			err = yang.ErrBudget
		}
		if j.end(&err) != rollback || rollback && (run.ht != nil || run.len() != 2 || run.first() != leader || run.At(1) != tail) {
			t.Fatal("rollback", err)
		}
	}
}

// Use the same recursive copy route as main for the control. Count
// reconstruction of keyless identity and the consumption of equal arrivals.
func TestNativeEditKeylessWork(t *testing.T) {
	for _, duplicates := range []bool{false, true} {
		for _, n := range []int{8, 14} {
			f := edits(t)
			var input strings.Builder
			for i := n - 1; i >= 0; i-- {
				input.WriteString(" n")
				if duplicates {
					input.WriteByte('A')
				} else {
					input.WriteByte("ABCDEFGHIJKLMNOPQRSTUVWX"[i])
				}
			}
			a, b := f.data(""), f.data(input.String())
			stop := errors.New("stop")
			w := f.h.work
			for _, merge := range []bool{false, true} {
				run := func() {
					err := f.apply(func() error {
						if merge {
							if err := f.merge(a, b); err != nil {
								return err
							}
							if a.first == nil || a.first.node.hash != b.first.node.hash {
								t.Fatal("unhashed keyless copy")
							}
						} else {
							_, rc, err := f.copyOne(b, b.binding.ctx, dupRecursive, nil, 0)
							if err != nil || rc != nativeOK {
								t.Fatal(rc, err)
							}
						}
						return stop
					})
					if !errors.Is(err, stop) || a.first != nil {
						t.Fatal("measurement rollback", err)
					}
				}
				v, u := w.Load(), w.hashUsed
				run()
				visits, cost := w.Load()-v, w.hashUsed-u
				allocations := testing.AllocsPerRun(3, run)
				t.Logf("equal=%t n=%d merge=%t visits=%d units=%d allocations=%.0f", duplicates, n, merge, visits, cost, allocations)
				if visits < int64(n) || visits > int64(60*n*n+150*n) || cost < 1 || allocations > float64(60*n) {
					t.Fatal("unbounded keyless work")
				}
			}
		}
	}
}

// A residual registration can be the last owner of a whole subtree. Use
// the descriptor after growth and drop it when the last record goes away.
func TestNativeEditRetainedIndex(t *testing.T) {
	f := edits(t)
	owner := f.data(editFour)
	table := &owner.binding.table
	retained := func() editWeak {
		source := f.data(editFour + " ua ub uc")
		first := source.first.next.next.next.next
		w := watchEdit(t, source)
		key, err := f.h.schemaHash(first.node.schema)
		f.must(err)
		rc, err := f.register(table, first, key, true)
		nativeRequire(t, rc, err, nativeOK)
		rc, err = f.register(table, first, first.node.hash, false)
		nativeRequire(t, rc, err, nativeOK)
		if table.size != 16 {
			t.Fatal("growth not reached")
		}
		f.must(f.apply(func() error { return f.release(source) }))
		sn := first.node.schema
		runtime.GC()
		hit, err := f.selectSchema(table, owner, sn, f.bindings)
		f.must(err)
		if hit != first || f.bindings[first.node] != nil {
			t.Fatal("missing retained occurrence")
		}
		x, err := f.bucket(table, first, false)
		f.must(err)
		if x != hit {
			t.Fatal("lost instance after resize")
		}
		for _, hash := range []uint32{key, first.node.hash} {
			rc, err = f.h.primitive(table, first.node, hash, true, true)
			nativeRequire(t, rc, err, nativeOK)
		}
		return w
	}()
	for range 8 {
		runtime.GC()
		if retained.released() {
			break
		}
	}
	if !retained.released() {
		t.Fatal("retained removed descriptor")
	}
	runtime.KeepAlive(f)
	runtime.KeepAlive(owner)
}
