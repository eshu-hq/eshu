// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// TestWriterAliasesTrackContract pins the Wave 1A inversion: the go-evidence
// lock port this package re-exports stays identical to the Layer 0
// definitions the storage fence embeds, so the writer and the fence take the
// same advisory locks.
func TestWriterAliasesTrackContract(t *testing.T) {
	t.Parallel()

	if SupplyChainImpactGoEvidenceSharedLockQuery != contractsupply.SupplyChainImpactGoEvidenceSharedLockQuery {
		t.Fatal("SupplyChainImpactGoEvidenceSharedLockQuery drifted from the contract statement")
	}
	if SupplyChainImpactGoEvidenceExclusiveLockQuery != contractsupply.SupplyChainImpactGoEvidenceExclusiveLockQuery {
		t.Fatal("SupplyChainImpactGoEvidenceExclusiveLockQuery drifted from the contract statement")
	}
	if SupplyChainImpactGoEvidenceChangedFailureClass != "supply_chain_impact_go_evidence_changed" {
		t.Fatalf("SupplyChainImpactGoEvidenceChangedFailureClass = %q, want %q",
			SupplyChainImpactGoEvidenceChangedFailureClass, "supply_chain_impact_go_evidence_changed")
	}
	if contractsupply.SupplyChainImpactGoEvidenceChangedFailureClass != SupplyChainImpactGoEvidenceChangedFailureClass {
		t.Fatal("SupplyChainImpactGoEvidenceChangedFailureClass drifted from the contract literal")
	}
	const scope = "go-reachability://repository:acme/app"
	if got, want := SupplyChainImpactGoEvidenceLockKey(scope), contractsupply.SupplyChainImpactGoEvidenceLockKey(scope); got != want || got == "" {
		t.Fatalf("SupplyChainImpactGoEvidenceLockKey(%q) = %q, want contract value %q", scope, got, want)
	}
}
