// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package owners

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type satelliteCodeownersPrecedence struct {
	SatelliteVersion string   `json:"satellite_version"`
	ProtocolVersion  string   `json:"protocol_version"`
	CandidatePaths   []string `json:"candidate_paths"`
	PrecedenceTiers  []struct {
		Tier             string   `json:"tier"`
		PresentPaths     []string `json:"present_paths"`
		WinnerSourcePath string   `json:"winner_source_path"`
	} `json:"precedence_tiers"`
}

// TestCodeownersOwnershipCandidatePathsMatchCollector locks this package's
// candidatePaths to the pinned Git satellite collector's observed CODEOWNERS
// location precedence recorded in testdata/satellite_codeowners_precedence.v1.json.
// Adding, removing, or reordering a CODEOWNERS location without updating both
// sides would silently break the whole-repo re-projection trigger (issue #5419).
// Order is significant because it is GitHub's location precedence, so the
// comparison is exact including order.
func TestCodeownersOwnershipCandidatePathsMatchCollector(t *testing.T) {
	t.Parallel()

	contractPath := filepath.Join("testdata", "satellite_codeowners_precedence.v1.json")
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read satellite CODEOWNERS precedence fixture %q: %v", contractPath, err)
	}
	var recorded satelliteCodeownersPrecedence
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatalf("unmarshal %q: %v", contractPath, err)
	}
	if len(recorded.CandidatePaths) == 0 || len(recorded.PrecedenceTiers) != len(recorded.CandidatePaths) {
		t.Fatalf("invalid satellite CODEOWNERS precedence fixture %q: %+v", contractPath, recorded)
	}

	got := candidatePaths
	want := recorded.CandidatePaths
	if !reflect.DeepEqual(got, want) {
		t.Fatalf(
			"owners candidatePaths = %v, want satellite collector precedence = %v — "+
				"the reducer and Git satellite CODEOWNERS location lists have drifted; update both in lockstep",
			got, want,
		)
	}
	for i, tier := range recorded.PrecedenceTiers {
		if tier.WinnerSourcePath != got[i] {
			t.Fatalf("tier %q winner = %q, want candidatePaths[%d] = %q", tier.Tier, tier.WinnerSourcePath, i, got[i])
		}
		if !deltaTouchesCandidate([]string{tier.WinnerSourcePath}) {
			t.Fatalf("deltaTouchesCandidate([%q]) = false, want true", tier.WinnerSourcePath)
		}
	}
}
