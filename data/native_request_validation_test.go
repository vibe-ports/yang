// SPDX-License-Identifier: BSD-3-Clause

//go:build oracle

package data

import (
	"strings"
	"testing"
)

// Each row is a live request fixture. The last request is the only one
// refused. Run the independent, successful neighbour through the same four
// build/mode combinations, including full evidence validation.
func TestNativeRequestValidation(t *testing.T) {
	const (
		root     = "context\nroot 1 c\n"
		keyed    = root + "list 2 1 i A\nchild 3 2 0\n"
		detached = keyed + "dup 4 3 0 0\n"
		// ONLY verifies required keys but accepts an extra physical key.
		extra      = "context\nparse-xml 1 <c xmlns=\"urn:m\"><i><k>A</k><k>B</k></i></c>\nchild 2 1 0\nchild 3 2 0\n"
		indexedKey = "context module m {yang-version 1.1;namespace urn:m;prefix m;container c {list i {key k;leaf k {type string;}leaf a {type string;}leaf b {type string;}leaf d {type string;}}}}\n" +
			"parse 1 {\"m:c\":{\"i\":[{\"k\":\"A\",\"a\":\"a\",\"b\":\"b\",\"d\":\"d\"}]}}\nchild 2 1 0\nchild 3 2 0\n"
		sorted    = "context module m {yang-version 1.1;namespace urn:m;prefix m;container c {leaf p {type string;}leaf q {type string;}leaf-list v {type uint32;}}}\nroot 1 c\n"
		pair      = sorted + "term 2 1 p A\nterm 3 1 q B\nterm 4 1 v 1\nterm 5 1 v 2\n"
		recursive = root + "list 2 1 i aQ9fut\nroot 3 c\nlist 4 3 i A\nlist 5 3 i B\nlist 6 3 i C\nlist 7 3 i D\n"
		// Schema hash of m:v, independent of the two uint32 values.
		repeated    = pair + "record 1 4 3096147493 0\nschema 1 4\n"
		user        = root + "term 2 1 q Q\nterm 3 1 ll A\nterm 4 1 ll B\nterm 5 1 ll C\n"
		split       = sorted + "root 10 c\nterm 11 10 v 1\nterm 12 10 v 2\ndup 4 11 1 66\ndup 5 12 1 66\nterm 2 1 p A\nterm 3 10 q B\nunlink 3\n"
		tree        = sorted + "term 4 1 v 1\nterm 5 1 v 2\nterm 2 1 p P\nroot 10 c\nterm 3 10 q Q\nunlink 3\n"
		indexedList = keyed + "term 4 1 p A\nterm 5 1 q B\nterm 6 1 ll C\n"
		zero        = user + "root 10 c\nterm 11 10 ll eaQcEO\n"
		missing     = root + "term 2 1 p P\nlist 3 1 i A\nlist 4 1 i B\nterm 5 1 ll C\n"
		metadata    = "context module m {yang-version 1.1;namespace urn:m;prefix m;import ietf-yang-metadata {prefix md;}md:annotation "
	)
	// Each row runs separate driver processes. Limit concurrent replays on
	// shared builders while keeping the suite within its package timeout.
	slots := make(chan struct{}, 2)
	for _, tc := range []struct{ id, prefix, refused, accepted string }{
		{"G01-canon", sorted, "term 2 1 v 01 4", sorted + "term 2 1 v 1 4"},
		{"G02-order", root, `parse 2 {"m:c":{"q":"B","p":"A"}}`, root + `parse 2 {"m:c":{"p":"A","q":"B"}}`},
		{"G02-item", root, `parse 2 {"m:c":{"i":[{"k":"A"},{"v":"B","k":"B"}]}}`, root + `parse 2 {"m:c":{"i":[{"k":"A"},{"k":"B","v":"B"}]}}`},
		{"G03-extra-key", extra, "dup 4 2 0 0", keyed + "dup 4 2 0 0"},
		{"G03-recursive", extra, "dup-to-context 4 1 0 1", keyed + "dup-to-context 4 1 0 1"},
		{"G04-key-winner", indexedKey + "U 3\n", "dup 4 3 2 0", indexedKey + "dup 4 3 2 0"},
		{"G04-mapped-winner", indexedKey + "U 3\n", "dup-to-context 4 3 2 4", indexedKey + "dup-to-context 4 3 2 4"},
		{"G05-detached", detached, "dup 5 4 0 4", detached + "dup 5 4 0 0"},
		{"G05-mapped", detached, "dup-to-context 5 4 2 4", detached + "dup-to-context 5 4 2 0"},
		{"G06-term", root, "term 2 1 p P 64", root + "term 2 1 p P 2"},
		{"G06-dup", root, "dup 2 1 0 128", root + "dup 2 1 0 127"},
		{"G06-mapped", root, "dup-to-context 2 1 0 128", root + "dup-to-context 2 1 0 127"},
		{"G06-equal", root, "equal 1 1 8", root + "equal 1 1 7"},
		{"G06-overflow", root, "equal 1 1 4294967296", root + "equal 1 1 0"},
		{"G07-key", keyed + "opaque 4 2 u A\n", "before 3 4", keyed + "opaque 4 2 u A\nopaque 5 2 u B\nbefore 4 5"},
		{"G07-run", user + "opaque 6 1 u U\n", "before 4 6", user + "opaque 6 1 u U\nbefore 6 3"},
		{"G07-tail", user + "opaque 6 1 u U\nopaque 7 1 v V\n", "before 7 4", user + "opaque 6 1 u U\nopaque 7 1 v V\nbefore 6 4"},
		{"G08-term", keyed, "term 4 2 k B", keyed + "term 4 2 v B"},
		{"G08-attach", detached, "attach 2 4", keyed + "term 4 2 v B\nunlink 4\nattach 2 4"},
		{"G08-map", "context-keyless\nroot 1 c\nlist 2 1 i ignored\nterm 3 2 k B\ncontext\nroot 4 c\nlist 5 4 i A\n", "dup-to-context 6 3 5 0", keyed + "dup-to-context 6 3 2 0"},
		{"G09-rehash", extra, "change 3 C", keyed + "change 3 C"},
		{"G09-owner", detached + "opaque 5 0 u U\nattach 5 4\n", "change 4 C", detached + "change 4 C"},
		{"G10-peer", extra, "list 4 1 i C", keyed + "list 4 1 i C"},
		{"G10-source", extra + "root 4 c\nlist 5 4 i C\n", "attach 4 2", keyed + "root 4 c\nlist 5 4 i C\nattach 4 2"},
		{"G11-runs", split + "frontier 1 2 4 3 5\n", "term 6 1 v 3", split + "frontier 1 2 3 4 5\nterm 6 1 v 3"},
		{"G11-bulk", split + "frontier 1 2 4 3 5\ndetach-siblings 2\nroot 20 c\n", "attach 20 2", split + "frontier 1 2 3 4 5\ndetach-siblings 2\nroot 20 c\nattach 20 2"},
		{"G12-members", tree + "frontier 1 2 3 5 4\n", "term 6 1 v 3", tree + "frontier 1 2 3 4 5\nterm 6 1 v 3"},
		{"G12-no-lyds", pair, "dup 6 5 1 66", pair + "dup 6 5 1 2"},
		{"G12-mapped", pair, "dup-to-context 6 5 1 66", pair + "dup-to-context 6 5 1 2"},
		{"G13-promote", repeated, "change 4 3", pair + "change 4 3"},
		{"G13-move", repeated, "attach 1 4", pair + "attach 1 4"},
		{"G13-survivor", pair + "record 1 4 3096147493 0\nrecord 1 5 3096147493 0\n", "change 4 3", pair + "record 1 5 3096147493 0\nchange 4 3"},
		{"G14-missing", missing + "U 5\n", "list 6 1 j ignored", missing + "list 6 1 j ignored"},
		{"G14-anchor", user + "U 3\n", "term 6 1 q P", user + "term 6 1 q P"},
		// These m:ll and m:i values produce a zero instance hash in the pinned build.
		{"G15-recursive", recursive, "equal 1 3 1", recursive + "equal 3 1 1"},
		{"G15-zero", zero, "read-instance 2 11 1", zero + "read-instance 11 11 10"},
		{"G15-typed-zero", user, "read-value 2 3 1 eaQcEO", user + "read-value 2 3 1 A"},
		{"G15-list-zero", indexedList, "read-value 2 2 1 [k='aQ9fut']", indexedList + "read-value 2 2 1 [k='A']"},
		{"G15-left", extra + "root 4 c\nlist 5 4 i A\n", "equal 2 5 0", keyed + "equal 2 2 0"},
		{"G15-right", extra + "root 4 c\nlist 5 4 i A\n", "equal 5 2 0", keyed + "root 4 c\nlist 5 4 i A\nequal 5 2 0"},
		{"G15-instance", extra, "instance 2 2", keyed + "instance 2 2"},
		{"G15-typed", extra, "read-value 2 2 1 [k='A']", keyed + "read-value 2 2 1 [k='A']"},
		{"G15-next", extra + "new 8 0\ninsert 2 7 0\n", "find-next-loop 2 7 2", keyed + "new 8 0\ninsert 2 7 0\nfind-next-loop 2 7 2"},
		{"G16-keys", extra, "validate 1", keyed + "validate 1"},
		{"G17-membership", pair + "U 5\n", "validate 1", pair + "U 5\nI 5\nvalidate 1"},
		{"G17-equivalent", pair + "U 5\nrecord-as 1 4 5 0\n", "validate 1", sorted + "term 2 1 p A\nterm 3 1 q B\nterm 4 1 v 1\nterm 5 1 v 1\nU 5\nvalidate 1"},
		{"G17-parent", root + "opaque 2 0 u A\nattach 2 1\n", "validate 1", root + "validate 1"},
		{"G18-annotation", root, metadata + "lyds_tree {type string;}}", root + metadata + "note {type string;}}"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			nativePreconditionRequest(t, tc.prefix+tc.refused+"\n")
			nativeCandidateReplay(t, tc.accepted+"\n", func(t *testing.T, rows []nativeDriverResult, _ bool) {
				last := rows[len(rows)-1]
				lines := strings.Split(tc.accepted, "\n")
				want := nativeOK
				if tc.id == "G15-recursive" {
					want = 11 // LY_ENOT, a valid unequal comparison
				}
				if tc.id == "G15-next" {
					want = nativeNotFound
				}
				if last.Event != strings.Fields(lines[len(lines)-1])[0] || last.RC != want {
					t.Fatalf("positive request ended at %s with status %d", last.Event, last.RC)
				}
			})
		})
	}

	// Isolate consumers of a mixed physical prefix. The public before
	// request that formerly produced this state is itself refused by G07.
	t.Run("G10-opaque-peer", func(t *testing.T) {
		nativePreconditionRequest(t, keyed+"opaque 4 2 u A\nopaque 7 2 x X\nopaque 8 2 y Y\nfrontier 2 4 3 7 8 mixed\nlist 9 1 i B\n")
	})
	t.Run("G16-tail", func(t *testing.T) {
		nativePreconditionRequest(t, root+"term 2 1 p P\nopaque 3 1 u U\nopaque 4 1 x X\nopaque 5 1 y Y\nfrontier 1 3 2 4 5 mixed\nvalidate 1\n")
	})
	t.Run("G17-collision", func(t *testing.T) {
		const prefix = "root 1 c\nterm 11 1 ll KpfzBg==\nterm 12 1 p P\nterm 13 1 q Q\nterm 14 1 ll QQ==\nterm 15 1 ll Qg==\nunlink 12\nunlink 13\n"
		nativeRefusedPrefixRequest(t, prefix+"validate 1\n", prefix)
	})
}
