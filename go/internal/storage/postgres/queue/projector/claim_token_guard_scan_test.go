// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The source scan both #11185 guards read: every package-level constant and
// variable initializer, with fragments from the same package and from other
// packages of the module resolved, so a statement is checked as it runs.

// sqlInitializer is one package-level constant or variable initializer and
// the file that declares it.
type sqlInitializer struct {
	path string
	expr ast.Expr
}

// sqlImport is one import of a file: its explicit alias ("" when none) and
// its path.
type sqlImport struct {
	alias, path string
}

// sqlPackage is one parsed package directory: its declared name, its
// initializers by name, and each file's imports.
type sqlPackage struct {
	name    string
	inits   map[string]sqlInitializer
	imports map[string][]sqlImport
}

// sqlScanner resolves initializer text across the package directories of one
// module. A package outside the module resolves to nothing.
type sqlScanner struct {
	module    string // module path from go.mod; "" when none was found
	moduleDir string
	packages  map[string]*sqlPackage // by directory
}

// newSQLScanner returns a scanner for the module that holds dir.
func newSQLScanner(dir string) (*sqlScanner, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	scanner := &sqlScanner{packages: map[string]*sqlPackage{}}
	for probe := abs; ; probe = filepath.Dir(probe) {
		if data, err := os.ReadFile(filepath.Join(probe, "go.mod")); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if module, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
					scanner.module = strings.Trim(strings.TrimSpace(module), `"`)
				}
			}
			scanner.moduleDir = probe
			break
		}
		if filepath.Dir(probe) == probe {
			break
		}
	}
	return scanner, nil
}

// load parses the non-test Go files of one directory, once.
func (s *sqlScanner) load(dir string) (*sqlPackage, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if pkg, ok := s.packages[dir]; ok {
		return pkg, nil
	}
	pkg := &sqlPackage{inits: map[string]sqlInitializer{}, imports: map[string][]sqlImport{}}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		path := filepath.Join(dir, name)
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		pkg.name = file.Name.Name
		for _, spec := range file.Imports {
			imported := sqlImport{}
			imported.path, _ = strconv.Unquote(spec.Path.Value)
			if spec.Name != nil {
				imported.alias = spec.Name.Name
			}
			pkg.imports[path] = append(pkg.imports[path], imported)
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
				for i, ident := range value.Names {
					if i < len(value.Values) {
						pkg.inits[ident.Name] = sqlInitializer{path: path, expr: value.Values[i]}
					}
				}
			}
		}
	}
	s.packages[dir] = pkg
	return pkg, nil
}

// importedPackage returns the in-module package that file refers to as
// qualifier, by explicit alias or by the imported package's declared name.
func (s *sqlScanner) importedPackage(pkg *sqlPackage, file, qualifier string) (string, *sqlPackage) {
	if s.module == "" {
		return "", nil
	}
	for _, spec := range pkg.imports[file] {
		rel, ok := strings.CutPrefix(spec.path, s.module+"/")
		if !ok || (spec.alias != "" && spec.alias != qualifier) {
			continue
		}
		dir := filepath.Join(s.moduleDir, filepath.FromSlash(rel))
		imported, err := s.load(dir)
		if err != nil || (spec.alias == "" && imported.name != qualifier) {
			continue
		}
		return dir, imported
	}
	return "", nil
}

// text returns the string text of expr, read in file of the package in dir:
// string literals, the operands of +, and package-level identifiers and
// in-module qualified identifiers resolved to their own text. resolving holds
// the initializers being expanded, so a cycle stops instead of recursing.
// Calls and other expressions are not evaluated and read as "".
func (s *sqlScanner) text(expr ast.Expr, dir, file string, resolving map[string]bool) string {
	pkg := s.packages[dir]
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
			return s.text(e.X, dir, file, resolving) + s.text(e.Y, dir, file, resolving)
		}
	case *ast.ParenExpr:
		return s.text(e.X, dir, file, resolving)
	case *ast.Ident:
		return s.resolve(dir, pkg, e.Name, resolving)
	case *ast.SelectorExpr:
		if qualifier, ok := e.X.(*ast.Ident); ok {
			if importedDir, imported := s.importedPackage(pkg, file, qualifier.Name); imported != nil {
				return s.resolve(importedDir, imported, e.Sel.Name, resolving)
			}
		}
	}
	return ""
}

// resolve returns the text of the initializer name in pkg (declared in dir).
func (s *sqlScanner) resolve(dir string, pkg *sqlPackage, name string, resolving map[string]bool) string {
	init, ok := pkg.inits[name]
	key := dir + ":" + name
	if !ok || resolving[key] {
		return ""
	}
	resolving[key] = true
	defer delete(resolving, key)
	return s.text(init.expr, dir, init.path, resolving)
}

