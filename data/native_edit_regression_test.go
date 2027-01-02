// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/tree_data_hash.c (BSD-3-Clause, © CESNET).

package data

import (
	"errors"
	"fmt"
	"maps"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"weak"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
	"github.com/vibe-ports/yang/internal/types"
)

const editSchema = `module m {yang-version 1.1;namespace urn:m;prefix m;
container c {presence yes;
leaf p {type string;}leaf q {type string;}leaf r {type string;}leaf s {type string;}
list l {key k;ordered-by user;leaf k {type string;}leaf x {type string;}leaf y {type string;}leaf z {type string;}}
leaf-list ll {type binary;ordered-by user;}leaf-list u {type string;config false;ordered-by user;}
list n {config false;leaf x {type string;}}anydata a;leaf-list v {type uint32;}}}`

const editFour = "pP qQ rR sS"
const editBinary = "bQQ== bQg== bQw== bRA== bRQ== bRg== bSA=="

type editFixture struct {
	*editUnit
	q     *copyProbe
	roots [6]*nativeChild
	stop  int
}

func edits(t *testing.T) *editFixture {
	q := newCopyProbe(t, editSchema)
	q.ctx.id = 1
	q.h.keepDescriptors = true
	q.bindings = make(producerBindings, 64)
	return &editFixture{q: q, editUnit: &editUnit{moveUnit: &moveUnit{producerUnit: &q.producerUnit}, notes: make(map[*nativeChild]editNote, 64)}}
}

// Synthetic registrations use the same descriptor lifetime as inserts.
func (f *editFixture) register(t *nativeTable, x *nativeChild, hash uint32, check bool) (nativeStatus, error) {
	return f.h.edit(t, func() (nativeStatus, error) { return f.h.insertBound(t, x.node, hash, check, x) })
}

func (f *editFixture) must(err error) {
	f.q.t.Helper()
	if err != nil {
		f.q.t.Fatal(err)
	}
}

func (f *editFixture) makeNode(s *schema.Node, value string) *nativeChild {
	x := f.q.node(s, value)
	f.bindings[x.node] = x
	return x
}

// Independent typed G4 setup. Lowercase initials identify child schemas.
// b denotes the binary leaf-list. The first list byte is the string key.
func (f *editFixture) data(text string) *nativeChild {
	if text == "-" {
		return nil
	}
	s := f.q.top[0]
	p := f.makeNode(s, "")
	for _, token := range strings.Fields(text) {
		if token == "@" {
			f.notes[p] = editNote{tag: "T", hasTag: true}
			continue
		}
		idx := strings.IndexByte("pqrslbunav", token[0])
		if idx < 0 {
			f.q.t.Fatal(token)
		}
		sn := s.Children[idx]
		value := token[1:]
		if isAny(sn) {
			value = ""
		}
		x := f.makeNode(sn, value)
		switch token[0] {
		case 'l', 'n':
			for j, v := range token[1:] {
				if v == '@' {
					f.notes[x.first] = editNote{tag: token[j+2:], hasTag: true}
					break
				}
				k := f.makeNode(sn.Children[j], string(v))
				f.q.must(func() error { return f.insert(&x.binding.table, &p.binding.table, x, k, nil) })
			}
			if token[0] == 'n' {
				f.q.must(func() error { return f.rehash(x) })
			}
		case 'a':
			body := editFour
			if token == "a" {
				body = "pold"
			}
			child := f.data(body)
			f.q.must(func() error { return f.adoptPayload(x, child) })
		}
		f.q.must(func() error { return f.link(&p.binding.table, p, x, nil) })
	}
	return p
}

type editInput struct {
	name, action, left, right string
	stop                      int
}

