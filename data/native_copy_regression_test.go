// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"weak"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/schema"
)

const copyModule = `module m {yang-version 1.1;namespace urn:m;prefix m;anydata a;anyxml b;container c {leaf p {type string;}leaf q {type string;}leaf r {type string;}leaf s {type string;}}}`

// Supply already parsed, directly mapped fixtures at the G5 boundary.
type copyProbe struct {
	producerUnit
	t     *testing.T
	ctx   *copyContext
	parse copyParse
	top   []*schema.Node
}

func newCopyProbe(t *testing.T, module string) *copyProbe {
	t.Helper()
	// The G5 boundary supplies a nil forest for an ordinary failed parse.
	// Keep unsupported fixtures distinct from that result.
	parse := func(_ *copyContext, value string) (*nativeChild, error) {
		if value != "plain" {
			return nil, errInProgress
		}
		return nil, nil
	}
	return &copyProbe{parse: parse, producerUnit: producerUnit{h: newNativeHarness(&workCounter{visits: true})}, t: t, ctx: &copyContext{id: 2, modules: []nativePrefixModule{{name: "m", namespace: "urn:m", implemented: true, latest: true}}}, top: opIndexModule(t, reviewDiffSet(t, module)).Top}
}

func (p *copyProbe) node(s *schema.Node, text string) *nativeChild {
	c := nativeModelNode(p.t, p.h, s, text)
	c.node.flags = FlagNew
	c.prev = c
	c.binding = &copyBinding{ctx: p.ctx, table: nativeTable{owner: p.h}}
	if s == nil {
		c.node.flags = 0
		c.binding.prefix = nativePrefixValue{text: text, context: p.ctx.id, modules: p.ctx.modules}
	}
	if isAny(s) && text != "" {
		p.t.Fatal("use anyValue for text")
	}
	return c
}

func (p *copyProbe) anyValue(s *schema.Node, text *string, hints uint32) *nativeChild {
	c := p.node(s, "")
	c.binding.text, c.binding.hints = text, hints
	return c
}

func (p *copyProbe) must(f func() error) {
	p.t.Helper()
	if err := p.run(f); err != nil {
		p.t.Fatal(err)
	}
}

func (p *copyProbe) build(s *schema.Node, values ...string) *nativeChild {
	parent := p.node(s, values[0])
	p.must(func() error {
		for i, v := range values {
			child := p.node(s.Children[min(i, len(s.Children)-1)], v)
			table := &parent.binding.table
			if err := p.insert(table, table, parent, child, nil); err != nil {
				return err
			}
		}
		return nil
	})
	return parent
}

func (p *copyProbe) dup(src, parent *nativeChild, ctx *copyContext, opts dupOpts) *nativeChild {
	p.t.Helper()
	var d *nativeChild
	p.must(func() error {
		var status nativeStatus
		var err error
		d, status, err = p.duplicate(src, parent, ctx, opts, false, p.parse)
		if err == nil && (status != nativeOK || d == nil) {
			p.t.Fatalf("dup status %d", status)
		}
		return err
	})
	return d
}

func TestNativeCopyLate(t *testing.T) {
	p := newCopyProbe(t, `module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf a {type string;}leaf z {type string;}leaf b {type string;}}}`)
	dst := opIndexModule(t, reviewDiffSet(t, `module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf a {type string;}leaf z {type string;}}}`)).Top[0]
	s := p.top[0]
	ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{s: dst, s.Children[0]: dst.Children[0]}}
	src := p.node(s, "")
	a, b := p.node(s.Children[0], "A"), p.node(s.Children[2], "B")
	nativeModelLink(src, a, b)
	target, z := p.node(dst, ""), p.node(dst.Children[1], "Z")
	target.binding.ctx, z.binding.ctx = ctx, ctx
	nativeModelLink(target, z)
	p.must(func() error {
		d, rc, err := p.duplicate(a, target, ctx, 0, true, p.parse)
		if err == nil && (d != nil || rc != nativeNotFound) {
			t.Fatalf("late mapping rc=%d", rc)
		}
		return err
	})
	if target.first != z || z.next != nil || z.prev != z || !p.member(target, z) || !p.member(src, a) || !p.member(src, b) {
		t.Fatal("D-0065 cleanup lost an old sibling or retained the copy")
	}
	// Clear first, then fail while copying a later payload sibling. Native
	// semantic failure commits the clear. A budget failure undoes it.
	q := newCopyProbe(t, copyModule)
	x, y := q.node(q.top[0], ""), q.node(q.top[0], "")
	old := q.node(nil, "old")
	nativeModelLink(x, old)
	left, right := q.node(nil, "A"), q.node(q.top[2], "")
	right.binding.ctx = ctx
	nativeModelLink(y, left, right)
	x.binding.hints = 17
	q.must(func() error {
		rc, err := q.copyPayload(x, y, nil, 0)
		if err == nil && rc != nativeNotFound {
			t.Fatalf("payload error %d", rc)
		}
		return err
	})
	if x.first != nil || x.binding.hints != 17 || old.parent != nil || !q.member(y, left) {
		t.Fatal("failed copy did not leave cleared target")
	}
}

