// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestLocalGraphPackagesRemainPureGo pins Arbiter Fork 2 / C2.7: the zero-Docker
// local SQLite packages (localgraph, localhooks) must resolve cleanly under
// CGO_ENABLED=0 with zero CgoFiles and zero dependencies on runtime/cgo,
// internal/parser, tree-sitter, or internal/collector/{repo,git}.
func TestLocalGraphPackagesRemainPureGo(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	goModuleDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	packages := []string{
		"./internal/storage/localgraph/...",
		"./internal/eshulocal/hooks/...",
	}
	args := append([]string{"list", "-deps", "-f", "{{.ImportPath}} {{len .CgoFiles}}"}, packages...)
	cmd := exec.Command("go", args...)
	cmd.Dir = goModuleDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list -deps failed: %v\n%s", err, string(output))
	}

	forbidden := []string{
		"runtime/cgo",
		"github.com/eshu-hq/eshu/go/internal/parser",
		"tree-sitter",
		"github.com/eshu-hq/eshu/go/internal/collector/repo",
		"github.com/eshu-hq/eshu/go/internal/collector/git",
	}

	var violations []string
	for line := range strings.SplitSeq(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		imp := fields[0]
		cgoCount, convErr := strconv.Atoi(fields[1])
		if convErr != nil {
			t.Fatalf("unexpected cgo count in line %q: %v", line, convErr)
		}
		if cgoCount > 0 {
			violations = append(violations, imp+" has non-empty CgoFiles="+fields[1])
		}
		for _, banned := range forbidden {
			if imp == banned || strings.Contains(imp, banned) {
				violations = append(violations, imp+" matches forbidden dependency "+banned)
				break
			}
		}
	}
	if len(violations) > 0 {
		t.Fatalf("pure-Go localgraph boundary violated:\n%s", strings.Join(violations, "\n"))
	}
}

// TestLocalGraphProductionNeverImportsInternalParser enforces the #13355/#13404
// architectural boundary under both CGO_ENABLED=0 and CGO_ENABLED=1: production
// Deps of ./internal/storage/localgraph (excluding external XTestImports) must
// never pull in github.com/eshu-hq/eshu/go/internal/parser.
func TestLocalGraphProductionNeverImportsInternalParser(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	goModuleDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	const bannedPrefix = "github.com/eshu-hq/eshu/go/internal/parser"

	checkMode := func(name string, wantTreeSitter bool, extraEnv ...string) {
		t.Helper()
		cmd := exec.Command("go", "list", "-f", `{{join .Deps "\n"}}`, "./internal/storage/localgraph")
		cmd.Dir = goModuleDir
		cmd.Env = append(os.Environ(), extraEnv...)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s go list Deps failed: %v\n%s", name, err, string(output))
		}
		var violations []string
		sawTreeSitter := false
		for line := range strings.SplitSeq(string(output), "\n") {
			imp := strings.TrimSpace(line)
			if imp == "" {
				continue
			}
			if imp == "github.com/tree-sitter/go-tree-sitter" {
				sawTreeSitter = true
			}
			if imp == bannedPrefix || strings.HasPrefix(imp, bannedPrefix+"/") {
				violations = append(violations, imp)
			}
		}
		if len(violations) > 0 {
			t.Fatalf("%s production Deps of localgraph illegally import internal/parser:\n%s",
				name, strings.Join(violations, "\n"))
		}
		if sawTreeSitter != wantTreeSitter {
			t.Fatalf("%s go list Deps saw go-tree-sitter=%v, want %v (build tags not evaluated as expected)",
				name, sawTreeSitter, wantTreeSitter)
		}
	}

	checkMode("CGO_ENABLED=0", false, "CGO_ENABLED=0")
	checkMode("CGO_ENABLED=1", true, "CGO_ENABLED=1")
}
