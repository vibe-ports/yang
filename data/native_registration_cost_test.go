// SPDX-License-Identifier: BSD-3-Clause

//go:build costgate

package data

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"weak"

	"github.com/vibe-ports/yang"
	"github.com/vibe-ports/yang/internal/types"
)

// The compiler overlay in native_registration/cost.py taps successful debits
// and refunds. Public calls can reset a quota or discard its owner before we
// see the result. Never wrap them in an extra hash scope or transaction.
const costN = 3
const costSamples = 3

type costLedger struct {
	Visits, ExtraVisits                       int64
	HashUsed, Journal, ReadCredit, LookupUsed uint64
	XPath, Trim                               int64
	Prepaid, Consumed, Refund, Targets        uint64
	Probe                                     bool
}

type costTotals struct {
	TotalAlloc, Mallocs                                            uint64
	Visits                                                         int64
	HashUsed, Journal, Consumed, ReadCredit, ProbeHash, LookupUsed uint64
	XPath, Trim                                                    int64
}

// This is an upper bound on distinct work counters in these fixed inputs.
// It is independent of the number of additions and never grows in a batch.
const costMaxDomains = 12

type costMeter struct {
	closedHash               [costMaxDomains]uint64
	owners                   [costMaxDomains]*workCounter
	books                    [costMaxDomains]costLedger
	used                     int
	phases                   bool
	start                    costTotals
	open, end                costTotals
	opened, closed, restores int
	levels, lent             int
	nodes, capacity          int
	undo, whole              int
}

var (
	costInstrumented bool
	costActive       *costMeter
	costIdle         costLedger
	costMemory       runtime.MemStats
)

// Fixed storage, allocated before the interval. Keep the two input counters
// separate even when one has zero work. Remaining rows follow first use.
func costAccount(w *workCounter) *costLedger {
	m := costActive
	if m == nil {
		return &costIdle
	}
	for i := range m.used {
		if m.owners[i] == w {
			return &m.books[i]
		}
	}
	i := m.used
	if i == len(m.owners) {
		panic("cost observation capacity exceeded")
	}
	m.owners[i] = w
	m.used++
	return &m.books[i]
}

// Record the actual net balance before the next public entry resets it.
// The event ledger also covers work outside a begin/end scope.
func costBalance(w *workCounter) {
	if m := costActive; m != nil && w.hashDepth == 0 {
		b := costAccount(w)
		for i := range m.used {
			if &m.books[i] == b {
				m.closedHash[i] += w.hashUsed
				if m.closedHash[i] > b.HashUsed {
					panic("missing hash debit")
				}
				return
			}
		}
	}
}

// Entries traversed by journal recovery and XML comparison do not call
// workCounter.Add. Count them separately without changing Load (used for
// some production debits). Equal's first operand owns its observation.
func costExtra(w *workCounter, n int) {
	if m := costActive; m != nil {
		if w == nil {
			w = m.owners[0]
		}
		b := costAccount(w)
		b.Visits += int64(n)
		b.ExtraVisits += int64(n)
	}
}

func costPrepay(w *workCounter, n uint64, read bool) {
	b := costAccount(w)
	b.Prepaid += n
	if read {
		b.ReadCredit += n
	}
}

func costRefund(w *workCounter) {
	b := costAccount(w)
	b.HashUsed -= w.credit
	b.Refund += w.credit
}

func (m *costMeter) totals() (v costTotals) {
	for _, b := range m.books[:m.used] {
		v.Visits += b.Visits
		v.HashUsed += b.HashUsed
		v.Journal += b.Journal
		v.Consumed += b.Consumed
		v.ReadCredit += b.ReadCredit
		if b.Probe {
			v.ProbeHash += b.HashUsed
		}
		v.LookupUsed += b.LookupUsed
		v.XPath += b.XPath
		v.Trim += b.Trim
	}
	return v
}

func (v *costTotals) add(x costTotals) {
	v.TotalAlloc += x.TotalAlloc
	v.Mallocs += x.Mallocs
	v.Visits += x.Visits
	v.HashUsed += x.HashUsed
	v.Journal += x.Journal
	v.Consumed += x.Consumed
	v.ReadCredit += x.ReadCredit
	v.ProbeHash += x.ProbeHash
	v.LookupUsed += x.LookupUsed
	v.XPath += x.XPath
	v.Trim += x.Trim
}

func costSnapshot() costTotals {
	v := costActive.totals()
	runtime.ReadMemStats(&costMemory)
	v.TotalAlloc = costMemory.TotalAlloc
	v.Mallocs = costMemory.Mallocs
	return v
}

// Phase samples are subintervals of the real Merge and NewPath operations.
// Take the full operation as a separate sample, including preparation.
func costStart(phase string) {
	if m := costActive; m != nil && m.phases {
		if phase == "open" {
			m.opened++
		} else {
			m.closed++
		}
		m.start = costSnapshot()
	}
}

func costStop(phase string) {
	m := costActive
	if m == nil || !m.phases {
		return
	}
	a, b := m.start, costSnapshot()
	d := costTotals{b.TotalAlloc - a.TotalAlloc, b.Mallocs - a.Mallocs, b.Visits - a.Visits,
		b.HashUsed - a.HashUsed, b.Journal - a.Journal, b.Consumed - a.Consumed, b.ReadCredit - a.ReadCredit, b.ProbeHash - a.ProbeHash,
		b.LookupUsed - a.LookupUsed, b.XPath - a.XPath, b.Trim - a.Trim}
	if phase == "open" {
		m.open = d
	} else {
		m.end = d
	}
}

func costClosing(j *hashTransaction) {
	if m := costActive; m != nil {
		m.nodes, m.capacity = max(m.nodes, len(j.img.nodes)), max(m.capacity, cap(j.img.nodes))
		m.whole, m.undo = len(j.whole), len(j.undo)
		costStart("end")
	}
}

func costRollback(j *hashTransaction) {
	if m := costActive; m != nil {
		m.restores++
		m.nodes, m.capacity = max(m.nodes, len(j.img.nodes)), max(m.capacity, cap(j.img.nodes))
	}
}

func costLevel(j *hashTransaction) {
	if m := costActive; m != nil {
		m.levels++
		m.lent = max(m.lent, len(j.lent))
	}
}

