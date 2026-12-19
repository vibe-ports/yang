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

// G19 exercises the text passed to the destination type, including copies
// that native duplication makes implicitly. Each pair changes the value,
// destination type or copy path while retaining valid source data.
func TestNativeMappedTermValidation(t *testing.T) {
	const (
		module      = "context module m {yang-version 1.1;namespace urn:m;prefix m;"
		root        = "context\nroot 1 c\n"
		binary      = module + "container c {leaf p {type binary;}}}\n"
		binaryFirst = module + "container c {leaf p {type union {type binary;type string;}}}}\n"
		stringFirst = module + "container c {leaf p {type union {type string;type binary;}}}}\n"
		restricted  = module + "container c {leaf p {type union {type binary {length 2;}type string;}}}}\n"
		reference   = module + "container c {leaf p {type leafref {path ../q;}}leaf q {type uint32;}}}\n"
		other       = module + "container c {leaf p {type string;}}container other {leaf p {type uint32;}}}\nroot 3 other\n"
		narrow      = module + "container c {leaf-list ll {type string {length 1;}}}}\n"
		key         = module + "container c {list i {key k;leaf k {type uint32;}leaf v {type string;}}}}\n"
		child       = module + "container c {list i {key k;leaf k {type string;}leaf v {type uint32;}}}}\n"
		list        = root + "list 2 1 i A\nchild 3 2 0\nterm 4 2 v 01\n"
		valid       = root + "list 2 1 i 7\nchild 3 2 0\nterm 4 2 v 1\n"
	)
	slots := make(chan struct{}, 2)
	for _, tc := range []struct{ id, prefix, refused, accepted string }{
		{"G19-binary", root + "term 2 1 p !!!!\n" + binary, "dup-to-context 5 2 0 0", root + "term 2 1 p QQ==\n" + binary + "dup-to-context 5 2 0 0"},
		{"G19-union", root + "term 2 1 p !!!!\n" + binaryFirst, "dup-to-context 5 2 0 0", root + "term 2 1 p !!!!\n" + stringFirst + "dup-to-context 5 2 0 0"},
		{"G19-fallback", root + "term 2 1 p !!!!\n" + restricted, "dup-to-context 5 2 0 0", root + "term 2 1 p QQ==\n" + restricted + "dup-to-context 5 2 0 0"},
		{"G19-leafref", root + "term 2 1 p 01\n" + reference, "dup-to-context 5 2 0 0", root + "term 2 1 p 1\n" + reference + "dup-to-context 5 2 0 0"},
		{"G19-relative", root + "term 2 1 p 01\n" + other, "dup-to-context 5 2 3 0", root + "term 2 1 p 01\n" + other + "dup-to-context 5 2 0 0"},
		{"G19-length", root + "term 2 1 ll AB\n" + narrow, "dup-to-context 5 2 0 0", root + "term 2 1 ll A\n" + narrow + "dup-to-context 5 2 0 0"},
		{"G19-key", list + key, "dup-to-context 5 2 0 0", valid + key + "dup-to-context 5 2 0 0"},
		{"G19-detached-key", list + key, "dup-to-context 5 3 0 0", valid + key + "dup-to-context 5 3 0 0"},
		{"G19-parent-key", list + key, "dup-to-context 5 4 0 4", valid + key + "dup-to-context 5 4 0 4"},
		{"G19-return-key", list + key, "dup-to-context 5 3 0 4", list + key + "root 6 c\nlist 7 6 i 7\ndup-to-context 5 3 7 0"},
		{"G19-recursive", list + child, "dup-to-context 5 1 0 1", list + child + "dup-to-context 5 2 0 0"},
		{"G19-term", binaryFirst + "root 1 c\n", "term 2 1 p !!!! 4", binaryFirst + "root 1 c\nterm 2 1 p QQ== 4"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			nativePreconditionRequest(t, tc.prefix+tc.refused+"\n")
			nativeCandidateReplay(t, tc.accepted+"\n", func(t *testing.T, rows []nativeDriverResult, _ bool) {
				last := rows[len(rows)-1]
				if last.Event != strings.Fields(tc.refused)[0] || last.RC != nativeOK || last.raw["output_generation"] == float64(0) {
					t.Fatalf("compatible terminal failed: %v", last.raw)
				}
			})
		})
	}
}

