// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package rolechain

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestImportBoundaryRejectsCoreImports keeps the plugin standalone: no Eshu
// internal implementation, no storage driver, no parser. Only the published
// reducer and runtimecontract SDK modules, the standard library, and yaml are
// allowed, so a plugin can never reach Postgres or the graph directly.
// The self-import prefix is derived from go.mod so renaming the module can
// never desync this allowlist.
func TestImportBoundaryRejectsCoreImports(t *testing.T) {
	t.Parallel()

	allowedPrefixes := []string{
		modulePath(t),
		"github.com/eshu-hq/eshu-sdk/reducer",
		"github.com/eshu-hq/eshu-sdk/runtimecontract",
		"gopkg.in/yaml.v3",
	}
	violations := []string{}
	walk := func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if info.Name() == "testdata" || info.Name() == "scripts" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("os.ReadFile(%s) error = %v", path, err)
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, src, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parser.ParseFile(%s) error = %v", path, err)
		}
		for _, imp := range file.Imports {
			importPath := strings.Trim(imp.Path.Value, `"`)
			if importPath == "C" {
				violations = append(violations, path+": cgo import is not allowed")
				continue
			}
			if isStandardOrRelative(importPath) {
				continue
			}
			allowed := false
			for _, prefix := range allowedPrefixes {
				if importPath == prefix || strings.HasPrefix(importPath, prefix+"/") {
					allowed = true
					break
				}
			}
			if !allowed {
				violations = append(violations, path+": import "+importPath)
			}
		}
		return nil
	}
	if err := filepath.Walk(".", walk); err != nil {
		t.Fatalf("filepath.Walk error = %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("forbidden imports:\n%s", strings.Join(violations, "\n"))
	}
}

// modulePath reads the repository's own module path from go.mod so the
// self-import allowlist entry tracks renames automatically.
func modulePath(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("os.ReadFile(go.mod) error = %v", err)
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			if strings.TrimSpace(path) == "" {
				break
			}
			return strings.TrimSpace(path)
		}
	}
	t.Fatal("go.mod declares no module path")
	return ""
}

func isStandardOrRelative(importPath string) bool {
	if strings.HasPrefix(importPath, ".") {
		return true
	}
	first, _, _ := strings.Cut(importPath, "/")
	return !strings.Contains(first, ".")
}

// TestModulePinsPublishedSDKWithoutReplace keeps the module buildable outside
// this monorepo: the reducer SDK is pinned to a published tag and no replace
// directive points at a local checkout.
func TestModulePinsPublishedSDKWithoutReplace(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("go.mod")
	if err != nil {
		t.Fatalf("os.ReadFile(go.mod) error = %v", err)
	}
	mod := string(raw)
	for _, line := range strings.Split(mod, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "replace") {
			t.Fatalf("go.mod carries a replace directive: %q", line)
		}
	}
	if !strings.Contains(mod, "github.com/eshu-hq/eshu-sdk/reducer v0.1.0") {
		t.Fatal("go.mod must pin github.com/eshu-hq/eshu-sdk/reducer v0.1.0")
	}
}