func TestNativeRegistrationCostAccounting(t *testing.T) {
	if !costInstrumented {
		t.Fatal("missing cost overlay: run native_registration/cost.py")
	}
	var w workCounter
	var meter costMeter
	costActive = &meter
	defer func() { costActive = nil }()
	for _, limit := range []uint64{10, 11, 12} {
		w.hashLimit = limit
		done := w.beginHashWork()
		nested, err := w.prepay(11, false)
		if limit < 11 {
			if !errors.Is(err, yang.ErrBudget) || w.hashUsed != 0 || meter.totals().HashUsed != 0 {
				t.Fatal("refusal debited work", err)
			}
		} else {
			if err != nil || nested {
				t.Fatal(err)
			}
			if err = w.chargeHash(4); err != nil {
				t.Fatal(err)
			}
			w.closeCredit(nested)
			if w.hashUsed != 4 {
				t.Fatal("refund", w.hashUsed)
			}
		}
		done()
	}
	if b := meter.books[0]; b.HashUsed != 8 || b.Consumed != 8 || b.Refund != 14 || b.Prepaid != 22 {
		t.Fatal(b)
	}
	tr := newTree(nil)
	j := beginHashTransaction(tr)
	var err error
	if err = j.charge(6); err != nil {
		t.Fatal(err)
	}
	j.end(&err)
	if err != nil || meter.totals().Journal != 7 || meter.totals().HashUsed != 15 {
		t.Fatal(err, meter.totals())
	}
	done := w.beginHashWork()
	opened, err := w.openRead(9)
	if err != nil || !opened {
		t.Fatal(err)
	}
	if err = w.chargeHash(2); err != nil {
		t.Fatal(err)
	}
	w.closeRead(opened)
	done()
	if err = w.chargeLookup(3); err != nil {
		t.Fatal(err)
	}
	w.Add(5)
	v := meter.totals()
	if v.ReadCredit != 9 || v.HashUsed != 24 || v.LookupUsed != 3 || v.Visits != 5 || meter.closedHash[0] != 17 {
		t.Fatal(v)
	}
	// Confirm that the measuring mode detects a real credit overdraft.
	old := overdraftPanics
	overdraftPanics = true
	defer func() { overdraftPanics = old }()
	done = w.beginHashWork()
	defer done()
	nested, err := w.prepay(1, false)
	if err != nil || nested {
		t.Fatal(err)
	}
	defer w.closeCredit(nested)
	defer func() {
		if r := recover(); r != "data: prepaid credit overdrawn by 1 units" {
			t.Fatal("overdraft detection", r)
		}
	}()
	w.draw(2)
}

const costModel = `module m { yang-version 1.1; namespace "urn:m"; prefix m;
 import ietf-inet-types { prefix inet; }
 leaf-list top { type uint32; ordered-by user; }
 container c {
  leaf-list v { type uint32; }
  leaf-list u { type uint32; ordered-by user; }
  leaf-list l { type binary; }
  list one { key k; leaf k {type uint32;} leaf x {type uint32;} }
  list four { key "a b c d"; leaf a {type uint32;} leaf b {type uint32;}
              leaf c {type uint32;} leaf d {type uint32;} }
  list user { ordered-by user; key k; leaf k {type uint32;} }
  list ref {key id; leaf id {type instance-identifier {require-instance false;}}}
 }
 list lp {key p; leaf p { type inet:ipv6-prefix { pattern ".*0db8.*"; } } }
 rpc r { input {leaf a {type string;} leaf a2 {type string;} leaf-list v {type uint32;}}
          output {leaf o {type string;}} }
 container partial { presence "test";
  leaf d {type string; default "created";} leaf r {type string; mandatory true;} }
}`

type costAction struct {
	dst, src *Tree
	call     func() error
	check    func(*testing.T, *costMeter)
}

type costCase struct {
	ID, Row                  string
	Setup, Call              string
	Expected, Survivor       string
	Accelerator, InputSHA256 string
	N, S                     int
	Limit                    uint64
	prepare                  func(*testing.T, *yang.Schema) costAction
}

type costSample struct {
	Total     costTotals
	Open, End *costTotals `json:",omitempty"`
	domains   []costLedger
}

type costResult struct {
	costCase
	DomainsPerCall []costLedger
	Samples        []costSample
}

func costMust(t *testing.T, err error) {
	if err != nil {
		t.Helper()
		t.Fatal(err)
	}
}

func costAssert(t *testing.T, ok bool, args ...any) {
	if !ok {
		t.Helper()
		t.Fatal(args...)
	}
}

func costBatch(t *testing.T, s *yang.Schema, c costCase, n int) costSample {
	var a [costN]costAction
	var meters [costN]costMeter
	var results [costN]error
	phase := c.Row == "J-whole" || c.Row == "J-narrow"
	for i := range n {
		a[i] = c.prepare(t, s)
		meters[i].phases = phase
		costActive = &meters[i]
		for _, tr := range []*Tree{a[i].dst, a[i].src} {
			if tr != nil {
				tr.work.visits = true
				tr.work.Store(0)
				costAccount(&tr.work)
			}
		}
		costActive = nil
	}
	// Finish pending sweep work before the interval, as in TestS4CompleteRollbackAllocs.
	runtime.GC()
	previous := debug.SetGCPercent(-1)
	defer debug.SetGCPercent(previous)
	defer func() { costActive = nil }()
	runtime.ReadMemStats(&costMemory)
	beforeBytes, beforeCount := costMemory.TotalAlloc, costMemory.Mallocs
	for i := range n {
		costActive = &meters[i]
		results[i] = a[i].call()
	}
	costActive = nil
	runtime.ReadMemStats(&costMemory)
	sample := costSample{Total: costTotals{TotalAlloc: costMemory.TotalAlloc - beforeBytes, Mallocs: costMemory.Mallocs - beforeCount}}
	if phase {
		sample.Open = new(costTotals)
		sample.End = new(costTotals)
	}
	for i := range n {
		m, err := &meters[i], results[i]
		switch c.Expected {
		case "success":
			costMust(t, err)
		case "rollback":
			costAssert(t, errors.Is(err, yang.ErrBudget), "want budget rollback", err)
		default:
			var ve *ValidationError
			costAssert(t, errors.As(err, &ve) && ve.RC() == "LY_EVALID" && len(ve.Diags) > 0, "want ordinary error", err)
		}
		if phase {
			costAssert(t, m.opened == 1 && m.closed == 1, "missing journal phase", m.opened, m.closed)
			sample.Open.add(m.open)
			sample.End.add(m.end)
			if c.Expected == "rollback" {
				costAssert(t, m.end.TotalAlloc == 0 && m.end.Mallocs == 0 && m.end.HashUsed == 0 && m.end.Visits > 0, "rollback costs", m.end)
			}
		}
		for j, w := range m.owners[:m.used] {
			b := m.books[j]
			costAssert(t, !w.prepaid && w.hashDepth == 0 && w.journal == nil && w.Load()+b.ExtraVisits == b.Visits &&
				m.closedHash[j] == b.HashUsed && b.Refund+b.Consumed <= b.Prepaid && b.Journal <= b.HashUsed, "unbalanced work", b, w.Load(), m.closedHash[j])
		}
		sample.Total.add(m.totals())
		if i == 0 {
			sample.domains = slices.Clone(m.books[:m.used])
		} else {
			costAssert(t, slices.Equal(sample.domains, m.books[:m.used]), "variable per-call ledgers")
		}
		// Drop all probe references before weak lifetime checks.
		clear(m.owners[:])
		a[i].check(t, m)
	}
	runtime.KeepAlive(a)
	return sample
}

