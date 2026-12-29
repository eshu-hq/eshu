// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// toolsModulePath is the nested module's import path.
const toolsModulePath = "github.com/eshu-hq/eshu/go/tools"

// toolsModuleViolations returns every AST-parsed import (production,
// same-package test, and external test) by a package outside go/tools/
// that resolves into the nested go/tools module. It reads the parsed
// import blocks loadRepository collected, never raw file text, so a
// backquoted import path cannot slip past a quote-shaped search and a
// comment naming the module cannot false-positive.
func toolsModuleViolations(repo *repository) []string {
	var violations []string
	for dir, pkg := range repo.packages {
		if dir == "go/tools" || strings.HasPrefix(dir, "go/tools/") {
			continue
		}
		for _, imports := range []map[string]string{pkg.prod, pkg.test, pkg.xtest} {
			for imported, where := range imports {
				if imported == "go/tools" || strings.HasPrefix(imported, "go/tools/") {
					violations = append(violations, where+" imports "+imported)
				}
			}
		}
	}
	sort.Strings(violations)
	return violations
}

// TestParentModuleNeverImportsToolsModule guards the nested go/tools module
// boundary (arbiter Ruling 2, #13507): tooling in go/tools may depend on the
// parent go module, but no parent-module package or command may import
// github.com/eshu-hq/eshu/go/tools, and the parent go.mod may not require
// it. A reverse import would drag gate and harness code back into runtime
// build and test closures.
func TestParentModuleNeverImportsToolsModule(t *testing.T) {
	t.Parallel()
	repo, err := loadRepository(repoRoot)
	if err != nil {
		t.Fatalf("loadRepository: %v", err)
	}
	if violations := toolsModuleViolations(repo); len(violations) > 0 {
		t.Fatalf("parent go module imports go/tools:\n%s", strings.Join(violations, "\n"))
	}
	gomod, err := os.ReadFile(filepath.Join(repoRoot, "go", "go.mod"))
	if err != nil {
		t.Fatalf("read go/go.mod: %v", err)
	}
	if strings.Contains(string(gomod), toolsModulePath) {
		t.Fatalf("go/go.mod requires %s; the parent module must not depend on go/tools", toolsModulePath)
	}
	if _, err := os.Stat(filepath.Join(repoRoot, "go", "tools", "go.mod")); err != nil {
		t.Fatalf("nested tools module go/tools/go.mod missing: %v", err)
	}
}

// TestToolsModuleViolationsSeeded proves the AST check catches both
// double-quoted and backquoted tools imports from parent packages
// (including from test files), while allowing tools packages to import
// the parent module and ignoring comments that merely name the module.
func TestToolsModuleViolationsSeeded(t *testing.T) {
	t.Parallel()
	root := writeTree(t, map[string]string{
		"go/go.mod":              "module github.com/eshu-hq/eshu/go\n",
		"go/tools/go.mod":        "module github.com/eshu-hq/eshu/go/tools\n",
		"go/clean/clean.go":      "package clean\n\n// Mentions \"github.com/eshu-hq/eshu/go/tools\" in a comment only.\nimport _ \"fmt\"\n",
		"go/dquoted/dquoted.go":  "package dquoted\n\nimport _ \"github.com/eshu-hq/eshu/go/tools/internal/reporoot\"\n",
		"go/bquoted/bquoted.go":  "package bquoted\n\nimport _ `github.com/eshu-hq/eshu/go/tools/internal/reporoot`\n",
		"go/testimp/t.go":        "package testimp\n",
		"go/testimp/t_test.go":   "package testimp_test\n\nimport _ \"github.com/eshu-hq/eshu/go/tools/cmd/ifa\"\n",
		"go/tools/ok/ok.go":      "package ok\n\nimport _ \"github.com/eshu-hq/eshu/go/clean\"\n",
		"go/tools/ok/ok_test.go": "package ok\n\nimport _ \"github.com/eshu-hq/eshu/go/tools/ok\"\n",
	})
	repo, err := loadRepository(root)
	if err != nil {
		t.Fatalf("loadRepository: %v", err)
	}
	got := toolsModuleViolations(repo)
	want := []string{
		"go/bquoted/bquoted.go:3 imports go/tools/internal/reporoot",
		"go/dquoted/dquoted.go:3 imports go/tools/internal/reporoot",
		"go/testimp/t_test.go:3 imports go/tools/cmd/ifa",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("toolsModuleViolations =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
