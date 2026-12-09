// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutate_test

import (
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/tools/go-mutate/mutate"
)

const sampleSrc = `package fixture

import "fmt"

var errSentinel = fmt.Errorf("sentinel")

func classify(n int, ok bool) string {
	if n == 0 {
		return "zero"
	}
	if n > 0 && ok {
		return "small"
	}
	if n != 999 {
		return "plain"
	}
	return fmt.Errorf("bad %d: %w", n, errSentinel).Error()
}

func add(a, b int) int {
	return a + b
}

func enabled() bool {
	return true
}
`

// TestSitesFindsEachOperatorClass proves the enumerator reports one site
// per mutation opportunity in source order with stable line:col:OP IDs.
func TestSitesFindsEachOperatorClass(t *testing.T) {
	sites, err := mutate.Sites("sample.go", []byte(sampleSrc), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range sites {
		got = append(got, s.Op)
	}
	// Pre-order walk: the outer && reports before the inner > on line 11.
	want := []string{"cond", "logic", "cond", "cond", "errwrap", "arith", "bool"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ops = %v, want %v", got, want)
	}
	if sites[0].Line != 8 || sites[1].Line != 11 || sites[2].Line != 11 {
		t.Fatalf("first sites at lines %d,%d,%d, want 8,11,11", sites[0].Line, sites[1].Line, sites[2].Line)
	}
	for _, s := range sites {
		if s.ID() == "" || s.Desc == "" {
			t.Fatalf("site missing ID/desc: %+v", s)
		}
	}
}

// TestSitesRespectsChangedLines proves diff scoping: only sites whose line
// falls in the changed set are reported.
func TestSitesRespectsChangedLines(t *testing.T) {
	changed := map[int]bool{8: true}
	sites, err := mutate.Sites("sample.go", []byte(sampleSrc), changed)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 || sites[0].Op != "cond" || sites[0].Line != 8 {
		t.Fatalf("scoped sites = %+v, want the single line-8 cond site", sites)
	}
}

// TestApplyRewritesExactlyOneSite proves each operator rewrites its node,
// the output still parses, and untouched lines are byte-identical.
func TestApplyRewritesExactlyOneSite(t *testing.T) {
	sites, err := mutate.Sites("sample.go", []byte(sampleSrc), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Expected mutant text of the addressed line per site ID. Each entry
	// pins the flipped operator AND any siblings sharing the line
	// (notably "11:7:cond" keeps &&), so a same-line double rewrite or a
	// silent no-op fails the comparison.
	wantLine := map[string]string{
		"8:7:cond":      "\tif n != 0 {",
		"11:11:logic":   "\tif n > 0 || ok {",
		"11:7:cond":     "\tif n <= 0 && ok {",
		"14:7:cond":     "\tif n == 999 {",
		"17:20:errwrap": "\treturn fmt.Errorf(\"bad %d: %v\", n, errSentinel).Error()",
		"21:11:arith":   "\treturn a - b",
		"25:9:bool":     "\treturn false",
	}
	if len(sites) != len(wantLine) {
		t.Fatalf("sites = %v, want %d sites covering %v", sites, len(wantLine), wantLine)
	}
	srcLines := strings.Split(string(sampleSrc), "\n")
	origKeys := lineOpKeys(sites)
	for _, s := range sites {
		out, err := mutate.Apply("sample.go", []byte(sampleSrc), s.ID())
		if err != nil {
			t.Fatalf("Apply(%s): %v", s.ID(), err)
		}
		mutantSites, err := mutate.Sites("sample.go", out, nil)
		if err != nil {
			t.Fatalf("Apply(%s) output does not parse: %v", s.ID(), err)
		}
		outLines := strings.Split(string(out), "\n")
		if len(outLines) != len(srcLines) {
			t.Fatalf("Apply(%s) changed line count %d -> %d", s.ID(), len(srcLines), len(outLines))
		}
		for i := range srcLines {
			if i+1 == s.Line {
				continue
			}
			if srcLines[i] != outLines[i] {
				t.Fatalf("Apply(%s) touched line %d:\n got %q\nwant %q", s.ID(), i+1, outLines[i], srcLines[i])
			}
		}
		want, ok := wantLine[s.ID()]
		if !ok {
			t.Fatalf("no expected mutant line for site %s", s.ID())
		}
		if outLines[s.Line-1] != want {
			t.Fatalf("Apply(%s) line %d =\n got %q\nwant %q", s.ID(), s.Line, outLines[s.Line-1], want)
		}
		// Exactly-one: every off-target site survives with its exact
		// ID, and the line:OP multiset minus the addressed rewrite is
		// unchanged. Columns compare exactly off-target; on the target
		// line only line:OP is compared because a width-changing flip
		// (">" -> "<=") shifts sibling columns on that line
		// (11:11:logic becomes 11:12:logic).
		assertOffTargetIDs(t, sites, mutantSites, s)
		assertLineOpMultiset(t, origKeys, lineOpKeys(mutantSites), s)
	}
	out, err := mutate.Apply("sample.go", []byte(sampleSrc), sites[0].ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "n != 0") {
		t.Fatalf("cond apply did not flip == to !=:\n%s", out)
	}
	logicOut, err := mutate.Apply("sample.go", []byte(sampleSrc), sites[1].ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logicOut), "n > 0 || ok") {
		t.Fatalf("logic apply did not flip && to ||:\n%s", logicOut)
	}
	wrapOut, err := mutate.Apply("sample.go", []byte(sampleSrc), sites[4].ID())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(wrapOut), "%w") || !strings.Contains(string(wrapOut), "%v") {
		t.Fatalf("errwrap apply did not drop %%w:\n%s", wrapOut)
	}
	arithOut, err := mutate.Apply("sample.go", []byte(sampleSrc), sites[5].ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(arithOut), "a - b") {
		t.Fatalf("arith apply did not flip + to -:\n%s", arithOut)
	}
	boolOut, err := mutate.Apply("sample.go", []byte(sampleSrc), sites[6].ID())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(boolOut), "return false") {
		t.Fatalf("bool apply did not flip true to false:\n%s", boolOut)
	}
}

