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

// foldStringLiteral returns the value of a string literal, a known constant or
// immutable string binding, or a + chain of them. Non-foldable shapes report
// false so AST inspection descends into their sub-expressions instead of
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

// collectReferencedIdents records every identifier referenced inside a folded
// expression so its declaration RHS is not double-counted when already folded
// into a + concatenation at a use site.
func collectReferencedIdents(n ast.Node, out map[string]struct{}) {
	ast.Inspect(n, func(cur ast.Node) bool {
		if id, ok := cur.(*ast.Ident); ok {
			out[id.Name] = struct{}{}
		}
		return true
	})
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

// findMutatedIdents returns identifier names assigned to (=, +=, etc.) or
// having their address taken (&x) anywhere inside root. Used so package-level
// var and local string folding only resolves bindings that are never mutated.
func findMutatedIdents(root ast.Node) map[string]struct{} {
	mutated := map[string]struct{}{}
	ast.Inspect(root, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok != token.DEFINE {
				for _, lhs := range x.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						mutated[id.Name] = struct{}{}
					}
				}
			}
		case *ast.UnaryExpr:
			if x.Op == token.AND {
				if id, ok := x.X.(*ast.Ident); ok {
					mutated[id.Name] = struct{}{}
				}
			}
		}
		return true
	})
	return mutated
}

// collectLocalStringBindings scans a function body for immutable local string
// declarations (p := "..." or var p = "...") so local prefix + suffix chains
// fold alongside package-level const/var declarations.
func collectLocalStringBindings(body *ast.BlockStmt, pkgResolve func(string) (string, bool)) (map[string]string, map[ast.Expr]string) {
	if body == nil {
		return nil, nil
	}
	mutated := findMutatedIdents(body)
	defCounts := map[string]int{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			if x.Tok == token.DEFINE {
				for _, lhs := range x.Lhs {
					if id, ok := lhs.(*ast.Ident); ok {
						defCounts[id.Name]++
					}
				}
			}
		case *ast.ValueSpec:
			for _, name := range x.Names {
				defCounts[name.Name]++
			}
		}
		return true
	})
	locals := map[string]string{}
	declRHS := map[ast.Expr]string{}
	resolve := func(name string) (string, bool) {
		if v, ok := locals[name]; ok {
			return v, true
		}
		return pkgResolve(name)
	}
	for pass := 0; pass < 4; pass++ {
		changed := false
		ast.Inspect(body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if x.Tok != token.DEFINE || len(x.Lhs) != len(x.Rhs) {
					return true
				}
				for i, lhs := range x.Lhs {
					id, ok := lhs.(*ast.Ident)
					if !ok || id.Name == "_" || defCounts[id.Name] != 1 {
						continue
					}
					if _, isMut := mutated[id.Name]; isMut {
						continue
					}
					if text, ok := foldStringLiteral(x.Rhs[i], resolve); ok {
						if prev, exists := locals[id.Name]; !exists || prev != text {
							locals[id.Name] = text
							declRHS[x.Rhs[i]] = id.Name
							changed = true
						}
					}
				}
			case *ast.ValueSpec:
				if len(x.Names) == 0 || len(x.Names) != len(x.Values) {
					return true
				}
				for i, name := range x.Names {
					if name.Name == "_" || defCounts[name.Name] != 1 {
						continue
					}
					if _, isMut := mutated[name.Name]; isMut {
						continue
					}
					if text, ok := foldStringLiteral(x.Values[i], resolve); ok {
						if prev, exists := locals[name.Name]; !exists || prev != text {
							locals[name.Name] = text
							declRHS[x.Values[i]] = name.Name
							changed = true
						}
					}
				}
			}
			return true
		})
		if !changed {
			break
		}
	}
	return locals, declRHS
}

func collectGoStringLiteralsChecked(repoRoot, root string) ([]goStringLiteral, error) {
	files, err := parseNonTestGoFiles(root)
	if err != nil {
		return nil, err
	}
	pkgBindings, pkgDeclRHS := resolvePackageStringBindings(files)
	pkgResolver := func(dir string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			v, ok := pkgBindings[dir][name]
			return v, ok
		}
	}
	foldedPkgNames := collectFoldedPackageRefs(files, pkgResolver)

	var literals []goStringLiteral
	for _, pf := range files {
		rel, err := filepath.Rel(repoRoot, pf.path)
		if err != nil {
			return nil, fmt.Errorf("relativize %s: %w", pf.path, err)
		}
		relSlash := filepath.ToSlash(rel)
		literals = append(literals, extractFileGoLiterals(pf, relSlash, pkgResolver(pf.dir), pkgDeclRHS, foldedPkgNames[pf.dir])...)
	}
	return literals, nil
}

func parseNonTestGoFiles(root string) ([]parsedGoFile, error) {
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
	return files, nil
}

