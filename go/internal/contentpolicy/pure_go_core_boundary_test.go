// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contentpolicy

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

var pureGoCoreBinaries = []string{
	"./cmd/reducer",
	"./cmd/projector",
	"./cmd/core-api",
	"./cmd/derived-planner",
	"./cmd/webhook-intake",
	"./cmd/bootstrap-data-plane",
	"./cmd/collector-component-extension",
	"./cmd/admin-status",
	"./cmd/ingester",
	"./cmd/bootstrap-index",
	"./cmd/collector-git",
	"./cmd/eshu",
	"./cmd/ifa",
	"./internal/collector/gitsatellite",
	"./internal/collector/githost/...",
}

var forbiddenCorePackagePrefixes = []string{
	"github.com/eshu-hq/eshu/go/internal/parser",
	"github.com/eshu-hq/eshu/go/internal/collector/repo",
	"github.com/eshu-hq/eshu/go/internal/collector/git",
	"github.com/eshu-hq/eshu/go/internal/workflowimage",
}

// TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps pins the #13355 Wave 3A
// boundary: all 13 Eshu core binaries (including cmd/ifa) plus
// internal/collector/gitsatellite and internal/collector/githost must resolve
// under CGO_ENABLED=0 with zero internal/parser, tree-sitter,
// internal/collector/repo, internal/collector/git, internal/workflowimage, or
// runtime/cgo dependencies.
//
// Under CGO_ENABLED=0, `go list -deps` itself fails closed if any transitive
// dependency requires a CGO-only tree-sitter grammar package (build constraints
// exclude all Go files), and the post-list scan additionally rejects pure-Go
// internal/parser, internal/collector/{repo,git}, tree-sitter, and runtime/cgo
// packages.
func TestPureGoCoreBinariesHaveNoParserCollectorOrCGODeps(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	goModuleDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))

	args := append([]string{"list", "-deps", "-f", "{{.ImportPath}}"}, pureGoCoreBinaries...)
	cmd := exec.Command("go", args...)
	cmd.Dir = goModuleDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list -deps failed (fails closed on CGO-only tree-sitter or broken pure-Go core imports): %v\n%s", err, string(output))
	}

	var violations []string
	for line := range strings.SplitSeq(string(output), "\n") {
		dep := strings.TrimSpace(line)
		if dep == "" {
			continue
		}
		if dep == "runtime/cgo" || strings.Contains(dep, "tree-sitter") {
			violations = append(violations, dep)
			continue
		}
		for _, forbidden := range forbiddenCorePackagePrefixes {
			if dep == forbidden || strings.HasPrefix(dep, forbidden+"/") {
				violations = append(violations, dep)
				break
			}
		}
	}
	if len(violations) > 0 {
		t.Fatalf("pure-Go core binaries pulled forbidden dependencies:\n%s", strings.Join(violations, "\n"))
	}
}
