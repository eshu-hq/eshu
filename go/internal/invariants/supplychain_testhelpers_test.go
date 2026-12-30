// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var supplyChainTestOnlyPackages = map[string]bool{
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil":    true,
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest": true,
}

// findSupplyChainTestHelperProductionImporters walks non-test Go files under
// <root>/go and returns any file importing one of the test-only supplychain
// helper packages along with the total non-test Go file count scanned.
func findSupplyChainTestHelperProductionImporters(root string) ([]string, int, error) {
	goRoot := filepath.Join(root, "go")
	fset := token.NewFileSet()
	var violations []string
	scanned := 0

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
		scanned++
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
			if supplyChainTestOnlyPackages[importPath] {
				violations = append(violations, filepath.ToSlash(rel)+" imports "+importPath)
			}
		}
		return nil
	})
	return violations, scanned, err
}

// TestSupplyChainTestHelpersHaveNoProductionImporters enforces the test-only
// contract on go/internal/reducer/supplychain/testutil and
// go/internal/reducer/supplychain/findingtest: no non-test Go file under go/
// may import either package.
func TestSupplyChainTestHelpersHaveNoProductionImporters(t *testing.T) {
	t.Parallel()

	violations, scanned, err := findSupplyChainTestHelperProductionImporters(repoRoot)
	if err != nil {
		t.Fatalf("findSupplyChainTestHelperProductionImporters(%s): %v", repoRoot, err)
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d non-test Go files under %s/go; scan lost the tree", scanned, repoRoot)
	}
	if len(violations) > 0 {
		t.Fatalf("production Go file(s) import test-only supplychain helper packages:\n%s", strings.Join(violations, "\n"))
	}
}

// TestSupplyChainTestHelpersGuardSeededViolations is the RED/GREEN proof for
// findSupplyChainTestHelperProductionImporters: test files importing either
// helper package pass, while production files importing either helper package
// are flagged.
func TestSupplyChainTestHelpersGuardSeededViolations(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	pkgDir := filepath.Join(root, "go", "internal", "sample")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// GREEN: production file without forbidden imports + _test.go importing both.
	if err := os.WriteFile(filepath.Join(pkgDir, "clean.go"), []byte("package sample\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testSrc := "package sample_test\nimport (\n\t_ \"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil\"\n\t_ \"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest\"\n)\n"
	if err := os.WriteFile(filepath.Join(pkgDir, "clean_test.go"), []byte(testSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	violations, scanned, err := findSupplyChainTestHelperProductionImporters(root)
	if err != nil || scanned != 1 || len(violations) != 0 {
		t.Fatalf("GREEN fixture: violations=%v scanned=%d err=%v, want 0 violations and 1 scanned", violations, scanned, err)
	}

	// RED: production files importing testutil and findingtest must both be caught.
	badTestutil := "package sample\nimport _ \"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil\"\n"
	badFindingtest := "package sample\nimport _ \"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest\"\n"
	if err := os.WriteFile(filepath.Join(pkgDir, "bad_testutil.go"), []byte(badTestutil), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "bad_findingtest.go"), []byte(badFindingtest), 0o644); err != nil {
		t.Fatal(err)
	}
	violations, scanned, err = findSupplyChainTestHelperProductionImporters(root)
	if err != nil || scanned != 3 || len(violations) != 2 {
		t.Fatalf("RED fixture: violations=%v scanned=%d err=%v, want 2 violations and 3 scanned", violations, scanned, err)
	}
}
