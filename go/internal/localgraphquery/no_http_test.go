// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraphquery

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestNoHTTPOrDisallowedImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}

	allowedExternalPrefixes := []string{
		"github.com/eshu-hq/eshu/go/internal/storage/localgraph",
		"github.com/eshu-hq/eshu/go/internal/apicontract",
	}

	fset := token.NewFileSet()
	scanned := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		scanned++
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range file.Imports {
			path, err := strconv.Unquote(imp.Path.Value)
			if err != nil {
				t.Fatalf("unquote import in %s: %v", name, err)
			}
			if path == "net" || strings.HasPrefix(path, "net/") {
				t.Errorf("%s imports forbidden network/HTTP package %q (C2.1)", name, path)
			}
			if strings.Contains(path, ".") {
				permitted := false
				for _, prefix := range allowedExternalPrefixes {
					if path == prefix {
						permitted = true
						break
					}
				}
				if !permitted {
					t.Errorf("%s imports disallowed non-stdlib package %q", name, path)
				}
			}
		}

		fullAST, err := parser.ParseFile(fset, filepath.Join(".", name), nil, 0)
		if err != nil {
			t.Fatalf("parse full AST %s: %v", name, err)
		}
		ast.Inspect(fullAST, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			if ident.Name == "http" && sel.Sel.Name == "Handler" {
				t.Errorf("%s references http.Handler (C2.1)", name)
			}
			if ident.Name == "net" && sel.Sel.Name == "Listener" {
				t.Errorf("%s references net.Listener (C2.1)", name)
			}
			return true
		})
	}
	if scanned == 0 {
		t.Fatal("expected at least one production .go file in localgraphquery")
	}
}
