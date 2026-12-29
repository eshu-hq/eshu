// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestStatusStoreImportsStayBelowStorageRoot proves that production files in
// status/store never import the storage/postgres root or upward runtime
// packages.
func TestStatusStoreImportsStayBelowStorageRoot(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}
	fset := token.NewFileSet()
	forbiddenPrefixes := []string{
		"github.com/eshu-hq/eshu/go/internal/reducer",
		"github.com/eshu-hq/eshu/go/internal/projector",
		"github.com/eshu-hq/eshu/go/internal/query",
		"github.com/eshu-hq/eshu/go/internal/app",
		"github.com/eshu-hq/eshu/go/internal/collector",
		"github.com/eshu-hq/eshu/go/internal/api",
		"github.com/eshu-hq/eshu/go/internal/mcp",
	}
	const forbiddenRoot = "github.com/eshu-hq/eshu/go/internal/storage/postgres"

	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports of %s: %v", name, err)
		}
		checked++
		for _, imp := range parsed.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if path == forbiddenRoot {
				t.Errorf("%s imports forbidden storage root %q", name, path)
			}
			for _, prefix := range forbiddenPrefixes {
				if path == prefix || strings.HasPrefix(path, prefix+"/") {
					t.Errorf("%s imports forbidden upward package %q", name, path)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one production Go file in status/store")
	}
}
