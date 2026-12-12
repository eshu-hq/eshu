// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"strings"
	"testing"
)

func TestVisibilityCovered(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		stats VisibilityStats
		want  bool
	}{
		{"empty heap is not proof", VisibilityStats{}, false},
		{"none visible", VisibilityStats{RelPages: 12, RelAllVisible: 0}, false},
		{"partially visible", VisibilityStats{RelPages: 12, RelAllVisible: 11}, false},
		{"fully visible", VisibilityStats{RelPages: 12, RelAllVisible: 12}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.stats.Covered(); got != tc.want {
				t.Fatalf("Covered(%+v) = %v, want %v", tc.stats, got, tc.want)
			}
		})
	}
}

func TestFormatVisibilityReportNamesHolders(t *testing.T) {
	t.Parallel()
	report := formatVisibilityReport("supply_chain_impact_canonical_winners",
		VisibilityStats{RelPages: 502, RelAllVisible: 0, RelTuples: 2000},
		[]snapshotHolder{{
			PID: 4242, Database: "eshu_proof_x", BackendType: "client backend",
			State: "idle in transaction", BackendXmin: "9001", Query: "SELECT 1",
		}})
	for _, want := range []string{
		"supply_chain_impact_canonical_winners",
		"relpages=502", "relallvisible=0", "reltuples=2000",
		"pid=4242", "datname=eshu_proof_x", "backend_type=client backend",
		"state=idle in transaction", "backend_xmin=9001", "SELECT 1",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("report missing %q:\n%s", want, report)
		}
	}
}

func TestFormatVisibilityReportWithoutHolders(t *testing.T) {
	t.Parallel()
	report := formatVisibilityReport("t", VisibilityStats{RelPages: 3, RelAllVisible: 1}, nil)
	if !strings.Contains(report, "no other backend holds a snapshot") {
		t.Fatalf("report must say no holder was visible:\n%s", report)
	}
}

func TestValidateVisibilityTable(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"winners", "public.winners", "supply_chain_impact_canonical_winners"} {
		if err := validateVisibilityTable(ok); err != nil {
			t.Errorf("validateVisibilityTable(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"", "a;DROP TABLE x", `"quoted"`, "a b", "a.b.c", "A"} {
		if err := validateVisibilityTable(bad); err == nil {
			t.Errorf("validateVisibilityTable(%q) = nil, want error", bad)
		}
	}
}
