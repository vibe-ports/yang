// SPDX-License-Identifier: BSD-3-Clause

//go:build costgate

package data

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/vibe-ports/yang/internal/opidx"
	"io"
	"os"
	"reflect"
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
	Domain                                    int
	Role                                      string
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
	preflight, cleanups, elements, endVisits, unwindVisits int
	closedHash                                             [costMaxDomains]uint64
	owners                                                 [costMaxDomains]*workCounter
	books                                                  [costMaxDomains]costLedger
	used                                                   int
	phases                                                 bool
	start                                                  costTotals
	open, end                                              costTotals
	opened, closed, restores                               int
	levels, lent                                           int
	nodes, capacity                                        int
	undo, whole                                            int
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
	if w == nil {
		panic("unattributed observation")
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
	m.books[i].Domain = i + 1
	m.books[i].Role = "created"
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
		// Commit purges the index. Rollback replays the same entries plus
		// whole images, field undo records and saved placements.
		m.endVisits = j.index.Len() + len(j.lent) + len(j.bound) + len(j.unboundSets)
		m.unwindVisits = m.whole + m.undo + len(j.placed)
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

// Identify a lookup counter even when construction fails before any debit.
func costProbe(w *workCounter) {
	b := costAccount(w)
	b.Role, b.Probe = "probe", true
}

func costPreflight(w *workCounter) {
	costExtra(w, 1)
	if m := costActive; m != nil {
		m.preflight++
	}
}

func costElement(w *workCounter) {
	costExtra(w, 1)
	if m := costActive; m != nil {
		m.elements++
	}
}

func costCleanup(first *Node, err error) {
	if m := costActive; m != nil && err == nil && first != nil && first.treeOf() == nil && first.Name() == "c" && first.kids.len() == 1 && first.kids.first().Name() == "one" && first.kids.first().kids.len() == 1 && first.kids.first().kids.first().Value() == "1" {
		m.cleanups++
	}
}

func costIndexPayments(t *testing.T) {
	// Exercise the defensive fallback in isolation. Restore the test guard before measuring.
	guard := unpaidReadPanics
	unpaidReadPanics = false
	defer func() { unpaidReadPanics = guard }()
	for _, prepaid := range []bool{false, true} {
		for _, rollback := range []bool{false, true} {
			tr, payer := newTree(nil), newTree(nil)
			var m costMeter
			costActive = &m
			j := beginHashTransaction(tr)
			owner := siblings{work: &payer.work}
			b := &orderBinding{owner: &owner, state: j}
			done := payer.work.beginHashWork()
			if prepaid {
				nested, err := payer.work.prepay(9, false)
				costMust(t, err)
				costAssert(t, !nested, "nested credit")
			}
			count := 0
			cells := map[int]*int{}
			opidx.AddInt(b, &count, 1)
			opidx.SetCell(b, cells, 0, &count)
			costAssert(t, j.index.Len() == 2, "missing index entries")
			if prepaid {
				payer.work.closeCredit(false)
			}
			done()
			var err error
			if rollback {
				err = yang.ErrBudget
			}
			restored := j.end(&err)
			costAssert(t, restored == rollback && (rollback && errors.Is(err, yang.ErrBudget) && count == 0 && len(cells) == 0 ||
				!rollback && err == nil && count == 1 && cells[0] == &count), "index recovery", err)
			ownerBook, transaction := costAccount(&payer.work), costAccount(&tr.work)
			if prepaid {
				costAssert(t, ownerBook.Journal == 5 && ownerBook.Consumed == 5 && ownerBook.Refund == 4 && transaction.Journal == 1, "prepaid journal", ownerBook, transaction)
			} else {
				costAssert(t, ownerBook.Journal == 0 && transaction.Journal == 6, "fallback journal", ownerBook, transaction)
			}
			costAssert(t, m.totals().Visits == 2, "index recovery visits", m.totals())
		}
	}
	var m costMeter
	costActive = &m
	tr := newTree(nil)
	tr.work.hashLimit = 1
	j := beginHashTransaction(tr)
	b := &orderBinding{state: j}
	count := 0
	opidx.AddInt(b, &count, 1)
	var err error
	restored := j.end(&err)
	costAssert(t, restored && errors.Is(err, yang.ErrBudget) && count == 0 && m.totals().Journal == 1, "refused journal entry", err, m.totals())
}

type costShortWriter struct{ err error }

func (w costShortWriter) Write(data []byte) (int, error) { return len(data) - 1, w.err }

func costWrite(w io.Writer, report []byte) error {
	n, err := fmt.Fprintf(w, "G3 %s\n", report)
	if err != nil {
		return err
	}
	if n != len(report)+4 {
		return io.ErrShortWrite
	}
	return nil
}

// These cases have exactly one diagnostic. Comparing the complete value
// also pins empty paths, app-tags and the absence of warnings.
func costDiagnostic(id string) (string, yang.Diagnostic) {
	d := yang.Diagnostic{Err: "LY_EVALID", Code: "LYVE_DATA"}
	switch id {
	case "F-edge/failure-miss":
		d.SchemaPath = "/m:c/ref/id"
		d.Msg = `Invalid instance-identifier "/m:lp[p='2001:db8::/64']" value - semantic error: Unsatisfied pattern - "2001:db8::/64" does not match ".*0db8.*".`
		return "typed failure", d
	case "X-discard/parse":
		d.DataPath, d.Line, d.Msg = "/m:c/u", 1, `Invalid type uint32 value "bad".`
		return "discarded error", d
	case "X-discard/newpath":
		d.DataPath, d.Msg = "/m:c/one[k='1']/x", `Invalid type uint32 value "bad".`
		return "discarded error", d
	case "X-partial/partial":
		d.DataPath, d.Msg = "/m:partial", `Mandatory node "r" instance does not exist.`
		return "retained error", d
	default:
		return "", yang.Diagnostic{}
	}
}

// Bind actual ordered inputs, including zero-length but allocated tables,
// to the manifest. Pointer identities belong only in the local state check.
func costOperand(tr *Tree) []any {
	if tr == nil {
		return nil
	}
	out := []any{tr.top.ht != nil, tr.work.hashLimit}
	for r := range tr.Top() {
		for n := range r.All() {
			out = append(out, []any{n.Name(), n.Value(), n.flags, n.hash, n.kids.len(), n.kids.ht != nil, n.inRB})
		}
	}
	return out
}

func costState(tr *Tree) func(*testing.T) {
	snapshot := snapshotHashBudgetTree(tr)
	shape := costDigest(costOperand(tr))
	return func(t *testing.T) {
		costAssert(t, shape == costDigest(costOperand(tr)) && reflect.DeepEqual(snapshot, snapshotHashBudgetTree(tr)), "input or rollback state changed")
	}
}

func costTree(t *testing.T, tr *Tree) {
	costAssert(t, tr != nil && tr.top.ht == nil, "invalid top")
	s4Check(t, "cost", []*Tree{tr})
	for root := range tr.Top() {
		costAssert(t, root.parent == nil && root.tree == tr, "wrong top owner")
		for p := range root.All() {
			for n := range p.Children() {
				costAssert(t, n.parent == p && n.treeOf() == tr, "invalid parent", n.Name())
				if p.kids.ht != nil && n.schema != nil {
					costAssert(t, n.hashed && p.kids.exactByNode[n] != nil && n.hkey.hash == n.hash, "missing indexed child", n.Name())
				}
			}
		}
	}
}

func costSequence(t *testing.T, nodes []*Node, name string, values []string) {
	costAssert(t, len(nodes) == len(values), "sequence length", name, len(nodes), len(values))
	for i, x := range nodes {
		costAssert(t, x != nil && x.Name() == name && x.Value() == values[i] && x.kids.len() == 0, "unexpected term", name, i, values[i], x)
	}
}

func costMembers(t *testing.T, p *Node, nodes []*Node, values []string) {
	seen := make(map[*Node]bool, len(nodes))
	for i, x := range nodes {
		costAssert(t, x != nil && !seen[x] && x.parent == p && x.Value() == values[i], "wrong public node", i)
		seen[x] = true
	}
	costAssert(t, len(seen) == p.kids.len(), "missing public nodes")
	for x := range p.Children() {
		costAssert(t, seen[x], "substituted node")
	}
}

func TestNativeRegistrationCostAccounting(t *testing.T) {
	if !costInstrumented {
		t.Fatal("missing cost overlay: run native_registration/cost.py")
	}
	defer func() { costActive = nil }()
	costIndexPayments(t)
	costAssert(t, errors.Is(costWrite(costShortWriter{}, nil), io.ErrShortWrite) && errors.Is(costWrite(costShortWriter{io.ErrClosedPipe}, nil), io.ErrClosedPipe), "report write failure lost")
	var w workCounter
	var meter costMeter
	costActive = &meter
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
	input                    any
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

func costBatch(t *testing.T, s *yang.Schema, c *costCase, n int) costSample {
	var a [costN]costAction
	var meters [costN]costMeter
	var results [costN]error
	var preserved [costN][]func(*testing.T)
	phase := c.Row == "J-whole" || c.Row == "J-narrow"
	for i := range n {
		a[i] = c.prepare(t, s)
		dst, src := a[i].dst, a[i].src
		digest := costDigest([]any{c.ID, c.Setup, c.Call, c.input, c.Limit, costOperand(dst), costOperand(src)})
		if c.InputSHA256 == "" {
			c.InputSHA256 = digest
		}
		costAssert(t, c.InputSHA256 == digest, "variable operands")
		if dst != nil && (c.Expected == "rollback" || strings.HasPrefix(c.Row, "F-") || c.Row == "P-prefix" || c.Row == "X-empty") {
			preserved[i] = append(preserved[i], costState(dst))
		}
		if src != nil && c.Row != "C-life" && (c.Row != "J-bound" || c.Expected == "rollback") {
			preserved[i] = append(preserved[i], costState(src))
		}
		meters[i].phases = phase
		costActive = &meters[i]
		for j, tr := range []*Tree{dst, src} {
			if tr != nil {
				tr.work.visits = true
				tr.work.Store(0)
				costAccount(&tr.work).Role = [2]string{"destination", "source"}[j]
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
			costAssert(t, errors.Is(err, yang.ErrBudget) && c.Limit > 0 && err.Error() == fmt.Sprintf("%s: more than %d stored-hash work units", yang.ErrBudget, c.Limit) && m.restores > 0, "want stored hash rollback", err, m.restores)
		case "typed failure", "discarded error", "retained error":
			outcome, d := costDiagnostic(c.ID)
			var ve *ValidationError
			costAssert(t, outcome == c.Expected && errors.As(err, &ve) && ve.RC() == d.Err && slices.Equal(ve.Diags, []yang.Diagnostic{d}), "wrong failure", err)
		default:
			t.Fatal("unknown expected result", c.Expected)
		}
		if phase {
			costAssert(t, m.opened == 1 && m.closed == 1 && m.end.Visits > 0, "missing journal phase", m.opened, m.closed)
			sample.Open.add(m.open)
			sample.End.add(m.end)
			want := m.endVisits
			if c.Expected == "rollback" {
				want += m.unwindVisits
			}
			costAssert(t, m.end.Visits == int64(want), "journal recovery traversal", m.end.Visits, want)
			if c.Expected == "rollback" {
				costAssert(t, m.end.TotalAlloc == 0 && m.end.Mallocs == 0 && m.end.HashUsed == 0 && m.end.Visits > 0, "rollback costs", m.end)
			}
		}
		for j, w := range m.owners[:m.used] {
			b := m.books[j]
			costAssert(t, !w.prepaid && w.hashDepth == 0 && w.journal == nil && w.Load()+b.ExtraVisits == b.Visits &&
				m.closedHash[j] == b.HashUsed && b.ExtraVisits >= 0 && b.ExtraVisits <= b.Visits && b.Refund <= b.Prepaid && b.ReadCredit <= b.Prepaid-b.Refund &&
				b.Consumed <= b.Prepaid-b.Refund && b.Prepaid-b.Refund-b.Consumed <= b.ReadCredit && b.Prepaid-b.Refund <= b.HashUsed &&
				b.Journal <= b.HashUsed && b.Domain == j+1 && b.Probe == (b.Role == "probe") && (b.Probe || b.Targets == 0), "unbalanced work", b, w.Load(), m.closedHash[j])
		}
		sample.Total.add(m.totals())
		if i == 0 {
			sample.domains = slices.Clone(m.books[:m.used])
		} else {
			costAssert(t, slices.Equal(sample.domains, m.books[:m.used]), "variable per-call ledgers")
		}
		// Drop all probe references before weak lifetime checks.
		clear(m.owners[:])
		for _, check := range preserved[i] {
			check(t)
		}
		if a[i].dst != nil {
			costTree(t, a[i].dst)
		}
		if c.Row == "C-life" {
			a[i].src = nil
		}
		if a[i].src != nil {
			costTree(t, a[i].src)
		}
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
	for i := range cases {
		c := &cases[i]
		costAssert(t, !seen[c.ID] && c.ID != "" && c.S >= 0 && c.S <= 1, "bad scenario", c.ID)
		seen[c.ID] = true
		t.Run(c.ID, func(t *testing.T) {
			costBatch(t, schema, c, 1) // warm shared schema caches only, using fresh operations
			row := costResult{costCase: *c}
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
	costMust(t, costWrite(os.Stdout, report))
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
		c.input = input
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
	reuse := []string{"4", "3", "2", "1", "5"}
	add("C-table", "reuse-empty", "c with four u, all removed", "NewTerm(u,5)", "", reuse, func(t *testing.T, s *yang.Schema) costAction {
		tr := NewTree(s)
		p := costRoot(t, tr)
		costFill(t, tr, p, "u", reuse[:4])
		for p.kids.len() > 0 {
			costMust(t, p.kids.first().Remove())
		}
		costAssert(t, p.kids.ht != nil, "missing present-empty table")
		var added *Node
		return costAction{dst: tr, call: func() error { var err error; added, err = tr.NewTerm(p, "u", reuse[4], NewOptions{}); return err }, check: func(t *testing.T, _ *costMeter) {
			costAssert(t, tr.top.first() == p && tr.top.len() == 1 && p.kids.first() == added && p.kids.len() == 1 && p.kids.ht != nil && p.kids.first().Value() == "5", "lost table on reuse")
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
					costTree(t, tr)
					if p == nil {
						costSequence(t, tr.top.nodes(), "top", values)
						costAssert(t, slices.Equal(tr.top.nodes(), nodes[:n]), "top results")
					} else {
						costAssert(t, tr.top.len() == 1 && tr.top.first() == p && p.Name() == "c", "root")
						if kind != "present-empty" {
							costSequence(t, p.kids.nodes(), "u", values)
							costAssert(t, slices.Equal(p.kids.nodes(), nodes[:n]), "constructed results")
						} else {
							for i, x := range nodes[:n] {
								costAssert(t, x != nil && x.Value() == values[i] && x.parent == nil && x.treeOf() == nil, "removed child")
							}
						}
					}
					if p == nil {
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
		values := []string{"1"}
		if kind == "subtree" {
			values = costValues(4, "")
		}
		add(row, kind, setup, call, owner, values, func(t *testing.T, s *yang.Schema) costAction {
			var src, dst *Tree
			var p, x *Node
			var ref weak.Pointer[Tree]
			var child *Node
			var children []*Node
			if move {
				dst, src = NewTree(s), NewTree(s)
				if kind == "subtree" {
					x = costRoot(t, src)
					costFill(t, src, x, "u", values)
				} else {
					var err error
					x, err = src.NewTerm(nil, "m:top", values[0], NewOptions{})
					costMust(t, err)
				}
				ref = weak.Make(src)
				children = slices.Collect(x.Children())
			} else if kind == "pending" {
				dst = NewTree(s)
				p = costRoot(t, dst)
			}
			return costAction{dst: dst, src: src, call: func() error {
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
						child, err = dst.NewTerm(x, "u", values[0], NewOptions{})
					}
				case "pending":
					x, err = dst.NewTerm(p, "u", values[0], NewOptions{})
				default:
					x, err = dst.NewTerm(nil, "m:top", values[0], NewOptions{})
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
					costAssert(t, x.Name() == "c" && x.kids.first() == child && child.parent == x && child.treeOf() == nil, "detached parent")
					costSequence(t, x.kids.nodes(), "u", values)
				} else if kind == "subtree" {
					costAssert(t, x.Name() == "c" && x.kids.ht != nil && slices.Equal(children, x.kids.nodes()), "moved descendants")
					costSequence(t, children, "u", []string{"4", "3", "2", "1"})
				} else if kind == "pending" {
					costAssert(t, p.kids.first() == x && dst.top.first() == p && dst.top.len() == 1, "pending")
					costSequence(t, p.kids.nodes(), "u", values)
				} else {
					costSequence(t, []*Node{x}, "top", values)
				}
				if move {
					costAssert(t, dst.top.first() == x && dst.top.len() == 1, "moved root")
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
				nodes := make([]*Node, n)
				var tr *Tree
				var p *Node
				return costAction{call: func() error {
					tr = NewTree(s)
					var err error
					p, err = tr.NewInner(nil, "m:c", NewOptions{})
					if err != nil {
						return err
					}
					for i, v := range values {
						if nodes[i], err = tr.NewTerm(p, name, v, NewOptions{}); err != nil {
							return err
						}
					}
					return nil
				}, check: func(t *testing.T, _ *costMeter) {
					costTree(t, tr)
					costMembers(t, p, nodes, values)
					costSorted(t, p, n, mode, false)
					runtime.KeepAlive(tr)
				}}
			})
			for _, cold := range []bool{true, false} {
				setup, kind := "NewTerm "+order+" with retained RB", "retained"
				if cold {
					setup, kind = "Dup each "+order+" NoSort NoMeta without RB", "cold"
				}
				add("P-sort", kind+"-"+suffix, setup, "NewTerm("+name+","+incoming+")", "", []any{cold, name, values, incoming}, func(t *testing.T, s *yang.Schema) costAction {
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
					initial := p.kids.nodes()
					wants := slices.Clone(values)
					if cold {
						costSequence(t, initial, name, values)
					} else {
						costSorted(t, p, n, mode, false)
						for i, x := range initial {
							wants[i] = x.Value()
						}
					}
					var added *Node
					return costAction{dst: tr, call: func() error {
						var err error
						added, err = tr.NewTerm(p, name, incoming, NewOptions{})
						return err
					}, check: func(t *testing.T, _ *costMeter) {
						costMembers(t, p, append(initial, added), append(wants, incoming))
						costSorted(t, p, n, mode, true)
					}}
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
				initial := n
				if grow {
					initial = 3
				}
				costFill(t, tr, p, "v", values[:initial])
				costAssert(t, (p.kids.ht == nil) == grow, "initial table")
				before := p.kids.nodes()
				made := make([]*Node, n)
				for i, x := range before {
					made[len(before)-1-i] = x
				}
				return costAction{dst: tr, call: func() error {
					for i, v := range values[3:] {
						if grow {
							var err error
							if made[i+3], err = tr.NewTerm(p, "v", v, NewOptions{}); err != nil {
								return err
							}
						} else if err := p.kids.first().Remove(); err != nil {
							return err
						}
					}
					return nil
				}, check: func(t *testing.T, _ *costMeter) {
					if grow {
						costMembers(t, p, made, values)
						costSorted(t, p, n, "distinct", false)
					} else {
						costRemaining(t, p, before, values[:3])
					}
				}}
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
			costAssert(t, p.kids.ht != nil && p.kids.len() == 4 && p.kids.At(2) == one, "retired survivors")
			costSequence(t, p.kids.nodes()[:1], "a", []string{"a"})
			costSequence(t, p.kids.nodes()[1:2], "a2", []string{"a2"})
			costSequence(t, p.kids.nodes()[2:], "v", []string{"1", "2"})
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
				costAssert(t, len(d) == 0 && p.kids.len() == 1 && p.kids.first() == keep && keep.Value() == "1" && p.kids.ht != nil && m.totals().Trim > 0, "bulk trim", d)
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
			expected := p.kids.nodes()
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
				want := []string{"9", "2", "3", "4"}
				if idx == 3 {
					expected = append(expected[1:], first)
					want = append(want[1:], want[0])
				}
				costAssert(t, p.kids.ht != nil && slices.Equal(expected, p.kids.nodes()), "changed sequence")
				for i, node := range expected {
					costAssert(t, node.Name() == name, "changed kind")
					if name == "one" || name == "user" {
						costAssert(t, node.kids.len() == 1, "key count")
						node = node.kids.first()
					}
					costAssert(t, node.Value() == want[i], "wrong changed value")
				}
				costAssert(t, changed && x.Value() == "9" && p.kids.At(idx) == first, "value change position", name)
				checkFindAgainstLinear(t, tr)
			}}
		})
	}
	for _, n := range []int{1, 64, 256} {
		values := costValues(n, "")
		add("M-narrow", strconv.Itoa(n), "same schema m:top user order, destination 0, distinct source 1..n descending", "Merge all misses", "", values, func(t *testing.T, s *yang.Schema) costAction {
			dst, src := NewTree(s), NewTree(s)
			costFill(t, dst, nil, "m:top", []string{"0"})
			costFill(t, src, nil, "m:top", values)
			first := dst.top.first()
			return costAction{dst: dst, src: src, call: func() error { return dst.Merge(src) }, check: func(t *testing.T, m *costMeter) {
				costAssert(t, m.used == 2, "additional work counter on Merge", m.used)
				costSequence(t, dst.top.nodes(), "top", append([]string{"0"}, values...))
				costAssert(t, dst.top.first() == first && dst.top.len() == n+1 && src.top.len() == n && dst.top.first().Value() == "0", "merge counts")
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
				want := append([]*Node{dst.top.first()}, original...)
				return costAction{dst: dst, src: src, call: func() error { return dst.Insert(nil, first) }, check: func(t *testing.T, m *costMeter) {
					wantCap := 8
					if n > 8 {
						wantCap = 24
					}
					costAssert(t, m.nodes == n && m.capacity == wantCap && m.levels > 0 && m.lent > 0, "journal boundary", n, m.nodes, m.capacity, m.levels, m.lent)
					if rollback {
						costAssert(t, m.restores > 0 && dst.top.len() == 1 && slices.Equal(original, slices.Collect(src.Top())), "nested rollback")
					} else {
						costAssert(t, src.top.len() == 0 && slices.Equal(dst.top.nodes(), want), "nested commit")
						costSequence(t, want, "top", append([]string{"0"}, costValues(n-1, "")...))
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
			const path = "/m:c/one[k='9']/x"
			const value = "7"
			var args []string
			if narrow {
				args = []string{path, value}
			}
			c := add(row, variant, "c with u 64..1, cold journal", call, "", args, func(t *testing.T, s *yang.Schema) costAction {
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
				var made *Node
				return costAction{dst: tr, src: src, call: func() error {
					if narrow {
						var err error
						made, err = tr.NewPath(path, value, NewPathOptions{})
						return err
					}
					return tr.Merge(src)
				}, check: func(t *testing.T, m *costMeter) {
					costAssert(t, (narrow && m.undo > 0 || !narrow && m.whole > 0) && m.totals().Journal > 0, "empty log", row, variant, m.undo, m.whole, m.totals())
					if rollback {
						costAssert(t, made == nil && m.restores > 0 && slices.Equal(before, slices.Collect(p.Children())), "rollback lost children")
						return
					}
					costAssert(t, tr.top.len() == 1 && tr.top.first() == p && p.kids.ht != nil && p.kids.len() >= 64 && slices.Equal(before, p.kids.nodes()[:64]), "commit lost input")
					costSequence(t, before, "u", costValues(64, ""))
					if narrow {
						costAssert(t, p.kids.len() == 65 && made != nil && p.kids.At(64) == made && made.Name() == "one" && made.kids.len() == 2, "first created list")
						costSequence(t, made.kids.nodes()[:1], "k", []string{"9"})
						costSequence(t, made.kids.nodes()[1:], "x", []string{"7"})
					} else {
						costSequence(t, p.kids.nodes()[64:], "u", costValues(80, "")[:16])
					}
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
			options := DupOptions{Recursive: recursive}
			add("D-copy", mode+"-"+kind, "source "+kind+" and "+mode+" destination", call, owner, []any{kind, options}, func(t *testing.T, s *yang.Schema) costAction {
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
				want := root.kids.len()
				if kind == "nonrecursive" {
					want = 0
				}
				original := root.kids.nodes()
				name := root.Name()
				var d []yang.Diagnostic
				return costAction{src: src, dst: dst, call: func() error {
					if !existing {
						dst = NewTree(s)
					}
					var err error
					got, d, err = dst.Dup(root, parent, options)
					return err
				}, check: func(t *testing.T, _ *costMeter) {
					costTree(t, dst)
					costAssert(t, got != nil && got.Name() == name && got.parent == parent && dst.top.len() == 1 &&
						(parent == nil && dst.top.first() == got || parent != nil && dst.top.first() == parent && parent.kids.len() == 1 && parent.kids.first() == got), "wrong copy parent")
					costAssert(t, len(d) == 0 && got != nil && got != root && got.treeOf() == dst && got.kids.len() == want &&
						(got.kids.ht != nil) == (recursive || kind == "keys"), "copy state", kind, d)
					if kind == "keys" {
						costAssert(t, want == 4, "keys")
						for i, x := range got.kids.nodes() {
							costAssert(t, x.Name() == string("abcd"[i]) && x.Value() == strconv.Itoa(i+1), "key order")
						}
					} else if recursive && kind != "inherited-empty" {
						costSequence(t, got.kids.nodes(), "u", costValues(8, ""))
					}

					for i, x := range got.kids.nodes() {
						y := original[i]
						costAssert(t, x != y && x.schema == y.schema && x.Value() == y.Value() && x.kids.len() == 0, "copy content")
					}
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
			opts := ParseOptions{ParseOnly: true, Unknown: Opaque}
			c := add(row, op+"-"+kind, setup, call, owner, []any{doc, FormatXML, opts.ParseOnly, opts.Unknown}, func(t *testing.T, s *yang.Schema) costAction {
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
						costPrefix(t, dst.top.first(), kind)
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
					costAssert(t, len(d) == 0 && dst != nil && dst.top.len() == 1, "XML result", d)
					costTree(t, dst)
					costPrefix(t, dst.top.first(), kind)
					if op == "dup" {
						costAssert(t, got == dst.top.first() && got != src.top.first(), "XML copy")
					}
					if op == "equal" || op == "trie" {
						costAssert(t, eq && src.top.first().Equal(dst.top.first(), CompareOptions{}) && m.totals().Visits > 0, "XML comparison")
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
		const path = "/m:c/one[k='1']/x"
		const invalid = "bad"
		var input any
		switch op {
		case "parse":
			input = doc
		case "newpath":
			input = []string{path, invalid}
		case "dup", "discard-tree":
			input = costValues(16, "")
		}
		c := add(row, op, setup, call, owner, input, func(t *testing.T, s *yang.Schema) costAction {
			var tr, src, result *Tree
			var node, partial *Node
			var d []yang.Diagnostic
			r := strings.NewReader(doc)
			if op != "parse" && op != "discard-tree" {
				tr = NewTree(s)
			}
			if op == "dup" || op == "discard-tree" {
				src = NewTree(s)
				costFill(t, src, costRoot(t, src), "u", input.([]string))
				if tr != nil {
					tr.work.hashLimit = 10
				}
			}
			if op == "partial" {
				var err error
				partial, err = tr.NewInner(nil, "m:partial", NewOptions{})
				costMust(t, err)
			}
			return costAction{dst: tr, src: src, call: func() error {
				var err error
				switch op {
				case "parse":
					result, d, err = Parse(context.Background(), r, FormatXML, s, ParseOptions{ParseOnly: true})
				case "newpath":
					node, err = tr.NewPath(path, invalid, NewPathOptions{})
				case "dup", "discard-tree":
					if op == "discard-tree" {
						tr = NewTree(s)
						tr.work.hashLimit = 10
					}
					node, d, err = tr.Dup(src.top.first(), nil, DupOptions{Recursive: true})

				default:
					result, d, err = tr.ValidateDiff(context.Background(), ValidateOptions{Present: true})
				}
				return err
			}, check: func(t *testing.T, m *costMeter) {
				if op == "partial" || op == "parse" {
					_, diag := costDiagnostic(row + "/" + op)
					costAssert(t, slices.Equal(d, []yang.Diagnostic{diag}), "diagnostic mismatch", d)
				}
				if op == "parse" {
					costAssert(t, m.elements == 3, "expected late XML failure", m.elements)
				}
				if op == "newpath" {
					costAssert(t, m.cleanups == 1 && m.undo > 0 && m.restores == 0, "late cleanup")
				}
				if op == "dup" || op == "discard-tree" {
					costTree(t, tr)
					costAssert(t, m.preflight == 17 && m.totals().Visits == 17 && tr.top.len() == 0 && tr.top.ht == nil, "dup preflight", m.preflight, m.totals())
				}
				if op == "partial" {
					costAssert(t, result != nil && result != tr && len(d) > 0, "partial diff", d)
					costTree(t, result)
					costAssert(t, tr.top.At(1) == partial && partial != result.top.At(1) && tr.top.first() != result.top.first(), "partial identities")
					for _, tree := range []*Tree{tr, result} {
						costAssert(t, tree.top.len() == 2 && tree.top.first().Name() == "c" && tree.top.first().flags&FlagDefault != 0 && tree.top.first().kids.len() == 0 && tree.top.At(1).Name() == "partial" && tree.top.At(1).kids.len() == 1, "unexpected partial tree")
						leaf, err := tree.Find("/m:partial/d")
						costMust(t, err)
						costAssert(t, leaf != nil && leaf.Value() == "created" && leaf.flags&FlagDefault != 0 && leaf.treeOf() == tree && leaf == tree.top.At(1).kids.first(), "missing default", d, leaf)
						operation, found := diffGetOp(leaf)
						costAssert(t, tree == tr && !found || tree == result && found && operation == diffCreate && hasOwnYangOp(leaf), "default operation", operation, found)
					}
					return
				}

				costAssert(t, result == nil && node == nil && (tr == nil || tr.top.len() == 0 && tr.top.ht == nil) &&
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

func costRemaining(t *testing.T, p *Node, before []*Node, descending []string) {
	want := slices.Clone(descending)
	slices.Reverse(want)
	costSequence(t, p.kids.nodes(), "v", want)
	costAssert(t, p.kids.ht != nil && p.kids.first().inRB && slices.Equal(p.kids.nodes(), before[len(before)-len(want):]), "retained order")
}

func costSorted(t *testing.T, p *Node, n int, mode string, added bool) {
	costAssert(t, p != nil && p.kids.ht != nil && p.kids.first().inRB && p.treeOf().top.first() == p && p.treeOf().top.len() == 1, "sort population")
	var values []string
	name := "v"
	if mode == "collision" {
		name = "l"
		if added {
			values = append(values, "QQ==")
		}
		for i := range n {
			if i < n/2 {
				values = append(values, "QQ==")
			} else {
				values = append(values, "QQNz1NKR")
			}
		}
		for x := range p.Children() {
			costAssert(t, x.hash == 0x9741a396, "wrong collision", x.Value(), x.hash)
		}
	} else {
		if added {
			values = append(values, "0")
		}
		for i := range n {
			v := i + 1
			if mode == "duplicates" {
				v = i * 17 / n
			}
			values = append(values, strconv.Itoa(v))
		}
	}
	costSequence(t, p.kids.nodes(), name, values)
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
		before := p.kids.nodes()
		var added *Node
		return costAction{dst: tr, call: func() error {
			if grow {
				var err error
				added, err = tr.NewTerm(p, "v", "0", NewOptions{})
				return err
			}
			if retain {
				return first.Unlink()
			}
			return first.Remove()
		}, check: func(t *testing.T, _ *costMeter) {
			values := costValues(peak, "")[:count]
			if grow {
				costAssert(t, p.kids.first() == added && added.Value() == "0", "threshold insert")
				costRemaining(t, p, append([]*Node{added}, before...), append(values, "0"))
			} else {
				costAssert(t, first.Parent() == nil && first.treeOf() == nil && first.Value() == values[count-1], "still linked")
				costRemaining(t, p, before, values[:count-1])
			}
		}}
	}
}

func costPrefix(t *testing.T, x *Node, kind string) {
	costAssert(t, x != nil && x.opaq != nil && x.opaq.Name == "x" && x.opaq.ModuleNS == "urn:other" && x.opaq.Format == types.FormatXML && x.kids.len() == 0, "not opaque")
	if kind != "many" {
		costAssert(t, x.opaq.Value == "plain", "opaque text")
	}
	if kind == "nil" {
		costAssert(t, x.opaq.Prefixes == nil, "expected nil prefix")
		return
	}
	ns, ok := x.opaq.Prefixes.(types.XMLNamespaces)
	costAssert(t, ok && ns.NS != nil && ns.Set == x.treeOf().set, "missing snapshot")
	if kind == "empty" {
		costAssert(t, len(ns.NS) == 0 && len(ns.Order) == 0 && x.opaq.Prefix == "z", "expected empty snapshot")
		return
	}
	costAssert(t, kind == "many" && x.opaq.Value == "a:x b:x c:x d:x e:x f:x g:x h:x i:x" && x.opaq.Prefix == "" && len(ns.NS) == 10 && slices.Equal(ns.Order, []string{"", "a", "b", "c", "d", "e", "f", "g", "h", "i"}), "wrong XML snapshot", ns.Order)
	for _, key := range ns.Order {
		uri := "urn:m"
		if key == "" {
			uri = "urn:other"
		}
		costAssert(t, ns.NS[key] == uri, "wrong namespace", key)
	}
}
