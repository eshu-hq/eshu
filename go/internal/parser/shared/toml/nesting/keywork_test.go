// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package nesting

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2/unstable"
)

// headerSetCeiling bounds the allocation of a rejection that came from distinct
// headers: the set holds one 8-byte hash per header, and the work limit stops
// it near sqrt(testWorkLimit) = 10,000 entries (about 0.6 MB measured).
const headerSetCeiling = 1 << 20

// testWorkLimit is the limit the unit tests use. Cargo's real limit lives in
// the rust package; this one only has to sit far above the legal documents
// below and far below the hostile ones.
const testWorkLimit = 25_000_000

// testBounds are the bounds the unit tests apply.
var testBounds = Bounds{Depth: 64, KeyWork: testWorkLimit}

// lockStructBounds are the bounds for a lockfile decoded into a struct whose
// only top-level table is [[package]].
var lockStructBounds = Bounds{Depth: 64, KeyWork: testWorkLimit, KnownTables: map[string]bool{"package": true}}

// buildInline joins n comma-separated entries into one inline table. Every
// hostile document must be valid TOML, or the guard is not what stands
// between the file and a quadratic decode: go-toml rejects a trailing comma
// (`k9 = 1,}`) without any key lookup.
func buildInline(head string, n int) string {
	var b strings.Builder
	b.WriteString(head)
	for i := range n {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "k%d = 1", i)
	}
	return b.String()
}

// hostileTableDocs returns n-entry documents that each hold the go-toml
// v2.3.1 key lookup (about 18 seconds at the full 100,000 scale), one per
// way of putting many entries into one table. The entry count comes from
// hostileTableEntries so the race detector runs a smaller but still
// over-limit shape.
func hostileTableDocs(n int) map[string]string {
	build := func(head string, row func(i int) string) string {
		var b strings.Builder
		b.WriteString(head)
		for i := range n {
			b.WriteString(row(i))
		}
		return b.String()
	}
	return map[string]string{
		"table keys":        build("[dependencies]\n", func(i int) string { return fmt.Sprintf("k%d = \"1\"\n", i) }),
		"root keys":         build("", func(i int) string { return fmt.Sprintf("k%d = 1\n", i) }),
		"dotted keys":       build("", func(i int) string { return fmt.Sprintf("a.k%d = 1\n", i) }),
		"inline table keys": buildInline("d = {", n) + "}\n",
		"inline dependency": build("[dependencies]\n", func(i int) string { return fmt.Sprintf("k%d = {version = \"1\"}\n", i) }),
		"subtable headers":  build("", func(i int) string { return fmt.Sprintf("[dependencies.k%d]\nversion = \"1\"\n", i) }),
		"root headers":      build("", func(i int) string { return fmt.Sprintf("[k%d]\nv = 1\n", i) }),
		"array headers":     build("", func(i int) string { return fmt.Sprintf("[[k%d]]\nv = 1\n", i) }),
	}
}

// repeatedHeaderDocs are the layouts from the #8991 review: headers that
// name an already-seen table cost the decoder a scan of the siblings every
// time, so they are linear in the repeat count and not bounded by distinct
// header texts. distinct is the number of sibling tables, repeats the number
// of times the array table comes back, and elemKeys the keys each repeated
// [[x.y]] element carries. Bare repeats of an empty array child cost the
// decoder almost nothing per repeat (each lookup hits a one-entry list), so
// the third layout carries keys: rebuilding each element's children is what
// makes the repeats rescan.
func repeatedHeaderDocs(distinct, repeats, elemKeys int) map[string]string {
	var rootSiblings strings.Builder
	rootSiblings.WriteString("[[package]]\nname = \"a\"\n")
	for i := range distinct {
		fmt.Fprintf(&rootSiblings, "[c%d]\n", i)
	}
	rootSiblings.WriteString(strings.Repeat("[[package]]\nname = \"a\"\n", repeats))
	var childBlock strings.Builder
	childBlock.WriteString("[[package]]\nname = \"a\"\n")
	for i := range distinct {
		fmt.Fprintf(&childBlock, "[package.c%d]\n", i)
	}
	var keysThenChildren strings.Builder
	keysThenChildren.WriteString("[x]\n")
	for i := range distinct {
		fmt.Fprintf(&keysThenChildren, "k%d = 1\n", i)
	}
	var elemBlock strings.Builder
	elemBlock.WriteString("[[x.y]]\n")
	for i := range elemKeys {
		fmt.Fprintf(&elemBlock, "k%d = 1\n", i)
	}
	keysThenChildren.WriteString(strings.Repeat(elemBlock.String(), repeats))
	return map[string]string{
		"array header after root siblings": rootSiblings.String(),
		"array element rebuilds children":  strings.Repeat(childBlock.String(), repeats),
		"array child after table keys":     keysThenChildren.String(),
	}
}

