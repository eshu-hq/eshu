// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/replaycoverage"
)

// updateReport regenerates the committed JSON coverage report from the live
// registries + manifest, mirroring -update-dashboard. Run after a change that
// moves coverage (a new scenario, a registry edit), then review the diff:
//
//	cd go/tools && go test ./cmd/replay-coverage-gate/ -update-report
//
// Without it, TestCommittedReportIsCurrent fails on any drift — so the
// committed report can never go stale relative to the real coverage.
var updateReport = flag.Bool("update-report", false, "regenerate the committed replay-coverage JSON report")

// committedReportRelPath is the committed machine-readable C-7 report,
// relative to the repository root. The blocking CI run rewrites it in place,
// so only this hermetic comparison (render in memory, never touch the file)
// keeps the committed bytes honest.
const committedReportRelPath = "specs/generated/replay-coverage-report.json"

// TestCommittedReportIsCurrent is the lockstep gate for the JSON report: the
// committed report must equal what the live coverage marshals in blocking
// mode. `-update-report` regenerates it.
func TestCommittedReportIsCurrent(t *testing.T) {
	// renderLiveDashboard builds the report from the real registries with
	// Blocking=true; the JSON report is the same report marshaled.
	_, report := renderLiveDashboard(t)
	rendered, err := replaycoverage.MarshalReport(report)
	if err != nil {
		t.Fatalf("marshal live report: %v", err)
	}
	path := filepath.Join(repoRootFromTest(t), committedReportRelPath)

	if *updateReport {
		if err := os.WriteFile(path, rendered, 0o600); err != nil {
			t.Fatalf("write report: %v", err)
		}
		t.Logf("updated %s (%d/%d satisfied)", path, report.Totals.Covered+report.Totals.Exempt, report.Totals.Total)
		return
	}

	committed, err := os.ReadFile(path) // #nosec G304 -- fixed repo-relative report path
	if err != nil {
		t.Fatalf("read committed report %q (run with -update-report to create it): %v", path, err)
	}
	if string(committed) != string(rendered) {
		t.Errorf("committed report %q is stale; re-run with -update-report and review the diff", committedReportRelPath)
	}
}