func TestNativeCopyAdopt(t *testing.T) {
	p := newCopyProbe(t, copyModule)
	dst, src := p.anyValue(p.top[1], new("old"), 17), p.anyValue(p.top[1], new("payload"), 0)
	dst.binding.hints = 17
	c := p.build(p.top[2], "P", "Q", "R", "S")
	old := c.binding.table
	opaque := p.node(nil, "p:x")
	opaque.binding.prefix.xml = true
	opaque.binding.prefix.namespaces = []nativePrefixNamespace{{"p", "urn:m"}}
	c.prev, c.next, opaque.prev = opaque, opaque, c
	parse := func(ctx *copyContext, value string) (*nativeChild, error) {
		if ctx != p.ctx || value != "payload" || dst.binding.text != nil || dst.first != nil || dst.binding.hints != 17 {
			t.Fatal("parse did not see cleared state")
		}
		return c, nil
	}
	apply := func() error {
		rc, err := p.copyPayload(dst, src, parse, 0)
		if rc != nativeOK {
			t.Fatalf("copy status %d", rc)
		}
		return err
	}
	before := dst.binding
	stopped := errors.New("stop after adoption")
	if err := p.run(func() error {
		if err := apply(); err != nil {
			return err
		}
		return stopped
	}); !errors.Is(err, stopped) || dst.binding != before || dst.first != nil || c.parent != nil || opaque.parent != nil {
		t.Fatal("adoption rollback")
	}
	p.must(apply)
	if dst.binding.table.present || dst.binding.hints != 0 || !p.member(dst, c) || !p.member(dst, opaque) || c.binding.table != old {
		t.Fatal("adoption rebuilt descendants or lost their owner")
	}
	d := p.dup(dst, nil, p.ctx, 0)
	if d.first == c || d.first.binding.table.records.root == old.records.root || d.first.binding.table.used != 4 || d.first.next.binding.prefix.namespaces[0].prefix != "p" {
		t.Fatal("shallow outer copy shared or skipped payload")
	}
	p.must(func() error { return p.clearPayload(dst) })
	if c.parent != nil || c.binding.table != old || c.next != nil || opaque.parent != nil || opaque.binding.prefix.namespaces[0].uri != "urn:m" {
		t.Fatal("clear destroyed a retained binding")
	}
	empty := p.node(p.top[1], "")
	text := p.anyValue(p.top[1], new("plain"), 17)
	text.binding.hints = 17
	for _, s := range []*nativeChild{text, empty} {
		p.must(func() error {
			rc, err := p.copyPayload(dst, s, nil, 0)
			if rc != nativeOK {
				t.Fatalf("copy status %d", rc)
			}
			return err
		})
		if dst.binding.hints != 17 || dst.binding.text != s.binding.text {
			t.Fatal("hinted string or empty copy")
		}
	}
}

func TestNativeCopyRelease(t *testing.T) {
	p := newCopyProbe(t, copyModule)
	dst := p.node(p.top[0], "")
	ref := func() weak.Pointer[copyBinding] {
		c := p.build(p.top[2], "P", "Q", "R", "S")
		nativeModelLink(dst, c)
		ref := weak.Make(c.binding)
		p.must(func() error { return p.clearPayload(dst) })
		return ref
	}()
	for range 5 {
		runtime.GC()
		if ref.Value() == nil {
			break
		}
	}
	if ref.Value() != nil {
		t.Fatal("cleared table retained after the last reference")
	}
	runtime.KeepAlive(dst)
	runtime.KeepAlive(p)
}