func costDigest(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func TestNativeRegistrationCost(t *testing.T) {
	if !costInstrumented || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || raceEnabled || testing.CoverMode() != "" || os.Getenv("TZ") != "UTC" || os.Getenv("CGO_ENABLED") != "0" {
		t.Fatal("run the pinned non-race cost.py launcher")
	}
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))
	prev := overdraftPanics
	overdraftPanics = true
	defer func() { overdraftPanics = prev }()
	ctx, d, err := yang.NewContext(yang.Options{NoYangLibrary: true}, fstest.MapFS{"m.yang": {Data: []byte(costModel)}})
	costMust(t, err)
	costAssert(t, len(d) == 0, "context diagnostics", d)
	d, err = ctx.Load("m", "", nil)
	costMust(t, err)
	costAssert(t, len(d) == 0, "schema diagnostics", d)
	schema := ctx.Schema()
	cases := costMatrix()
	var rows []costResult
	seen := map[string]bool{}
	for _, c := range cases {
		costAssert(t, !seen[c.ID] && c.ID != "" && c.S >= 0 && c.S <= 1, "bad scenario", c.ID)
		seen[c.ID] = true
		t.Run(c.ID, func(t *testing.T) {
			costBatch(t, schema, c, 1) // warm shared schema caches only, using fresh operations
			row := costResult{costCase: c}
			for range costSamples {
				sample := costBatch(t, schema, c, c.N)
				if len(row.Samples) == 0 {
					row.DomainsPerCall = sample.domains
				} else {
					costAssert(t, slices.Equal(sample.domains, row.DomainsPerCall), "variable visits or charges", c.ID, sample.Total, row.Samples[0].Total)
				}
				row.Samples = append(row.Samples, sample)
			}
			rows = append(rows, row)
		})
	}
	if t.Failed() {
		return
	}
	report, err := json.Marshal(map[string]any{"go": runtime.Version(), "schema": fmt.Sprintf("%x", sha256.Sum256([]byte(costModel))), "manifest": costDigest(cases), "rows": rows})
	costMust(t, err)
	fmt.Printf("G3 %s\n", report)
}

func costValues(n int, mode string) []string {
	v := make([]string, n)
	for i := range v {
		x := n - i
		switch mode {
		case "duplicates":
			x = (x - 1) * 17 / n // duplicate groups in descending order
		case "collision":
			// The suffix A3PU0pE= maps the m/l hash after 'A' back to itself.
			v[i] = []string{"QQNz1NKR", "QQ=="}[i%2]
			continue
		}
		v[i] = strconv.Itoa(x)
	}
	return v
}

func costRoot(t *testing.T, tr *Tree) *Node {
	p, err := tr.NewInner(nil, "m:c", NewOptions{})
	costMust(t, err)
	return p
}

func costFill(t *testing.T, tr *Tree, p *Node, name string, values []string) {
	for _, v := range values {
		_, err := tr.NewTerm(p, name, v, NewOptions{})
		costMust(t, err)
	}
}

type costAdd func(row, variant, setup, call, survivor string, input any, prepare func(*testing.T, *yang.Schema) costAction) *costCase

const freshCostTree = "one retained Tree"

func costMatrix() []costCase {
	var cases []costCase
	add := func(row, variant, setup, call, survivor string, input any, prepare func(*testing.T, *yang.Schema) costAction) *costCase {
		c := costCase{ID: row + "/" + variant, Row: row, Setup: setup, Call: call, Expected: "success", N: costN, Survivor: survivor, Accelerator: "none", prepare: prepare}
		if survivor != "" {
			c.S = 1
		}
		c.InputSHA256 = costDigest([]any{setup, call, input})
		cases = append(cases, c)
		return &cases[len(cases)-1]
	}
	costConstruct(add)
	costPopulation(add)
	costMutations(add)
	costJournals(add)
	costLookups(add)
	costCopies(add)
	costXML(add)
	costResults(add)
	return cases
}