func editInputs() []editInput {
	const pair = "lK1 lK2"
	const many = "@ " + editFour + " ua ub uc"
	return []editInput{
		{"linear", "collect", pair, "", 0},
		{"indexed", "collect", editFour + " " + pair, "", 0},
		{"state", "collect", editFour + " ua ub ua", "", 0},
		{"keyless", "collect", editFour + " na nb na", "", 0},
		{"pending", "merge", "pold qQ", editFour + " " + pair, 0},
		{"nested", "merge", editFour + " " + pair, "lK3 lK4", 0},
		{"any", "merge", "a", "a4", 0},
		{"parent", "apply", "-", many, 1},
		{"child", "apply", "-", many, 3},
		{"create", "apply", "-", many, 0},
		{"keys", "apply", "", "lK123", 2},
		{"payload", "apply", "", "a4", 0},
		{"delete", "apply", editFour, "pnew qQ sS", 0},
		{"anchor", "apply", editBinary, "bQw== bQQ== bRw== bQg== bRA== bRQ== bRg== bSA==", 0},
		{"position", "apply", "ua ub", "ua ub uc", 0},
		{"remote", "apply", "ua ub", "ua ub uc", 0},
		{"partial", "apply", "bQQ==", "bQQ== bQg==", 0},
		{"ancestor", "add", "-", editFour + " lK12", 0},
		{"generate", "generate", "lK0", editFour + " lK1", 0},
		{"metadata", "generate", "lA lB@old", "lB@new lA", 0},
		{"same", "generate", editFour, editFour, 0},
		{"compose", "compose", "-", editFour, 0},
		{"reverse", "reverse", "", editBinary, 0},
		{"collision", "reverse", "", "bQg== bKpfzBg== bQQ== bQw== bRA== bRQ== bSA==", 0},
		{"value", "reverse", "pold", "pnew", 0},
		{"defaults", "reverse", "pold", "pnew", 0},
		{"empty", "apply", "b", "b bQQ==", 0},
		{"stationary", "generate", "lB@old", "lB@new", 0},
		{"tag", "generate", "", "@", 0},
		{"keycopy", "merge", "", "lK@T", 0},
		{"keylesscopy", "merge", editFour, "na", 0},
		{"keylessdrop", "compose", "-", "na", 0},
		{"sorted", "merge", "v1 v4", "v2 v2 v3", 0},
	}
}

func (f *editFixture) prepare(in editInput) {
	a, b := f.data(in.left), f.data(in.right)
	f.roots[1], f.roots[2], f.stop = a, b, in.stop
	if in.name == "defaults" {
		f.defaults = true
		f.must(f.apply(func() error {
			if err := f.touch(nil, nil, a.first.node); err != nil {
				return err
			}
			a.first.node.flags |= FlagDefault
			return nil
		}))
	}
	if in.action != "apply" && in.action != "reverse" && in.action != "compose" {
		return
	}
	var err error
	f.roots[3], err = f.generate(a, b)
	f.must(err)
	switch in.name {
	case "compose", "keylessdrop":
		f.roots[4], err = f.generate(b, nil)
		f.must(err)
	case "partial":
		f.roots[4] = f.data("pP qQ bKpfzBg== bQQ==")
	case "remote":
		f.roots[4] = f.data(editFour)
		hash, err := f.h.schemaHash(a.first.node.schema)
		f.must(err)
		rc, err := f.register(&f.roots[4].binding.table, a.first, hash, true)
		nativeRequire(f.q.t, rc, err, nativeOK)
	}
}

func (f *editFixture) collection() error {
	p, dst := f.roots[1], f.roots[2]
	members, err := f.collect(p.first, p.first.prev)
	if err != nil {
		return err
	}
	if members == nil || members.next == nil || members.next.next != nil || members.next.x != p.first.prev {
		return fmt.Errorf("wrong members")
	}
	x := members.x
	f.trace("member", x, p.first.prev)
	f.trace("member", members.next.x, p.first.prev)
	var cache editCache
	for i, want := range []*nativeChild{x, members.next.x, nil} {
		got, err := f.consume(&cache, x)
		if err != nil {
			return err
		}
		if got != want {
			return fmt.Errorf("consumption %d", i)
		}
		f.trace("used", got, x)
		if i != 0 {
			continue
		}
		if x.first != nil {
			value := x.first.prev
			v := nativeModelNode(f.q.t, f.h, value.node.schema, "changed")
			if err = f.replace(value, v); err != nil {
				return err
			}
		}
		if err = f.unlink(&p.binding.table, x); err != nil {
			return err
		}
		if err = f.place(dst, x); err != nil {
			return err
		}
	}
	return nil
}

