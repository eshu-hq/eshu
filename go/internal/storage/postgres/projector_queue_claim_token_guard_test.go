// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// The #11185 source guards. Every projector worker in a process shares one
// lease owner, so a projector claim is identified by its work row and the
// attempt it took: every fence must name work_item_id, and no writer may lower
// a projector row's attempt_count. Both guards read the shipped SQL from
// source, so a new statement is checked without being listed here.

// sqlLiteralText returns the string-literal text of a constant or variable
// initializer, concatenating the literal operands of + and skipping
// identifiers and calls. The fence and lowering patterns sit inside literals,
// so a shared fragment such as priorFailureWorkSQL does not hide them.
func sqlLiteralText(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return ""
		}
		text, err := strconv.Unquote(e.Value)
		if err != nil {
			return ""
		}
		return text
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			return sqlLiteralText(e.X) + sqlLiteralText(e.Y)
		}
	case *ast.ParenExpr:
		return sqlLiteralText(e.X)
	}
	return ""
}

// sqlDeclarations returns every package-level constant and variable
// initializer in the non-test Go files under root (recursively when recurse
// is set), keyed by "path:name".
func sqlDeclarations(t *testing.T, root string, recurse bool) map[string]string {
	t.Helper()
	decls := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (!recurse || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
				continue
			}
			for _, spec := range gen.Specs {
				value, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for i, name := range value.Names {
					if i < len(value.Values) {
						if text := sqlLiteralText(value.Values[i]); text != "" {
							decls[path+":"+name.Name] = text
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	return decls
}

var (
	// projectorAttemptFencePattern matches the owner-and-attempt fence of a
	// projector work row; only projector statements fence on attempt_count.
	projectorAttemptFencePattern = regexp.MustCompile(`lease_owner = \$\d+\s+AND (?:work\.)?attempt_count = \$\d+`)
	// rowScopedFencePattern is that fence followed by the work row id.
	rowScopedFencePattern = regexp.MustCompile(`lease_owner = \$\d+\s+AND (?:work\.)?attempt_count = \$\d+\s+AND (?:work\.)?work_item_id = \$\d+`)
	// attemptAssignmentPattern matches an attempt_count assignment at the start
	// of a SET-list line (after an optional SET), with its right-hand side up
	// to the next assignment. A predicate (AND attempt_count = 0) never starts
	// a line.
	attemptAssignmentPattern = regexp.MustCompile(`(?ms)^\s*(?:SET\s+)?attempt_count\s*=\s*(CASE\b.*?\bEND|[^,\n]*)`)
	loweringValuePattern     = regexp.MustCompile(`(?:^|\bTHEN|\bELSE)\s*0\b`)
)

// fenceSitesWithoutRowID counts the projector attempt fences in text that do
// not also name work_item_id.
func fenceSitesWithoutRowID(text string) int {
	return len(projectorAttemptFencePattern.FindAllString(text, -1)) - len(rowScopedFencePattern.FindAllString(text, -1))
}

// lowersProjectorAttemptCount reports whether a statement that writes
// projector rows assigns attempt_count a literal 0, directly or in a CASE arm.
func lowersProjectorAttemptCount(text string) bool {
	if !strings.Contains(text, "'projector'") {
		return false
	}
	for _, match := range attemptAssignmentPattern.FindAllStringSubmatch(text, -1) {
		if loweringValuePattern.MatchString(strings.TrimSpace(match[1])) {
			return true
		}
	}
	return false
}

// TestProjectorFenceGuardsCatchSeededViolations is the seeded RED/GREEN pair
// for both guards' matchers.
func TestProjectorFenceGuardsCatchSeededViolations(t *testing.T) {
	t.Parallel()

	unscoped := "WHERE stage = 'projector'\n  AND lease_owner = $4\n  AND attempt_count = $5\n  AND status IN ('claimed')"
	scoped := "WHERE stage = 'projector'\n  AND work.lease_owner = $4\n  AND work.attempt_count = $5\n  AND work.work_item_id = $6"
	if fenceSitesWithoutRowID(unscoped) != 1 || fenceSitesWithoutRowID(scoped) != 0 {
		t.Fatalf("fence matcher: unscoped=%d scoped=%d, want 1 and 0",
			fenceSitesWithoutRowID(unscoped), fenceSitesWithoutRowID(scoped))
	}
	for name, text := range map[string]string{
		"plain":    "INSERT INTO fact_work_items VALUES ('projector') ON CONFLICT DO UPDATE\nSET status = 'pending',\n    attempt_count = 0,\n",
		"case arm": "SELECT 'projector'\nSET attempt_count = CASE\n        WHEN status = 'succeeded' THEN 0\n        ELSE attempt_count\n    END,\n",
	} {
		if !lowersProjectorAttemptCount(text) {
			t.Fatalf("lowering matcher missed the seeded %s violation:\n%s", name, text)
		}
	}
	for name, text := range map[string]string{
		"raise":     "SELECT 'projector'\nSET attempt_count = GREATEST(attempt_count, 1),\n",
		"keep case": "SELECT 'projector'\nSET attempt_count = CASE\n        WHEN stage = 'projector' THEN GREATEST(attempt_count, 1)\n        ELSE attempt_count\n    END,\n",
		"predicate": "SELECT 'projector' WHERE stage = 'projector'\n      AND work.attempt_count = 0\n",
		"reducer":   "SET attempt_count = 0,\n",
	} {
		if lowersProjectorAttemptCount(text) {
			t.Fatalf("lowering matcher flagged the clean %s statement:\n%s", name, text)
		}
	}
}

// TestEveryProjectorFenceNamesWorkItemID fails when a projector statement
// fences on lease_owner and attempt_count without the work row id: a stale
// holder of one row would then match a sibling row of the same scope
// generation claimed at the same attempt (#11185 trace F1c).
func TestEveryProjectorFenceNamesWorkItemID(t *testing.T) {
	t.Parallel()

	var fenced []string
	for name, text := range sqlDeclarations(t, ".", false) {
		if !projectorAttemptFencePattern.MatchString(text) {
			continue
		}
		fenced = append(fenced, name[strings.LastIndex(name, ":")+1:])
		if n := fenceSitesWithoutRowID(text); n != 0 {
			t.Errorf("%s has %d projector fence site(s) without work_item_id", name, n)
		}
	}
	// The scan must find the shipped fences, or it proves nothing.
	for _, want := range []string{
		"ackProjectorWorkItemQuery", "heartbeatProjectorWorkQuery", "retryProjectorWorkQuery",
		"retryProjectorWorkWithAdmissionWaitQuery", "retryProjectorWorkWithSourcePacedWaitQuery",
		"failProjectorWorkQuery", "markProjectorAckSupersededQuery", "supersedeRunningProjectorWorkQuery",
		"markProjectorDeltaBaselineRefusedQuery", "markProjectionWriteStartedQuery",
	} {
		if !slices.Contains(fenced, want) {
			t.Errorf("fence scan did not find %s (found %v)", want, fenced)
		}
	}
}

// TestNoWriterLowersProjectorAttemptCount fails when any statement that writes
// projector rows assigns attempt_count 0: attempt_count is the claim fence,
// and a lowered count lets a stale holder of an earlier claim match a later
// claim of the same row (#11185 traces F1a and F1b). It covers this package,
// its subpackages, and the admin store's replay.
func TestNoWriterLowersProjectorAttemptCount(t *testing.T) {
	t.Parallel()

	decls := sqlDeclarations(t, ".", true)
	for name, text := range sqlDeclarations(t, filepath.Join("..", "..", "query", "admin", "store"), false) {
		decls[name] = text
	}
	scanned := 0
	for name, text := range decls {
		if strings.Contains(text, "'projector'") && strings.Contains(text, "attempt_count") {
			scanned++
		}
		if lowersProjectorAttemptCount(text) {
			t.Errorf("%s lowers a projector row's attempt_count, the claim fence", name)
		}
	}
	if scanned == 0 {
		t.Fatal("the lowering scan read no projector statement")
	}
}