// TestCheckBoundsRejectsHostileTablesWithBoundedAllocation is the contract
// from #8991: a document with up to 100,000 entries in one table (12,000
// under -race; see hostileTableEntries) is rejected with
// a typed error before any decode, and the rejection allocates a bounded
// amount whatever the size. It measures bytes, not time.
func TestCheckBoundsRejectsHostileTablesWithBoundedAllocation(t *testing.T) {
	for name, doc := range hostileTableDocs(hostileTableEntries()) {
		t.Run(name, func(t *testing.T) {
			src := []byte(doc)
			var err error
			got := allocatedBytes(func() { err = CheckBounds(src, testBounds) })
			if !errors.Is(err, ErrTooManyKeys) {
				t.Fatalf("CheckBounds() = %v, want ErrTooManyKeys", err)
			}
			ceiling := uint64(guardAllocCeiling)
			if strings.Contains(name, "headers") {
				ceiling = headerSetCeiling
			}
			if got > ceiling {
				t.Fatalf("CheckBounds() allocated %d bytes per op, want <= %d", got, ceiling)
			}
		})
	}
}

// repeatScale returns the sibling width, repeat count, and per-element key
// count for the repeated-header layouts. It is the same with and without the
// race detector: at 100,000 repeats one layout is a 7 GiB string, copied
// again to bytes, which is more memory than a CI runner has.
func repeatScale() (distinct, repeats, elemKeys int) {
	return 4900, 12_000, 0
}

// TestCheckBoundsRejectsRepeatedHeaders is the P1 from the #8991 review. Each
// layout passes the old distinct-header count at any size and is rejected once
// the decoder has rescanned the siblings too often: after many repeats for two
// layouts, and inside the first block for "array element rebuilds children",
// whose size serves the allocation ceiling. The document is converted
// once outside the measured closure: converting inside would charge the copy
// of the multi-megabyte file to the guard.
func TestCheckBoundsRejectsRepeatedHeaders(t *testing.T) {
	for name, doc := range repeatedHeaderDocs(repeatScale()) {
		t.Run(name, func(t *testing.T) {
			src := []byte(doc)
			var err error
			got := allocatedBytes(func() { err = CheckBounds(src, testBounds) })
			if !errors.Is(err, ErrTooManyKeys) {
				t.Fatalf("CheckBounds() = %v, want ErrTooManyKeys", err)
			}
			if got > headerSetCeiling {
				t.Fatalf("CheckBounds() allocated %d bytes per op, want <= %d", got, headerSetCeiling)
			}
		})
	}
}

// TestHostileTableDocsAreValidTOML keeps the hostile documents honest: each
// must parse, so the guard is what stands between the file and a quadratic
// decode. An invalid document is rejected by the decoder without any key
// lookup, which makes its rejection prove nothing.
func TestHostileTableDocsAreValidTOML(t *testing.T) {
	t.Parallel()
	for name, doc := range hostileTableDocs(10) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p unstable.Parser
			p.Reset([]byte(doc))
			for p.NextExpression() {
			}
			if err := p.Error(); err != nil {
				t.Fatalf("parser error = %v, want nil", err)
			}
		})
	}
}