func (f *editFixture) execute(in editInput) int {
	a, b := f.roots[1], f.roots[2]
	var err error
	switch in.action {
	case "collect":
		f.must(f.apply(f.collection))
	case "merge":
		f.must(f.mutate(func() error { return f.merge(a, b) }))
	case "apply":
		dst := 1
		if f.roots[4] != nil {
			dst = 4
		}
		count := 0
		f.roots[dst], err = f.applyDiff(f.roots[dst], f.roots[3], func(src, x *nativeChild) error {
			count++
			f.trace("callback", x, src)
			if count == f.stop {
				return &opError{"LY_EINVAL", "callback"}
			}
			return nil
		})
		if f.stop != 0 || in.name == "partial" {
			var op *opError
			if !errors.As(err, &op) || op.Err != "LY_EINVAL" || f.stop != 0 && count != f.stop || in.name == "partial" && op.Msg != `Node "ll" instance to insert next to not found.` {
				f.q.t.Fatal(count, err)
			}
		} else {
			f.must(err)
		}
		return dst
	case "compose":
		var redundant bool
		f.must(f.apply(func() error {
			redundant, err = f.mergeDelete(f.roots[3], f.roots[4])
			if err != nil || !redundant {
				return err
			}
			return f.release(f.roots[3])
		}))
		if !redundant {
			f.q.t.Fatal("retained create/delete")
		}
		f.roots[3] = nil
		return 3
	case "add":
		f.roots[5], err = f.result(func(root **nativeChild) error {
			for x := b.first.prev.first.next; x != nil; x = x.next {
				if _, err := f.addDiff(root, x, editNote{explicit: true, op: diffCreate}); err != nil {
					return err
				}
			}
			return nil
		})
		f.must(err)
		return 5
	case "generate":
		f.roots[5], err = f.generate(a, b)
		f.must(err)
		return 5
	case "reverse":
		f.roots[5], err = f.reverse(f.roots[3])
		f.must(err)
		return 5
	default:
		f.q.t.Fatal(in)
	}
	return 1
}

func TestNativeEditModel(t *testing.T) {
	for _, in := range editInputs() {
		t.Run(in.name, func(t *testing.T) {
			f := edits(t)
			f.prepare(in)
			result := f.roots[f.execute(in)]
			if (result == nil) != (in.name == "same" || in.action == "compose") {
				t.Fatal("result presence")
			}
			switch in.name {
			case "generate":
				if !result.binding.table.present || result.first.prev.first.next.node.Value() != "1" {
					t.Fatal("ancestor and key")
				}
			case "metadata":
				n := f.notes[result.first.first]
				if n.to != "new" || n.from != "old" || !n.explicit && f.notes[result.first].op != diffReplace {
					t.Fatal(n)
				}
			case "defaults":
				if result.first.node.flags&FlagDefault == 0 || f.notes[result.first].dflt != 0 {
					t.Fatal("default flags were not exchanged")
				}
			case "value":
				if result.first.node.Value() != "old" || f.notes[result.first].orig.Canonical() != "new" {
					t.Fatal("unreversed values")
				}
			case "child", "parent", "create":
				if f.notes[result].tag != "T" || in.name == "parent" && result.first != nil || in.name == "child" && result.first.prev.node.Name() != "q" {
					t.Fatal("callback prefix")
				}
			case "reverse", "collision":
				if result.first.node.Value() != "SA==" || f.notes[result.first].op != diffDelete {
					t.Fatal("wrong reverse anchor")
				}
			}
		})
	}
}

func TestNativeEditCache(t *testing.T) {
	f := edits(t)
	p := f.data("lK1 lK2")
	first := p.first
	var cache editCache
	stop := errors.New("stop")
	err := f.apply(func() error {
		for i, want := range []*nativeChild{first, first.next} {
			if err := f.frame(func() error {
				got, err := f.consume(&cache, first)
				if err == nil && got != want {
					t.Fatalf("position %d", i)
				}
				return err
			}); err != nil {
				return err
			}
		}
		if err := f.touch(nil, nil, first.node); err != nil {
			return err
		}
		first.node.hash++
		hit, err := f.consume(&cache, first)
		if err != nil {
			return err
		}
		if hit != first {
			t.Fatal("cached under stale hash")
		}
		return stop
	})
	if !errors.Is(err, stop) || cache != (editCache{}) {
		t.Fatal("retained set", err)
	}
	f.must(f.apply(func() error {
		var c editCache
		leaf := first.first
		for range 2 {
			hit, err := f.consume(&c, leaf)
			if err != nil {
				return err
			}
			if hit != leaf {
				t.Fatal("non-user exhaustion")
			}
		}
		return nil
	}))
}

