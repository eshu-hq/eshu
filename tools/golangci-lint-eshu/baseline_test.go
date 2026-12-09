// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/parser"
	"go/token"
	"os"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

// churnBaselineFor parses the churnorig fixture and returns the
// identity baseline that excuses exactly its one call site.
func churnBaselineFor(t *testing.T) map[string]map[string]bool {
	t.Helper()
	path := "testdata/src/internal/projector/churnorig/seed.go"
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	hits := clockHits(fset, f, src)
	if len(hits) != 1 {
		t.Fatalf("clockHits(churnorig) = %v, want 1 hit", hits)
	}
	return map[string]map[string]bool{
		"internal/projector/churnorig/seed.go": {hits[0].id: true},
		"internal/projector/churned/seed.go":   {hits[0].id: true},
	}
}

// TestClockChurn is the #12384 B1 regression: with the original call
// site's identity baselined, the untouched file stays green, but a
// net-zero churn (old call removed, new call in another function,
// same count of one) must still report.
func TestClockChurn(t *testing.T) {
	saved := baselineClockIDs
	baselineClockIDs = churnBaselineFor(t)
	defer func() { baselineClockIDs = saved }()
	analysistest.Run(t, analysistest.TestData(), ClockAnalyzer,
		"internal/projector/churnorig", "internal/projector/churned")
}

func clockIDs(t *testing.T, src string) []string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "seed.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, h := range clockHits(fset, f, []byte(src)) {
		ids = append(ids, h.id)
	}
	return ids
}

func TestClockIdentityStableUnderLineShift(t *testing.T) {
	base := "package p\n\nimport \"time\"\n\nfunc A() time.Time { return time.Now() }\n"
	shifted := "package p\n\n\n\n\n\nimport \"time\"\n\n// unrelated comment\nfunc A() time.Time { return time.Now() }\n"
	a, b := clockIDs(t, base), clockIDs(t, shifted)
	if len(a) != 1 || len(b) != 1 || a[0] != b[0] {
		t.Fatalf("identity drift under line shift: %v vs %v", a, b)
	}
}

func TestClockIdentityNamesFunction(t *testing.T) {
	src := "package p\n\nimport \"time\"\n\n" +
		"func A() time.Time { return time.Now() }\n" +
		"func B() time.Time { return time.Now() }\n"
	ids := clockIDs(t, src)
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("identical lines in different funcs share identity: %v", ids)
	}
}

func TestClockIdentityDisambiguatesDuplicates(t *testing.T) {
	src := "package p\n\nimport \"time\"\n\n" +
		"func A() (time.Time, time.Time) { return time.Now(), time.Now() }\n"
	ids := clockIDs(t, src)
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("duplicate call sites share identity: %v", ids)
	}
}

func TestNolintIdentityUsesFollowingLine(t *testing.T) {
	parse := func(src string) []string {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "seed.go", src, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		var ids []string
		for _, h := range nolintHits(fset, f, []byte(src)) {
			ids = append(ids, h.id)
		}
		return ids
	}
	a := parse("package p\n\nfunc A() {} //nolint:errcheck // legacy\n")
	b := parse("package p\n\nfunc B() {} //nolint:errcheck // legacy\n")
	if len(a) != 1 || len(b) != 1 || a[0] == b[0] {
		t.Fatalf("same directive on different code shares identity: %v vs %v", a, b)
	}
}

func TestNewUnknownAnalyzerFailsClosed(t *testing.T) {
	got, err := New(map[string]any{"analyzer": "nope"})
	if err == nil || len(got) != 0 {
		t.Fatalf("New(unknown) = %v, %v; want error and no analyzers", got, err)
	}
}