// TestCheckBoundsStopsEarly proves the pass stops at the limit instead of
// scanning the whole hostile file: the work counter at rejection is within
// one entry of the limit.
func TestCheckBoundsStopsEarly(t *testing.T) {
	t.Parallel()
	doc := []byte(hostileTableDocs(hostileTableEntries())["table keys"])
	got, err := scanBounds(doc, testBounds)
	if !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("scanBounds() error = %v, want ErrTooManyKeys", err)
	}
	if got.work <= testWorkLimit || got.work > testWorkLimit+10_001 {
		t.Fatalf("work = %d at rejection, want just past %d", got.work, testWorkLimit)
	}
}

// TestCheckBoundsAcceptsLegalDocuments keeps the bound well clear of real
// Cargo files: a 50,000-package lockfile (12.6 MB of [[package]] sections),
// a manifest with a 2,000-entry dependency table, and many target tables.
func TestCheckBoundsAcceptsLegalDocuments(t *testing.T) {
	t.Parallel()
	var manifest strings.Builder
	manifest.WriteString("[package]\nname = \"x\"\nversion = \"0.1.0\"\n\n[dependencies]\n")
	for i := range 2000 {
		fmt.Fprintf(&manifest, "dep%d = { version = \"1\", features = [\"a\", \"b\"] }\n", i)
	}
	for name, tc := range map[string]struct {
		doc    []byte
		bounds Bounds
	}{
		"lockfile":          {legalLockfile(50_000), lockStructBounds},
		"v1 lockfile":       {legalLockfileV1(50_000), lockStructBounds},
		"manifest":          {[]byte(manifest.String()), testBounds},
		"repeated headers":  {[]byte(strings.Repeat("[[bin]]\nname = \"b\"\n", 20_000)), testBounds},
		"target tables":     {targetTables(500), testBounds},
		"dotted dependency": {[]byte("[dependencies]\nserde.version = \"1\"\nserde.features = [\"derive\"]\n"), testBounds},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := scanBounds(tc.doc, tc.bounds)
			if err != nil {
				t.Fatalf("scanBounds() = %v, want nil (work %d)", err, got.work)
			}
		})
	}
}

// TestStructBoundsSkipPlainEntriesUnderUnknownTables is the P2 from the
// #8991 review. A v1 Cargo.lock has one `"checksum ..."` key per package under
// [metadata]. The lock struct has no metadata field, so go-toml never enters
// that table and its plain entries are never tracker-checked (30,000 of them
// decode in about a millisecond), so a struct caller is not charged for
// them, and a map caller (every entry looked up) is.
func TestStructBoundsSkipPlainEntriesUnderUnknownTables(t *testing.T) {
	t.Parallel()
	doc := legalLockfileV1(50_000)
	if _, err := scanBounds(doc, lockStructBounds); err != nil {
		t.Fatalf("struct bounds: scanBounds() = %v, want nil", err)
	}
	if _, err := scanBounds(doc, testBounds); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("map bounds: scanBounds() = %v, want ErrTooManyKeys", err)
	}
}

// unknownKeysInPackage returns one [[package]] element holding a known key
// plus n keys the lock struct does not know.
func unknownKeysInPackage(n int) []byte {
	var b strings.Builder
	b.WriteString("[[package]]\nname = \"a\"\n")
	for i := range n {
		fmt.Fprintf(&b, "x%d = 1\n", i)
	}
	return []byte(b.String())
}

