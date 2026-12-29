// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"errors"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// TestFindingAliasesTrackContract pins the Wave 1A inversion: the symbols
// this package still re-exports resolve to the identical Layer 0 definitions
// with identical behavior, so callers that import this path observe the
// contract values.
func TestFindingAliasesTrackContract(t *testing.T) {
	t.Parallel()

	if SupplyChainImpactFanOutFailureClass != "supply_chain_impact_fanout_failed" {
		t.Fatalf("SupplyChainImpactFanOutFailureClass = %q, want %q", SupplyChainImpactFanOutFailureClass, "supply_chain_impact_fanout_failed")
	}
	if contractsupply.SupplyChainImpactFanOutFailureClass != SupplyChainImpactFanOutFailureClass {
		t.Fatal("SupplyChainImpactFanOutFailureClass drifted from the contract literal")
	}
	if ErrFanOutReadTimeout != contractsupply.ErrFanOutReadTimeout {
		t.Fatal("ErrFanOutReadTimeout drifted from the contract sentinel")
	}
	cause := errors.New("holder read timed out")
	failure := FanOutError{Err: cause}
	if failure.Error() != cause.Error() {
		t.Fatalf("FanOutError.Error() = %q, want %q", failure.Error(), cause.Error())
	}
	if !failure.Retryable() {
		t.Fatal("FanOutError.Retryable() = false, want true")
	}
	if failure.FailureClass() != SupplyChainImpactFanOutFailureClass {
		t.Fatalf("FanOutError.FailureClass() = %q", failure.FailureClass())
	}
	var status SupplyChainImpactStatus
	if status != contractsupply.SupplyChainImpactStatus("") {
		t.Fatal("SupplyChainImpactStatus alias drifted from the contract type")
	}
}
