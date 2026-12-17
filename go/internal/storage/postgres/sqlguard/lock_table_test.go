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

const lockTargetExpr = `(?:ONLY\s+)?(?:(?:"?[a-z_][a-z0-9_]*"?|%[0-9$]*[svIq])\s*\.\s*)?(?:"?[a-z_][a-z0-9_]*"?|%[0-9$]*[svIq])(?:\s*\*)?`

// lockTableExplicitExclusivePattern matches PostgreSQL LOCK [TABLE] statements
// specifying EXCLUSIVE, ACCESS EXCLUSIVE, or a dynamic format verb (%s/%v)
// mode. Postgres makes the TABLE keyword optional, so both "LOCK TABLE t IN
// EXCLUSIVE MODE" and "LOCK t IN EXCLUSIVE MODE" are caught.
var lockTableExplicitExclusivePattern = regexp.MustCompile(
	`(?i)\bLOCK\s+(?:TABLE\s+)?` + lockTargetExpr + `(?:\s*,\s*` + lockTargetExpr + `)*\s+IN\s+(?:ACCESS\s+EXCLUSIVE|EXCLUSIVE|%[0-9$]*[sv])\s+MODE\b`,
)

// lockTableDefaultExclusivePattern matches PostgreSQL LOCK [TABLE] statements
// that omit the IN <mode> MODE clause (PostgreSQL defaults to ACCESS EXCLUSIVE).
// It catches all SQL forms (TABLE, ONLY, NOWAIT, schema dot, double quotes,
// snake_case identifier, format verb) plus uppercase-keyword bare single-word
// statements (such as "LOCK items;"), while leaving lowercase 2-word English
// prose like "lock acquisition" unflagged.
var lockTableDefaultExclusivePattern = regexp.MustCompile(
	`(?i)^\s*LOCK\s+(?:TABLE\s+` + lockTargetExpr + `|ONLY\s+` + lockTargetExpr + `|` + lockTargetExpr + `\s+NOWAIT|(?:(?:"?[a-z_][a-z0-9_]*"?|%[0-9$]*[svIq])\s*\.\s*(?:"?[a-z_][a-z0-9_]*"?|%[0-9$]*[svIq])|"[a-z_][a-z0-9_]*"|[a-z][a-z0-9]*_[a-z0-9_]+|%[0-9$]*[svIq])(?:\s*\*)?)(?:\s*,\s*` + lockTargetExpr + `)*(?:\s+NOWAIT)?\s*$`,
)

// lockBareUpperDefaultExclusivePattern catches uppercase SQL "LOCK <ident>"
// (even for short single-word table names like "LOCK items" or "LOCK jobs;")
// without flagging lowercase English phrases such as "lock acquisition".
var lockBareUpperDefaultExclusivePattern = regexp.MustCompile(
	`^\s*LOCK\s+[a-zA-Z_][a-zA-Z0-9_]*(?:\s*\*)?(?:\s*,\s*[a-zA-Z_][a-zA-Z0-9_]*(?:\s*\*)?)*\s*$`,
)

// lockTableAllowlist pins the exact existing production Go call sites at HEAD.
// Any growth, new file, or unrecorded decrease fails TestNoNewProductionLockTableExclusive.
var lockTableExclusiveAllowlist = map[string]int{
	"go/internal/storage/postgres/rebuild/reset/claim_fence.go":        1,
	"go/internal/storage/postgres/repository_retirements_fence_sql.go": 1,
}

func scanLockTableExclusiveInLiterals(literals []goStringLiteral) (map[string]int, []string) {
	counts := make(map[string]int)
	var sites []string
	for _, lit := range literals {
		cleaned := stripSQLComments(lit.value)
		for _, stmt := range splitSQLStatements(cleaned) {
			noStrings := stripSQLSingleQuotedBodies(stmt.text)
			matched := false
			if loc := lockTableExplicitExclusivePattern.FindStringIndex(noStrings); loc != nil {
				matched = true
			} else if lockTableDefaultExclusivePattern.MatchString(noStrings) || lockBareUpperDefaultExclusivePattern.MatchString(noStrings) {
				matched = true
			}
			if !matched {
				continue
			}
			counts[lit.file]++
			matchLine := lit.line + stmt.startLine - 1
			snippet := collapseWhitespace(stmt.text, 120)
			sites = append(sites, fmt.Sprintf("%s:%d: %s", lit.file, matchLine, snippet))
		}
	}
	return counts, sites
}

// TestNoNewProductionLockTableExclusive sweeps every non-test Go source file
// under go/ (folding package-level const/var and immutable local string
// concatenations) and enforces the exact-count burn-down allowlist on runtime
// LOCK [TABLE] ... statements that take EXCLUSIVE or ACCESS EXCLUSIVE mode
// (including default-mode LOCK [TABLE] t;).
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
			"runtime LOCK [TABLE] EXCLUSIVE/ACCESS EXCLUSIVE guardrail failed (#12922):\n%s\n\nall matched sites:\n%s",
			strings.Join(violations, "\n"),
			strings.Join(sites, "\n"),
		)
	}
}