// TestStructBoundsRejectUnknownKeysInKnownTable is the P0 regression from the
// PR #9270 review. go-toml checks every key of a table it decodes into a
// struct element against its key tracker, known field or not, so 30,000
// unknown keys in one [[package]] element cost about 450 million tracker
// steps (1.47 s measured for a 319 KB document). The lock bounds must charge
// them in full and reject the document.
func TestStructBoundsRejectUnknownKeysInKnownTable(t *testing.T) {
	t.Parallel()
	doc := unknownKeysInPackage(30_000)
	if _, err := scanBounds(doc, lockStructBounds); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("scanBounds() = %v, want ErrTooManyKeys", err)
	}
}

// TestStructBoundsStillChargeInlineTablesAndHeaders keeps the struct reading
// from becoming a hole: inline tables and headers are looked up in full.
func TestStructBoundsStillChargeInlineTablesAndHeaders(t *testing.T) {
	t.Parallel()
	docs := hostileTableDocs(hostileTableEntries())
	for _, name := range []string{"inline table keys", "subtable headers", "root headers", "array headers"} {
		if _, err := scanBounds([]byte(docs[name]), lockStructBounds); !errors.Is(err, ErrTooManyKeys) {
			t.Errorf("%s: scanBounds() = %v, want ErrTooManyKeys", name, err)
		}
	}
	// Bare repeats of an empty array child are not rejected here: the struct
	// decode never enters the unknown tables, so their keys are untracked
	// and each repeated lookup hits a one-entry list; the document is
	// genuinely cheap and struct bounds accept it. Map bounds still reject
	// it as policy (see TestCheckBoundsRejectsRepeatedHeaders), and
	// TestStructShapeWorkCoversTheDecoder proves the work still covers the
	// steps, so the acceptance is sound.
	layouts := repeatedHeaderDocs(repeatScale())
	for _, name := range []string{"array header after root siblings", "array element rebuilds children"} {
		if _, err := scanBounds([]byte(layouts[name]), lockStructBounds); !errors.Is(err, ErrTooManyKeys) {
			t.Errorf("%s: scanBounds() = %v, want ErrTooManyKeys", name, err)
		}
	}
	// Inline tables are charged in every scope, even under a header the
	// struct does not know: the guard exempts only plain entries there.
	first := []byte("[metadata]\nx = {" + strings.Repeat("a=1,", hostileTableEntries()) + "}\n")
	if _, err := scanBounds(first, lockStructBounds); !errors.Is(err, ErrTooManyKeys) {
		t.Errorf("first entry inline table: scanBounds() = %v, want ErrTooManyKeys", err)
	}
}

