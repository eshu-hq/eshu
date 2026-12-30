// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners

import (
	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"

	reducerderivedv1 "github.com/eshu-hq/eshu-sdk/factschema/reducerderived/v1"
)

// Keyed resweep of the #3389 canonical winners read model (#9805). The
// maintainer decides every tick from the persisted winners contract (#11117):
// a missing, NULL or lower stored version runs one guarded full across all
// instances, an equal version runs keyed ticks, and a higher version stands the
// binary down. A keyed tick consumes the winners dirty log and recomputes only
// the keys it names.

// WinnersDirtyIdentifier names one canonical key of the winners read model by
// the five columns every candidate fact of that key shares: the package triple
// (package id, repository id, subject digest), the key's first component C0
// (CVE id, else advisory id, else empty) and the advisory id. They are the
// fields the keyed probe of the keyed winners index matches.
type WinnersDirtyIdentifier = contractsupply.WinnersDirtyIdentifier

// SupplyChainImpactWinnersCapturer is the optional surface a write transaction
// offers for appending dirty-log identifiers in the transaction that writes the
// findings. supplywinners.SupplyChainImpactBeginner's transaction implements it. A
// transaction without it captures nothing, which is only valid in a test: the
// audit repairs a missed capture in production.
type SupplyChainImpactWinnersCapturer = contractsupply.SupplyChainImpactWinnersCapturer

// SupplyChainImpactWinnersKeyedRebuilder recomputes only the keys the dirty log
// names and stamps the watermark. The result carries Path "keyed", or "full"
// when the cap sent it to the bounded full sweep and the sweep finished. The tick stamp is sourced from
// the DB clock inside the tick transaction (#10706), never from the caller,
// so no stamp is passed in; the result reports the watermark the tick
// committed.
type SupplyChainImpactWinnersKeyedRebuilder = contractsupply.SupplyChainImpactWinnersKeyedRebuilder

// SupplyChainImpactWinnersShardedKeyedRebuilder reconciles one hash-partitioned
// shard (shardID in 0..shardCount-1) of the dirty log and canonical winners
// under its own per-shard advisory lock (#11940). Implemented by
// supplywinners.SupplyChainImpactWinnersStore.
type SupplyChainImpactWinnersShardedKeyedRebuilder = contractsupply.SupplyChainImpactWinnersShardedKeyedRebuilder

// SupplyChainImpactWinnersDirtyStats is the dirty log's depth and the age of
// its oldest row, sampled every tick. Depth unions the log and the staging
// queue (#10837 direction C); StagingDepth and StagingOldestAge carry the
// staging queue's own backlog for its gauges. StagingDepthUpperBound is true
// when StagingDepth, and so Depth, is an upper bound: the staging backlog
// passed the reader's exact-count cap and the reader reported the visible
// seq span instead of walking the whole queue (#11129). The ages stay exact.
// ScopeMarks is the scope rows queued in the log itself (staged scope rows
// not yet collapsed are not in it): the backlog the keyed tick's scope
// budget drains (#11836).
type SupplyChainImpactWinnersDirtyStats = contractsupply.SupplyChainImpactWinnersDirtyStats

// SupplyChainImpactWinnersDirtyLogReader reads the dirty log's depth and age.
type SupplyChainImpactWinnersDirtyLogReader = contractsupply.SupplyChainImpactWinnersDirtyLogReader

// SupplyChainImpactWinnersContract is the winners contract a committed full
// resweep recorded with the watermark, beside the contract this binary runs
// (#11117). The version names the rebuild and keyed statements' semantics; the
// hash is the digest of their rendered text, pinned to the version by a test.
type SupplyChainImpactWinnersContract = contractsupply.SupplyChainImpactWinnersContract

// SupplyChainImpactWinnersContractStore reads the persisted winners contract
// and runs the full resweep only while that contract is behind this binary's.
// Implemented by supplywinners.SupplyChainImpactWinnersStore.
type SupplyChainImpactWinnersContractStore = contractsupply.SupplyChainImpactWinnersContractStore

// DigestExcludedPayloadKeys lists the payload keys the finding content digest
// leaves out: the top-level volatile keys, plus the nested provenance entry
// carrying the selected EPSS score date (a rescan re-dates an unchanged score,
// so the date is digest-excluded while the score stays covered). The
// provenance keys that carry the digests themselves are the other nested
// exclusions and are handled by contentDigestOf.
//
// The #9805 capture filter skips a rewrite whose digest equals the stored one.
// That is sound only while no payload key the winners select reads is in this
// list; a guard in the postgres package reads the select and fails if one is.
// Since #10880 the stored winner payload carries evidence_fact_ids, the one
// top-level served key in this list: the select strips the volatile keys
// before storing. Under the #11598 Option C amendment to #10880
// Decision 4, neither evidence_fact_ids nor the nested provenance score date is
// secondary-compared at capture: both accept staleness on canonical_winners
// across content-identical rescans until the next semantic change while
// supports.payload stays fresh for Explain and AuditWinners masks both fields
// so steady-state Audits keep Repairs=0.
func DigestExcludedPayloadKeys() []string {
	return []string{"intent_id", "cause", "generation_id", "evidence_fact_ids", "selected_epss_score_date"}
}

// DirtyIdentifierOf derives the dirty-log identifier of a finding from the
// typed payload the writer persists, using the same empty-string and first-key
// component rules as the winners select.
func DirtyIdentifierOf(payload reducerderivedv1.SupplyChainImpactFinding) WinnersDirtyIdentifier {
	c0 := payload.CVEID
	if c0 == "" {
		c0 = payload.AdvisoryID
	}
	return WinnersDirtyIdentifier{
		PackageID:     payload.PackageID,
		RepositoryID:  payload.RepositoryID,
		SubjectDigest: payload.SubjectDigest,
		C0:            c0,
		AdvisoryID:    payload.AdvisoryID,
	}
}