func costConstruct(add costAdd) {
	add("C-table", "reuse-empty", "c with four u, all removed", "NewTerm(u,5)", "", []string{"4", "3", "2", "1", "5"}, func(t *testing.T, s *yang.Schema) costAction {
		tr := NewTree(s)
		p := costRoot(t, tr)
		costFill(t, tr, p, "u", costValues(4, ""))
		for p.kids.len() > 0 {
			costMust(t, p.kids.first().Remove())
		}
		costAssert(t, p.kids.ht != nil, "missing present-empty table")
		return costAction{dst: tr, call: func() error { _, err := tr.NewTerm(p, "u", "5", NewOptions{}); return err }, check: func(t *testing.T, _ *costMeter) {
			costAssert(t, p.kids.len() == 1 && p.kids.ht != nil && p.kids.first().Value() == "5", "lost table on reuse")
		}}
	})
	for _, kind := range []string{"empty", "present-empty", "1", "2", "3", "top"} {
		for _, existing := range []bool{false, true} {
			if existing && kind == "empty" {
				continue
			}
			row, mode, setup, call, owner := "C-table", "new", "schema", "NewTree", freshCostTree
			if kind == "empty" {
				row = "C-empty"
			}
			if existing {
				mode, setup, call, owner = "existing", "NewTree", "", ""
			}
			n := map[string]int{"empty": 0, "present-empty": 4, "top": 4, "1": 1, "2": 2, "3": 3}[kind]
			if kind == "top" {
				call += " NewTerm(m:top) x4"
			} else if n > 0 {
				if existing {
					setup += " NewInner(m:c)"
				} else {
					call += " NewInner(m:c)"
				}
				call += " NewTerm(u) x" + strconv.Itoa(n)
				if kind == "present-empty" {
					call += " Remove all"
				}
			}
			values := costValues(n, "")
			add(row, mode+"-"+kind, setup, strings.TrimSpace(call), owner, values, func(t *testing.T, s *yang.Schema) costAction {
				var tr *Tree
				var p *Node
				if existing {
					tr = NewTree(s)
					if kind != "top" {
						p = costRoot(t, tr)
					}
				}
				var nodes [4]*Node
				return costAction{dst: tr, call: func() error {
					if !existing {
						tr = NewTree(s)
						costAccount(&tr.work)
					}
					var err error
					name := "u"
					if kind == "top" {
						name = "m:top"
					} else if n > 0 && !existing {
						p, err = tr.NewInner(nil, "m:c", NewOptions{})
						if err != nil {
							return err
						}
					}
					for i, v := range values {
						nodes[i], err = tr.NewTerm(p, name, v, NewOptions{})
						if err != nil {
							return err
						}
					}
					if kind == "present-empty" {
						for _, x := range nodes {
							if err = x.Remove(); err != nil {
								return err
							}
						}
					}
					return nil
				}, check: func(t *testing.T, _ *costMeter) {
					costAssert(t, tr.top.ht == nil, "table at top")
					if p == nil {
						costAssert(t, tr.top.len() == n, "top count")
						return
					}
					if kind == "present-empty" {
						costAssert(t, p.kids.len() == 0 && p.kids.ht != nil, "lost empty table")
						return
					}
					costAssert(t, p.kids.len() == n && p.kids.ht == nil, "unexpected table")
				}}
			})
		}
	}
	for _, kind := range []string{"singleton", "parent", "pending", "move", "subtree"} {
		row, setup, call, owner := "C-detached", "schema", "NewTree NewTerm(m:top) Unlink", "one independent detached node"
		if kind == "parent" {
			call = "NewTree NewInner(m:c) NewTerm(u) Unlink(parent)"
		}
		if kind == "pending" {
			setup, call, owner = "NewTree with c", "NewTerm(u) Unlink Insert(c)", ""
		}
		move := kind == "move" || kind == "subtree"
		if move {
			row, setup, call, owner = "C-life", "source "+kind+" and empty destination", "Insert(nil) release source", ""
		}
		add(row, kind, setup, call, owner, "1", func(t *testing.T, s *yang.Schema) costAction {
			var src, dst *Tree
			var p, x *Node
			var ref weak.Pointer[Tree]
			if move {
				dst, src = NewTree(s), NewTree(s)
				if kind == "subtree" {
					x = costRoot(t, src)
					costFill(t, src, x, "u", costValues(4, ""))
				} else {
					var err error
					x, err = src.NewTerm(nil, "m:top", "1", NewOptions{})
					costMust(t, err)
				}
				src.work.Store(0)
				src.work.visits = true
				ref = weak.Make(src)
			} else if kind == "pending" {
				dst = NewTree(s)
				p = costRoot(t, dst)
			}
			return costAction{dst: dst, call: func() error {
				if move {
					err := dst.Insert(nil, x)
					src = nil
					return err
				}
				if dst == nil {
					dst = NewTree(s)
				}
				var err error
				switch kind {
				case "parent":
					x, err = dst.NewInner(nil, "m:c", NewOptions{})
					if err == nil {
						_, err = dst.NewTerm(x, "u", "1", NewOptions{})
					}
				case "pending":
					x, err = dst.NewTerm(p, "u", "1", NewOptions{})
				default:
					x, err = dst.NewTerm(nil, "m:top", "1", NewOptions{})
				}
				if err != nil {
					return err
				}
				if err = x.Unlink(); err != nil {
					return err
				}
				if kind == "pending" {
					return dst.Insert(p, x)
				}
				dst = nil
				return nil
			}, check: func(t *testing.T, _ *costMeter) {
				costAssert(t, x != nil && x.treeOf() == dst && x.parent == p, "bad owner")
				if kind == "parent" {
					costAssert(t, x.kids.len() == 1, "detached parent")
				}
				if move {
					for range 4 {
						runtime.GC()
						if ref.Value() == nil {
							break
						}
					}
					costAssert(t, ref.Value() == nil, "moved node retains source")
					runtime.KeepAlive(x)
				}
			}}
		})
	}
}