// TestCheckBoundsCountsEveryTableForm pins the work total for each way a
// lookup happens, so a form that drops out of the count fails here. Each
// total is worked out in the case: a header of s segments costs
// (s+1) * (distinct headers + widest scope), a plain entry of m segments costs
// m * (its scope's segments + distinct headers), and an inline entry costs
// m * (its inline table's segments).
func TestCheckBoundsCountsEveryTableForm(t *testing.T) {
	knownPackage := map[string]bool{"package": true}
	for _, tc := range []struct {
		name   string
		doc    string
		bounds Bounds
		work   int
	}{
		{"root keys", "a=1\nb=2\nc=3\n", testBounds, 1 + 2 + 3},
		{
			"keys reset at header", "[x]\na=1\nb=2\n[y]\nc=1\n", testBounds,
			2*1 + // [x]: 1 distinct, widest scope 0
				1*(1+1) + 1*(2+1) + // a, b: scope entries so far plus 1 distinct
				2*(2+2) + // [y]: 2 distinct, widest scope 2
				1*(1+2),
		}, // c
		{"dotted keys", "a.b=1\na.c=1\n", testBounds, 2*2 + 2*4},
		{"inline table", "d = {a=1, b=2, c=3}\nz=1\n", testBounds, 1 + (1 + 2 + 3) + 2},
		{"nested inline", "d = {a={b=1,c=2}}\n", testBounds, 1 + 1 + (1 + 2)},
		{"array of inline", "d = [{a=1},{a=2}]\n", testBounds, 1 + 1 + 1},
		{"distinct headers", "[a]\n[b]\n[c]\n", testBounds, 2*1 + 2*2 + 2*3},
		{"repeated array header", "[[p]]\n[[p]]\n[[p]]\n", testBounds, 3 * 2 * 1},
		{"dotted header", "[a.b.c]\n", testBounds, 4 * 1},
		{"string and comment", "a = \"b = 1\" # c = 2\n", testBounds, 1},
		{"header comment", "[a] # [b]\nx=1\n", testBounds, 2*1 + 1*(1+1)},
		{"header at eof", "[a]\n[b]", testBounds, 2*1 + 2*2},
		// KnownTables pins the decoder's real skip. Root keys and keys in a
		// known table are charged in full, known field or not; only plain
		// entries under a single-segment header naming no known table are
		// free. Quoted and dotted spellings stay charged (fail closed).
		{"known tables: root keys charged", "a=1\nb=2\nc=3\nd=4\n", Bounds{Depth: 64, KnownTables: knownPackage}, 1 + 2 + 3 + 4},
		{"known tables: package entries charged", "[[package]]\na=1\nb=2\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2*1 + 1*(1+1) + 1*(2+1)},
		// go-toml matches headers to struct fields case-insensitively, so a
		// case variant of a known table is entered and tracked.
		{"known tables: case-variant package charged", "[[Package]]\na=1\nb=2\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2*1 + 1*(1+1) + 1*(2+1)},
		{"known tables: case-variant unknown free", "[METADATA]\na=1\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2 * 1},
		{"known tables: unknown table free", "[metadata]\na=1\nb=2\nc=3\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2 * 1},
		{"known tables: unknown array table free", "[[bin]]\na=1\nb=2\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2 * 1},
		{"known tables: spaced unknown header free", "[ metadata ]\na=1\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2 * 1},
		{"known tables: quoted header charged", "[\"metadata\"]\na=1\nb=2\n", Bounds{Depth: 64, KnownTables: knownPackage}, 2*1 + 1*(1+1) + 1*(2+1)},
		{"known tables: dotted header charged", "[metadata.sub]\na=1\n", Bounds{Depth: 64, KnownTables: knownPackage}, 3*1 + 1*(1+1)},
		{"known tables: empty set charges all", "[metadata]\na=1\nb=2\n", Bounds{Depth: 64, KnownTables: map[string]bool{}}, 2*1 + 1*(1+1) + 1*(2+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.bounds.KeyWork = math.MaxInt
			got, err := scanBounds([]byte(tc.doc), tc.bounds)
			if err != nil {
				t.Fatalf("scanBounds() = %v", err)
			}
			if got.work != tc.work {
				t.Fatalf("work = %d, want %d", got.work, tc.work)
			}
		})
	}
}

// TestBoundsZeroFailsClosed: a caller that leaves a bound out gets the
// strictest reading, never an unlimited one.
func TestBoundsZeroFailsClosed(t *testing.T) {
	if err := CheckBounds([]byte("a = 1\n"), Bounds{Depth: 64}); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("CheckBounds(zero KeyWork) = %v, want ErrTooManyKeys", err)
	}
	if err := CheckBounds([]byte("a = [1]\n"), Bounds{KeyWork: 10}); !errors.Is(err, ErrTooDeep) {
		t.Fatalf("CheckBounds(zero Depth) = %v, want ErrTooDeep", err)
	}
	if err := CheckBounds([]byte("a = 1\n"), Bounds{Depth: -3, KeyWork: -3}); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("CheckBounds(negative) = %v, want ErrTooManyKeys", err)
	}
}

// targetTables returns n [target.'cfg(...)'.dependencies] sections of three
// keys each, the widest legal Cargo manifest layout.
func targetTables(n int) []byte {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "[target.'cfg(x%d)'.dependencies]\na = \"1\"\nb = \"1\"\nc = \"1\"\n", i)
	}
	return []byte(b.String())
}

// legalLockfileV1 returns a Cargo.lock v1 with n packages: each has a source,
// and [metadata] holds one checksum key per package.
func legalLockfileV1(n int) []byte {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, "[[package]]\nname = \"crate-%d\"\nversion = \"1.0.0\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n\n", i)
	}
	b.WriteString("[metadata]\n")
	for i := range n {
		fmt.Fprintf(&b, "\"checksum crate-%d 1.0.0 (registry+https://github.com/rust-lang/crates.io-index)\" = \"%064x\"\n", i, i)
	}
	return []byte(b.String())
}

