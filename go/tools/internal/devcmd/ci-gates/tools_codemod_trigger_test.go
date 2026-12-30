// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu/go/tools/internal/cigates/globmatch"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/cigates"
)

// toolsCodemodGateIDs are the registry gates that must select a change
// touching only tools/codemod/**. go-fmt/go-lint/exported-doc-comments are
// the hygiene gates the reviewd advisory names; go-file-cap is how the
// established tools-module precedent (tools/golangci-lint-filelength) rides
// the registry, so codemod mirrors it there.
var toolsCodemodGateIDs = []string{
	"go-fmt",
	"go-lint",
	"exported-doc-comments",
	"go-file-cap",
}

// trackedToolsCodemodGoFiles returns every tracked .go file under
// tools/codemod/. The assertion below must never pass vacuously: a move or
// rename that empties this set fails loudly instead of proving nothing.
func trackedToolsCodemodGoFiles(t *testing.T, root string) []string {
	t.Helper()
	files := []string{}
	for _, f := range trackedGoFiles(t, root) {
		if strings.HasPrefix(f, "tools/codemod/") && strings.HasSuffix(f, ".go") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		t.Fatal("expected at least one tracked tools/codemod/*.go file")
	}
	return files
}

// trackedToolsGoMutateGoFiles returns every tracked .go file under
// tools/go-mutate/. The assertion below must never pass vacuously: a move or
// rename that empties this set fails loudly instead of proving nothing.
func trackedToolsGoMutateGoFiles(t *testing.T, root string) []string {
	t.Helper()
	files := []string{}
	for _, f := range trackedGoFiles(t, root) {
		if strings.HasPrefix(f, "tools/go-mutate/") && strings.HasSuffix(f, ".go") {
			files = append(files, f)
		}
	}
	if len(files) == 0 {
		t.Fatal("expected at least one tracked tools/go-mutate/*.go file")
	}
	return files
}

// leafGoCorePatterns returns the dorny path patterns of the go_core key in
// .github/leaf-go-core-filter.yml. The file is a plain key plus a quoted
// scalar list, so a line scanner is exact here without a YAML dependency.
func leafGoCorePatterns(t *testing.T, root string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, ".github", "leaf-go-core-filter.yml"))
	if err != nil {
		t.Fatal("read leaf-go-core-filter.yml:", err)
	}
	var patterns []string
	inKey := false
	for _, line := range strings.Split(string(raw), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			inKey = strings.HasSuffix(trimmed, ":") && strings.TrimSuffix(trimmed, ":") == "go_core"
			continue
		}
		if !inKey {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "-"))
		rest = strings.Trim(rest, "'\"")
		if rest == "" || strings.HasPrefix(rest, "!") {
			t.Fatalf("unexpected go_core filter entry %q (negations are forbidden)", trimmed)
		}
		patterns = append(patterns, rest)
	}
	if len(patterns) == 0 {
		t.Fatal("no go_core patterns found in .github/leaf-go-core-filter.yml")
	}
	return patterns
}

// patternCovers reports whether a dorny leaf pattern selects a registry
// trigger, with the same any-match /** reading the CI superset check uses:
// an exact pattern covers itself, and a trailing /** covers its subtree.
func patternCovers(pattern, trigger string) bool {
	if pattern == trigger {
		return true
	}
	if strings.HasSuffix(pattern, "/**") {
		prefix := strings.TrimSuffix(pattern, "/**")
		return trigger == prefix || strings.HasPrefix(trigger, prefix+"/")
	}
	return false
}

