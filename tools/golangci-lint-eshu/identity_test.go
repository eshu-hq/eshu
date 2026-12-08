// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// The tests in this file are the reviewer's probe table for the
// #12384 narrowed recurrence: identities keyed by func plus the
// hash of the single carrying line (clock) or by linters plus that
// hash alone (nolint) let a brand-new violation inherit a deleted
// twin's baseline entry whenever the carrying lines are identical
// and the ordinal multiset is preserved. Statement-span identities
// guarantee non-growth of the excused identity multiset, nothing
// more: they fail every net-growth and every
// different-statement-text churn shape, and pass only edits that
// preserve a file's identity multiset:
//
//   - net-zero, new function: FAIL (TestClockChurn in
//     baseline_test.go)
//   - net-zero, same func, new statement, identical line: FAIL
//     (W1, below)
//   - net-zero, nolint identical line moved across funcs: FAIL
//   - net-zero, closure to closure, while the surrounding
//     literals are unchanged: FAIL
//   - net+1: FAIL
//   - condition placement changes identity: FAIL
//     (TestClockConditionPlacementChangesIdentity)
//   - identical statement relocated within the same func
//     (straight-line reposition, into a branch or loop body, or
//     back out): PASS by design
//     (TestClockIdenticalStatementRelocationPassesByDesign,
//     TestNolintIdenticalStatementRelocationPassesByDesign)
//   - identical statement as a clock if/for init clause: PASS by
//     design (TestClockIdenticalStatementAsInitClausePassesByDesign)
//   - literal deleted and recreated at the same ordinal with an
//     identical innermost statement: PASS by design
//     (TestClockLiteralRecreatedAtSameOrdinalPassesByDesign,
//     TestNolintLiteralRecreatedAtSameOrdinalPassesByDesign)
//   - pure deletion: pass
//   - +50 line shift: pass
//   - enclosing-func rename: FAIL until the baseline line is
//     updated (documented behavior)

