// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package suppress

import (
	"slices"
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

// TestSuppressAliasTracksContract pins the Wave 1A inversion: the hidden
// suppression states this package re-exports stay identical to the Layer 0
// set, so the suppression evaluation and its readers agree on membership.
func TestSuppressAliasTracksContract(t *testing.T) {
	t.Parallel()

	mine, theirs := SupplyChainSuppressionHiddenStates(), contractsupply.SupplyChainSuppressionHiddenStates()
	if !slices.Equal(mine, theirs) {
		t.Fatalf("SupplyChainSuppressionHiddenStates() = %v, want contract value %v", mine, theirs)
	}
	if len(mine) == 0 {
		t.Fatal("SupplyChainSuppressionHiddenStates must not be empty")
	}
}
