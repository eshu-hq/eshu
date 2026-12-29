// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"reflect"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestSupplyImpactDTOAliasesPreserveHistoricSpellings pins the DTO move: the
// reducer keeps its historic names as aliases over the facts-root DTOs, so
// handler, evidence, and fan-out code is unchanged. A broken alias (a
// redefined struct instead of `=`) fails this test at compile time through
// the uncast assignments and at run time through the TypeOf comparison.
func TestSupplyImpactDTOAliasesPreserveHistoricSpellings(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(AuthorizedScanImpactEvidence{}) != reflect.TypeOf(facts.AuthorizedScanImpactEvidence{}) {
		t.Fatalf(
			"AuthorizedScanImpactEvidence type = %v, want identical to %v",
			reflect.TypeOf(AuthorizedScanImpactEvidence{}),
			reflect.TypeOf(facts.AuthorizedScanImpactEvidence{}),
		)
	}

	// Direct uncast assignments both ways: these stop compiling the moment
	// the alias becomes a redefined struct.
	acceptFactsEvidence := func(v facts.AuthorizedScanImpactEvidence) facts.AuthorizedScanImpactEvidence { return v }
	acceptLocalEvidence := func(v AuthorizedScanImpactEvidence) AuthorizedScanImpactEvidence { return v }
	acceptContractCPE := func(v contractsupply.AssetCPEKey) contractsupply.AssetCPEKey { return v }

	local := AuthorizedScanImpactEvidence{
		ScanTargetID:     "t1",
		ScanGenerationID: "g1",
		OSPackages:       []facts.Envelope{{FactID: "o1"}},
		Complete:         true,
	}
	moved := acceptFactsEvidence(local)
	roundTrip := acceptLocalEvidence(facts.AuthorizedScanImpactEvidence{
		ScanTargetID: "t2",
		Analyses:     []facts.Envelope{{FactID: "a1"}},
	})
	if roundTrip.ScanTargetID != "t2" || len(roundTrip.Analyses) != 1 || roundTrip.Analyses[0].FactID != "a1" {
		t.Fatalf("round-trip evidence = %+v, want t2/a1", roundTrip)
	}
	if moved.ScanTargetID != "t1" || moved.ScanGenerationID != "g1" || !moved.Complete {
		t.Fatalf("aliased evidence = %+v, want the t1/g1 complete snapshot", moved)
	}
	if len(moved.OSPackages) != 1 || moved.OSPackages[0].FactID != "o1" {
		t.Fatalf("aliased packages = %+v, want one o1", moved.OSPackages)
	}

	if reflect.TypeOf(AssetCPEKey{}) != reflect.TypeOf(contractsupply.AssetCPEKey{}) {
		t.Fatalf(
			"AssetCPEKey type = %v, want identical to %v",
			reflect.TypeOf(AssetCPEKey{}),
			reflect.TypeOf(contractsupply.AssetCPEKey{}),
		)
	}
	cpe := acceptContractCPE(AssetCPEKey{CPEProductKey: "p", CPE: "cpe:/a:x", Version: "v"})
	if cpe.CPEProductKey != "p" || cpe.Version != "v" {
		t.Fatalf("aliased cpe = %+v, want p/v", cpe)
	}
}