func nolintIDs(t *testing.T, src string) []string {
	t.Helper()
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

// unbaselined simulates the ratchet: orig identities form the
// baseline; it returns churned identities no baseline entry
// matches (what the analyzer would report).
func unbaselined(orig, churned []string) []string {
	base := map[string]bool{}
	for _, id := range orig {
		base[id] = true
	}
	var out []string
	for _, id := range churned {
		if !base[id] {
			out = append(out, id)
		}
	}
	return out
}

// w1Source mirrors WorkloadMaterializationHandler.Handle: one
// function holding several call statements whose argument line
// `time.Now().UTC(),` is byte-identical, differing only in callee
// arguments around it.
func w1Source(callees ...string) string {
	var b strings.Builder
	b.WriteString("package p\n\nimport \"time\"\n\n")
	b.WriteString("func Handle() {\n")
	for _, callee := range callees {
		b.WriteString("\tpublish(\n\t\t\"" + callee + "\",\n\t\ttime.Now().UTC(),\n\t)\n")
	}
	b.WriteString("}\n\nfunc publish(string, time.Time) {}\n")
	return b.String()
}

// TestClockSameFuncStatementChurnW1 is the proven bypass: delete
// one of the identical carrying-line sites and add a brand-new one
// (new statement, identical `time.Now().UTC(),` line) in the same
// function. The count is unchanged; the ratchet must still report.
func TestClockSameFuncStatementChurnW1(t *testing.T) {
	orig := clockIDs(t, w1Source("a", "b", "c", "d", "e", "f", "g", "h", "i", "j"))
	// Site "c" deleted, brand-new site "z" appended: 10 sites again.
	churned := clockIDs(t, w1Source("a", "b", "d", "e", "f", "g", "h", "i", "j", "z"))
	if len(orig) != 10 || len(churned) != 10 {
		t.Fatalf("hits = %d orig, %d churned; want 10 and 10", len(orig), len(churned))
	}
	if got := unbaselined(orig, churned); len(got) != 1 {
		t.Fatalf("W1 churn unbaselined = %v, want exactly the new site", got)
	}
}

// TestClockIdenticalLineDistinctStatements: identical carrying
// lines in different statements of one function must not share an
// identity (the root fact behind W1).
func TestClockIdenticalLineDistinctStatements(t *testing.T) {
	ids := clockIDs(t, w1Source("a", "b"))
	if len(ids) != 2 || ids[0] == ids[1] {
		t.Fatalf("identical lines in distinct statements share identity: %v", ids)
	}
}

// TestNolintCrossFuncIdenticalLineChurn: the old nolint identity
// had no function component, so an identical suppressed statement
// under the same directive moved to another function inherited the
// baseline entry.
func TestNolintCrossFuncIdenticalLineChurn(t *testing.T) {
	orig := nolintIDs(t, "package p\n\nfunc A() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc B() int { return 0 }\n\nfunc f() int { return 1 }\n")
	churned := nolintIDs(t, "package p\n\nfunc A() int { return 0 }\n\nfunc B() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc f() int { return 1 }\n")
	if got := unbaselined(orig, churned); len(got) != 1 {
		t.Fatalf("cross-func nolint churn unbaselined = %v, want 1", got)
	}
}

// TestClosureToClosureMove: func literals used to share the name
// Outer/func(), so moving a violation from one closure to a
// sibling closure kept its identity. Literal ordinals must split
// them, for clock calls and nolint directives alike.
func TestClosureToClosureMove(t *testing.T) {
	// Each closure body sits on its own lines, so the violating
	// statement (`return time.Now()`) is byte-identical in both
	// versions; only the literal ordinal can distinguish them.
	head := "package p\n\nimport \"time\"\n\nfunc Outer() {\n"
	orig := clockIDs(t, head+"\ta := func() time.Time {\n\t\treturn time.Now()\n\t}\n\t_ = a\n\tb := func() time.Time {\n\t\treturn time.Time{}\n\t}\n\t_ = b\n}\n")
	moved := clockIDs(t, head+"\ta := func() time.Time {\n\t\treturn time.Time{}\n\t}\n\t_ = a\n\tb := func() time.Time {\n\t\treturn time.Now()\n\t}\n\t_ = b\n}\n")
	if got := unbaselined(orig, moved); len(got) != 1 {
		t.Fatalf("clock closure-to-closure move unbaselined = %v, want 1", got)
	}

	nHead := "package p\n\nfunc Outer() {\n"
	inFirst := "\tg := func() int {\n\t\treturn f() //nolint:errcheck // legacy\n\t}\n\t_ = g\n\th := func() int { return 0 }\n\t_ = h\n}\n\nfunc f() int { return 1 }\n"
	inSecond := "\tg := func() int { return 0 }\n\t_ = g\n\th := func() int {\n\t\treturn f() //nolint:errcheck // legacy\n\t}\n\t_ = h\n}\n\nfunc f() int { return 1 }\n"
	a, b := nolintIDs(t, nHead+inFirst), nolintIDs(t, nHead+inSecond)
	if got := unbaselined(a, b); len(got) != 1 {
		t.Fatalf("nolint closure-to-closure move unbaselined = %v, want 1 (ids %v vs %v)", got, a, b)
	}
}

// TestClockNetPlusOneFails: one more copy of an identical
// statement must report (the extra ordinal is unbaselined).
func TestClockNetPlusOneFails(t *testing.T) {
	orig := clockIDs(t, w1Source("a", "a"))
	churned := clockIDs(t, w1Source("a", "a", "a"))
	if got := unbaselined(orig, churned); len(got) != 1 {
		t.Fatalf("net+1 unbaselined = %v, want 1", got)
	}
}

// TestPureDeletionPasses: removing a baselined site leaves a stale
// entry but never reports.
func TestPureDeletionPasses(t *testing.T) {
	orig := clockIDs(t, w1Source("a", "b", "c"))
	churned := clockIDs(t, w1Source("a", "c"))
	if got := unbaselined(orig, churned); len(got) != 0 {
		t.Fatalf("clock pure deletion unbaselined = %v, want none", got)
	}
	nOrig := nolintIDs(t, "package p\n\nfunc A() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc f() int { return 1 }\n")
	nChurned := nolintIDs(t, "package p\n\nfunc A() int { return 0 }\n\nfunc f() int { return 1 }\n")
	if got := unbaselined(nOrig, nChurned); len(got) != 0 {
		t.Fatalf("nolint pure deletion unbaselined = %v, want none", got)
	}
}

// TestFiftyLineShiftPasses: a +50 line insertion above the sites
// keeps every identity.
func TestFiftyLineShiftPasses(t *testing.T) {
	orig := w1Source("a", "b")
	shifted := strings.Replace(orig, "func Handle()", strings.Repeat("// filler\n", 50)+"func Handle()", 1)
	if got := unbaselined(clockIDs(t, orig), clockIDs(t, shifted)); len(got) != 0 {
		t.Fatalf("clock +50 line shift unbaselined = %v, want none", got)
	}
	nOrig := "package p\n\nfunc A() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc f() int { return 1 }\n"
	nShifted := strings.Replace(nOrig, "func A()", strings.Repeat("// filler\n", 50)+"func A()", 1)
	if got := unbaselined(nolintIDs(t, nOrig), nolintIDs(t, nShifted)); len(got) != 0 {
		t.Fatalf("nolint +50 line shift unbaselined = %v, want none", got)
	}
}

// TestFuncRenameChangesIdentity records the documented behavior:
// identities name the enclosing function, so renaming it reports
// its baselined sites until the baseline lines are updated in the
// same commit.
func TestFuncRenameChangesIdentity(t *testing.T) {
	orig := w1Source("a")
	renamed := strings.Replace(orig, "func Handle()", "func HandleRenamed()", 1)
	if got := unbaselined(clockIDs(t, orig), clockIDs(t, renamed)); len(got) != 1 {
		t.Fatalf("clock rename unbaselined = %v, want the renamed site to report", got)
	}
	nOrig := "package p\n\nfunc A() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc f() int { return 1 }\n"
	nRenamed := strings.Replace(nOrig, "func A()", "func ARenamed()", 1)
	if got := unbaselined(nolintIDs(t, nOrig), nolintIDs(t, nRenamed)); len(got) != 1 {
		t.Fatalf("nolint rename unbaselined = %v, want 1", got)
	}
}

// TestClockIdenticalStatementRelocationPassesByDesign pins the
// documented pass-by-design: moving a textually identical
// innermost statement within the same function preserves the
// file's identity multiset, so the ratchet stays green.
func TestClockIdenticalStatementRelocationPassesByDesign(t *testing.T) {
	head := "package p\n\nimport \"time\"\n\nfunc Handle() {\n"
	decl := "\n\nfunc publish(string, time.Time) {}\n"
	straight := head + "\tpublish(\"a\", time.Now().UTC())\n\t_ = 1\n}" + decl
	repositioned := head + "\t_ = 1\n\tpublish(\"a\", time.Now().UTC())\n}" + decl
	ifBranch := head + "\tif true {\n\t\tpublish(\"a\", time.Now().UTC())\n\t}\n\t_ = 1\n}" + decl
	forBody := head + "\tfor i := 0; i < 1; i++ {\n\t\tpublish(\"a\", time.Now().UTC())\n\t}\n\t_ = 1\n}" + decl
	cases := []struct {
		name    string
		orig    string
		churned string
	}{
		{"straight->straight repositioned", straight, repositioned},
		{"straight->if-branch", straight, ifBranch},
		{"straight->for-body", straight, forBody},
		{"branch->straight unwrap", ifBranch, straight},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig, churned := clockIDs(t, tc.orig), clockIDs(t, tc.churned)
			if len(orig) != 1 || len(churned) != 1 {
				t.Fatalf("hits = %d orig, %d churned; want exactly the baselined hit count of 1 each", len(orig), len(churned))
			}
			if got := unbaselined(orig, churned); len(got) != 0 {
				t.Fatalf("identical-statement relocation unbaselined = %v, want none (pass by design)", got)
			}
		})
	}
}