// TestCheckBoundsPinsRepeatedHeaderCalibration is the numerical pin from
// #9937 (arbiter verdict B): the "array header after root siblings" layout at
// the ratified scale costs exactly 24,034,504 steps with repeats=0 — below
// the limit but close enough to catch calibration drift — and already exceeds
// the limit at repeats=200. The tuple assertion below is what freezes the
// scale: repeatScale() must stay (4900, 12_000, 0).
//
// Derivation (keywork.go header/plainKey charges; testBounds sets no known
// tables, so no scope is skipped):
//
//   - `[[package]]` opens the first distinct header with the widest scope
//     still 0: (1+1)*(1+0) = 2. `name = "a"` then holds scope 1 under 1
//     header: 1*(1+1) = 2. Subtotal 4, widest scope 1.
//   - Each of the 4900 `[cN]` siblings adds one distinct header with the
//     widest scope still 1, so the k-th header (k = 2..4901 distinct)
//     costs 2*(k+1): 6 + 8 + ... + 9804 = (6+9804)*4900/2 = 24,034,500.
//   - Total 24,034,504, inside (24_000_000, 25_000_000). The arbiter's
//     24,014,900 estimate is 19,604 short of the measured value; the exact
//     pin below is the observed scanBounds total, confirmed by hand against
//     the charge formulas above.
//
// Each repeated `[[package]]` block then costs a header rescan plus its key:
// 2*(4901+1) + 1*(1+4901) = 14,706, so repeats=200 adds ~2.9M and passes the
// 25M limit (rejection lands at work 25,000,198, just past the limit).
//
// Mutation check: dropping distinct to 4800 removes the top 100 headers
// (2*(4802+...+4901+100) = 970,500) for a total of 23,064,004, breaking the
// exact pin; even 4899 leaves 24,024,700, which only the
// exact pin catches. Lowering testWorkLimit to 24M rejects the repeats=0
// document, breaking the nil-error assertion; raising it to 30M accepts the
// repeats=200 document (26,975,704 uncapped), breaking the rejection.
func TestCheckBoundsPinsRepeatedHeaderCalibration(t *testing.T) {
	t.Parallel()
	distinct, repeats, elemKeys := repeatScale()
	if distinct != 4900 || repeats != 12_000 || elemKeys != 0 {
		t.Fatalf("repeatScale() = (%d, %d, %d), want arbiter-ratified (4900, 12000, 0) per #9937 verdict B: any change needs re-derivation + fresh arbiter review", distinct, repeats, elemKeys)
	}
	layouts := repeatedHeaderDocs(distinct, 0, 0)
	got, err := scanBounds([]byte(layouts["array header after root siblings"]), testBounds)
	if err != nil {
		t.Fatalf("scanBounds(repeats=0) = %v, want nil (work %d)", err, got.work)
	}
	const wantWork = 24_034_504
	if got.work != wantWork {
		t.Fatalf("work = %d, want %d", got.work, wantWork)
	}
	repeated := repeatedHeaderDocs(distinct, 200, 0)
	if _, err := scanBounds([]byte(repeated["array header after root siblings"]), testBounds); !errors.Is(err, ErrTooManyKeys) {
		t.Fatalf("scanBounds(repeats=200) = %v, want ErrTooManyKeys", err)
	}
}
