// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/facts/supply/impact"
)

// TestSupplyImpactDTOAliasesPreserveHistoricSpellings pins the DTO move: the
// reducer keeps its historic names as aliases over the facts/supply/impact
// DTOs, so handler, evidence, and fan-out code is unchanged. A broken alias
// (a redefined struct instead of `=`) fails this conversion both ways.
func TestSupplyImpactDTOAliasesPreserveHistoricSpellings(t *testing.T) {
	t.Parallel()

	local := AuthorizedScanImpactEvidence{
		ScanTargetID:     "t1",
		ScanGenerationID: "g1",
		OSPackages:       []facts.Envelope{{FactID: "o1"}},
		Complete:         true,
	}
	moved := supplyimpact.AuthorizedScanImpactEvidence(local)
	if moved.ScanTargetID != "t1" || moved.ScanGenerationID != "g1" || !moved.Complete {
		t.Fatalf("aliased evidence = %+v, want the t1/g1 complete snapshot", moved)
	}
	if len(moved.OSPackages) != 1 || moved.OSPackages[0].FactID != "o1" {
		t.Fatalf("aliased packages = %+v, want one o1", moved.OSPackages)
	}
	var back AuthorizedScanImpactEvidence = supplyimpact.AuthorizedScanImpactEvidence{
		ScanTargetID: "t2",
		Analyses:     []facts.Envelope{{FactID: "a1"}},
	}
	if back.ScanTargetID != "t2" || len(back.Analyses) != 1 {
		t.Fatalf("round trip = %+v, want t2 with one analysis", back)
	}

	key := AssetCPEKey{CPEProductKey: "p", CPE: "cpe:/a:x", Version: "v"}
	contractKey := contractsupply.AssetCPEKey(key)
	if contractKey.CPEProductKey != "p" || contractKey.CPE != "cpe:/a:x" || contractKey.Version != "v" {
		t.Fatalf("aliased CPE key = %+v, want p/cpe:/a:x/v", contractKey)
	}
}
