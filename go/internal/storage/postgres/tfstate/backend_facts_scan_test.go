// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"testing"

	coretfstate "github.com/eshu-hq/eshu/go/internal/tfstate"
)

func TestScanTerraformStateLocalCandidateScanError(t *testing.T) {
	t.Parallel()

	rows := &queueFakeRows{rows: [][]any{{123, "env/prod/terraform.tfstate", "/repos/repo-a"}}}
	candidate, ok, err := scanTerraformStateLocalCandidate(rows, map[localCandidateKey]string{})
	if err == nil {
		t.Fatal("scanTerraformStateLocalCandidate() error = nil, want scan error")
	}
	if ok {
		t.Fatal("scanTerraformStateLocalCandidate() ok = true, want false on scan error")
	}
	if candidate != (coretfstate.DiscoveryCandidate{}) {
		t.Fatalf("scanTerraformStateLocalCandidate() candidate = %+v, want zero value", candidate)
	}
}
