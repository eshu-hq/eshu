// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// TestTestsImportNoInternalPackages proves every test in this module
// compiles against the exported surface alone: an external consumer such as
// eshu-api cannot import any /internal/ path, so a test that does would
// pass here and fail for the consumer.
func TestTestsImportNoInternalPackages(t *testing.T) {
	files, err := filepath.Glob("*_test.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob test files = %v, %v; want at least one", files, err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		parsed, err := parser.ParseFile(fset, name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, spec := range parsed.Imports {
			if path := strings.Trim(spec.Path.Value, `"`); strings.Contains(path, "/internal/") {
				t.Errorf("%s imports %q: tests must use only the exported coreserve surface", name, path)
			}
		}
	}
}
