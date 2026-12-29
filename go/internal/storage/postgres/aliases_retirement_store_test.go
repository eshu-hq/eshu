// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"

// Test-only SQL aliases bound directly to the canonical constants in
// retirement/store so root live barrier proofs cannot drift from shipped SQL.
const (
	retirementRecheckGenerationsSQL         = retirementstore.RetirementRecheckGenerationsSQL
	retirementRecheckReducerRowsSQL         = retirementstore.RetirementRecheckReducerRowsSQL
	retirementRecheckLiveReducerLeasesSQL   = retirementstore.RetirementRecheckLiveReducerLeasesSQL
	retirementRecheckLiveProjectorLeasesSQL = retirementstore.RetirementRecheckLiveProjectorLeasesSQL
	fenceLiveReducerLeasesQuery             = retirementstore.FenceLiveReducerLeasesQuery
	fenceLiveProjectorLeasesQuery           = retirementstore.FenceLiveProjectorLeasesQuery
	fenceSupersedeGenerationsQuery          = retirementstore.FenceSupersedeGenerationsQuery
	fenceMarkProjectorRowsQuery             = retirementstore.FenceMarkProjectorRowsQuery
	fenceMarkReducerRowsQuery               = retirementstore.FenceMarkReducerRowsQuery
)

var censusCascadeChildren = map[string]string{
	"service_evidence_snapshots": "service_materialization_generations",
}