func TestNativeEditCycle(t *testing.T) {
	f := edits(t)
	p := f.data(editFour + " ua")
	x := p.first.prev
	rc, err := f.register(&p.binding.table, x, x.node.hash, false)
	nativeRequire(t, rc, err, nativeOK)
	w := f.h.work
	w.hashLimit = w.hashUsed + 4000
	var c editCache
	err = f.apply(func() error {
		hit, err := f.consume(&c, x)
		if hit != nil {
			t.Fatal("partial set")
		}
		return err
	})
	if !errors.Is(err, yang.ErrBudget) || !errors.Is(err, w.hashErr) || c != (editCache{}) {
		t.Fatal(err)
	}
}

func TestNativeEditRun(t *testing.T) {
	f := edits(t)
	a, b := f.data(editFour+" ua ub"), f.data("uc ud")
	first := a.first.prev
	key := a.first.node.schema
	rc, err := f.h.primitive(&a.binding.table, first.prev.node, types.FinishHash32(schemaHash(first.node.schema)), true, true)
	nativeRequire(t, rc, err, nativeOK)
	rc, err = f.register(&a.binding.table, b.first, types.FinishHash32(schemaHash(first.node.schema)), true)
	nativeRequire(t, rc, err, nativeOK)
	var runs *editRun
	r, err := f.order(first, key, &runs)
	f.must(err)
	if r.key != key || r.count != 2 || r.inst[0] != b.first || r.inst[1] != b.first.next {
		t.Fatal("selected wrong physical run")
	}
	if _, err = f.attrs(r, first, nil); err == nil || !strings.Contains(err.Error(), "D-0121") {
		t.Fatal(err)
	}
	f.h.work.hashLimit = f.h.work.hashUsed + 1
	var failed *editRun
	if hit, err := f.order(first, key, &failed); hit != nil || failed != nil || !errors.Is(err, yang.ErrBudget) {
		t.Fatal(err)
	}
}

func TestNativeEditRollback(t *testing.T) {
	for _, name := range []string{"reverse", "collision", "create", "anchor", "remote", "generate", "pending", "compose", "any", "delete", "metadata", "sorted"} {
		t.Run(name, func(t *testing.T) {
			in := editInputs()[slices.IndexFunc(editInputs(), func(c editInput) bool { return c.name == name })]
			f := edits(t)
			f.prepare(in)
			bindings, notes := maps.Clone(f.bindings), maps.Clone(f.notes)
			type image struct {
				links   nativeChild
				binding copyBinding
				value   string
				hash    uint32
				flags   Flags
			}
			capture := func() map[*nativeChild]image {
				m := make(map[*nativeChild]image)
				for _, x := range f.bindings {
					m[x] = image{*x, *x.binding, x.node.Value(), x.node.hash, x.node.flags}
				}
				return m
			}
			before := capture()
			roots, childRC, parentRC := f.roots, f.childRC, f.parentRC
			tables := make(map[*nativeTable]moveStorage)
			for x := range before {
				tables[&x.binding.table] = captureStorage(&x.binding.table)
			}

			w := f.h.work
			base := w.hashUsed
			var debits []uint64
			w.hashTrace = &debits
			boundary := false
			f.phase = func(phase string, x, p *nativeChild) {
				if phase == "reverse" {
					if p.first != x || x.next != nil || p.binding.table.size != 8 {
						t.Fatal("incomplete unlink phase", p.binding.table.size)
					}
					boundary = true
				}
			}
			trial := func() error {
				switch in.action {
				case "reverse":
					out, err := f.reverse(f.roots[3])
					if err != nil && out != nil {
						t.Fatal("failed reverse escaped")
					}
					return err
				case "apply":
					dst := f.roots[1]
					if f.roots[4] != nil {
						dst = f.roots[4]
					}
					out, err := f.applyDiff(dst, f.roots[3], nil)
					if err != nil && out != dst {
						t.Fatal("failed create escaped")
					}
					return err
				case "merge":
					return f.mutate(func() error { return f.merge(f.roots[1], f.roots[2]) })
				case "compose":
					return f.apply(func() error {
						drop, err := f.mergeDelete(f.roots[3], f.roots[4])
						if err != nil || !drop {
							return err
						}
						return f.release(f.roots[3])
					})
				default:
					out, err := f.generate(f.roots[1], f.roots[2])
					if err != nil && out != nil {
						t.Fatal("failed result escaped")
					}
					return err
				}
			}
			// Record a full run on a separate fixture.
			ref := edits(t)
			ref.prepare(in)
			ref.h.work.hashTrace = &debits
			ref.execute(in)
			w.hashTrace = nil
			for i, limit := range debits {
				w.hashUsed, w.hashLimit, w.hashErr = base, limit-1, nil
				err := trial()
				for table, stored := range tables {
					if !stored.matches(table) {
						t.Fatalf("table changed at debit %d", i)
					}
				}
				if f.roots != roots || f.childRC != childRC || f.parentRC != parentRC || !errors.Is(err, yang.ErrBudget) || !maps.Equal(bindings, f.bindings) || !reflect.DeepEqual(notes, f.notes) || !reflect.DeepEqual(before, capture()) || f.undo != nil || f.rb.undoParse != nil {
					t.Fatalf("debit %d/%d: %v", i, len(debits), err)
				}
			}
			if len(debits) == 0 || in.action == "reverse" && !boundary {
				t.Fatal("missed failure boundary")
			}
			t.Logf("%d interrupted debits", len(debits))
		})
	}
}