func costPopulation(add costAdd) {
	for _, n := range []int{64, 256} {
		for _, mode := range []string{"distinct", "duplicates", "collision"} {
			values := costValues(n, mode)
			name, incoming := "v", "0"
			if mode == "collision" {
				name, incoming = "l", "QQ=="
			}
			order := "descending"
			if mode == "collision" {
				order = "alternating collision pair"
			}
			suffix := mode + "-" + strconv.Itoa(n)
			add("P-build", suffix, "schema", "NewTree NewInner(m:c) NewTerm("+name+") "+order, freshCostTree, values, func(t *testing.T, s *yang.Schema) costAction {
				var tr *Tree
				var p *Node
				return costAction{call: func() error {
					tr = NewTree(s)
					var err error
					p, err = tr.NewInner(nil, "m:c", NewOptions{})
					if err != nil {
						return err
					}
					for _, v := range values {
						if _, err = tr.NewTerm(p, name, v, NewOptions{}); err != nil {
							return err
						}
					}
					return nil
				}, check: func(t *testing.T, _ *costMeter) {
					costSorted(t, p, n, mode)
					runtime.KeepAlive(tr)
				}}
			})
			for _, cold := range []bool{true, false} {
				setup, kind := "NewTerm "+order+" with retained RB", "retained"
				if cold {
					setup, kind = "Dup each "+order+" NoSort NoMeta without RB", "cold"
				}
				add("P-sort", kind+"-"+suffix, setup, "NewTerm("+name+","+incoming+")", "", values, func(t *testing.T, s *yang.Schema) costAction {
					tr := NewTree(s)
					p := costRoot(t, tr)
					if cold {
						seeds := NewTree(s)
						root := costRoot(t, seeds)
						for _, v := range values {
							x, err := seeds.NewTerm(root, name, v, NewOptions{})
							costMust(t, err)
							_, d, err := tr.Dup(x, p, DupOptions{NoSort: true, NoMeta: true})
							costMust(t, err)
							costAssert(t, len(d) == 0, "seed diagnostics", d)
						}
					} else {
						costFill(t, tr, p, name, values)
					}
					costAssert(t, p.kids.ht != nil && p.kids.first().inRB != cold, "wrong sort route", cold)
					if cold {
						costAssert(t, p.kids.first().Value() == values[0], "lost adverse order")
					}
					return costAction{dst: tr, call: func() error {
						_, err := tr.NewTerm(p, name, incoming, NewOptions{})
						return err
					}, check: func(t *testing.T, _ *costMeter) { costSorted(t, p, n+1, mode) }}
				})
			}
		}
		for _, grow := range []bool{true, false} {
			values := costValues(n, "")
			route, boundary, op := "remove", "v descending to 1", "Remove first until three remain"
			if grow {
				route, boundary, op = "insert", "first three descending v", "NewTerm v through n"
			}
			add("P-sort", route+"-"+strconv.Itoa(n), boundary, op, "", values, func(t *testing.T, s *yang.Schema) costAction {
				tr := NewTree(s)
				p := costRoot(t, tr)
				initial, want := n, 3
				if grow {
					initial, want = 3, n
				}
				costFill(t, tr, p, "v", values[:initial])
				costAssert(t, (p.kids.ht == nil) == grow, "initial table")
				return costAction{dst: tr, call: func() error {
					for _, v := range values[3:] {
						if grow {
							if _, err := tr.NewTerm(p, "v", v, NewOptions{}); err != nil {
								return err
							}
						} else if err := p.kids.first().Remove(); err != nil {
							return err
						}
					}
					return nil
				}, check: func(t *testing.T, _ *costMeter) { costSorted(t, p, want, "distinct") }}
			})
			// One run contributes one additional schema occurrence. The next
			// insert reaches 75%, or the next removal falls below 25%.
			count, peak, kind, call := n/4-1, n/2, "shrink", "Remove first"
			if grow {
				count = 3*n/4 - 2
				peak = count
				kind, call = "grow", "NewTerm(v,0)"
			}
			add("P-sort", kind+"-"+strconv.Itoa(n), fmt.Sprintf("v descending from %d, remove to %d", peak, count), call, "", costValues(peak, ""), costThreshold(peak, count, grow, false))
		}
	}
}

func costMutations(add costAdd) {
	add("R-single", "shrink", "v descending from 32, remove to 15", "Remove first", "", 15, costThreshold(32, 15, false, false))
	add("R-single", "residual", "v descending from 32, remove to 15", "Unlink first and retain", "", 15, costThreshold(32, 15, false, true))
	add("R-single", "retired-record", "r input a a2 v1 v2, output o, Dup v3 NoSort NoMeta, Remove o", "Remove v3", "", []string{"a", "a2", "1", "2", "o", "3"}, func(t *testing.T, s *yang.Schema) costAction {
		tr, seed := NewTree(s), NewTree(s)
		p, err := tr.NewInner(nil, "m:r", NewOptions{})
		costMust(t, err)
		q, err := seed.NewInner(nil, "m:r", NewOptions{})
		costMust(t, err)
		costFill(t, tr, p, "a", []string{"a"})
		costFill(t, tr, p, "a2", []string{"a2"})
		costFill(t, tr, p, "v", []string{"1", "2"})
		one := p.kids.At(2)
		o, err := tr.NewTerm(p, "o", "o", NewOptions{Output: true})
		costMust(t, err)
		v, err := seed.NewTerm(q, "v", "3", NewOptions{})
		costMust(t, err)
		x, d, err := tr.Dup(v, p, DupOptions{NoSort: true, NoMeta: true})
		costMust(t, err)
		costMust(t, o.Remove())
		costAssert(t, len(d) == 0 && slices.Equal(p.kids.records(x.schema), []*Node{one, x}), "missing residual record")
		return costAction{dst: tr, call: x.Remove, check: func(t *testing.T, _ *costMeter) {
			costAssert(t, slices.Equal(p.kids.records(x.schema), []*Node{one}) && x.treeOf() == nil, "retained removed record")
		}}
	})
	add("R-bulk", "shrink", "64 u descending", "TrimXPath(/m:c/u[.='1'])", "", 64, func(t *testing.T, s *yang.Schema) costAction {
		tr := NewTree(s)
		p := costRoot(t, tr)
		costFill(t, tr, p, "u", costValues(64, ""))
		keep := p.kids.At(63)
		var d []yang.Diagnostic
		return costAction{dst: tr, call: func() error { var err error; d, err = tr.TrimXPath("/m:c/u[.='1']", XPathOptions{}); return err },
			check: func(t *testing.T, m *costMeter) {
				costAssert(t, len(d) == 0 && p.kids.len() == 1 && p.kids.first() == keep && p.kids.ht != nil && m.totals().Trim > 0, "bulk trim", d)
			}}
	})
	for _, name := range []string{"u", "v", "one", "user"} {
		add("V-change", name, "four "+name+" ascending", "SetValue(9) first value or key", "", name, func(t *testing.T, s *yang.Schema) costAction {
			tr := NewTree(s)
			p := costRoot(t, tr)
			for _, v := range []string{"1", "2", "3", "4"} {
				if name == "u" || name == "v" {
					costFill(t, tr, p, name, []string{v})
				} else {
					_, err := tr.NewList(p, name, []string{v}, NewOptions{})
					costMust(t, err)
				}
			}
			first := p.kids.first()
			x := first
			if x.kids.len() != 0 {
				x = x.kids.first()
			}
			var changed bool
			return costAction{dst: tr, call: func() error {
				var err error
				changed, err = x.SetValue("9")
				return err
			}, check: func(t *testing.T, _ *costMeter) {
				idx := 0
				if name == "v" || name == "one" {
					idx = 3
				}
				costAssert(t, changed && x.Value() == "9" && p.kids.At(idx) == first, "value change position", name)
			}}
		})
	}
	for _, n := range []int{1, 64, 256} {
		values := costValues(n, "")
		add("M-narrow", strconv.Itoa(n), "same schema m:top user order, destination 0, distinct source 1..n descending", "Merge all misses", "", values, func(t *testing.T, s *yang.Schema) costAction {
			dst, src := NewTree(s), NewTree(s)
			costFill(t, dst, nil, "m:top", []string{"0"})
			costFill(t, src, nil, "m:top", values)
			return costAction{dst: dst, src: src, call: func() error { return dst.Merge(src) }, check: func(t *testing.T, m *costMeter) {
				costAssert(t, m.used == 2, "additional work counter on Merge", m.used)
				costAssert(t, dst.top.len() == n+1 && src.top.len() == n && dst.top.first().Value() == "0", "merge counts")
				for i, v := range values {
					a, b := dst.top.At(i+1), src.top.At(i)
					costAssert(t, a != b && a.Value() == v && b.Value() == v && a.treeOf() == dst && b.treeOf() == src, "merge ownership", i)
				}
			}}
		})
	}
}

