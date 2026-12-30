// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// The read-snapshot fencing helpers live in internal/pgshared (Wave 1A-0,
// #13538) so the domain clusters moving out of this package can share them
// without importing root. Root callers keep the historical unexported names
// through these aliases until their own lane repoints them; there are no
// forwarding func wrappers, so reachability stays exact.
var (
	resolveCurrentPrimaryWALMinLSN = pgshared.ResolveCurrentPrimaryWALMinLSN
	resolveScopeGenerationMinLSN   = pgshared.ResolveScopeGenerationCommittedLSN
	withLSNFencedOrRepeatableRead  = pgshared.WithLSNFencedOrRepeatableRead
	withReadOnlyRepeatableRead     = pgshared.WithReadOnlyRepeatableRead
)

// The waiting-wake requeue deferral lives in internal/pgshared (Wave
// 1A-L3, #13538) so the queue packages and the root transaction owners
// share one deferral without an import cycle. Root callers keep the
// historical unexported names through these aliases; there are no
// forwarding func wrappers, so reachability stays exact.
type deferredWakeRequeues = pgshared.DeferredWakeRequeues

var (
	deferWakeRequeues        = pgshared.DeferWakeRequeues
	withDeferredWakeRequeues = pgshared.WithDeferredWakeRequeues
)

// The reducer claim readiness SQL builders live in internal/pgshared (Wave
// 1A-L3, #13538); root status, backpressure, and sweep statements keep the
// historical unexported names through these aliases.
var (
	reducerClaimReadinessRequirementsCTE           = pgshared.ReducerClaimReadinessRequirementsCTE
	reducerClaimReadinessCTEs                      = pgshared.ReducerClaimReadinessCTEs
	reducerClaimReadinessDomainsSQL                = pgshared.ReducerClaimReadinessDomainsSQL
	reducerClaimReadinessRequirementsSQL           = pgshared.ReducerClaimReadinessRequirementsSQL
	reducerClaimReadinessGateSQL                   = pgshared.ReducerClaimReadinessGateSQL
	reducerClaimReadinessObservabilityExemptionSQL = pgshared.ReducerClaimReadinessObservabilityExemptionSQL
	reducerClaimReadinessGateForGenerationSQL      = pgshared.ReducerClaimReadinessGateForGenerationSQL
	reducerClaimReadinessAcceptanceUnitSQL         = pgshared.ReducerClaimReadinessAcceptanceUnitSQL
)

// The winners-wake contention classification and the context-bounded sleep
// live in internal/pgshared (Waves 1A-0 and 1A-L3, #13538); root callers
// keep the historical unexported names through these aliases.
const (
	defaultWinnersWakeLockTimeout = pgshared.DefaultWinnersWakeLockTimeout
	winnersWakeLockTimeoutSQL     = pgshared.WinnersWakeLockTimeoutSQL
)

var classifyWinnersWakeError = pgshared.ClassifyWinnersWakeError