type editWeak struct {
	child       weak.Pointer[nativeChild]
	node        weak.Pointer[Node]
	binding     weak.Pointer[copyBinding]
	records     weak.Pointer[nativePageDir[nativeOccurrence]]
	buckets     weak.Pointer[nativePageDir[nativeBucket]]
	descriptors weak.Pointer[nativePageDir[*nativeChild]]
}

func watchEdit(t *testing.T, root *nativeChild) editWeak {
	t.Helper()
	table := root.binding.table
	if !table.present || root.first == nil {
		t.Fatal("missing lifetime control")
	}
	w := editWeak{weak.Make(root.first), weak.Make(root.first.node), weak.Make(root.binding), weak.Make(table.records.root), weak.Make(table.buckets.root), weak.Make(table.descriptors.root)}
	runtime.GC()
	if w.child.Value() == nil || w.node.Value() == nil || w.binding.Value() == nil || w.records.Value() == nil || w.buckets.Value() == nil || w.descriptors.Value() == nil {
		t.Fatal("lost retained allocation")
	}
	runtime.KeepAlive(root)
	return w
}
func (w editWeak) released() bool {
	return w.child.Value() == nil && w.node.Value() == nil && w.binding.Value() == nil && w.records.Value() == nil && w.buckets.Value() == nil && w.descriptors.Value() == nil
}

func TestNativeEditLifetime(t *testing.T) {
	f := edits(t)
	p := f.data("a4")
	src := f.data("a")
	old := watchEdit(t, p.first.first)
	f.must(f.mutate(func() error { return f.merge(p, src) }))
	if f.bindings[p.first.first.node] != p.first.first {
		t.Fatal("unbound payload")
	}
	q := edits(t)
	out, source := func() (*nativeChild, editWeak) {
		a, b := q.data(""), q.data(editBinary)
		d, err := q.generate(a, b)
		q.must(err)
		w := watchEdit(t, d)
		r, err := q.reverse(d)
		q.must(err)
		if r.first == d.first.prev || r.binding.table.size != 16 {
			t.Fatal("shared reverse result")
		}
		q.must(q.apply(func() error {
			for _, x := range []*nativeChild{d, a, b} {
				if err := q.release(x); err != nil {
					return err
				}
			}
			return nil
		}))
		return r, w
	}()
	for range 8 {
		runtime.GC()
		if source.released() && old.released() {
			break
		}
	}
	if !source.released() || !old.released() || f.undo != nil || f.rb.undoParse != nil {
		t.Fatal("retained input or discarded payload")
	}
	hit, err := q.selectSchema(&out.binding.table, out, out.first.node.schema, q.bindings)
	q.must(err)
	if hit != out.first || q.notes[hit].op != diffDelete {
		t.Fatal("lost usable result")
	}
	again, err := q.reverse(out)
	q.must(err)
	if again.first.node.Value() != "QQ==" || q.notes[again.first].op != diffCreate {
		t.Fatal("unusable reversal")
	}
	runtime.KeepAlive(q)
	runtime.KeepAlive(p)
	runtime.KeepAlive(f)
}