func costJournals(add costAdd) {
	for _, n := range []int{7, 8, 9} {
		for _, rollback := range []bool{false, true} {
			variant, limit := "commit-", uint64(0)
			if rollback {
				// One below the destination peak (observed with hashTrace). The
				// source is already enrolled and the node log has reached n.
				variant = "rollback-"
				limit = map[int]uint64{7: 238, 8: 270, 9: 307}[n]
			}
			c := add("J-bound", variant+strconv.Itoa(n), "m:top source and existing destination", "Insert first (whole forest, savepoint, enroll)", "", n, func(t *testing.T, s *yang.Schema) costAction {
				dst, src := NewTree(s), NewTree(s)
				costFill(t, dst, nil, "m:top", []string{"0"})
				costFill(t, src, nil, "m:top", costValues(n-1, ""))
				first := src.top.first()
				dst.work.hashLimit = limit
				original := slices.Collect(src.Top())
				return costAction{dst: dst, src: src, call: func() error { return dst.Insert(nil, first) }, check: func(t *testing.T, m *costMeter) {
					wantCap := 8
					if n > 8 {
						wantCap = 24
					}
					costAssert(t, m.nodes == n && m.capacity == wantCap && m.levels > 0 && m.lent > 0, "journal boundary", n, m.nodes, m.capacity, m.levels, m.lent)
					if rollback {
						costAssert(t, m.restores > 0 && dst.top.len() == 1 && slices.Equal(original, slices.Collect(src.Top())), "nested rollback")
					} else {
						costAssert(t, src.top.len() == 0 && dst.top.len() == n, "nested commit")
					}
				}}
			})
			if rollback {
				c.Expected = "rollback"
				c.Limit = limit
			}
		}
	}
	for _, narrow := range []bool{false, true} {
		row, call := "J-whole", "Merge c with u 80..65"
		if narrow {
			row, call = "J-narrow", "NewPath(/m:c/one[k='9']/x,7)"
		}
		for _, rollback := range []bool{false, true} {
			variant := "commit"
			if rollback {
				variant = "rollback"
			}
			limit := uint64(0)
			if rollback {
				limit = 1000
				if narrow {
					limit = 140
				}
			}
			c := add(row, variant, "c with u 64..1, cold journal", call, "", limit, func(t *testing.T, s *yang.Schema) costAction {
				tr := NewTree(s)
				p := costRoot(t, tr)
				costFill(t, tr, p, "u", costValues(64, ""))
				var src *Tree
				if !narrow {
					src = NewTree(s)
					costFill(t, src, costRoot(t, src), "u", costValues(80, "")[:16])
				}
				tr.work.hashLimit = limit
				before := slices.Collect(p.Children())
				return costAction{dst: tr, src: src, call: func() error {
					if narrow {
						_, err := tr.NewPath("/m:c/one[k='9']/x", "7", NewPathOptions{})
						return err
					}
					return tr.Merge(src)
				}, check: func(t *testing.T, m *costMeter) {
					costAssert(t, (narrow && m.undo > 0 || !narrow && m.whole > 0) && m.totals().Journal > 0, "empty log", row, variant, m.undo, m.whole, m.totals())
					if rollback {
						costAssert(t, m.restores > 0 && slices.Equal(before, slices.Collect(p.Children())), "rollback lost children")
						return
					}
					want := 80
					if narrow {
						want = 65
					}
					costAssert(t, p.kids.len() == want, "commit", p.kids.len())
				}}
			})
			c.Limit = limit
			if rollback {
				c.Expected = "rollback"
			}
		}
	}
}

