// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// Shared marker statements for the online supports fills that keep a
// resumable cursor row in
// supply_chain_impact_finding_supports_backfill: the known_exploited fill
// and the owner-scope fill. The canonical statements live in pgshared;
// these aliases keep the root names for the remaining root fills.

// SupplyChainImpactSupportsBackfillMarker aliases the leaf declaration of the same name.
const SupplyChainImpactSupportsBackfillMarker = pgshared.SupplyChainImpactSupportsBackfillMarker

const supplyChainImpactSupportsBackfillDefaultVerifySlice = pgshared.SupplyChainImpactSupportsBackfillDefaultVerifySlice

const supplyChainImpactSupportsBackfillEnsureMarkerSQL = pgshared.SupplyChainImpactSupportsBackfillEnsureMarkerSQL

const supplyChainImpactSupportsBackfillReadMarkerSQL = pgshared.SupplyChainImpactSupportsBackfillReadMarkerSQL

const supplyChainImpactSupportsBackfillAdvanceSQL = pgshared.SupplyChainImpactSupportsBackfillAdvanceSQL

const supplyChainImpactSupportsBackfillRestartSQL = pgshared.SupplyChainImpactSupportsBackfillRestartSQL

const supplyChainImpactSupportsBackfillVerifyAdvanceSQL = pgshared.SupplyChainImpactSupportsBackfillVerifyAdvanceSQL

const supplyChainImpactSupportsBackfillVerifyClearSQL = pgshared.SupplyChainImpactSupportsBackfillVerifyClearSQL

var queryBackfillFactIDs = pgshared.QueryBackfillFactIDs