func TestNativeCopyPrefix(t *testing.T) {
	p := newCopyProbe(t, copyModule)
	target := &copyContext{id: 3, modules: []nativePrefixModule{{name: "other", namespace: "urn:m", implemented: true, latest: true}}}
	prefix := strings.Repeat("x", 1<<20)
	src, dst := p.node(nil, prefix+":a"), p.node(nil, "m:b")
	src.binding.prefix.xml = true
	src.binding.hints = 17
	for _, ns := range [][]nativePrefixNamespace{nil, {}, make([]nativePrefixNamespace, 12)} {
		if len(ns) > 0 {
			ns[11] = nativePrefixNamespace{prefix, "urn:m"}
		}
		src.binding.prefix.namespaces = ns
		d := p.dup(src, nil, target, 0)
		v := &d.binding.prefix
		if v.context != 3 || !reflect.DeepEqual(v.namespaces, ns) || !reflect.DeepEqual(v.modules, target.modules) {
			t.Fatal("lost capture or wrong context")
		}
		if len(ns) == 0 {
			continue
		}
		if &v.namespaces[0] == &ns[0] {
			t.Fatal("copied writable prefix array by reference")
		}
		other := nativePrefixValue{text: "other:a"}
		for _, reverse := range []bool{false, true} {
			a, b := v, &other
			if reverse {
				a, b = b, a
			}
			for range 2 {
				result, err := nativePrefixPay(p.h.pay).compare(a, b)
				if err != nil || result.rc != nativeOK {
					t.Fatal(result, err)
				}
			}
		}
	}
	old := dst.binding
	fail := errors.New("after replacement")
	replace := func() error {
		result, err := p.replacePrefix(dst, src)
		if err == nil && result.rc != nativeUnequal {
			t.Fatal("missed prefix replacement")
		}
		return err
	}
	if err := p.run(func() error {
		if err := replace(); err != nil {
			return err
		}
		return fail
	}); !errors.Is(err, fail) || dst.binding != old {
		t.Fatal("replacement rollback")
	}
	p.must(replace)
	if dst.binding.hints != 17 || dst.binding.prefix.text != src.binding.prefix.text || !dst.binding.prefix.xml || &dst.binding.prefix.namespaces[0] == &src.binding.prefix.namespaces[0] {
		t.Fatal("incomplete replacement")
	}
	same := dst.binding
	p.must(func() error {
		r, err := p.replacePrefix(dst, src)
		if r.rc != nativeOK || dst.binding != same {
			t.Fatal("equal value replaced")
		}
		return err
	})
	bad := p.node(nil, ":unresolved")
	bad.binding.prefix.xml = true
	bad.binding.prefix.namespaces = []nativePrefixNamespace{}
	p.must(func() error {
		r, err := p.replacePrefix(p.node(nil, "x"), bad)
		if r.code != nativeInvalid || r.context != p.ctx.id || r.message == "" {
			t.Fatal("lost diagnostic")
		}
		return err
	})
}

func TestNativeCopyRollback(t *testing.T) {
	p := newCopyProbe(t, copyModule)
	src, dst := p.node(p.top[0], ""), p.node(p.top[0], "")
	c := p.build(p.top[2], "P", "Q", "R", "S")
	nativeModelLink(src, c)
	old := p.node(nil, "old")
	nativeModelLink(dst, old)
	b, table := dst.binding, c.binding.table
	probe := func() error {
		rc, err := p.copyPayload(dst, src, nil, 0)
		if rc != nativeOK {
			t.Fatal(rc)
		}
		return err
	}
	before := p.h.work.hashUsed
	polls := &nativeStopContext{Context: context.Background()}
	p.h.ctx = polls
	end := errors.New("measure")
	if err := p.run(func() error {
		if err := probe(); err != nil {
			return err
		}
		return end
	}); !errors.Is(err, end) {
		t.Fatal(err)
	}
	cost := p.h.work.hashUsed - before + 1
	for _, stop := range []int{1, polls.calls / 2, polls.calls, polls.calls + 1, 0} {
		p.h.ctx = &nativeStopContext{Context: context.Background(), stop: stop}
		p.h.work = &workCounter{visits: true}
		want := context.Canceled
		if stop == 0 {
			p.h.work.hashLimit = cost - 1
			want = yang.ErrBudget
		}
		if err := p.run(probe); !errors.Is(err, want) || dst.binding != b || dst.first != old || !p.member(dst, old) || c.binding.table != table || p.undo != nil {
			t.Fatalf("interrupted copy stop=%d cost=%d used=%d err=%v", stop, cost, p.h.work.hashUsed, err)
		}
	}
	p.h.work = &workCounter{visits: true, hashLimit: cost}
	p.must(probe)
	if p.h.work.hashUsed != cost || dst.first == old {
		t.Fatal("exact copy budget failed")
	}
}

