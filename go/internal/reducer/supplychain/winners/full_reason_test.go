// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestFullResweepReasonPrefersTheSweepStartReason pins review P3-4 of #11119:
// a bounded full sweep can be started by one route and finished by another
// (a keyed_cap sweep continued by a supports-ready tick), so a committed full
// is labelled by the start reason the store reports, and by the route only
// when the store reports none (the single-transaction full, older stores).
func TestFullResweepReasonPrefersTheSweepStartReason(t *testing.T) {
	for _, tc := range []struct {
		name, start, route, want string
	}{
		{
			"keyed_cap sweep finished by a supports-ready tick", telemetry.SupplyChainImpactWinnersFullReasonKeyedCap,
			telemetry.SupplyChainImpactWinnersFullReasonSupportsReady, telemetry.SupplyChainImpactWinnersFullReasonKeyedCap,
		},
		{
			"supports-ready sweep finished by a keyed tick", telemetry.SupplyChainImpactWinnersFullReasonSupportsReady,
			telemetry.SupplyChainImpactWinnersFullReasonKeyedCap, telemetry.SupplyChainImpactWinnersFullReasonSupportsReady,
		},
		{
			"scanned-volume sweep finished by a keyed tick", telemetry.SupplyChainImpactWinnersFullReasonScannedVolume,
			telemetry.SupplyChainImpactWinnersFullReasonKeyedCap, telemetry.SupplyChainImpactWinnersFullReasonScannedVolume,
		},
		{
			"no start reason keeps the route", "", telemetry.SupplyChainImpactWinnersFullReasonContractVersion,
			telemetry.SupplyChainImpactWinnersFullReasonContractVersion,
		},
	} {
		got := fullResweepReason(SupplyChainImpactWinnersResweep{FullSweepReason: tc.start}, tc.route)
		if got != tc.want {
			t.Errorf("%s: reason = %q, want %q", tc.name, got, tc.want)
		}
	}
}
