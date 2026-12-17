// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sqlguard

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// minGoStringLiterals is the floor on production Go string literals the
// repo sweeps must examine. It prevents a broken root path or AST walker from
// passing vacuously (mirrors md5SweepMinLiterals in parent package postgres).
const minGoStringLiterals = 1000

// minMigrationsSQLFiles and minSchemaSQLFiles keep SQL directory sweeps from
// passing vacuously if a root path drifts.
const (
	minMigrationsSQLFiles = 100
	minSchemaSQLFiles     = 20
)

// goStringLiteral is one folded Go string value examined by a static sweep,
// with its repo-root-relative forward-slash path and 1-based starting line.
type goStringLiteral struct {
	value  string
	file   string
	line   int
	origin string
}

type parsedGoFile struct {
	path string
	dir  string
	fset *token.FileSet
	file *ast.File
}

// repoRootFromTest resolves the repository root from
// go/internal/storage/postgres/sqlguard and verifies go/go.mod exists there.
func repoRootFromTest(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("working directory: %v", err)
	}
	root := filepath.Clean(filepath.Join(dir, "..", "..", "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go", "go.mod")); err != nil {
		t.Fatalf("resolved repo root %q missing go/go.mod: %v", root, err)
	}
	return root
}

// foldStringLiteral returns the value of a string literal, a package-level
// string constant known to resolve, or a + chain of them. Non-foldable shapes
// report false so ast.Inspect descends into their sub-expressions instead of
// dropping fragments.
func foldStringLiteral(n ast.Node, resolve func(string) (string, bool)) (string, bool) {
	switch x := n.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.Ident:
		return resolve(x.Name)
	case *ast.ParenExpr:
		return foldStringLiteral(x.X, resolve)
	case *ast.BinaryExpr:
		if x.Op != token.ADD {
			return "", false
		}
		l, lok := foldStringLiteral(x.X, resolve)
		r, rok := foldStringLiteral(x.Y, resolve)
		return l + r, lok && rok
	}
	return "", false
}

var (
	repoGoLiteralsOnce sync.Once
	repoGoLiterals     []goStringLiteral
	repoGoLiteralsErr  error
)

// repoGoStringLiterals parses non-test Go string literals under <repoRoot>/go
// once per test binary so multiple parallel sweeps share one AST walk.
func repoGoStringLiterals(t *testing.T, repoRoot string) []goStringLiteral {
	t.Helper()
	repoGoLiteralsOnce.Do(func() {
		repoGoLiterals, repoGoLiteralsErr = collectGoStringLiteralsChecked(repoRoot, filepath.Join(repoRoot, "go"))
	})
	if repoGoLiteralsErr != nil {
		t.Fatalf("collect repo Go string literals: %v", repoGoLiteralsErr)
	}
	return repoGoLiterals
}

// collectGoStringLiterals parses every non-test .go file under root (skipping
// testdata/) and returns every outermost folded string literal with its
// repo-root-relative origin.
func collectGoStringLiterals(t *testing.T, repoRoot, root string) []goStringLiteral {
	t.Helper()
	literals, err := collectGoStringLiteralsChecked(repoRoot, root)
	if err != nil {
		t.Fatalf("%v", err)
	}
	return literals
}

func collectGoStringLiteralsChecked(repoRoot, root string) ([]goStringLiteral, error) {
	var files []parsedGoFile
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return fmt.Errorf("parse %s: %w", path, err)
		}
		files = append(files, parsedGoFile{
			path: path,
			dir:  filepath.Dir(path),
			fset: fset,
			file: parsed,
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk Go sources under %s: %w", root, err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].path < files[j].path })

	consts := map[string]map[string]string{} // package dir -> const name -> value
	resolver := func(dir string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			v, ok := consts[dir][name]
			return v, ok
		}
	}
	for pass := 0; pass < 6; pass++ {
		changed := false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || gen.Tok != token.CONST {
					continue
				}
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) == 0 || len(vs.Names) != len(vs.Values) {
						continue
					}
					for i, name := range vs.Names {
						if text, ok := foldStringLiteral(vs.Values[i], resolver(pf.dir)); ok {
							if consts[pf.dir] == nil {
								consts[pf.dir] = map[string]string{}
							}
							if prev, exists := consts[pf.dir][name.Name]; !exists || prev != text {
								consts[pf.dir][name.Name] = text
								changed = true
							}
						}
					}
				}
			}
		}
		if !changed {
			break
		}
	}

	var literals []goStringLiteral
	for _, pf := range files {
		rel, err := filepath.Rel(repoRoot, pf.path)
		if err != nil {
			return nil, fmt.Errorf("relativize %s: %w", pf.path, err)
		}
		relSlash := filepath.ToSlash(rel)
		ast.Inspect(pf.file, func(node ast.Node) bool {
			if _, isIdent := node.(*ast.Ident); isIdent {
				return true
			}
			value, ok := foldStringLiteral(node, resolver(pf.dir))
			if !ok {
				return true
			}
			line := pf.fset.Position(node.Pos()).Line
			literals = append(literals, goStringLiteral{
				value:  value,
				file:   relSlash,
				line:   line,
				origin: relSlash + ":" + strconv.Itoa(line),
			})
			return false
		})
	}
	return literals, nil
}

