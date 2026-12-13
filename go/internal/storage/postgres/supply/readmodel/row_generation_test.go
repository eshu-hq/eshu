// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import "testing"

// TestUpsertRowsBindFenceGeneration pins that every upsert row builder binds
// the row's own fence generation, not the write's. A retained PatchSnapshot
// fact keeps its source generation's fence; stamping the write's newer
// generation onto that fence's token would make a later first-lease write of
// the newer generation compare as a lower same-generation token and freeze.
func TestUpsertRowsBindFenceGeneration(t *testing.T) {
	own := Fence{GenerationID: "gen-1", Token: 2, ObservedAt: testTime}
	blank := Fence{Token: 1, ObservedAt: testTime}
	cases := []struct {
		name string
		spec tableSpec
		row  func(Fence) []string
	}{
		{"sbom_component", sbomComponentsSpec, func(f Fence) []string {
			return sbomComponentRow(SBOMComponentWrite{GenerationID: "gen-2"}, SBOMComponent{Fence: f})
		}},
		{"scanning_alert", scanningAlertsSpec, func(f Fence) []string {
			return scanningAlertRow(ScanningAlertWrite{GenerationID: "gen-2"}, ScanningAlert{Fence: f})
		}},
		{"cicd_run", cicdRunsSpec, func(f Fence) []string {
			return cicdRunRow(CICDWrite{GenerationID: "gen-2"}, CICDRun{Fence: f})
		}},
		{"cicd_deployment", cicdDeploymentsSpec, func(f Fence) []string {
			return cicdDeploymentRow(CICDWrite{GenerationID: "gen-2"}, CICDDeployment{Fence: f})
		}},
	}
	for _, tc := range cases {
		idx := -1
		for i, c := range tc.spec.columns {
			if c.name == "generation_id" {
				idx = i
			}
		}
		if idx < 0 {
			t.Fatalf("%s: spec has no generation_id column", tc.name)
		}
		if got := tc.row(own)[idx]; got != "gen-1" {
			t.Errorf("%s: generation_id = %q for a gen-1 fence under a gen-2 write, want gen-1", tc.name, got)
		}
		if got := tc.row(blank)[idx]; got != "gen-2" {
			t.Errorf("%s: generation_id = %q for a blank fence, want the write's gen-2", tc.name, got)
		}
	}
}
