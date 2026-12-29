// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"reflect"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// TestWinnersAliasesTrackContract pins the Wave 1A inversion: the supports
// gate types this package re-exports stay identical to the Layer 0
// definitions the storage gate reader implements.
func TestWinnersAliasesTrackContract(t *testing.T) {
	t.Parallel()

	if reflect.TypeOf(SupplyChainImpactWinnersSupportsGate{}) != reflect.TypeOf(contractsupply.SupplyChainImpactWinnersSupportsGate{}) {
		t.Fatal("SupplyChainImpactWinnersSupportsGate alias drifted from the contract type")
	}
	if reflect.TypeOf((*SupplyChainImpactWinnersSupportsGateReader)(nil)).Elem() !=
		reflect.TypeOf((*contractsupply.SupplyChainImpactWinnersSupportsGateReader)(nil)).Elem() {
		t.Fatal("SupplyChainImpactWinnersSupportsGateReader alias drifted from the contract type")
	}
}
