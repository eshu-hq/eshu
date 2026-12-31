// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/tools/internal/conformance/stack"
	"github.com/eshu-hq/eshu/go/tools/internal/ifa"
)

func TestParseShardValidation(t *testing.T) {
	valid := []struct {
		in   string
		want Shard
	}{
		{"", Shard{}},
		{"1/4", Shard{Index: 1, Total: 4}},
		{"4/4", Shard{Index: 4, Total: 4}},
		{"1/1", Shard{Index: 1, Total: 1}},
	}
	for _, tc := range valid {
		got, err := ParseShard(tc.in)
		if err != nil {
			t.Errorf("ParseShard(%q) unexpected error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Errorf("ParseShard(%q) = %+v, want %+v", tc.in, got, tc.want)
		}
	}

	invalid := []string{"2", "0/4", "5/4", "1/0", "-1/4", "a/4", "1/b", "1/2/3", "/4", "1/"}
	for _, raw := range invalid {
		if got, err := ParseShard(raw); err == nil {
			t.Errorf("ParseShard(%q) = %+v, want error", raw, got)
		}
	}
}

func TestSelectFaultCellsShardsPartitionAllNonBaselineCellsExactlyOnce(t *testing.T) {
	all := SelectFaultCells(Shard{})
	if len(all) != 8 || all[0] != CellBaseline {
		t.Fatalf("full cell list = %v, want 8 cells starting with baseline", all)
	}

	seen := map[string]int{}
	for k := 1; k <= 4; k++ {
		cells := SelectFaultCells(Shard{Index: k, Total: 4})
		if len(cells) < 2 || cells[0] != CellBaseline {
			t.Fatalf("shard %d/4 = %v, want baseline first plus assigned cells", k, cells)
		}
		for _, c := range cells[1:] {
			seen[c]++
		}
	}
	for _, cell := range nonBaselineFaultCells {
		if seen[cell] != 1 {
			t.Errorf("cell %q appeared %d times across 4 shards, want exactly 1", cell, seen[cell])
		}
	}
}

func TestRunReplayPassesOffline(t *testing.T) {
	report, err := RunReplay(context.Background(), ReplayOptions{})
	if err != nil {
		t.Fatalf("RunReplay failed: %v (checks: %+v)", err, report.Checks)
	}
	if !report.Passed() {
		t.Fatalf("RunReplay report status = %q, want passed", report.Status)
	}
	if len(report.Checks) != 4 {
		t.Fatalf("len(Checks) = %d, want 4", len(report.Checks))
	}
	for _, c := range report.Checks {
		if c.Name == "catalog-payload-schemas" {
			if !strings.Contains(c.Detail, "all ") && !strings.Contains(c.Detail, "skipped ") {
				t.Errorf("catalog-payload-schemas detail must name skipped scenarios when not all are validated: %q", c.Detail)
			}
		}
	}
}

func TestRunLoadPassesSmokeAndSmall(t *testing.T) {
	report, err := RunLoad(context.Background(), LoadOptions{
		Slots: []string{"smoke", "small"},
		Seed:  4580,
	})
	if err != nil {
		t.Fatalf("RunLoad failed: %v (checks: %+v)", err, report.Checks)
	}
	if !report.Passed() {
		t.Fatalf("RunLoad report status = %q, want passed", report.Status)
	}
	if len(report.Checks) != 4 {
		t.Fatalf("len(Checks) = %d, want 4 (perf-contract, smoke, small, saturation)", len(report.Checks))
	}
}

func TestResolveLoadSlotsRejectsUnknownSlot(t *testing.T) {
	if _, err := resolveLoadSlots([]string{"nonexistent"}); err == nil {
		t.Fatal("resolveLoadSlots accepted unknown slot, want error")
	}
}

func TestPermitPoolSaturationHermetic(t *testing.T) {
	detail, err := runPermitPoolSaturation(context.Background())
	if err != nil {
		t.Fatalf("runPermitPoolSaturation failed: %v", err)
	}
	if detail == "" {
		t.Fatal("runPermitPoolSaturation returned empty detail")
	}
}

func TestBuildDeltaRetractionCassettesSplitsProjectA(t *testing.T) {
	dir := t.TempDir()
	gen1, gen2, plan, err := buildDeltaRetractionCassettes(dir, 4580)
	if err != nil {
		t.Fatalf("buildDeltaRetractionCassettes: %v", err)
	}
	if gen1 == "" || gen2 == "" {
		t.Fatal("expected non-empty cassette paths")
	}
	if len(plan.removed) != 2 || len(plan.survivingA) != 4 || len(plan.survivingB) != 4 {
		t.Fatalf("unexpected retraction plan: %+v", plan)
	}
	for _, r := range plan.removed {
		if slices.Contains(plan.survivingA, r) || slices.Contains(plan.survivingB, r) {
			t.Fatalf("removed resource %q overlaps surviving sets", r)
		}
	}
}

func TestNoDockerRejectsMultiCellDeterminismAndLiveFaults(t *testing.T) {
	if _, err := RunDeterminism(context.Background(), DeterminismOptions{
		Workers:     []int{1, 2},
		DeadLetters: false,
		NoDocker:    true,
	}); err == nil {
		t.Fatal("RunDeterminism accepted multi-cell -no-docker, want error")
	}

	if _, err := RunDeterminism(context.Background(), DeterminismOptions{
		Workers:     []int{1},
		DeadLetters: true,
		NoDocker:    true,
	}); err == nil {
		t.Fatal("RunDeterminism accepted -dead-letters with -no-docker, want error")
	}

	if _, err := RunFaultInjection(context.Background(), FaultInjectionOptions{
		NoDocker: true,
	}); err == nil {
		t.Fatal("RunFaultInjection accepted live cells with -no-docker, want error")
	}
}

func TestPerfContractCheckFailsClosedOnUnreadableRepoRoot(t *testing.T) {
	res := runPerfContractCheck(t.TempDir())
	if res.Status != StatusFailed {
		t.Fatalf("runPerfContractCheck(empty temp dir) status = %q, want %q", res.Status, StatusFailed)
	}
}

func TestDeterminismRejectsSingleWorkerCountAndVacuousComparisons(t *testing.T) {
	if _, err := RunDeterminism(context.Background(), DeterminismOptions{
		Workers: []int{1},
	}); err == nil {
		t.Fatal("RunDeterminism accepted single worker count in Docker mode, want error")
	}

	if res := compareDeterminismSnapshots(nil, false); res.Status != StatusFailed {
		t.Fatalf("compareDeterminismSnapshots(nil) status = %q, want failed", res.Status)
	}
	singleSnap := []cellSnapshot{{workers: 1, snap: stack.GraphSnapshot{Digest: "0123456789abcdef0123456789abcdef"}}}
	if res := compareDeterminismSnapshots(singleSnap, false); res.Status != StatusFailed {
		t.Fatalf("compareDeterminismSnapshots(1 cell) status = %q, want failed", res.Status)
	}
	matching := []cellSnapshot{
		{workers: 1, snap: stack.GraphSnapshot{Digest: "0123456789abcdef0123456789abcdef"}},
		{workers: 2, snap: stack.GraphSnapshot{Digest: "0123456789abcdef0123456789abcdef"}},
	}
	if res := compareDeterminismSnapshots(matching, false); res.Status != StatusPassed {
		t.Fatalf("compareDeterminismSnapshots(2 matching) status = %q, want passed (%s)", res.Status, res.Error)
	}

	if res := compareDeadLetterResults(nil); res.Status != StatusFailed {
		t.Fatalf("compareDeadLetterResults(nil) status = %q, want failed", res.Status)
	}
	rec := []ifa.DeadLetterRecord{{WorkItemID: "wi-1", Stage: "reducer", Domain: "gcp_resource_materialization", FailureClass: "schema_major"}}
	if res := compareDeadLetterResults([]deadLetterCellResult{{workers: 1, records: rec}}); res.Status != StatusFailed {
		t.Fatalf("compareDeadLetterResults(1 cell) status = %q, want failed", res.Status)
	}
	if res := compareDeadLetterResults([]deadLetterCellResult{{workers: 1, records: rec}, {workers: 2, records: rec}}); res.Status != StatusPassed {
		t.Fatalf("compareDeadLetterResults(2 matching) status = %q, want passed (%s)", res.Status, res.Error)
	}
}
