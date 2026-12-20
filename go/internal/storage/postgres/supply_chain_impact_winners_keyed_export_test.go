// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

// WinnerSelectSQLForTest exposes the shipped winners select to the external
// test package, so a guard can read the payload fields it depends on.
var WinnerSelectSQLForTest = supplyChainImpactWinnerSelectSQL

// WinnersAuditDiffSelectForTest and the range audit SQL exports expose every
// shipped audit diff statement so tests can pin the #11598 audit payload mask
// without altering the winners contract v4 select.
var (
	WinnersAuditDiffSelectForTest         = winnersAuditDiffSelect("winners_now", "supply_chain_impact_canonical_winners")
	WinnersAuditRangeFirstSQLForTest      = selectWinnersAuditFirstRangeSQL
	WinnersAuditRangeNextSQLForTest       = selectWinnersAuditNextRangeSQL
	WinnersAuditSingleScanFirstSQLForTest = selectWinnersAuditSingleScanFirstRangeSQL
	WinnersAuditSingleScanNextSQLForTest  = selectWinnersAuditSingleScanNextRangeSQL
)

// WinnerBodySQLForTest exposes the shipped winner select body to the
// external test package, so the M6 narrow-store proof can compose it over a
// shape-built active-facts table. The body is byte-identical to the shipped
// select's tail: a digest match proves the shape preserves winner truth.
var WinnerBodySQLForTest = supplyChainImpactWinnerBodySQL

// WinnerSelectFromSupportsSQLForTest exposes the supports-swapped winners
// select: the legacy select's row source moved to the supports table, which
// is the oracle the chunked full agrees with on production-shaped data. On
// supports-only data the fact_records twin reads nothing, so a differential
// against it is vacuous; this twin is the comparison that can fail.
var WinnerSelectFromSupportsSQLForTest = supplyChainImpactWinnerSelectFromSupportsSQL

// WinnersKeyedActiveFactsSQLForTest exposes the statement that builds the keyed
// active_facts temp table from the analyzed identifier temp table, so a plan
// test can assert the once-per-identifier probe on the keyed winners index.
const WinnersKeyedActiveFactsSQLForTest = buildWinnersKeyedActiveFactsSQL

// WinnersKeyedScannedCopiesSQLForTest exposes the pre-filter scanned-copies
// COUNT(*) over the same identifier temp table, so a plan test can assert it
// takes the same keyed-index path instead of scanning fact_records (#11343).
// The export derives from the shipped constant, so the explained statement is
// the statement the tick runs.
const WinnersKeyedScannedCopiesSQLForTest = countWinnersKeyedScannedCopiesSQL

// WinnersKeyedActiveFactsTableForTest names the temp table that statement
// creates, so a test can drop it between two explains on one connection.
const WinnersKeyedActiveFactsTableForTest = winnersKeyedActiveFactsTable

// WinnersKeyedIdentsTableForTest names the identifier temp table that statement
// reads.
const WinnersKeyedIdentsTableForTest = winnersKeyedIdentsTable

// WinnersKeyedNarrowBuildSQLForTest exposes the statement that persists the
// identifier probe to the narrow temp table, which the active-facts build
// reads; a proof must run it first, mirroring runKeyedOrFull. A var, not a
// const: the shipped whole-chunk build is now composed by
// winnersKeyedNarrowProbeSelect (shared with the budgeted per-identifier
// probes), so it is not a compile-time constant. The value is unchanged.
var WinnersKeyedNarrowBuildSQLForTest = buildWinnersKeyedNarrowSQL

// WinnersKeyedNarrowAnalyzeSQLForTest exposes the ANALYZE of the narrow
// temp table, so the active-facts build plans on real statistics.
const WinnersKeyedNarrowAnalyzeSQLForTest = analyzeWinnersKeyedNarrowSQL

// WinnersKeyedNarrowTableForTest names the narrow probe temp table, so a
// test can drop it before an EXPLAIN of the build that creates it.
const WinnersKeyedNarrowTableForTest = winnersKeyedNarrowTable

// WinnersKeyedNarrowBuildFromSupportsSQLForTest exposes the shipped supports
// twin of the narrow probe: the statement the tick actually runs. A plan
// proof must explain this twin, never the legacy fact_records statement.
var WinnersKeyedNarrowBuildFromSupportsSQLForTest = buildWinnersKeyedNarrowFromSupportsSQL

// WinnersKeyedNarrowKeyPresenceBuildSQLForTest exposes the triple-guarded
// whole-chunk probe (#9975 round 6): the statement the tick runs once the
// key-presence fill marker completes. Row agreement with the twin above is
// proven live by TestSupplyChainImpactWinnersNarrowTripleGuardProbeMatchesShippedLive.
var WinnersKeyedNarrowKeyPresenceBuildSQLForTest = buildWinnersKeyedNarrowKeyPresenceSQL

// WinnersDetoastFactLateralForTest exposes the shipped once-extracted record
// lateral, so the live field-equivalence proof exercises the exact text the
// tick runs, over a seed table aliased AS fact.
var WinnersDetoastFactLateralForTest = winnersDetoastFactLateral