// G20 supplies malformed tokens after an independently replayable prefix.
// Every refusal must precede handle lookup, reuse preparation and dispatch.
func TestNativeArgumentTokens(t *testing.T) {
	const (
		root  = "root 1 c\n"
		leaf  = root + "term 2 1 p A\n"
		table = leaf + "new 8 0\ninsert 2 7 0\n"
		full  = leaf + "term 3 1 q B\nterm 4 1 ll C\nterm 5 1 ll D\n"
	)
	slots := make(chan struct{}, 2)
	for _, tc := range []struct {
		family, prefix string
		requests       []string
	}{
		{"reads", leaf, []string{
			"read-instance 2 2 bad", "read-schema 2 2 bad", "read-value 2 2 bad A", "read-opaque 2 2 bad u",
			"read-instance 2 2 1x", "read-schema 2 2 4294967297", "read-value 2 2 1 A extra", "read-opaque 2 2 1 u extra",
			"instance 2 2x", "schema 1 2x", "opaq-find 2 u extra", "equal 2 2 0 extra",
		}},
		{"null", leaf + "unlink 2\n", []string{"null-reads 1 2x"}},
		{"construct", root, []string{
			"root +2 c extra", "term 2 1 p A bad", "term 2 1 p A 0 bad", "term 2 1 p A 0 1 extra", "list 2 1 i A extra",
			"opaque 2 1 u A extra", "opaque-invalid-xml 2 1x", "dup 2 1 0 0 extra", "dup-to-context 2 1 0 0 extra",
		}},
		{"parse", root, []string{"parse 2x {}", "parse-xml 2x <c/>", "parse 2", "parse-xml 2"}},
		{"mutate", leaf, []string{
			"change 2 A extra", "unlink 2x", "detach-siblings 2x", "attach 1 2x", "I 2x", "U 2x",
			"free 2 bad", "free-root 1 bad", "free 2 2 extra", "free-root 1 2 extra", "validate 1x",
		}},
		{"index", full, []string{"record 1 2 7 0x", "record-as 1 2 3 0 extra", "before 4 5x"}},
		{"frontier", leaf + "term 3 1 q B\nroot 6 c\nterm 4 6 ll C\nunlink 4\nterm 5 6 ll D\nunlink 5\n", []string{
			"frontier 1 2 3 4 4294967301", "frontier 1 2 3 4 5 mixed extra",
		}},
		{"generic", table, []string{
			"new 8 1x", "insert 3 7 bad", "insert 3 7 0 bad", "insert 3 7 0 2 extra",
			"remove 2 7x", "remove 2 7 0", "find-next-loop 2 7 1x",
		}},
		{"utility", leaf, []string{
			"child 3 1 0x", "rewind 2x", "print 2x", "check-handle 2x", "check-handle 4294967298",
			"check-handle -4294967294", "check-handle +", "dump extra",
		}},
		{"reuse", full, []string{
			"# reuse-table-free 1x", "# reuse-table-next 1 extra", "# reuse-free 2 self extra", "# reuse-next self extra",
			"# reuse-next typo", "# reuse-free 2", "# reuse-table-next", "# reuse-table-free",
		}},
		{"retired", leaf + "free 2\n", []string{"read-instance 2 2 bad", "print 2 extra", "# reuse-free 2 typo"}},
	} {
		for _, request := range tc.requests {
			t.Run("G20-"+tc.family+"/"+request, func(t *testing.T) {
				t.Parallel()
				slots <- struct{}{}
				defer func() { <-slots }()
				nativePreconditionRequest(t, tc.prefix+request+"\n")
			})
		}
	}
}

func TestNativeArgumentDefaults(t *testing.T) {
	const script = "root +1 c\nterm 002 1 p A\nread-instance 2 2\nread-instance 2 2 +01\n" +
		"new 8 0\ninsert 2 +4294967295\nremove 2 4294967295\nfree 2\nfree-root 1\n"
	nativeCandidateReplay(t, script, func(t *testing.T, rows []nativeDriverResult, _ bool) {
		for _, row := range rows {
			if row.RC != nativeOK {
				t.Fatalf("valid arguments failed at %s with status %d", row.Event, row.RC)
			}
		}
	})
}