// collectSQLFiles recursively collects every .sql file under root, sorted.
func collectSQLFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk SQL root %s: %v", root, err)
	}
	sort.Strings(files)
	return files
}

// parseMigrationNumber parses the leading numeric prefix of a migration file
// basename (for example "525_foo.sql" -> 525, "525b_foo.sql" -> 525).
func parseMigrationNumber(filename string) (int, bool) {
	base := filepath.Base(filename)
	end := 0
	for end < len(base) && base[end] >= '0' && base[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	n, err := strconv.Atoi(base[:end])
	if err != nil {
		return 0, false
	}
	return n, true
}

// evaluateAllowlistRatchet enforces a shrink-only per-file count ratchet:
//   - any unlisted file with actual > 0 fails;
//   - any listed file with actual > allowed fails;
//   - any listed file with actual == 0 fails (stale allowlist entry).
//
// Partial burn-down (0 < actual < allowed) passes so incremental cleanup inside
// a multi-site file does not block unrelated work; once a file reaches 0, the
// stale-entry failure forces removing it from the allowlist.
func evaluateAllowlistRatchet(actual map[string]int, allowlist map[string]int) []string {
	keys := make(map[string]struct{}, len(actual)+len(allowlist))
	for k := range actual {
		keys[k] = struct{}{}
	}
	for k := range allowlist {
		keys[k] = struct{}{}
	}
	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	var violations []string
	for _, file := range sorted {
		got := actual[file]
		allowed, listed := allowlist[file]
		switch {
		case !listed && got > 0:
			violations = append(violations, fmt.Sprintf("%s: unlisted file has %d match(es)", file, got))
		case listed && got > allowed:
			violations = append(violations, fmt.Sprintf("%s: match count increased to %d (allowlist ceiling %d)", file, got, allowed))
		case listed && got == 0:
			violations = append(violations, fmt.Sprintf("%s: stale allowlist entry (allowlist %d, actual 0); remove it to lock in burn-down", file, allowed))
		}
	}
	return violations
}

func collapseWhitespace(s string, maxLen int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if maxLen > 0 && len(collapsed) > maxLen {
		return collapsed[:maxLen] + "..."
	}
	return collapsed
}

func TestParseMigrationNumber(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		want   int
		wantOK bool
	}{
		{"525_new.sql", 525, true},
		{"525b_followup.sql", 525, true},
		{"003b_eshu_search_index.sql", 3, true},
		{"524_fact_records_partition_cutover.sql", 524, true},
		{"README.md", 0, false},
		{"no_prefix.sql", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseMigrationNumber(tc.name)
		if got != tc.want || ok != tc.wantOK {
			t.Errorf("parseMigrationNumber(%q) = (%d, %v), want (%d, %v)", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestEvaluateAllowlistRatchet(t *testing.T) {
	t.Parallel()
	allow := map[string]int{"a.go": 2, "b.go": 1}

	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2, "b.go": 1}, allow); len(v) != 0 {
		t.Fatalf("exact match failed: %v", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 1, "b.go": 1}, allow); len(v) != 0 {
		t.Fatalf("partial burn-down failed: %v", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2, "b.go": 1, "c.go": 1}, allow); len(v) != 1 || !strings.Contains(v[0], "unlisted") {
		t.Fatalf("unlisted file violations = %v, want 1 unlisted failure", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 3, "b.go": 1}, allow); len(v) != 1 || !strings.Contains(v[0], "increased") {
		t.Fatalf("count increase violations = %v, want 1 increase failure", v)
	}
	if v := evaluateAllowlistRatchet(map[string]int{"a.go": 2}, allow); len(v) != 1 || !strings.Contains(v[0], "stale") {
		t.Fatalf("stale allowlist violations = %v, want 1 stale failure", v)
	}
}
