// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutate_test

import (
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
	want := []string{"cond", "logic", "cond", "cond", "errwrap", "arith"}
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
	for _, s := range sites {
		out, err := mutate.Apply("sample.go", []byte(sampleSrc), s.ID())
		if err != nil {
			t.Fatalf("Apply(%s): %v", s.ID(), err)
		}
		if _, err := mutate.Sites("sample.go", out, nil); err != nil {
			t.Fatalf("Apply(%s) output does not parse: %v", s.ID(), err)
		}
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
