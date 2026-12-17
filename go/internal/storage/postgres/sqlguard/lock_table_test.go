// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// lockTableExclusivePattern matches runtime SQL statements taking an EXCLUSIVE
// or ACCESS EXCLUSIVE table lock. Table-wide exclusive locks stall every
// concurrent claim/enqueue/writer lane (#12922, #12919); new production Go
// code must not introduce them.
var lockTableExclusivePattern = regexp.MustCompile(`(?i)\bLOCK\s+TABLE\b[^;]*\bIN\s+(?:ACCESS\s+EXCLUSIVE|EXCLUSIVE)\s+MODE\b`)

// lockTableExclusiveAllowlist pins the exact existing production Go call sites
// at HEAD. Entries can only shrink: new files, count increases, or stale
// zero-match entries all fail TestNoNewProductionLockTableExclusive.
var lockTableExclusiveAllowlist = map[string]int{
	"go/internal/storage/postgres/rebuild/reset/claim_fence.go":        1,
	"go/internal/storage/postgres/repository_retirements_fence_sql.go": 1,
}

func scanLockTableExclusiveInLiterals(literals []goStringLiteral) (map[string]int, []string) {
	counts := make(map[string]int)
	var sites []string
	for _, lit := range literals {
		cleaned := stripSQLComments(lit.value)
		matches := lockTableExclusivePattern.FindAllStringIndex(cleaned, -1)
		if len(matches) == 0 {
			continue
		}
		counts[lit.file] += len(matches)
		for _, loc := range matches {
			matchLine := lit.line + strings.Count(cleaned[:loc[0]], "\n")
			snippet := collapseWhitespace(cleaned[loc[0]:loc[1]], 120)
			sites = append(sites, fmt.Sprintf("%s:%d: %s", lit.file, matchLine, snippet))
		}
	}
	return counts, sites
}

// TestNoNewProductionLockTableExclusive sweeps every non-test Go source file
// under go/ (folding package-level string constants and + concatenations) and
// enforces the shrink-only allowlist on runtime LOCK TABLE ... IN
// (ACCESS EXCLUSIVE|EXCLUSIVE) MODE statements.
func TestNoNewProductionLockTableExclusive(t *testing.T) {
	t.Parallel()
	repoRoot := repoRootFromTest(t)
	literals := repoGoStringLiterals(t, repoRoot)
	if len(literals) < minGoStringLiterals {
		t.Fatalf("examined %d Go string literals, want at least %d", len(literals), minGoStringLiterals)
	}
	t.Logf("lock-table guardrail examined %d Go string literals", len(literals))

	counts, sites := scanLockTableExclusiveInLiterals(literals)
	if violations := evaluateAllowlistRatchet(counts, lockTableExclusiveAllowlist); len(violations) > 0 {
		t.Fatalf(
			"runtime LOCK TABLE ... IN [ACCESS] EXCLUSIVE MODE guardrail failed (#12922):\n%s\n\nall matched sites:\n%s",
			strings.Join(violations, "\n"),
			strings.Join(sites, "\n"),
		)
	}
}

// TestLockTableExclusiveDetector proves RED-on-violation and GREEN-on-clean
// across single-line, multi-line, ACCESS EXCLUSIVE, multi-statement, and
// comment-only inputs.
func TestLockTableExclusiveDetector(t *testing.T) {
	t.Parallel()
	badLiterals := []goStringLiteral{
		{file: "a.go", line: 10, value: "LOCK TABLE fact_work_items IN EXCLUSIVE MODE"},
		{file: "b.go", line: 20, value: "LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE"},
		{file: "c.go", line: 30, value: "LOCK TABLE\n  ONLY public.fact_work_items\n  IN EXCLUSIVE MODE NOWAIT"},
		{file: "d.go", line: 40, value: "LOCK TABLE a IN EXCLUSIVE MODE; LOCK TABLE b IN ACCESS EXCLUSIVE MODE;"},
	}
	counts, sites := scanLockTableExclusiveInLiterals(badLiterals)
	wantCounts := map[string]int{"a.go": 1, "b.go": 1, "c.go": 1, "d.go": 2}
	for file, want := range wantCounts {
		if counts[file] != want {
			t.Errorf("bad literal %s: got %d matches, want %d (sites=%v)", file, counts[file], want, sites)
		}
	}
	if len(sites) != 5 {
		t.Fatalf("bad literals total sites = %d, want 5 (%v)", len(sites), sites)
	}

	cleanLiterals := []goStringLiteral{
		{file: "clean1.go", line: 1, value: "LOCK TABLE eshu_search_index_terms IN SHARE MODE"},
		{file: "clean2.go", line: 2, value: "-- LOCK TABLE fact_work_items IN EXCLUSIVE MODE\nSELECT 1"},
		{file: "clean3.go", line: 3, value: "/* LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE */\nSELECT 1"},
		{file: "clean4.go", line: 4, value: "s3 state lock table name must not be blank"},
	}
	cleanCounts, cleanSites := scanLockTableExclusiveInLiterals(cleanLiterals)
	if len(cleanCounts) != 0 || len(cleanSites) != 0 {
		t.Fatalf("clean literals flagged: counts=%v sites=%v", cleanCounts, cleanSites)
	}
}

// TestLockTableExclusiveGoFolding proves that package-level const + literal
// concatenations are folded and caught, while Go comments and _test.go files
// are ignored.
func TestLockTableExclusiveGoFolding(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	pkgDir := filepath.Join(root, "go", "internal", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir sample: %v", err)
	}
	prodSrc := `package sample

// LOCK TABLE fact_work_items IN EXCLUSIVE MODE (Go comment must not match)
const lockPrefix = "LOCK TABLE fact_work_items "

func query() string {
	return lockPrefix + "IN EXCLUSIVE MODE"
}
`
	testSrc := `package sample

const ignoredInTests = "LOCK TABLE fact_work_items IN ACCESS EXCLUSIVE MODE"
`
	if err := os.WriteFile(filepath.Join(pkgDir, "sample.go"), []byte(prodSrc), 0o600); err != nil {
		t.Fatalf("write sample.go: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "sample_test.go"), []byte(testSrc), 0o600); err != nil {
		t.Fatalf("write sample_test.go: %v", err)
	}

	literals := collectGoStringLiterals(t, root, filepath.Join(root, "go"))
	counts, sites := scanLockTableExclusiveInLiterals(literals)
	wantFile := "go/internal/sample/sample.go"
	if len(counts) != 1 || counts[wantFile] != 1 {
		t.Fatalf("folded scan counts = %v (sites=%v), want map[%s:1]", counts, sites, wantFile)
	}
	if !strings.Contains(sites[0], wantFile+":"+strconv.Itoa(7)) {
		t.Fatalf("folded site = %q, want %s:7", sites[0], wantFile)
	}
	if violations := evaluateAllowlistRatchet(counts, map[string]int{}); len(violations) != 1 {
		t.Fatalf("empty allowlist violations = %v, want 1", violations)
	}
}
