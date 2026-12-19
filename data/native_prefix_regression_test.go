// SPDX-License-Identifier: BSD-3-Clause

package data

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vibe-ports/yang"
)

func TestValuePrefixLeadingNUL(t *testing.T) {
	for _, s := range []string{"\x00", "\x00p:x", "p:\x00x"} {
		h := newNativeHarness(&workCounter{hashLimit: 1})
		got, err := nativePrefixPay(h.pay).scan(s, strings.IndexByte(s, 0))
		if err != nil || got != (nativePrefixToken{next: -1}) || h.work.hashUsed != 1 {
			t.Fatalf("leading NUL: token=%+v work=%d err=%v", got, h.work.hashUsed, err)
		}
	}
}

func TestNativePrefixEmptyResolutionBoundary(t *testing.T) {
	xml := nativePrefixValue{xml: true, text: ":value", context: 1, namespaces: []nativePrefixNamespace{{"", "urn:m"}}}
	json := nativePrefixValue{text: "m:value", context: 1}
	want := nativePrefixResult{nativeUnequal, nativeInvalid, 1, "Invalid argument prefix_len (ly_resolve_prefix())."}
	for _, pair := range [][2]*nativePrefixValue{{&xml, &json}, {&json, &xml}} {
		h := newNativeHarness(&workCounter{hashLimit: 1})
		pay := nativePrefixPay(h.pay)
		got, err := pay.compare(pair[0], pair[1])
		if err != nil || got != want {
			t.Fatalf("empty prefix result=%+v error=%v want=%+v", got, err, want)
		}
		// The next read shares the exhausted allowance. No semantic result
		// (not even the argument diagnostic) may escape that failure.
		got, err = pay.compare(pair[0], pair[1])
		if !errors.Is(err, yang.ErrBudget) || got != (nativePrefixResult{}) {
			t.Fatalf("budget result=%+v err=%v", got, err)
		}
	}
}

func TestNativePrefixWork(t *testing.T) {
	const size = 1 << 20
	long := strings.Repeat("a", size)
	for _, tc := range []struct {
		text  string
		work  uint64
		token nativePrefixToken
	}{
		{long, size, nativePrefixToken{length: size, next: -1}},
		{long + ":x", size + 1, nativePrefixToken{length: size, prefix: true, next: size + 1}},
		{"!p:" + long, 3, nativePrefixToken{length: 1, next: 1}},
		{"\xf1\x80!" + long, 3, nativePrefixToken{next: -1, rc: nativeInvalid}},
		{"a\x00" + long, 2, nativePrefixToken{next: -1, rc: nativeInvalid}},
	} {
		for _, limit := range []uint64{tc.work, tc.work - 1} {
			h := newNativeHarness(&workCounter{hashLimit: limit, visits: true})
			got, err := nativePrefixPay(h.pay).scan(tc.text, 0)
			if limit == tc.work {
				if err != nil || got != tc.token {
					t.Fatalf("token=%+v err=%v want=%+v", got, err, tc.token)
				}
			} else if !errors.Is(err, yang.ErrBudget) {
				t.Fatalf("short budget: %v", err)
			}
			if limit > size+1 || h.work.hashUsed != limit || h.work.Load() != int64(limit) {
				t.Fatalf("work=%d visits=%d limit=%d", h.work.hashUsed, h.work.Load(), limit)
			}
		}
	}
	// XML/XML scans both prefixes, including the second resolution if the
	// first set is nil. No scan or allocation for either unread suffix.
	a := nativePrefixValue{xml: true, text: "p:" + long}
	b := nativePrefixValue{xml: true, text: "q:" + long, namespaces: []nativePrefixNamespace{{"q", "u"}}, modules: []nativePrefixModule{{name: "m", namespace: "u", implemented: true}}}
	for _, pair := range [][2]*nativePrefixValue{{&a, &b}, {&b, &a}} {
		h := newNativeHarness(&workCounter{})
		pay := nativePrefixPay(h.pay)
		run := func() {
			got, err := pay.compare(pair[0], pair[1])
			if err != nil || got != (nativePrefixResult{rc: nativeUnequal}) {
				t.Fatalf("unresolved=%+v err=%v", got, err)
			}
		}
		run()
		if h.work.hashUsed != 10 {
			t.Fatalf("unresolved work=%d want 10", h.work.hashUsed)
		}
		if allocs := testing.AllocsPerRun(10, run); allocs != 0 {
			t.Fatalf("prefix allocations=%g", allocs)
		}
	}
}

func TestNativePrefixResolution(t *testing.T) {
	// More than eight entries, reverse search, and implemented before latest.
	left := nativePrefixValue{xml: true, text: "p:x", namespaces: make([]nativePrefixNamespace, 10),
		modules: []nativePrefixModule{{"fallback", "u", "", false, true}, {"m", "u", "r", true, false}}}
	left.namespaces[0] = nativePrefixNamespace{"p", "old"}
	left.namespaces[9] = nativePrefixNamespace{"p", "u"}
	right := nativePrefixValue{xml: true, text: "q:x", namespaces: []nativePrefixNamespace{{"q", "v"}},
		modules: []nativePrefixModule{{"m", "v", "r", false, true}}}
	h := newNativeHarness(&workCounter{})
	pay := nativePrefixPay(h.pay)
	for _, revision := range []string{"r", "", "s"} {
		right.modules[0].revision = revision
		for _, pair := range [][2]*nativePrefixValue{{&left, &right}, {&right, &left}} {
			result, err := pay.compare(pair[0], pair[1])
			if err != nil || (result.rc == nativeOK) != (revision == "r") {
				t.Fatalf("revision %q: %+v %v", revision, result, err)
			}
		}
	}
	// Cancel on an intervening debit and at the final result poll.
	for _, stop := range []int{1, 2, 3} {
		visits := 0
		poll := nativePrefixPay(func(n uint64) error {
			visits++
			if visits == stop {
				return context.Canceled
			}
			return h.pay(n)
		})
		xml := nativePrefixValue{xml: true, text: ":x"}
		got, err := poll.compare(&xml, &nativePrefixValue{text: "m:x"})
		if !errors.Is(err, context.Canceled) || got != (nativePrefixResult{}) || visits != stop {
			t.Fatalf("poll %d: %+v %v", stop, got, err)
		}
	}
}