// TestToolsCodemodGateTriggersCoverModule pins the reviewd advisory fix: a PR
// touching only tools/codemod/** must select the Go hygiene gates and the
// go-core lane. Before the fix the go-fmt/go-lint/exported-doc-comments
// triggers were exactly `go/**` and no registry row, workflow, or hook
// referenced tools/codemod, so the module's formatting and lint rested on
// manually-run commands (verified by rg across specs/ci-gates.d,
// .github/workflows, and scripts/dev at e12f0b5).
//
// Like TestLicenseHeaderGateTriggersCoverEveryScannedGoFile this asserts over
// the real tracked file list, so a future file added to the module is
// covered the day it lands instead of silently reopening the same hole.
func TestToolsCodemodGateTriggersCoverModule(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	regPath := filepath.Join(root, "specs", "ci-gates.v1.yaml")
	if _, err := os.Stat(regPath); os.IsNotExist(err) {
		t.Skip("specs/ci-gates.v1.yaml not yet committed — skipping")
	}

	reg, err := cigates.Load(regPath)
	if err != nil {
		t.Fatal("load registry:", err)
	}
	byID := map[string]*cigates.Gate{}
	for i := range reg.Gates {
		byID[reg.Gates[i].ID] = &reg.Gates[i]
	}

	files := trackedToolsCodemodGoFiles(t, root)
	leafPatterns := leafGoCorePatterns(t, root)

	var uncovered []string
	for _, gateID := range toolsCodemodGateIDs {
		gate, ok := byID[gateID]
		if !ok {
			t.Fatalf("gate %q not present in the registry", gateID)
		}
		leafOK := false
		for _, trig := range gate.Triggers {
			if patternCovers("tools/codemod/**", trig) || patternCovers(trig, "tools/codemod/**") {
				// The trigger itself names the module subtree; the leaf
				// filter must then select that trigger (drift class #6055).
				for _, pat := range leafPatterns {
					if patternCovers(pat, trig) {
						leafOK = true
						break
					}
				}
			}
		}
		if !leafOK {
			t.Errorf("gate %q has no tools/codemod/** trigger covered by .github/leaf-go-core-filter.yml (triggers %v)",
				gateID, gate.Triggers)
		}
		for _, f := range files {
			matched := false
			for _, trig := range gate.Triggers {
				if globmatch.Match(trig, f) {
					matched = true
					break
				}
			}
			if !matched {
				uncovered = append(uncovered, gateID+":"+f)
			}
		}
	}
	if len(uncovered) > 0 {
		sort.Strings(uncovered)
		shown := uncovered
		if len(shown) > 10 {
			shown = shown[:10]
		}
		t.Errorf("hygiene gates do not select %d tools/codemod file(s); a PR touching only one of these "+
			"would pass `make pre-pr` and first fail in CI. First offenders:\n  %s",
			len(uncovered), strings.Join(shown, "\n  "))
	}
}

// TestToolsGoMutateGateTriggersCoverModule is the tools/go-mutate twin of
// TestToolsCodemodGateTriggersCoverModule (#12386): a PR touching only
// tools/go-mutate/** must select the same Go hygiene gates and the
// go-core lane, or the mutation tool's own formatting and lint rest on
// manually-run commands.
func TestToolsGoMutateGateTriggersCoverModule(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	regPath := filepath.Join(root, "specs", "ci-gates.v1.yaml")
	if _, err := os.Stat(regPath); os.IsNotExist(err) {
		t.Skip("specs/ci-gates.v1.yaml not yet committed — skipping")
	}

	reg, err := cigates.Load(regPath)
	if err != nil {
		t.Fatal("load registry:", err)
	}
	byID := map[string]*cigates.Gate{}
	for i := range reg.Gates {
		byID[reg.Gates[i].ID] = &reg.Gates[i]
	}

	files := trackedToolsGoMutateGoFiles(t, root)
	leafPatterns := leafGoCorePatterns(t, root)

	var uncovered []string
	for _, gateID := range toolsCodemodGateIDs {
		gate, ok := byID[gateID]
		if !ok {
			t.Fatalf("gate %q not present in the registry", gateID)
		}
		leafOK := false
		for _, trig := range gate.Triggers {
			if patternCovers("tools/go-mutate/**", trig) || patternCovers(trig, "tools/go-mutate/**") {
				// The trigger itself names the module subtree; the leaf
				// filter must then select that trigger (drift class #6055).
				for _, pat := range leafPatterns {
					if patternCovers(pat, trig) {
						leafOK = true
						break
					}
				}
			}
		}
		if !leafOK {
			t.Errorf("gate %q has no tools/go-mutate/** trigger covered by .github/leaf-go-core-filter.yml (triggers %v)",
				gateID, gate.Triggers)
		}
		for _, f := range files {
			matched := false
			for _, trig := range gate.Triggers {
				if globmatch.Match(trig, f) {
					matched = true
					break
				}
			}
			if !matched {
				uncovered = append(uncovered, gateID+":"+f)
			}
		}
	}
	if len(uncovered) > 0 {
		sort.Strings(uncovered)
		shown := uncovered
		if len(shown) > 10 {
			shown = shown[:10]
		}
		t.Errorf("hygiene gates do not select %d tools/go-mutate file(s); a PR touching only one of these "+
			"would pass `make pre-pr` and first fail in CI. First offenders:\n  %s",
			len(uncovered), strings.Join(shown, "\n  "))
	}
}