// lineOpKey renders a site as line:OP, ignoring the column.
func lineOpKey(s mutate.Site) string {
	return strconv.Itoa(s.Line) + ":" + s.Op
}

// lineOpKeys renders sites as a sorted line:OP multiset.
func lineOpKeys(sites []mutate.Site) []string {
	keys := make([]string, 0, len(sites))
	for _, s := range sites {
		keys = append(keys, lineOpKey(s))
	}
	sort.Strings(keys)
	return keys
}

// assertLineOpMultiset proves (mutant sites - addressed) == (original
// sites - addressed) as line:OP multisets: exactly one site's class
// changed, none added or lost. The addressed key is removed once from
// each side; an errwrap rewrite drops its key from the mutant side, so
// its removal there is a no-op.
func assertLineOpMultiset(t *testing.T, orig, mutant []string, addressed mutate.Site) {
	t.Helper()
	want := removeOne(append([]string(nil), orig...), lineOpKey(addressed))
	got := removeOne(append([]string(nil), mutant...), lineOpKey(addressed))
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Apply(%s) site multiset drift:\n got %v\nwant %v", addressed.ID(), got, want)
	}
}

// assertOffTargetIDs proves every site off the addressed line survives
// with its exact line:col:OP address: no second rewrite elsewhere.
func assertOffTargetIDs(t *testing.T, orig, mutant []mutate.Site, addressed mutate.Site) {
	t.Helper()
	var want, got []string
	for _, s := range orig {
		if s.Line != addressed.Line {
			want = append(want, s.ID())
		}
	}
	for _, s := range mutant {
		if s.Line != addressed.Line {
			got = append(got, s.ID())
		}
	}
	sort.Strings(want)
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("Apply(%s) off-target sites drift:\n got %v\nwant %v", addressed.ID(), got, want)
	}
}

// removeOne drops the first occurrence of key, or nothing when absent.
func removeOne(keys []string, key string) []string {
	for i, k := range keys {
		if k == key {
			return append(keys[:i], keys[i+1:]...)
		}
	}
	return keys
}

// TestApplyPreservesComments proves directives survive Apply verbatim:
// a stripped //go:build line would compile an excluded file (a false
// kill), and a stripped //go:embed line would break the build.
func TestApplyPreservesComments(t *testing.T) {
	src := "//go:build linux\n\npackage fixture\n\nimport _ \"embed\"\n\n//go:embed data.txt\nvar data string\n\n// keep reports whether n is positive.\nfunc keep(n int) bool {\n\treturn n > 0\n}\n"
	sites, err := mutate.Sites("tagged.go", []byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(sites) != 1 {
		t.Fatalf("sites = %+v, want the single cond site", sites)
	}
	out, err := mutate.Apply("tagged.go", []byte(src), sites[0].ID())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"//go:build linux", "//go:embed data.txt", "// keep reports whether n is positive.", "n <= 0"} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("Apply output missing %q:\n%s", want, out)
		}
	}
}

// TestApplyUnknownSiteFailsClosed proves an unparsable or unknown site ID
// is an error, never a silent no-op rewrite.
func TestApplyUnknownSiteFailsClosed(t *testing.T) {
	if _, err := mutate.Apply("sample.go", []byte(sampleSrc), "bogus"); err == nil {
		t.Fatal("Apply(bogus) succeeded, want error")
	}
	if _, err := mutate.Apply("sample.go", []byte("package p\nfunc f( {"), "1:1:cond"); err == nil {
		t.Fatal("Apply over broken source succeeded, want error")
	}
}