// TestClockIdenticalStatementAsInitClausePassesByDesign pins the
// documented clock-scoped pass-by-design: a clock call's init
// clause is its own statement, so the identical init clause of a
// new if/for preserves the identity.
func TestClockIdenticalStatementAsInitClausePassesByDesign(t *testing.T) {
	straight := "package p\n\nimport \"time\"\n\nfunc Handle() {\n\tt := time.Now()\n\t_ = t\n}\n"
	cases := []struct {
		name    string
		churned string
	}{
		{"if-init", "package p\n\nimport \"time\"\n\nfunc Handle() {\n\tif t := time.Now(); true {\n\t\t_ = t\n\t}\n}\n"},
		{"for-init", "package p\n\nimport \"time\"\n\nfunc Handle() {\n\tfor t := time.Now(); false; {\n\t\t_ = t\n\t\tbreak\n\t}\n}\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig, churned := clockIDs(t, straight), clockIDs(t, tc.churned)
			if len(orig) != 1 || len(churned) != 1 {
				t.Fatalf("hits = %d orig, %d churned; want exactly the baselined hit count of 1 each", len(orig), len(churned))
			}
			if got := unbaselined(orig, churned); len(got) != 0 {
				t.Fatalf("identical init-clause unbaselined = %v, want none (pass by design)", got)
			}
		})
	}
}