func TestNativeEditCallback(t *testing.T) {
	f := edits(t)
	d, err := f.generate(nil, f.data(editFour))
	f.must(err)
	before := maps.Clone(f.bindings)
	for _, fail := range []error{errInProgress, yang.ErrBudget} {
		out, err := f.applyDiff(nil, d, func(_, x *nativeChild) error {
			if x.parent != nil {
				return fail
			}
			return nil
		})
		if !errors.Is(err, fail) || out != nil || !maps.Equal(before, f.bindings) {
			t.Fatal(out, err)
		}
	}
	func() {
		defer func() {
			if recover() != "stop" || !maps.Equal(before, f.bindings) {
				t.Fatal("callback panic escaped rollback")
			}
		}()
		_, err := f.applyDiff(nil, d, func(_, _ *nativeChild) error { panic("stop") })
		t.Fatal(err)
	}()
	ordinary := errors.New("callback")
	prefix, err := f.applyDiff(nil, d, func(_, _ *nativeChild) error { return ordinary })
	if !errors.Is(err, ordinary) || prefix == nil || prefix.first != nil {
		t.Fatal("ordinary callback", err)
	}
	before = maps.Clone(f.bindings)
	// An ordinary error commits earlier actions, unless the final poll fails.
	stop := &opError{"LY_EINVAL", "stop"}
	out, err := f.applyDiff(nil, d, func(_, _ *nativeChild) error {
		f.h.work.hashLimit = f.h.work.hashUsed
		return stop
	})
	if !errors.Is(err, yang.ErrBudget) || out != nil || !maps.Equal(before, f.bindings) {
		t.Fatal(out, err)
	}
}

func TestNativeEditPresence(t *testing.T) {
	f := edits(t)
	p, q := f.data(editFour), f.data(editFour)
	// Remove only the occurrence. The physical child remains present.
	rc, err := f.h.primitive(&q.binding.table, q.first.node, q.first.node.hash, true, true)
	nativeRequire(t, rc, err, nativeOK)
	f.must(f.apply(func() error {
		if err := f.annotate(p.first.next, editNote{explicit: true, op: diffNone}); err != nil {
			return err
		}
		return f.preserve(p, q, diffCreate)
	}))
	if f.notes[p.first].explicit || f.notes[p.first.next].op != diffNone || !f.notes[p.first.prev].explicit || f.notes[p.first.prev].op != diffCreate {
		t.Fatal("incorrect inherited operation")
	}
}

func TestNativeEditRemote(t *testing.T) {
	f := edits(t)
	local, remote, target := f.data(editFour), f.data("ua ub ua"), f.data("ua")
	hash, err := f.h.schemaHash(remote.first.node.schema)
	f.must(err)
	rc, err := f.register(&local.binding.table, remote.first, hash, true)
	nativeRequire(t, rc, err, nativeOK)
	f.must(f.apply(func() error {
		var cache editCache
		for _, want := range []*nativeChild{remote.first, remote.first.prev, nil} {
			hit, err := f.match(local, target.first, &cache)
			if err != nil {
				return err
			}
			if hit != want {
				t.Fatal("collected in the registration owner")
			}
		}
		return nil
	}))
	// A self anchor must be refused before unlink, even through a remote record.
	for _, pos := range []int{0, 1} {
		original := remote.first
		links := map[*nativeChild]nativeChild{}
		for _, x := range f.bindings {
			links[x] = *x
		}
		left, right := captureStorage(&local.binding.table), captureStorage(&remote.binding.table)
		f.h.recordChange = func(*nativeTable) { t.Fatal("self move wrote registration") }
		f.observeTouch = func() { t.Fatal("self move reached a write") }

		err = f.mutate(func() error {
			return f.insertDiff(local, original, editAnchor{kind: "position", canonical: []string{"", "1"}[pos]})
		})
		for x, old := range links {
			if *x != old {
				t.Fatal("self move changed links")
			}
		}

		var op *opError
		if !errors.As(err, &op) || op.Err != "LY_EINVAL" || !strings.Contains(err.Error(), "sibling != node") || remote.first != original || original.parent != remote || !left.matches(&local.binding.table) || !right.matches(&remote.binding.table) {
			t.Fatal(err)
		}
	}
}