// G21 keeps the data schemas compatible. Only the copied annotation or its
// canonical text conflicts with the destination.
func TestNativeMappedMetadataValidation(t *testing.T) {
	const (
		module  = "context module m {yang-version 1.1;namespace urn:m;prefix m;"
		data    = "container c {leaf p {type string;}list i {key k;leaf k {type string;}}}}\n"
		md      = module + "import ietf-yang-metadata {prefix md;}"
		note    = "md:annotation note {type string;}"
		source  = md + note + data
		missing = module + data
		number  = md + "md:annotation note {type uint32;}" + data
		root    = source + `parse 1 {"m:c":{"@":{"m:note":"01"},"p":"A"}}` + "\n"
		child   = source + `parse 1 {"m:c":{"p":"A","@p":{"m:note":"01"}}}` + "\n"
		key     = source + `parse 1 {"m:c":{"i":[{"k":"A","@k":{"m:note":"01"}}]}}` + "\nchild 2 1 0\nchild 3 2 0\n"
	)
	slots := make(chan struct{}, 2)
	for _, tc := range []struct{ id, prefix, refused string }{
		{"missing", root + missing, "dup-to-context 5 1 0 0"},
		{"revision", root + md + "revision 2024-01-01;" + note + data, "dup-to-context 5 1 0 0"},
		{"canonical", root + number, "dup-to-context 5 1 0 0"},
		{"binary", root + md + "md:annotation note {type binary;}" + data, "dup-to-context 5 1 0 0"},
		{"length", root + md + "md:annotation note {type string {length 1;}}" + data, "dup-to-context 5 1 0 0"},
		{"union", root + md + "md:annotation note {type union {type binary;type string;}}" + data, "dup-to-context 5 1 0 0"},
		{"second", md + note + "md:annotation extra {type string;}" + data +
			`parse 1 {"m:c":{"@":{"m:note":"A","m:extra":"B"}}}` + "\n" + source, "dup-to-context 5 1 0 0"},
		{"ancestor", root + "child 2 1 0\n" + missing, "dup-to-context 5 2 0 4"},
		{"descendant", child + missing, "dup-to-context 5 1 0 1"},
		{"terminal", child + "child 2 1 0\n" + number + "root 4 c\n", "dup-to-context 5 2 4 0"},
		{"shallow-key", key + missing, "dup-to-context 5 2 0 0"},
		{"ancestor-key", key + number, "dup-to-context 5 3 0 4"},
	} {
		t.Run("G21-"+tc.id, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			nativePreconditionRequest(t, tc.prefix+tc.refused+"\n")
		})
	}

	for _, tc := range []struct{ id, script, metadata string }{
		{"compatible", root + source + "dup-to-context 5 1 0 0", "note"},
		{"converted", strings.Replace(root, "01", "1", 1) + number + "dup-to-context 5 1 0 0", "note"},
		{"same-context", root + "dup 5 1 0 0", "note"},
		{"no-meta", root + missing + "dup-to-context 5 1 0 2", ""},
		{"no-meta-parents", root + "child 2 1 0\n" + missing + "dup-to-context 5 2 0 6", ""},
		{"no-meta-recursive", child + missing + "dup-to-context 5 1 0 3", ""},
		{"shallow", child + missing + "dup-to-context 5 1 0 0", ""},
		{"matched-parent", root + "child 2 1 0\n" + missing + "root 4 c\ndup-to-context 5 2 4 4", ""},
		{"lookup-key", key + missing + "root 4 c\nlist 6 4 i A\ndup-to-context 5 3 6 0", ""},
		{"sorting", module + "container c {leaf-list v {type string;}}}\nroot 1 c\nterm 2 1 v A\nterm 3 1 v B\n" +
			module + "container c {leaf-list v {type string;}}}\ndup-to-context 5 2 0 0", "lyds_tree"},
	} {
		t.Run("G21-"+tc.id, func(t *testing.T) {
			t.Parallel()
			slots <- struct{}{}
			defer func() { <-slots }()
			nativeCandidateReplay(t, tc.script+"\n", func(t *testing.T, rows []nativeDriverResult, _ bool) {
				last := rows[len(rows)-1]
				if (last.Event != "dup" && last.Event != "dup-to-context") || last.RC != nativeOK || last.raw["output_generation"] == float64(0) {
					t.Fatalf("compatible copy failed: %v", last.raw)
				}
				for _, item := range nativeEvidenceArray(last.raw["nodes"]) {
					node := item.(map[string]any)
					if node["generation"] != last.raw["output_generation"] {
						continue
					}
					got := nativeEvidenceArray(node["metadata"])
					if tc.metadata == "" && len(got) == 0 || len(got) == 1 && nativeByteText(t, got[0]) == tc.metadata {
						return
					}
					t.Fatalf("copied metadata %v, want %q", got, tc.metadata)
				}
				t.Fatal("missing copied node")
			})
		})
	}
}

// G22 directives have no operation of their own. A retired handle must leave
// exactly the completed free request and its predecessors in the transcript.
func TestNativeReuseDirectiveLiveness(t *testing.T) {
	const prefix = "root 1 c\nfree 1\n"
	for _, directive := range []string{
		"# reuse-free 1 self", "# reuse-free 1 parent", "# reuse-free 1 child",
		"# reuse-table-free 1", "# reuse-table-next 1",
	} {
		t.Run("G22-"+directive, func(t *testing.T) {
			nativePreconditionRequest(t, prefix+directive+"\n")
		})
	}
	t.Run("G22-descendant", func(t *testing.T) {
		nativePreconditionRequest(t, "root 1 c\nterm 2 1 p A\nfree 1\n# reuse-free 2 parent\n")
	})
	t.Run("G22-reused", func(t *testing.T) {
		nativePreconditionRequest(t, "root 1 c\nroot 2 c\nterm 3 2 p A\nfree 2 3\nterm 4 1 p B 0 3\n# reuse-free 3 self\n")
	})
}
