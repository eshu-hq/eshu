// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Standalone stdlib-only Go AST census of Fuzz targets for
// scripts/tests/test-run-go-fuzz.sh (#12040). Independent of the runner's awk
// parser and requires no external modules.
package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: run-go-fuzz-ast-census.go <root>")
		os.Exit(2)
	}
	root, err := filepath.EvalSymlinks(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "resolve %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
	root, err = filepath.Abs(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "abs %s: %v\n", root, err)
		os.Exit(1)
	}

	seen := make(map[string]struct{})
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			base := d.Name()
			if path != root && (base == ".git" || base == "vendor" || base == "testdata" || base == "node_modules" || strings.HasPrefix(base, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			return fmt.Errorf("parse %s: %w", path, parseErr)
		}
		aliases, dotImport := testingImports(file)
		if len(aliases) == 0 && !dotImport {
			return nil
		}
		pkgDir := filepath.Dir(path)
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Type == nil {
				continue
			}
			if !isFuzzName(fn.Name.Name) || !isFuzzSignature(fn.Type, aliases, dotImport) {
				continue
			}
			seen[pkgDir+" "+fn.Name.Name] = struct{}{}
		}
		return nil
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "ast census: %v\n", err)
		os.Exit(1)
	}

	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	for _, line := range out {
		fmt.Println(line)
	}
}

func testingImports(file *ast.File) (map[string]bool, bool) {
	aliases := make(map[string]bool)
	dotImport := false
	for _, imp := range file.Imports {
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil || val != "testing" {
			continue
		}
		if imp.Name == nil {
			aliases["testing"] = true
		} else if imp.Name.Name == "." {
			dotImport = true
		} else if imp.Name.Name != "_" {
			aliases[imp.Name.Name] = true
		}
	}
	return aliases, dotImport
}

func isFuzzName(name string) bool {
	if !strings.HasPrefix(name, "Fuzz") {
		return false
	}
	if len(name) == len("Fuzz") {
		return true
	}
	r, _ := utf8.DecodeRuneInString(name[len("Fuzz"):])
	return !unicode.IsLower(r)
}

func isFuzzSignature(ft *ast.FuncType, aliases map[string]bool, dotImport bool) bool {
	if ft.TypeParams != nil && len(ft.TypeParams.List) > 0 {
		return false
	}
	if ft.Results != nil && len(ft.Results.List) > 0 {
		return false
	}
	if ft.Params == nil || len(ft.Params.List) != 1 {
		return false
	}
	param := ft.Params.List[0]
	if len(param.Names) > 1 {
		return false
	}
	star, ok := param.Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	switch x := star.X.(type) {
	case *ast.Ident:
		return dotImport && x.Name == "F"
	case *ast.SelectorExpr:
		pkg, ok := x.X.(*ast.Ident)
		return ok && aliases[pkg.Name] && x.Sel.Name == "F"
	default:
		return false
	}
}
