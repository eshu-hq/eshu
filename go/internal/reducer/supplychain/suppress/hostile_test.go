// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestEvaluateSupplyChainSuppressionUnknownJustificationStaysVisible(t *testing.T) {
	t.Parallel()

	finding := scfinding.SupplyChainImpactFinding{
		CVEID:        "CVE-2026-0001",
		PackageID:    testutil.PackageID,
		RepositoryID: testutil.RepositoryID,
	}
	suppression := VulnerabilitySuppression{
		SuppressionID: "suppression-unknown",
		Source:        chain.VulnerabilitySuppressionSourcePolicy,
		Justification: "external_unknown",
		AuthoredAt:    time.Date(2026, 7, 27, 12, 0, 0, 0, time.UTC),
		Scope: VulnerabilitySuppressionScope{
			CVEID:        "CVE-2026-0001",
			PackageID:    testutil.PackageID,
			RepositoryID: testutil.RepositoryID,
		},
	}

	decision := EvaluateSupplyChainSuppression(
		finding,
		[]VulnerabilitySuppression{suppression},
		time.Date(2026, 7, 27, 13, 0, 0, 0, time.UTC),
	)
	if decision.State != SupplyChainSuppressionStateActive {
		t.Fatalf("State = %q, want %q", decision.State, SupplyChainSuppressionStateActive)
	}
}
