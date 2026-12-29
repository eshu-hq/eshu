// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package invariants

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRuntimeMainsWireInvariantReporter guards the B1 wiring: every non-test
// Go file under go/cmd that builds telemetry instruments must install the
// production violation reporter, because the telemetry package itself cannot
// (leaf ban: telemetry prod code may not import go/internal/contract/invariant). A
// runtime that drops the line logs violations without counting them on
// eshu_dp_runtime_invariant_violations_total.
func TestRuntimeMainsWireInvariantReporter(t *testing.T) {
	t.Parallel()
	var unwired []string
	var checked int
	err := filepath.WalkDir(filepath.Join(repoRoot, "go", "cmd"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !strings.Contains(string(data), "telemetry.NewInstruments(") {
			return nil
		}
		checked++
		if !strings.Contains(string(data), "invariant.SetViolationReporter(telemetry.InvariantReporter(") {
			rel, _ := filepath.Rel(repoRoot, path)
			unwired = append(unwired, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk go/cmd: %v", err)
	}
	if checked == 0 {
		t.Fatal("no go/cmd files build telemetry instruments; the check looked at nothing")
	}
	if len(unwired) > 0 {
		t.Errorf("runtime files build instruments without installing the invariant reporter:\n%s", strings.Join(unwired, "\n"))
	}
}
