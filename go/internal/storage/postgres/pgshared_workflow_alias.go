// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// Root aliases for the workflow helpers hoisted into pgshared ahead of the
// workflow/control extraction: the claim validators the ingestion paths
// share with the control store, and the source-pacing latch and signal
// fragments the status readers share with the consult paths. Each name
// stays as an alias so root callers resolve the one leaf definition.

var validateClaimMutation = pgshared.ValidateClaimMutation

var validateClaimMutationTenantBoundary = pgshared.ValidateClaimMutationTenantBoundary

type sourceLatchState = pgshared.SourceLatchState

const sourceBackpressureLatchQuery = pgshared.SourceBackpressureLatchQuery

var sourceClaimableSignalQuery = pgshared.SourceClaimableSignalQuery

var claimableReadySQL = pgshared.ClaimableReadySQL

var engagedFor = pgshared.EngagedFor

var readSourceBackpressureLatches = pgshared.ReadSourceBackpressureLatches

var unpreparedSignalArgs = pgshared.UnpreparedSignalArgs

var boundedSourceSignalQuery = pgshared.BoundedSourceSignalQuery
