// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestParentModuleNeverImportsToolsModule guards the nested go/tools module
// boundary (arbiter Ruling 2, #13507): tooling in go/tools may depend on the
// parent go module, but no parent-module package or command may import
// github.com/eshu-hq/eshu/go/tools. A reverse import would drag gate and
// harness code back into runtime build and test closures.
func TestParentModuleNeverImportsToolsModule(t *testing.T) {
	goDir := filepath.Join(repoRoot, "go")
	toolsPrefix := filepath.Join(goDir, "tools") + string(filepath.Separator)
	const banned = `"github.com/eshu-hq/eshu/go/tools`
	var violations []string
	err := filepath.Walk(goDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if path+string(filepath.Separator) == toolsPrefix {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "tools_module_test.go") {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.Contains(string(raw), banned) {
			rel, relErr := filepath.Rel(goDir, path)
			if relErr != nil {
				rel = path
			}
			violations = append(violations, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk go module: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("parent go module imports go/tools in %d file(s): %s",
			len(violations), strings.Join(violations, ", "))
	}
	if _, err := os.Stat(filepath.Join(goDir, "tools", "go.mod")); err != nil {
		t.Fatalf("nested tools module go/tools/go.mod missing: %v", err)
	}
}