// sqlDeclarations returns the text of every package-level constant and
// variable initializer in the non-test Go files under root (recursively when
// recurse is set), keyed by "path:name" with path as the walk reports it.
func sqlDeclarations(t *testing.T, root string, recurse bool) map[string]string {
	t.Helper()
	scanner, err := newSQLScanner(root)
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	decls := map[string]string{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if path != root && (!recurse || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		pkg, err := scanner.load(path)
		if err != nil {
			return err
		}
		dir, err := filepath.Abs(path)
		if err != nil {
			return err
		}
		for name, init := range pkg.inits {
			text := scanner.text(init.expr, dir, init.path, map[string]bool{dir + ":" + name: true})
			if text != "" {
				decls[filepath.Join(path, filepath.Base(init.path))+":"+name] = text
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	return decls
}

// writeGuardScanFile writes one Go source file for a guard-scan fixture.
func writeGuardScanFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestProjectorGuardScanResolvesFragments is the seeded RED/GREEN pair for the
// source scan both #11185 guards read: a lowering assignment or an unscoped
// fence that lives in a +-concatenated fragment, declared in another file of
// the same package, must reach the guard; a same-named fragment in a
// subpackage must not leak into this package's statements.
func TestProjectorGuardScanResolvesFragments(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	fragments := filepath.Join(root, "fragments.go")
	writeGuardScanFile(t, fragments, "package scratch\n\n"+
		"const lowerFragment = \"status = 'pending', attempt_count = 0\"\n\n"+
		"const unscopedFenceFragment = \"AND lease_owner = $4 AND attempt_count = $5\"\n\n"+
		"const (\n\tstageFragment = \"'projector'\"\n\tnestedFragment = \" SET \" + lowerFragment\n)\n")
	// Fragments in other packages of the same module resolve through the
	// importing file's imports, by alias or by the package's declared name.
	writeGuardScanFile(t, filepath.Join(root, "go.mod"), "module example.com/scratch\n\ngo 1.22\n")
	writeGuardScanFile(t, filepath.Join(root, "shared", "shared.go"), "package shared\n\n"+
		"const LowerAssignments = \"attempt_count = 0, updated_at = $2\"\n")
	writeGuardScanFile(t, filepath.Join(root, "named", "named.go"), "package fragments\n\n"+
		"const UnscopedFence = \"AND lease_owner = $4 AND attempt_count = $5\"\n")
	queries := filepath.Join(root, "queries.go")
	writeGuardScanFile(t, queries, "package scratch\n\n"+
		"import (\n\tqueuestore \"example.com/scratch/shared\"\n\t\"example.com/scratch/named\"\n)\n\n"+
		"const selectorReopenQuery = \"UPDATE fact_work_items SET status = 'pending', \" + queuestore.LowerAssignments + \" WHERE stage = 'projector'\"\n\n"+
		"var selectorFenceQuery = \"UPDATE fact_work_items SET status = 'failed' WHERE stage = 'projector' \" + fragments.UnscopedFence\n\n"+
		"const reopenQuery = \"UPDATE fact_work_items SET \" + lowerFragment + \" WHERE stage = 'projector'\"\n\n"+
		"var nestedQuery = (\"UPDATE fact_work_items\" + nestedFragment) + \" WHERE stage = \" + stageFragment\n\n"+
		"var fenceQuery = (\"UPDATE fact_work_items SET status = 'failed' WHERE stage = 'projector' \") + unscopedFenceFragment\n\n"+
		"const scopedQuery = \"UPDATE fact_work_items SET status = 'failed' WHERE work_item_id = $6 \" + unscopedFenceFragment\n")
	sub := filepath.Join(root, "sub", "sub.go")
	writeGuardScanFile(t, sub, "package sub\n\n"+
		"const lowerFragment = \"status = 'pending'\"\n\n"+
		"const subQuery = \"UPDATE fact_work_items SET \" + lowerFragment + \" WHERE stage = 'projector'\"\n")

	for _, recurse := range []bool{false, true} {
		decls := sqlDeclarations(t, root, recurse)
		for _, name := range []string{"reopenQuery", "nestedQuery", "selectorReopenQuery"} {
			if !lowersProjectorAttemptCount(decls[queries+":"+name]) {
				t.Errorf("recurse=%v: lowering guard missed the assignment %s takes from a fragment:\n%s",
					recurse, name, decls[queries+":"+name])
			}
		}
		for _, name := range []string{"fenceQuery", "selectorFenceQuery"} {
			if total, unscoped := projectorAttemptFences(decls[queries+":"+name]); total != 1 || unscoped != 1 {
				t.Errorf("recurse=%v: fence guard on %s = %d fence(s), %d unscoped, want 1 and 1:\n%s",
					recurse, name, total, unscoped, decls[queries+":"+name])
			}
		}
		if total, unscoped := projectorAttemptFences(decls[queries+":scopedQuery"]); total != 1 || unscoped != 0 {
			t.Errorf("recurse=%v: fence guard on scopedQuery = %d fence(s), %d unscoped, want 1 and 0:\n%s",
				recurse, total, unscoped, decls[queries+":scopedQuery"])
		}
		if !recurse {
			continue
		}
		text, ok := decls[sub+":subQuery"]
		if !ok {
			t.Fatalf("recursive scan did not read the subpackage statement (got %d declarations)", len(decls))
		}
		if lowersProjectorAttemptCount(text) {
			t.Errorf("subpackage statement resolved a fragment from its parent package:\n%s", text)
		}
	}
}
