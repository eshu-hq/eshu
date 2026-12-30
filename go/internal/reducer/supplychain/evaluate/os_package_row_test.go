// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// osPackageRowForTest is an index holding the fixture Ubuntu row.
func osPackageRowForTest(t *testing.T) evaluate.SupplyChainImpactIndex {
	t.Helper()
	index, _, err := evaluate.BuildSupplyChainImpactIndexWithQuarantine([]facts.Envelope{testutil.UbuntuCurl("22.04", testutil.RepJoinVersion).Envelope()})
	if err != nil {
		t.Fatalf("build index: %v", err)
	}
	return index
}
