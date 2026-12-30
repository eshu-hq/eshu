// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import "fmt"

// SupplyChainImpactGoEvidenceLockKey is the advisory-lock key text for one go scope.
// It is its own derivation: the prefix namespaces it away from the conflict-domain key
// of supplyChainImpactConflictDomainKey (which starts with the finding fact kind) and
// from every other advisory key. A 64-bit hash collision only adds exclusion, never a
// wrong result.
func SupplyChainImpactGoEvidenceLockKey(goScopeID string) string {
	return "supply_chain_impact_go_evidence\x1f" + goScopeID
}

// SupplyChainImpactGoEvidenceExclusiveLockQuery is the exclusive form the Go-modules
// fence takes for the go scope it is about to retract, before any other lock.
const SupplyChainImpactGoEvidenceExclusiveLockQuery = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

// SupplyChainImpactGoEvidenceSharedLockQuery is the shared advisory lock a pass takes
// for one go scope, as the closing statements of its write transaction. The postgres
// transaction wrapper recognises this text to map a lock timeout (55P03) to
// SupplyChainImpactGoEvidenceChangedError.
const SupplyChainImpactGoEvidenceSharedLockQuery = `SELECT pg_advisory_xact_lock_shared(hashtextextended($1, 0))`

// GoEvidenceGeneration names one go-reachability scope and the generation the pass's
// loader read Go evidence from. The loader returns exactly the pairs it resolved; a
// scope it asked about but did not resolve is not in the set.
type GoEvidenceGeneration struct {
	ScopeID      string
	GenerationID string
}

// SupplyChainImpactGoEvidenceChangedError is the typed refusal of a pass whose Go
// evidence went stale before its commit. It is retryable and an expected wait, so
// the queue defers the intent after the normal delay without spending an attempt
// and the service records it as deferred.
type SupplyChainImpactGoEvidenceChangedError struct {
	// Cause is one of the GoEvidenceCause values.
	Cause string
	// Err is the database error behind a lock timeout; nil for a changed generation.
	Err error
}

// GoEvidenceCauseLockTimeout is the cause recorded when the shared lock hits
// the lock timeout (SQLSTATE 55P03) behind a fence's exclusive lock. The
// pass's own transaction sets no lock timeout, so this is the server or role
// default when one is set.
const GoEvidenceCauseLockTimeout = "lock_timeout"

// SupplyChainImpactGoEvidenceChangedFailureClass classifies a pass that aborted
// before its commit, so its writes rolled back, because the Go evidence it loaded no
// longer names its go scope's active generation, or because the shared lock timed out
// behind a fence. It is
// enrolled in nonCountingReducerRetryFailureClasses
// (go/internal/storage/postgres/queue/reducer/readiness_sql.go): another actor's
// legitimate change caused it, and the retry reloads the evidence, so a counting
// class would spend attempts on a loop the pass cannot cause.
const SupplyChainImpactGoEvidenceChangedFailureClass = "supply_chain_impact_go_evidence_changed"

// Error implements error.
func (e *SupplyChainImpactGoEvidenceChangedError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("supply chain impact go evidence changed before the write (%s): %v", e.Cause, e.Err)
	}
	return fmt.Sprintf("supply chain impact go evidence changed before the write (%s): reload it", e.Cause)
}

// Unwrap returns the database error, when there is one.
func (e *SupplyChainImpactGoEvidenceChangedError) Unwrap() error { return e.Err }

// Retryable marks the refusal retryable: the retry reloads the evidence.
func (*SupplyChainImpactGoEvidenceChangedError) Retryable() bool { return true }

// ExpectedWait marks the refusal as a designed wait, recorded as deferred.
func (*SupplyChainImpactGoEvidenceChangedError) ExpectedWait() bool { return true }

// FailureClass names the non-counting class for the queue.
func (*SupplyChainImpactGoEvidenceChangedError) FailureClass() string {
	return SupplyChainImpactGoEvidenceChangedFailureClass
}
