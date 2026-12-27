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
// local SQLite packages (localgraph, localgraphquery, localhooks) must resolve
// cleanly under CGO_ENABLED=0 with zero CgoFiles and zero dependencies on
// runtime/cgo, internal/parser, tree-sitter, or internal/collector/{repo,git}.
func TestLocalGraphPackagesRemainPureGo(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	goModuleDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	packages := []string{
		"./internal/storage/localgraph/...",
		"./internal/localgraphquery/...",
		"./internal/localhooks/...",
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