// WinnersDetoastFieldsForTest exposes the record's field list, so the live
// proof covers every field the body extracts without naming them twice.
var WinnersDetoastFieldsForTest = winnersDetoastFields

// WinnersKeyedActiveFactsBuildFromSupportsSQLForTest exposes the shipped
// supports twin of the active-facts fetch.
var WinnersKeyedActiveFactsBuildFromSupportsSQLForTest = buildWinnersKeyedActiveFactsFromSupportsSQL

// WinnersKeyedActiveFactsNarrowBuildFromSupportsSQLForTest exposes the
// stage-1 narrow temp build the keyed tick runs: copy identity plus the
// once-extracted detoast fields, without the payload.
var WinnersKeyedActiveFactsNarrowBuildFromSupportsSQLForTest = buildWinnersKeyedActiveFactsNarrowFromSupportsSQL

// WinnersKeyedOperatorFactsNarrowBuildFromSupportsSQLForTest exposes the
// narrow operator insert the keyed tick runs.
var WinnersKeyedOperatorFactsNarrowBuildFromSupportsSQLForTest = addWinnersKeyedOperatorFactsNarrowFromSupportsSQL

// WinnersKeyedOperatorFactsSQLForTest exposes the legacy wide operator
// insert, so the streaming differential can build the legacy arm with the
// shipped statement.
const WinnersKeyedOperatorFactsSQLForTest = addWinnersKeyedOperatorFactsSQL

// WinnersKeyedStreamBodySQLForTest exposes the CTE-streaming keyed winner
// body, so the streaming differential composes it over a narrow temp table.
var WinnersKeyedStreamBodySQLForTest = winnersKeyedStreamBodySQL

// ActivationPointerMoveSQLForTest exposes the projector Ack statement that
// moves a scope's active pointer and appends the old and new generation to the
// winners dirty log, so a live proof runs the production capture site.
var ActivationPointerMoveSQLForTest = updateProjectorScopeGenerationQuery

// WinnersAuditCandidateSelectSQLForTest exposes the split-scan candidate SELECT
// (#10416 slice 1), so a plan test can prove the read shape against the stored
// winners without running the audit.
var WinnersAuditCandidateSelectSQLForTest = selectWinnersAuditCandidatesSQL

// FenceNullActivePointerSQLForTest exposes the retirement fence statement that
// nulls the active pointers of retired partitions and captures their prior
// generations.
var FenceNullActivePointerSQLForTest = fenceNullActivePointerQuery

// FailProjectorWorkSQLForTest exposes the projector Fail statement that fails a
// generation and nulls the pointer it held (the reconcile path).
var FailProjectorWorkSQLForTest = failProjectorWorkQuery

// UpsertIngestionScopeSQLForTest exposes the collector commit statement whose
// conflict arm moves the active pointer when the incoming one is not NULL.
const UpsertIngestionScopeSQLForTest = upsertIngestionScopeQuery

// WinnersKeyedBatchIdentsTableForTest names the one-identifier staging table
// the budgeted probe admits next, so a buffers proof can stage the exact row
// the tick's admission loop stages.
const WinnersKeyedBatchIdentsTableForTest = winnersKeyedBatchIdentsTable

// CreateWinnersKeyedBatchIdentsSQLForTest exposes the staging-table DDL for
// the budgeted per-identifier probe.
const CreateWinnersKeyedBatchIdentsSQLForTest = createWinnersKeyedBatchIdentsSQL

// WinnersKeyedBatchFallbackInsertSQLForTest exposes the shipped budgeted
// per-identifier probe insert, so a buffers proof can EXPLAIN the exact text
// the pre-marker fallback tick runs.
var WinnersKeyedBatchFallbackInsertSQLForTest = insertWinnersKeyedNarrowBatchSQL

// CreateWinnersKeyedNarrowSQLForTest exposes the fallback narrow temp DDL
// the budgeted probe insert targets.
const CreateWinnersKeyedNarrowSQLForTest = createWinnersKeyedNarrowSQL

// WinnersKeyedBatchTop1InsertSQLForTest exposes the marker-gated TOP-1
// budgeted per-identifier probe insert, so a buffers proof can EXPLAIN the
// exact text the post-marker tick runs.
var WinnersKeyedBatchTop1InsertSQLForTest = insertWinnersKeyedTop1NarrowBatchSQL

// CreateWinnersKeyedTop1NarrowSQLForTest exposes the TOP-1 narrow temp DDL
// the marker-gated probe insert targets.
const CreateWinnersKeyedTop1NarrowSQLForTest = createWinnersKeyedTop1NarrowSQL

// WinnersKeyedTop1NarrowTableForTest names the TOP-1 probe temp table, so a
// buffers proof can count and compare the copies each probe text staged.
const WinnersKeyedTop1NarrowTableForTest = winnersKeyedTop1NarrowTable

// WinnersTop1NarrowProbeSelectForTest exposes the TOP-1 narrow probe body
// over a caller-named identifier table, so the #12366 EXPLAIN proof can plan
// the shipped probe text over covering_winner_v2_idx.
func WinnersTop1NarrowProbeSelectForTest(identsTable string) string {
	return winnersTop1NarrowProbeSelect(identsTable)
}
