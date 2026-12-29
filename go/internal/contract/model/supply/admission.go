// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// SupplyChainImpactConflictDomainKeyExported builds the advisory-lock key
// text for one (scope, generation) finding set. The fact kind namespaces the
// key away from other domains' advisory keys; a 64-bit hash collision costs
// only a brief extra wait, never a wrong result.
//
// The fact kind is a parameter (not a package constant) because the canonical
// kind string lives in go/internal/facts, which Layer 0 must not import;
// callers pass it explicitly (upper wrappers pass the canonical kind).
func SupplyChainImpactConflictDomainKeyExported(factKind, scopeID, generationID string) string {
	return factKind + "\x1f" + scopeID + "\x1f" + generationID
}

// SupplyChainImpactConflictDomainKey returns the lock key text of one (scope,
// generation) finding set, the argument of SupplyChainImpactConflictDomainLockQuery.
func SupplyChainImpactConflictDomainKey(factKind, scopeID, generationID string) string {
	return SupplyChainImpactConflictDomainKeyExported(factKind, scopeID, generationID)
}

// LockSupplyChainImpactConflictDomainQuery serializes the write transactions
// of one (scope, generation) finding set (#6831). Replace-set semantics need
// it: under Read Committed a pass's retraction cannot see rows a concurrent,
// still-uncommitted pass just upserted, so two overlapping passes would each
// keep their own rows and commit the union of two different finding sets --
// truth neither pass derived. With the lock, the later pass's retraction runs
// after the earlier pass commits and sees its rows, so the committed set is
// exactly the last pass's. The lock is transaction-scoped and released at
// commit or rollback; only the write transaction serializes, never evidence
// loading or finding construction, and passes for other (scope, generation)
// pairs proceed concurrently.
const LockSupplyChainImpactConflictDomainQuery = `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`

// SupplyChainImpactConflictDomainLockQuery is the transaction-scoped advisory
// lock statement the impact writer takes for one (scope, generation).
const SupplyChainImpactConflictDomainLockQuery = LockSupplyChainImpactConflictDomainQuery

// SupplyChainImpactWriteSupersededFailureClass classifies a write whose
// evidence-read fencing token is older than one this (scope, generation) pair
// already admitted (#7142). The reducer queue treats it as a non-counting
// retry class (nonCountingReducerRetryFailureClasses in
// go/internal/storage/postgres/reducer_queue_readiness_sql.go): losing this
// race is not the item's fault, and a retry re-reads evidence with a fresher
// token and, absent a still-fresher concurrent pass, is admitted.
const SupplyChainImpactWriteSupersededFailureClass = "supply_chain_impact_write_superseded"