func resolvePackageStringBindings(files []parsedGoFile) (map[string]map[string]string, map[ast.Expr]string) {
	pkgMutated := map[string]map[string]struct{}{}
	for _, pf := range files {
		if pkgMutated[pf.dir] == nil {
			pkgMutated[pf.dir] = map[string]struct{}{}
		}
		for name := range findMutatedIdents(pf.file) {
			pkgMutated[pf.dir][name] = struct{}{}
		}
	}

	pkgBindings := map[string]map[string]string{}
	pkgDeclRHS := map[ast.Expr]string{}
	resolver := func(dir string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			v, ok := pkgBindings[dir][name]
			return v, ok
		}
	}
	for pass := 0; pass < 6; pass++ {
		changed := false
		for _, pf := range files {
			for _, decl := range pf.file.Decls {
				gen, ok := decl.(*ast.GenDecl)
				if !ok || (gen.Tok != token.CONST && gen.Tok != token.VAR) {
					continue
				}
				for _, spec := range gen.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok || len(vs.Names) == 0 || len(vs.Names) != len(vs.Values) {
						continue
					}
					for i, name := range vs.Names {
						if name.Name == "_" {
							continue
						}
						if gen.Tok == token.VAR {
							if _, isMut := pkgMutated[pf.dir][name.Name]; isMut {
								continue
							}
						}
						if text, ok := foldStringLiteral(vs.Values[i], resolver(pf.dir)); ok {
							if pkgBindings[pf.dir] == nil {
								pkgBindings[pf.dir] = map[string]string{}
							}
							if prev, exists := pkgBindings[pf.dir][name.Name]; !exists || prev != text {
								pkgBindings[pf.dir][name.Name] = text
								pkgDeclRHS[vs.Values[i]] = name.Name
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
	return pkgBindings, pkgDeclRHS
}

func collectFoldedPackageRefs(files []parsedGoFile, pkgResolver func(string) func(string) (string, bool)) map[string]map[string]struct{} {
	foldedPkgNames := map[string]map[string]struct{}{}
	for _, pf := range files {
		if foldedPkgNames[pf.dir] == nil {
			foldedPkgNames[pf.dir] = map[string]struct{}{}
		}
		resolvePkg := pkgResolver(pf.dir)
		ast.Inspect(pf.file, func(node ast.Node) bool {
			switch x := node.(type) {
			case *ast.BinaryExpr:
				if x.Op == token.ADD {
					if _, ok := foldStringLiteral(x, resolvePkg); ok {
						collectReferencedIdents(x, foldedPkgNames[pf.dir])
						return false
					}
				}
			case *ast.FuncDecl:
				collectBodyFoldedRefs(x.Body, resolvePkg, foldedPkgNames[pf.dir])
			case *ast.FuncLit:
				collectBodyFoldedRefs(x.Body, resolvePkg, foldedPkgNames[pf.dir])
			}
			return true
		})
	}
	return foldedPkgNames
}

func collectBodyFoldedRefs(body *ast.BlockStmt, resolvePkg func(string) (string, bool), out map[string]struct{}) {
	if body == nil {
		return
	}
	locals, _ := collectLocalStringBindings(body, resolvePkg)
	fnResolve := func(name string) (string, bool) {
		if v, ok := locals[name]; ok {
			return v, true
		}
		return resolvePkg(name)
	}
	ast.Inspect(body, func(inner ast.Node) bool {
		if bin, ok := inner.(*ast.BinaryExpr); ok && bin.Op == token.ADD {
			if _, ok := foldStringLiteral(bin, fnResolve); ok {
				collectReferencedIdents(bin, out)
				return false
			}
		}
		return true
	})
}

func extractFileGoLiterals(
	pf parsedGoFile,
	relSlash string,
	resolvePkg func(string) (string, bool),
	pkgDeclRHS map[ast.Expr]string,
	foldedPkg map[string]struct{},
) []goStringLiteral {
	var literals []goStringLiteral
	var walk func(node ast.Node, resolve func(string) (string, bool), localDeclRHS map[ast.Expr]string, foldedLocals map[string]struct{})
	walk = func(node ast.Node, resolve func(string) (string, bool), localDeclRHS map[ast.Expr]string, foldedLocals map[string]struct{}) {
		if node == nil {
			return
		}
		ast.Inspect(node, func(cur ast.Node) bool {
			if cur == nil {
				return false
			}
			var body *ast.BlockStmt
			switch fn := cur.(type) {
			case *ast.FuncDecl:
				body = fn.Body
			case *ast.FuncLit:
				body = fn.Body
			}
			if body != nil {
				locals, lDecl := collectLocalStringBindings(body, resolve)
				lFolded := map[string]struct{}{}
				fnResolve := func(name string) (string, bool) {
					if v, ok := locals[name]; ok {
						return v, true
					}
					return resolve(name)
				}
				collectBodyFoldedRefs(body, fnResolve, lFolded)
				walk(body, fnResolve, lDecl, lFolded)
				return false
			}
			if _, isIdent := cur.(*ast.Ident); isIdent {
				return true
			}
			if expr, ok := cur.(ast.Expr); ok {
				if name, isPkgDecl := pkgDeclRHS[expr]; isPkgDecl {
					if _, folded := foldedPkg[name]; folded {
						return false
					}
				}
				if name, isLocDecl := localDeclRHS[expr]; isLocDecl {
					if _, folded := foldedLocals[name]; folded {
						return false
					}
				}
			}
			value, ok := foldStringLiteral(cur, resolve)
			if !ok {
				return true
			}
			line := pf.fset.Position(cur.Pos()).Line
			literals = append(literals, goStringLiteral{
				value:  value,
				file:   relSlash,
				line:   line,
				origin: relSlash + ":" + strconv.Itoa(line),
			})
			return false
		})
	}
	walk(pf.file, resolvePkg, nil, nil)
	return literals
}
