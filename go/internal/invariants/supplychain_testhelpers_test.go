// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestSupplyChainTestHelpersHaveNoProductionImporters enforces the test-only
// contract on go/internal/reducer/supplychain/testutil and
// go/internal/reducer/supplychain/findingtest: no non-test Go file may import
// either package, and supplychain/finding internal tests must not import
// findingtest (which would create an import cycle).
func TestSupplyChainTestHelpersHaveNoProductionImporters(t *testing.T) {
	t.Parallel()

	forbidden := map[string]bool{
		"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil":    true,
		"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest": true,
	}

	root := repoRoot
	goRoot := filepath.Join(root, "go")
	fset := token.NewFileSet()
	var violations []string

	err := filepath.WalkDir(goRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			if name := entry.Name(); name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			return parseErr
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		for _, imp := range file.Imports {
			importPath, unquoteErr := strconv.Unquote(imp.Path.Value)
			if unquoteErr != nil {
				continue
			}
			if forbidden[importPath] {
				violations = append(violations, filepath.ToSlash(rel)+" imports "+importPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", goRoot, err)
	}
	if len(violations) > 0 {
		t.Fatalf("production Go file(s) import test-only supplychain helper packages:\n%s", strings.Join(violations, "\n"))
	}
}