// TestLockTableExclusiveDetector proves RED-on-violation and GREEN-on-clean
// across explicit EXCLUSIVE/ACCESS EXCLUSIVE, omitted-TABLE, default-mode
// LOCK TABLE t [NOWAIT], fmt.Sprintf format templates, multi-statement, and
// comment/prose inputs.
func TestLockTableExclusiveDetector(t *testing.T) {
	t.Parallel()
	badLiterals := []goStringLiteral{
		{file: "a.go", line: 10, value: "LOCK TABLE fact_work_items IN EXCLUSIVE MODE"},
		{file: "b.go", line: 20, value: "LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE"},
		{file: "c.go", line: 30, value: "LOCK TABLE\n  ONLY public.fact_work_items\n  IN EXCLUSIVE MODE NOWAIT"},
		{file: "d.go", line: 40, value: "LOCK TABLE a IN EXCLUSIVE MODE; LOCK TABLE b IN ACCESS EXCLUSIVE MODE;"},
		{file: "e.go", line: 50, value: "LOCK TABLE fact_work_items;"},
		{file: "f.go", line: 60, value: "LOCK TABLE fact_work_items NOWAIT;"},
		{file: "g.go", line: 70, value: "LOCK fact_work_items IN EXCLUSIVE MODE;"},
		{file: "h.go", line: 80, value: "LOCK fact_work_items;"},
		{file: "i.go", line: 90, value: "LOCK TABLE %s IN %s MODE"},
		{file: "j.go", line: 100, value: "LOCK items;"},
		{file: "k.go", line: 110, value: "LOCK jobs"},
	}
	counts, sites := scanLockTableExclusiveInLiterals(badLiterals)
	wantCounts := map[string]int{
		"a.go": 1, "b.go": 1, "c.go": 1, "d.go": 2,
		"e.go": 1, "f.go": 1, "g.go": 1, "h.go": 1, "i.go": 1,
		"j.go": 1, "k.go": 1,
	}
	for file, want := range wantCounts {
		if counts[file] != want {
			t.Errorf("bad literal %s: got %d matches, want %d (sites=%v)", file, counts[file], want, sites)
		}
	}
	if len(sites) != 12 {
		t.Fatalf("bad literals total sites = %d, want 12 (%v)", len(sites), sites)
	}

	cleanLiterals := []goStringLiteral{
		{file: "clean1.go", line: 1, value: "LOCK TABLE eshu_search_index_terms IN SHARE MODE"},
		{file: "clean2.go", line: 2, value: "LOCK eshu_search_index_terms IN SHARE UPDATE EXCLUSIVE MODE"},
		{file: "clean3.go", line: 3, value: "-- LOCK TABLE fact_work_items IN EXCLUSIVE MODE\nSELECT 1"},
		{file: "clean4.go", line: 4, value: "/* LOCK TABLE fact_records IN ACCESS EXCLUSIVE MODE */\nSELECT 1"},
		{file: "clean5.go", line: 5, value: "s3 state lock table name must not be blank"},
		{file: "clean6.go", line: 6, value: "lock acquisition"},
	}
	cleanCounts, cleanSites := scanLockTableExclusiveInLiterals(cleanLiterals)
	if len(cleanCounts) != 0 || len(cleanSites) != 0 {
		t.Fatalf("clean literals flagged: counts=%v sites=%v", cleanCounts, cleanSites)
	}
}

// TestLockTableExclusiveGoFolding proves that package-level const, immutable
// package-level var, and immutable local string concatenations are folded and
// caught without double-counting, while Go comments and _test.go files stay
// ignored.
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
var varPrefix = "LOCK TABLE scope_generations "
const fullLock = "LOCK TABLE fact_records IN EXCLUSIVE MODE"

func queryConst() string {
	return lockPrefix + "IN EXCLUSIVE MODE"
}

func queryVar() string {
	return varPrefix + "IN EXCLUSIVE MODE"
}

func queryLocal() string {
	p := "LOCK TABLE ingestion_scopes "
	return p + "IN ACCESS EXCLUSIVE MODE"
}

func queryReusedConst() string {
	return fullLock + ";"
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
	if len(counts) != 1 || counts[wantFile] != 4 {
		t.Fatalf("folded scan counts = %v (sites=%v), want map[%s:4]", counts, sites, wantFile)
	}
	if !strings.Contains(sites[0], wantFile+":"+strconv.Itoa(9)) {
		t.Fatalf("first folded site = %q, want %s:9", sites[0], wantFile)
	}
	if violations := evaluateAllowlistRatchet(counts, map[string]int{}); len(violations) != 1 {
		t.Fatalf("empty allowlist violations = %v, want 1", violations)
	}
}