// Compare copying with the G4 insertions into an equally sized fresh
// table. Inputs descend, including repeated values with the same hash.
func TestNativeCopyWork(t *testing.T) {
	for _, n := range []int{64, 256} {
		for _, dups := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d/duplicates=%t", n, dups), func(t *testing.T) {
				p := newCopyProbe(t, nativeBuildModule)
				s := p.top[0]
				src := p.node(s, "")
				input := make([]*nativeChild, n)
				prepared := make([]*nativeChild, n)
				for i := range input {
					v := n - i
					if dups {
						v %= 7
					}
					input[i] = p.node(s.Children[3], strconv.Itoa(v))
					prepared[i] = p.node(s.Children[3], strconv.Itoa(v))
				}
				nativeModelLink(src, input...)
				rc, err := p.h.event(&src.binding.table, input[n-1], false)
				nativeRequire(t, rc, err, nativeOK)
				var visits int64
				var charge uint64
				var allocs float64
				for _, main := range []bool{true, false} {
					run := func() {
						p.h.work.Store(0)
						p.h.work.hashUsed = 0
						var d *nativeChild
						if main {
							d = p.node(s, "")
							p.must(func() error {
								table := &d.binding.table
								rc, err := p.h.create(table, src.binding.table.size, 1)
								if err != nil || rc != nativeOK {
									t.Fatal(rc, err)
								}
								for _, c := range prepared {
									c.parent, c.next, c.prev = nil, nil, c
									if err := p.insert(table, nil, d, c, nil); err != nil {
										return err
									}
								}
								return nil
							})
						} else {
							d = p.dup(src, nil, p.ctx, dupRecursive)
						}
						if d.binding.table.used != src.binding.table.used || d.first.prev.node.hash != input[n-1].node.hash {
							t.Fatal("incomplete copy")
						}
					}
					a := testing.AllocsPerRun(3, run)
					v, w := p.h.work.Load(), p.h.work.hashUsed
					t.Logf("main=%v visits=%d charges=%d allocations=%.0f", main, v, w, a)
					if main {
						visits, charge, allocs = v, w, a
					} else if v <= visits || v > visits+int64(16*n+32) || w <= charge || w > 3*charge || a > allocs+float64(8*n+32) {
						t.Fatal("copy work outside paid linear allowance")
					}
				}
			})
		}
	}
}

func TestNativeCopyTextFallback(t *testing.T) {
	for _, nested := range []bool{false, true} {
		t.Run(strconv.FormatBool(nested), func(t *testing.T) {
			p := newCopyProbe(t, copyModule)
			src := p.anyValue(p.top[1], new("plain"), 0)
			if nested {
				parent := p.node(p.top[0], "")
				nativeModelLink(parent, src)
				src = parent
			}
			d := p.dup(src, nil, p.ctx, 0)
			if nested {
				d = d.first
			}
			if d.binding.text == nil || *d.binding.text != "plain" || d.binding.hints != 0 || d.first != nil {
				t.Fatal("lost unhinted text")
			}
		})
	}
}

func TestNativeCopyMappedLength(t *testing.T) {
	const module = "module m {yang-version 1.1;namespace urn:m;prefix m;leaf p {type string;}}"
	p := newCopyProbe(t, module)
	target := opIndexModule(t, reviewDiffSet(t, module)).Top[0]
	ctx := &copyContext{id: 3, mapped: map[*schema.Node]*schema.Node{p.top[0]: target}}
	var previous uint64
	for _, size := range []uint16{255, 256} {
		text := strings.Repeat("x", int(size))
		src := p.node(p.top[0], text)
		before := p.h.work.hashUsed
		d := p.dup(src, nil, ctx, 0)
		work := p.h.work.hashUsed - before
		t.Logf("canonical bytes=%d work=%d", size, work)
		if d.node.schema != target || d.node.value.Canonical() != text || work < uint64(size) || previous != 0 && work != previous+1 {
			t.Fatal("mapped canonical value or charge")
		}
		previous = work
	}
}
