// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localsupervisor

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// TestLocalSupervisorRemainsPureGoAndCollectorFree pins Arbiter Fork D:
// internal/cli/localsupervisor must resolve cleanly under CGO_ENABLED=0 with
// zero direct imports under internal/collector (matching the
// localsupervisor-no-collector depguard rule and README.md), and zero
// transitive dependencies on CgoFiles, runtime/cgo, internal/parser,
// tree-sitter, or Git/repo collector packages (internal/collector/{repo,git,
// githost,gitsatellite}). Note that internal/storage/postgres transitively
// imports pure-Go collector metadata packages (internal/collector, sdk,
// scannercomponent, extensionhost/awscarry), which are not Git collectors.
func TestLocalSupervisorRemainsPureGoAndCollectorFree(t *testing.T) {
	t.Parallel()

	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	goModuleDir := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))

	directCmd := exec.Command(
		"go", "list", "-f",
		"{{range .Imports}}{{.}}\n{{end}}{{range .TestImports}}{{.}}\n{{end}}{{range .XTestImports}}{{.}}\n{{end}}",
		"./internal/cli/localsupervisor/...",
	)
	directCmd.Dir = goModuleDir
	directCmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	directOut, err := directCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list direct imports failed: %v\n%s", err, string(directOut))
	}

	directForbidden := []string{
		"github.com/eshu-hq/eshu/go/internal/collector",
		"github.com/eshu-hq/eshu/go/internal/parser",
	}

	var violations []string
	for line := range strings.SplitSeq(string(directOut), "\n") {
		imp := strings.TrimSpace(line)
		if imp == "" {
			continue
		}
		for _, banned := range directForbidden {
			if imp == banned || strings.HasPrefix(imp, banned+"/") {
				violations = append(violations, "direct import "+imp+" matches forbidden prefix "+banned)
				break
			}
		}
	}

	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}} {{len .CgoFiles}}", "./internal/cli/localsupervisor/...")
	cmd.Dir = goModuleDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("CGO_ENABLED=0 go list -deps failed: %v\n%s", err, string(output))
	}

	transitiveForbidden := []string{
		"github.com/eshu-hq/eshu/go/internal/collector/repo",
		"github.com/eshu-hq/eshu/go/internal/collector/git",
		"github.com/eshu-hq/eshu/go/internal/collector/githost",
		"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite",
		"github.com/eshu-hq/eshu/go/internal/parser",
	}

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
		if imp == "runtime/cgo" || strings.Contains(imp, "tree-sitter") {
			violations = append(violations, imp+" matches forbidden dependency")
			continue
		}
		for _, banned := range transitiveForbidden {
			if imp == banned || strings.HasPrefix(imp, banned+"/") {
				violations = append(violations, "transitive dep "+imp+" matches forbidden dependency "+banned)
				break
			}
		}
	}
	if len(violations) > 0 {
		t.Fatalf("pure-Go localsupervisor boundary violated:\n%s", strings.Join(violations, "\n"))
	}
}