// TestClockLiteralRecreatedAtSameOrdinalPassesByDesign pins the
// documented pass-by-design: a violation in a function literal
// that is deleted and recreated at the same literal ordinal,
// carrying a textually identical innermost statement, preserves
// the identity multiset.
func TestClockLiteralRecreatedAtSameOrdinalPassesByDesign(t *testing.T) {
	head := "package p\n\nimport \"time\"\n\nfunc Outer() {\n"
	tail := "\n\tb := func() time.Time {\n\t\treturn time.Time{}\n\t}\n\t_ = b\n}\n"
	orig := head + "\ta := func() time.Time {\n\t\treturn time.Now()\n\t}\n\t_ = a" + tail
	churned := head + "\tz := func() time.Time {\n\t\treturn time.Now()\n\t}\n\t_ = z" + tail
	origIDs, churnedIDs := clockIDs(t, orig), clockIDs(t, churned)
	if len(origIDs) != 1 || len(churnedIDs) != 1 {
		t.Fatalf("hits = %d orig, %d churned; want exactly the baselined hit count of 1 each", len(origIDs), len(churnedIDs))
	}
	if got := unbaselined(origIDs, churnedIDs); len(got) != 0 {
		t.Fatalf("literal recreated at same ordinal unbaselined = %v, want none (pass by design)", got)
	}
}

// TestClockConditionPlacementChangesIdentity is the negative
// control for the init-clause pin above: for a clock call in an
// if/for condition, the innermost statement is the whole compound
// statement, so editing the compound statement (here, the branch
// body) while the carrying line stays identical changes the
// identity and must report.
func TestClockConditionPlacementChangesIdentity(t *testing.T) {
	orig := "package p\n\nimport \"time\"\n\nfunc Handle() {\n\tif time.Now().IsZero() {\n\t\t_ = 1\n\t}\n}\n"
	churned := "package p\n\nimport \"time\"\n\nfunc Handle() {\n\tif time.Now().IsZero() {\n\t\t_ = 2\n\t}\n}\n"
	origIDs, churnedIDs := clockIDs(t, orig), clockIDs(t, churned)
	if len(origIDs) != 1 || len(churnedIDs) != 1 {
		t.Fatalf("hits = %d orig, %d churned; want 1 and 1", len(origIDs), len(churnedIDs))
	}
	if got := unbaselined(origIDs, churnedIDs); len(got) != 1 {
		t.Fatalf("condition-placement churn unbaselined = %v, want exactly the recreated site", got)
	}
}

// TestNolintIdenticalStatementRelocationPassesByDesign pins the
// documented pass-by-design for eshunolint: moving a textually
// identical suppressed statement from straight-line code into a
// branch of the same function preserves the identity multiset.
func TestNolintIdenticalStatementRelocationPassesByDesign(t *testing.T) {
	orig := "package p\n\nfunc A() int {\n\treturn f() //nolint:errcheck // legacy\n}\n\nfunc f() int { return 1 }\n"
	churned := "package p\n\nfunc A() int {\n\tif true {\n\t\treturn f() //nolint:errcheck // legacy\n\t}\n\treturn 0\n}\n\nfunc f() int { return 1 }\n"
	origIDs, churnedIDs := nolintIDs(t, orig), nolintIDs(t, churned)
	if len(origIDs) != 1 || len(churnedIDs) != 1 {
		t.Fatalf("hits = %d orig, %d churned; want exactly the baselined hit count of 1 each", len(origIDs), len(churnedIDs))
	}
	if got := unbaselined(origIDs, churnedIDs); len(got) != 0 {
		t.Fatalf("nolint identical-statement relocation unbaselined = %v, want none (pass by design)", got)
	}
}

// TestNolintLiteralRecreatedAtSameOrdinalPassesByDesign pins the
// documented pass-by-design for eshunolint: a directive in a
// function literal that is deleted and recreated at the same
// literal ordinal, suppressing a textually identical statement,
// preserves the identity multiset.
func TestNolintLiteralRecreatedAtSameOrdinalPassesByDesign(t *testing.T) {
	head := "package p\n\nfunc Outer() {\n"
	tail := "\n\th := func() int { return 0 }\n\t_ = h\n}\n\nfunc f() int { return 1 }\n"
	orig := head + "\tg := func() int {\n\t\treturn f() //nolint:errcheck // legacy\n\t}\n\t_ = g" + tail
	churned := head + "\tz := func() int {\n\t\treturn f() //nolint:errcheck // legacy\n\t}\n\t_ = z" + tail
	origIDs, churnedIDs := nolintIDs(t, orig), nolintIDs(t, churned)
	if len(origIDs) != 1 || len(churnedIDs) != 1 {
		t.Fatalf("hits = %d orig, %d churned; want exactly the baselined hit count of 1 each", len(origIDs), len(churnedIDs))
	}
	if got := unbaselined(origIDs, churnedIDs); len(got) != 0 {
		t.Fatalf("nolint literal recreated at same ordinal unbaselined = %v, want none (pass by design)", got)
	}
}