func costLookups(add costAdd) {
	for _, kind := range []string{"leaf-list", "one", "four", "null", "failure"} {
		for _, hit := range []bool{false, true} {
			if hit && (kind == "null" || kind == "failure") {
				continue
			}
			row, variant, setup := "F-list", kind+"-miss", "c with four "+kind
			value := "9"
			if hit {
				variant = kind + "-hit"
				value = "2"
			}
			path := "/m:c/" + kind + "[k='" + value + "']"
			switch kind {
			case "four":
				path = "/m:c/four[a='" + value + "'][b='2'][c='3'][d='4']"
			case "leaf-list":
				row = "F-ll"
				path = "/m:c/u[.='" + value + "']"
			case "null":
				row = "F-edge"
				path = "/m:c/u[.='1']"
				setup = "empty Tree"
			case "failure":
				row = "F-edge"
				setup = "c with four u, invalid canonical instance-identifier on key re-store"
				path = `/m:c/ref[id="/m:lp[p='2001:0db8::/64']"]`
			}
			c := add(row, variant, setup, "Find "+path, "", path, func(t *testing.T, s *yang.Schema) costAction {
				tr := NewTree(s)
				var want, got *Node
				if kind != "null" {
					p := costRoot(t, tr)
					for _, v := range []string{"1", "2", "3", "4"} {
						var x *Node
						var err error
						switch kind {
						case "four":
							x, err = tr.NewList(p, "four", []string{v, "2", "3", "4"}, NewOptions{})
						case "one":
							x, err = tr.NewList(p, "one", []string{v}, NewOptions{})
						default:
							x, err = tr.NewTerm(p, "u", v, NewOptions{})
						}
						costMust(t, err)
						if v == value {
							want = x
						}
					}
					costAssert(t, p.kids.ht != nil, "missing lookup table")
				}
				return costAction{dst: tr, call: func() error {
					var err error
					got, err = tr.Find(path)
					return err
				}, check: func(t *testing.T, m *costMeter) {
					costAssert(t, got == want && (got != nil) == hit, "wrong lookup", path)
					if kind == "one" || kind == "four" || kind == "failure" {
						costAssert(t, m.used >= 2 && m.books[1].Probe && m.books[1].Targets == 1, "did not construct typed target", path)
					}
					if kind == "null" {
						costAssert(t, m.used == 1, "unexpected private probe")
					}
				}}
			})
			if kind == "failure" {
				c.Expected = "typed failure"
			}
		}
	}
}

func costCopies(add costAdd) {
	for _, kind := range []string{"recursive", "nonrecursive", "inherited-empty", "keys"} {
		for _, existing := range []bool{false, true} {
			if kind == "keys" && !existing {
				continue
			}
			call, mode, owner := "NewTree Dup", "independent", freshCostTree
			if existing {
				call, mode, owner = "Dup", "existing", ""
			}
			recursive := kind == "recursive" || kind == "inherited-empty"
			if recursive {
				call += " Recursive"
			}
			if kind == "keys" {
				call += " four under c"
			}
			add("D-copy", mode+"-"+kind, "source "+kind+" and "+mode+" destination", call, owner, kind, func(t *testing.T, s *yang.Schema) costAction {
				src := NewTree(s)
				root := costRoot(t, src)
				var dst *Tree
				var parent, got *Node
				if existing {
					dst = NewTree(s)
				}
				switch kind {
				case "keys":
					var err error
					root, err = src.NewList(root, "four", []string{"1", "2", "3", "4"}, NewOptions{})
					costMust(t, err)
					parent = costRoot(t, dst)
				default:
					costFill(t, src, root, "u", costValues(16, ""))
					keep := 8
					if kind == "inherited-empty" {
						keep = 0
					}
					for root.kids.len() > keep {
						costMust(t, root.kids.first().Remove())
					}
				}
				costAssert(t, root.kids.ht != nil, "missing source table")
				var d []yang.Diagnostic
				return costAction{src: src, dst: dst, call: func() error {
					if !existing {
						dst = NewTree(s)
					}
					var err error
					got, d, err = dst.Dup(root, parent, DupOptions{Recursive: recursive})
					return err
				}, check: func(t *testing.T, _ *costMeter) {
					want := root.kids.len()
					if kind == "nonrecursive" {
						want = 0
					}
					costAssert(t, len(d) == 0 && got != nil && got != root && got.treeOf() == dst && got.kids.len() == want &&
						(got.kids.ht != nil) == (recursive || kind == "keys"), "copy state", kind, d)
				}}
			})
		}
	}
}

func costXML(add costAdd) {
	const xmlEmpty = `<z:x xmlns:z="urn:other">plain</z:x>`
	const xmlMany = `<x xmlns="urn:other" xmlns:a="urn:m" xmlns:b="urn:m" xmlns:c="urn:m" xmlns:d="urn:m" xmlns:e="urn:m" xmlns:f="urn:m" xmlns:g="urn:m" xmlns:h="urn:m" xmlns:i="urn:m">a:x b:x c:x d:x e:x f:x g:x h:x i:x</x>`
	for _, kind := range []string{"nil", "empty", "many"} {
		doc := xmlMany
		if kind == "empty" {
			doc = xmlEmpty
		} else if kind == "nil" {
			doc = "plain"
		}
		for _, op := range []string{"parse", "dup", "equal", "trie"} {
			if op == "parse" && kind == "nil" || (op == "equal" || op == "trie") && kind != "many" {
				continue
			}
			row, setup, call, owner := "D-copy", "source opaque XML "+kind, "NewTree Dup", freshCostTree
			if op == "parse" {
				setup, call = "XML reader", "Parse XML ParseOnly Opaque"
			}
			if kind == "many" {
				row = "P-prefix"
			}
			if op == "equal" || op == "trie" {
				setup, call, owner = "two cold XML snapshots", "Equal XML", ""
			}
			c := add(row, op+"-"+kind, setup, call, owner, doc, func(t *testing.T, s *yang.Schema) costAction {
				opts := ParseOptions{ParseOnly: true, Unknown: Opaque}
				r := strings.NewReader(doc)
				var dst, src *Tree
				var got *Node
				var d []yang.Diagnostic
				var eq bool
				if op != "parse" {
					var err error
					if kind == "nil" {
						src = NewTree(s)
						_, err = src.NewOpaque(nil, "x", doc, OpaqueOptions{Format: FormatXML, Namespace: "urn:other"})
					} else {
						src, d, err = Parse(context.Background(), strings.NewReader(doc), FormatXML, s, opts)
					}
					costMust(t, err)
					costAssert(t, len(d) == 0, "XML setup", d)
					costPrefix(t, src.top.first(), kind)
					if op != "dup" {
						dst, d, err = Parse(context.Background(), r, FormatXML, s, opts)
						costMust(t, err)
						costAssert(t, len(d) == 0, "XML peer", d)
					}
				}
				return costAction{dst: dst, src: src, call: func() error {
					var err error
					switch op {
					case "parse":
						dst, d, err = Parse(context.Background(), r, FormatXML, s, opts)
					case "dup":
						dst = NewTree(s)
						got, d, err = dst.Dup(src.top.first(), nil, DupOptions{})
					default:
						eq = dst.top.first().Equal(src.top.first(), CompareOptions{})
					}
					return err
				}, check: func(t *testing.T, m *costMeter) {
					costAssert(t, len(d) == 0 && dst.top.len() == 1, "XML result", d)
					costPrefix(t, dst.top.first(), kind)
					if op == "dup" {
						costAssert(t, got == dst.top.first() && got != src.top.first(), "XML copy")
					}
					if op == "equal" || op == "trie" {
						costAssert(t, eq && m.totals().Visits > 0, "XML comparison")
					}
				}}
			})
			if op == "trie" {
				c.Accelerator = "trie requested, unavailable on legacy route"
			}
		}
	}
}

func costResults(add costAdd) {
	for _, op := range []string{"parse", "newpath", "dup", "discard-tree", "empty", "partial"} {
		row, setup, call, owner := "X-discard", "empty destination", "NewPath(/m:c/one[k='1']/x,bad)", ""
		const doc = `<c xmlns="urn:m"><u>1</u><u>bad</u></c>`
		switch op {
		case "parse":
			setup, call = "XML reader", "Parse XML ParseOnly"
		case "dup":
			setup, call = "source c with 16 u and empty destination", "Dup Recursive, hash budget refusal"
		case "discard-tree":
			setup, call = "source c with 16 u", "NewTree Dup Recursive, hash budget refusal, discard Tree"
		case "empty":
			row, call = "X-empty", "ValidateDiff Present"
		case "partial":
			row, setup, call, owner = "X-partial", "partial container", "ValidateDiff Present", "one surviving partial diff"
		}
		var input any
		switch op {
		case "parse":
			input = doc
		case "dup", "discard-tree":
			input = costValues(16, "")
		}
		c := add(row, op, setup, call, owner, input, func(t *testing.T, s *yang.Schema) costAction {
			var tr, src, result *Tree
			var node *Node
			var d []yang.Diagnostic
			r := strings.NewReader(doc)
			if op != "parse" && op != "discard-tree" {
				tr = NewTree(s)
			}
			if op == "dup" || op == "discard-tree" {
				src = NewTree(s)
				costFill(t, src, costRoot(t, src), "u", costValues(16, ""))
				if tr != nil {
					tr.work.hashLimit = 10
				}
			}
			if op == "partial" {
				_, err := tr.NewInner(nil, "m:partial", NewOptions{})
				costMust(t, err)
			}
			return costAction{dst: tr, src: src, call: func() error {
				var err error
				switch op {
				case "parse":
					result, d, err = Parse(context.Background(), r, FormatXML, s, ParseOptions{ParseOnly: true})
				case "newpath":
					node, err = tr.NewPath("/m:c/one[k='1']/x", "bad", NewPathOptions{})
				case "dup", "discard-tree":
					if op == "discard-tree" {
						tr = NewTree(s)
						tr.work.hashLimit = 10
					}
					node, d, err = tr.Dup(src.top.first(), nil, DupOptions{Recursive: true})
					if op == "discard-tree" {
						tr = nil
					}
				default:
					result, d, err = tr.ValidateDiff(context.Background(), ValidateOptions{Present: true})
				}
				return err
			}, check: func(t *testing.T, _ *costMeter) {
				if op == "partial" {
					costAssert(t, result != nil && result != tr && len(d) > 0, "partial diff", d)
					for _, tree := range []*Tree{tr, result} {
						leaf, err := tree.Find("/m:partial/d")
						costMust(t, err)
						costAssert(t, leaf != nil && leaf.Value() == "created", "missing default", d)
					}
					return
				}
				costAssert(t, result == nil && node == nil && (tr == nil || tr.top.len() == 0) &&
					(op == "parse") == (len(d) > 0), "discard leaked result or unexpected diagnostics", op, d)
			}}
		})
		if op != "empty" {
			c.Expected = "discarded error"
		}
		if op == "partial" {
			c.Expected = "retained error"
		}
		if op == "dup" || op == "discard-tree" {
			c.Limit = 10
			c.Expected = "rollback"
		}
	}
}

func costSorted(t *testing.T, p *Node, count int, mode string) {
	costAssert(t, p.kids.ht != nil && p.kids.len() == count && p.kids.first().inRB, "sort population", count)
	prev := -1
	for x := range p.Children() {
		if mode == "collision" {
			costAssert(t, x.hash == 0x9741a396, "wrong collision", x.Value(), x.hash)
			continue
		}
		v, err := strconv.Atoi(x.Value())
		costMust(t, err)
		costAssert(t, v >= prev, "unsorted", prev, v)
		prev = v
	}
}

func costThreshold(peak, count int, grow, retain bool) func(*testing.T, *yang.Schema) costAction {
	return func(t *testing.T, s *yang.Schema) costAction {
		tr := NewTree(s)
		p := costRoot(t, tr)
		costFill(t, tr, p, "v", costValues(peak, ""))
		for p.kids.len() > count {
			costMust(t, p.kids.first().Remove())
		}
		first := p.kids.first()
		costAssert(t, p.kids.ht != nil && first.inRB, "missing table or RB root")
		return costAction{dst: tr, call: func() error {
			if grow {
				_, err := tr.NewTerm(p, "v", "0", NewOptions{})
				return err
			}
			if retain {
				return first.Unlink()
			}
			return first.Remove()
		}, check: func(t *testing.T, _ *costMeter) {
			want := count - 1
			if grow {
				want = count + 1
			} else {
				costAssert(t, first.Parent() == nil && first.treeOf() == nil, "still linked")
			}
			costSorted(t, p, want, "distinct")
		}}
	}
}

func costPrefix(t *testing.T, x *Node, kind string) {
	costAssert(t, x != nil && x.opaq != nil, "not opaque")
	if kind == "nil" {
		costAssert(t, x.opaq.Prefixes == nil, "expected nil prefix")
		return
	}
	ns, ok := x.opaq.Prefixes.(types.XMLNamespaces)
	costAssert(t, ok && ns.NS != nil && len(ns.NS) == len(ns.Order) && (kind == "empty" && len(ns.NS) == 0 || kind == "many" && len(ns.NS) > 8), "wrong XML snapshot", ns.Order)
}
