// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generation

// This file holds the generation retention event schema DDL and event writer,
// the key-index guard (#7279), countRows, the row-limit selection rules and
// the own-fact pre-screen. The selection re-lock (relockRetentionSelection,
// #7334) lives in generation_retention_relock.go since #7903 split it out
// over the 500-line cap. They share one directory because it is over the
// dirgate cap, which admits no new non-test file without a Dirgate-Growth
// trailer. Follow-up: extract a
// generationretention subpackage.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	retentioncache "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/cache"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/statements"
)

// RowCountCacheQueries derives the per-table row-count cache reads from
// RowCountsQuery. Retention event recording and the row-count guards share
// this single derivation so the cache arms can never drift from the query
// arms.
var RowCountCacheQueries = retentioncache.NewQueries(RowCountsQuery)

// GenerationRetentionEventSchemaSQL creates the retention event ledger the
// prune pass records per-generation outcomes into. It stores only hashed
// scope and generation identifiers, never raw scope content.
const GenerationRetentionEventSchemaSQL = `
CREATE TABLE IF NOT EXISTS generation_retention_events (
    event_id TEXT PRIMARY KEY,
    scope_id_hash TEXT NOT NULL,
    generation_id_hash TEXT NOT NULL,
    scope_class TEXT NOT NULL,
    policy_scope TEXT NOT NULL,
    policy_revision TEXT NOT NULL,
    generation_observed_at TIMESTAMPTZ NULL,
    generation_superseded_at TIMESTAMPTZ NULL,
    reason TEXT NOT NULL,
    row_counts JSONB NOT NULL DEFAULT '{}'::jsonb,
    pruned_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX IF NOT EXISTS generation_retention_events_scope_idx
    ON generation_retention_events (scope_id_hash, generation_observed_at DESC);

CREATE INDEX IF NOT EXISTS generation_retention_events_generation_idx
    ON generation_retention_events (scope_id_hash, generation_id_hash);

CREATE INDEX IF NOT EXISTS generation_retention_events_reason_idx
    ON generation_retention_events (reason, pruned_at DESC);
`

// InsertGenerationRetentionEventQuery records one retention event row.
const InsertGenerationRetentionEventQuery = `
INSERT INTO generation_retention_events (
    event_id,
    scope_id_hash,
    generation_id_hash,
    scope_class,
    policy_scope,
    policy_revision,
    generation_observed_at,
    generation_superseded_at,
    reason,
    row_counts,
    pruned_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11
)
ON CONFLICT (event_id) DO NOTHING
`

// ErrGenerationRetentionKeyIndexUnavailable reports that a retention cycle was
// refused because fact_records_content_entity_key_idx or
// fact_records_file_key_idx (migrations 146 and 147), a key sidecar
// partition index (#7420: migrations 058, 182, 183), the intents
// generation index (#10512: migration 292), or the work-items generation
// index (#10525: migration 294) is missing, invalid, or
// not the expected shape. The retention statements probe those indexes per
// candidate; without them each probe scans its table while the batch holds
// its scope locks (the #6809 cliff), so the store refuses rather than run that
// shape. The cycle is retried on the runner's next poll.
var ErrGenerationRetentionKeyIndexUnavailable = errors.New("generation retention key index unavailable")

// checkGenerationRetentionKeyIndexes returns an error wrapping
// ErrGenerationRetentionKeyIndexUnavailable that names each unusable key index,
// or nil when all are valid.
func checkGenerationRetentionKeyIndexes(ctx context.Context, tx db.Queryer) error {
	rows, err := tx.QueryContext(ctx, KeyIndexesQuery)
	if err != nil {
		return fmt.Errorf("generation retention: check key indexes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var missing []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("generation retention: scan key index check: %w", err)
		}
		missing = append(missing, name)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("generation retention: check key indexes: %w", err)
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s missing, invalid, or not the expected shape",
			ErrGenerationRetentionKeyIndexUnavailable, strings.Join(missing, ", "))
	}
	return nil
}

func (s GenerationRetentionStore) recordRetentionEvent(
	ctx context.Context,
	tx db.Transaction,
	candidate Candidate,
	policy GenerationRetentionPolicy,
	rowCounts map[string]int64,
) error {
	// The event stamps the insert time (#10677): the caller captured its
	// now before the pre-Begin pre-deletes, which can lag by a full cycle.
	eventNow := s.now()
	if rowCounts == nil {
		rowCounts = map[string]int64{}
	}
	rowCountsJSON, err := json.Marshal(rowCounts)
	if err != nil {
		return fmt.Errorf("generation retention: marshal row counts: %w", err)
	}
	scopeHash := RetentionHashID("scope", candidate.ScopeID)
	generationHash := RetentionHashID("generation", candidate.GenerationID)
	eventID := RetentionHashID("event", scopeHash+"\x00"+generationHash+"\x00"+policy.PolicyRevision)
	reason := "superseded_window_expired"
	var supersededAt any = candidate.SupersededAt
	switch normalizeRetentionClass(candidate.RetentionClass) {
	case GenerationRetentionClassDeactivated:
		reason = "deactivated_scope_expired"
	case GenerationRetentionClassFailed:
		reason = "failed_generation_expired"
		supersededAt = nil
	}
	if _, err := tx.ExecContext(
		ctx,
		InsertGenerationRetentionEventQuery,
		eventID,
		scopeHash,
		generationHash,
		candidate.ScopeKind,
		policy.PolicyScope,
		policy.PolicyRevision,
		candidate.ObservedAt,
		supersededAt,
		reason,
		rowCountsJSON,
		eventNow,
	); err != nil {
		return fmt.Errorf("generation retention: record event: %w", err)
	}
	return nil
}

// RetentionHashID hashes one retention identity component (scope, generation,
// or event) into the hex digest the retention events and the changed-since
// ledger use as a stable, joinable key. It delegates to the single shared
// definition in pgshared so the retention writer and the status store's
// changed-since read can never drift.
var RetentionHashID = pgshared.RetentionHashID

// CountRows resolves per-table totals and per-generation table counts for
// generationIDs (oldest first, with their scopeIDs in parallel) using the
// epoch-fenced generation_retention_row_count_cache (#11937) backed by
// RowCountsQuery, plus the changed-since ledger's row
// counts. It returns the totals per table, the counts per generation and table
// (the events' row_counts), and the grand total BatchRowLimit is checked
// against.
func (s GenerationRetentionStore) CountRows(
	ctx context.Context,
	tx db.Transaction,
	scopeIDs []string,
	generationIDs []string,
) (map[string]int64, map[string]map[string]int64, int64, error) {
	cacheFillDB, _ := s.database.(db.Beginner)
	totals, perGeneration, total, err := retentioncache.CountRows(
		ctx, tx, cacheFillDB, RowCountCacheQueries, generationIDs, s.now(),
	)
	if err != nil {
		return nil, nil, 0, err
	}
	// The changed-since link ledger counts too (#7127 ruling 2.8).
	ledger, err := linksfreshnessstore.PrunedGenerationRowCounts(ctx, tx, scopeIDs, generationIDs)
	if err != nil {
		return nil, nil, 0, fmt.Errorf("generation retention: %w", err)
	}
	for generationID, tables := range ledger {
		if _, ok := perGeneration[generationID]; !ok {
			perGeneration[generationID] = make(map[string]int64)
		}
		for tableName, rowCount := range tables {
			perGeneration[generationID][tableName] = rowCount
			totals[tableName] += rowCount
			total += rowCount
		}
	}
	return totals, perGeneration, total, nil
}

// ledgerRetentionTables are the changed-since ledger tables countRows adds to
// the row counts (#7127 ruling 2.8).
var ledgerRetentionTables = []string{
	linksfreshnessstore.TableLinks,
	linksfreshnessstore.TableLinkDeltas,
	linksfreshnessstore.TableLinkBucketCounts,
	linksfreshnessstore.TableActivations,
}

// rowLimitSkipReason names why a counted generation missed the batch:
// row_limit_ledger when only ledger rows push it over (the collector will
// age the link out and a later pass prunes it), row_limit_own_rows when its
// own rows outside the ledger exceed the limit at count time after a clean
// pre-screen (a facts-grew race; the next cycle's pre-screen diverts it to
// a #7981 chunk), row_limit for the deferred rest (a smaller batch or a
// recount may still admit them).
func rowLimitSkipReason(rows map[string]int64, limit int) string {
	rowLimit := int64(limit)
	if generationRetentionRowsTotal(rows) <= rowLimit {
		return "row_limit"
	}
	if generationRetentionRowsOutsideLedger(rows) <= rowLimit {
		return "row_limit_ledger"
	}
	return "row_limit_own_rows"
}

// generationRetentionRecheckLimit caps the limit re-checks that follow a
// row-limit skip in one candidate query (arbiter ruling arb-7127-3d-b). Each
// re-check is a count run; since #7334 the planning re-checks run unlocked
// (the mandatory recount under the re-locked narrow set is separate and
// always runs once). After this many re-checks that still skip, the batch
// keeps its first member only.
const generationRetentionRecheckLimit = 3

// generationRetentionRowsOutsideLedger sums a candidate's rows in the tables
// outside the changed-since ledger: the rows ADR #2248's BatchRowLimit was
// sized for.
func generationRetentionRowsOutsideLedger(rows map[string]int64) int64 {
	var outside int64
	for tableName, count := range rows {
		if !slices.Contains(ledgerRetentionTables, tableName) {
			outside += count
		}
	}
	return outside
}

// selectCandidatesWithinRowLimit picks, oldest first, the candidates one batch
// prunes (arbiter ruling arb-7127-3d-b):
//
//  1. rows outside the ledger over the limit: skip (ADR #2248,
//     row_limit_own_rows);
//  2. nothing selected yet: admit, whatever the candidate's total;
//  3. the batch total plus the candidate over the limit: skip (deferred);
//  4. otherwise admit.
//
// So a batch of two or more stays within BatchRowLimit, a batch of one exceeds
// it by at most its own ledger rows, and every pass that has a candidate
// within the limit outside the ledger prunes at least one generation: a link
// larger than the limit no longer starves the generations it names.
func selectCandidatesWithinRowLimit(
	candidates []Candidate,
	eventRowCounts map[string]map[string]int64,
	limit int,
) ([]Candidate, map[string]int64, map[string]map[string]int64, []string) {
	var selected []Candidate
	selectedRows := make(map[string]int64)
	selectedEventRows := make(map[string]map[string]int64)
	var skipped []string
	var total int64
	rowLimit := int64(limit)
	for _, candidate := range candidates {
		rows := eventRowCounts[candidate.GenerationID]
		candidateRows := generationRetentionRowsTotal(rows)
		if generationRetentionRowsOutsideLedger(rows) > rowLimit ||
			(len(selected) > 0 && total+candidateRows > rowLimit) {
			skipped = append(skipped, candidate.GenerationID)
			continue
		}
		selected = append(selected, candidate)
		selectedEventRows[candidate.GenerationID] = rows
		for tableName, count := range rows {
			selectedRows[tableName] += count
		}
		total += candidateRows
	}
	return selected, selectedRows, selectedEventRows, skipped
}

// recheckRetentionBatch settles the provisionally selected set from the first
// count: it fits the batch, recounts the survivors while anything is skipped,
// and re-fits, at most generationRetentionRecheckLimit times, then keeps the
// first member only (arbiter ruling arb-7127-3d-b). Since #7334 these
// re-checks run unlocked; the caller's re-lock recounts once more under the
// narrow lock set.
func (s GenerationRetentionStore) recheckRetentionBatch(
	ctx context.Context,
	tx db.Transaction,
	countable []Candidate,
	eventRowCounts map[string]map[string]int64,
	limit int,
	result *GenerationRetentionResult,
) ([]Candidate, map[string]int64, map[string]map[string]int64, error) {
	selected, rowCounts, selectedEventRowCounts, skipped := selectCandidatesWithinRowLimit(
		countable, eventRowCounts, limit)
	for rechecks := 0; len(skipped) > 0; rechecks++ {
		for _, generationID := range skipped {
			result.Skipped[rowLimitSkipReason(eventRowCounts[generationID], limit)]++
		}
		if len(selected) == 0 {
			break
		}
		if rechecks == generationRetentionRecheckLimit {
			// Keep the first member only; its rows outside the ledger only
			// shrink on a recount, so one recount settles it.
			for _, dropped := range selected[1:] {
				result.Skipped[rowLimitSkipReason(eventRowCounts[dropped.GenerationID], limit)]++
			}
			selected = selected[:1]
		}
		// Skipped generations stay on disk. Their facts protect keys the
		// count charged to a selected one (#6809), and a changed-since link
		// shared with one is still deleted with the selected generation, so
		// its charge moves there (#7127). The recount can shrink or grow;
		// re-check the limit, at most generationRetentionRecheckLimit times.
		phaseStart := time.Now()
		_, eventRowCounts, _, err := s.CountRows(ctx, tx, retentionScopeIDs(selected), retentionGenerationIDs(selected))
		result.PhaseDurations[GenerationRetentionPhaseCountRows] += time.Since(phaseStart)
		if err != nil {
			return nil, nil, nil, err
		}
		selected, rowCounts, selectedEventRowCounts, skipped = selectCandidatesWithinRowLimit(
			selected, eventRowCounts, limit)
		if rechecks == generationRetentionRecheckLimit {
			break
		}
	}
	return selected, rowCounts, selectedEventRowCounts, nil
}

func retentionScopeIDs(candidates []Candidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.ScopeID)
	}
	return ids
}

func retentionGenerationIDs(candidates []Candidate) []string {
	ids := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		ids = append(ids, candidate.GenerationID)
	}
	return ids
}

func oldestEligibleAge(now time.Time, candidates []Candidate) time.Duration {
	var oldest time.Duration
	for _, candidate := range candidates {
		age := now.Sub(candidate.SupersededAt)
		if age > oldest {
			oldest = age
		}
	}
	return oldest
}

func generationRetentionRowsTotal(rows map[string]int64) int64 {
	var total int64
	for _, count := range rows {
		total += count
	}
	return total
}

// ScanCandidates scans candidate rows from a query whose column
// order matches the selection queries: scope id, generation id, scope kind,
// superseded at, observed at, uncovered, then the #7981 same-identity triple
// (source commit SHA, is_delta, freshness hint, already COALESCE'd to an
// empty string), then delta_protected (#7802), then retention_class (#11936).
// The caller wraps the error with its query context.
func ScanCandidates(rows db.Rows) ([]Candidate, error) {
	var candidates []Candidate
	for rows.Next() {
		var candidate Candidate
		if err := rows.Scan(&candidate.ScopeID, &candidate.GenerationID, &candidate.ScopeKind, &candidate.SupersededAt, &candidate.ObservedAt, &candidate.Uncovered, &candidate.sourceCommitSHA, &candidate.isDelta, &candidate.freshnessHint, &candidate.DeltaProtected, &candidate.RetentionClass); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("generation retention: scan candidate: %w", err)
		}
		candidate.RetentionClass = normalizeRetentionClass(candidate.RetentionClass)
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	return candidates, nil
}

// sortRetentionCandidatesOldestFirst orders candidates so the batch fitting
// admits the oldest generation first; the re-lock's loose rows need the same
// order after the targeted query returns them in lock order.
func sortRetentionCandidatesOldestFirst(candidates []Candidate) {
	slices.SortFunc(candidates, func(a, b Candidate) int {
		if c := a.SupersededAt.Compare(b.SupersededAt); c != 0 {
			return c
		}
		return strings.Compare(a.GenerationID, b.GenerationID)
	})
}

// mergeChunkProgress records one drained over-limit chunk on the cycle
// result after pruneCandidates rebuilt the normal batch's counts: the
// chunk's deleted rows add to RowsPruned by table and to
// PredrainedSkippedRows (#10677), the progress reason tells the runner to
// retry soon, and the oldest age covers a chunk-only cycle.
func mergeChunkProgress(
	result *GenerationRetentionResult,
	target Candidate,
	chunk ChunkCounts,
	now time.Time,
) {
	result.RowsPruned["fact_records"] += chunk.FactsDeleted
	if chunk.supportsDeleted > 0 {
		result.RowsPruned["supply_chain_impact_finding_supports"] += chunk.supportsDeleted
	}
	result.RowsPruned["content_files"] += chunk.filesPruned
	result.RowsPruned["content_file_references"] += chunk.referencesPruned
	result.RowsPruned["content_entities"] += chunk.entitiesPruned
	result.RowsPruned["infra_resource_entities"] += chunk.mirrorPruned
	result.RowsPruned["content_file_secret_lines"] += chunk.secretLinesPruned
	for table, rows := range chunk.factKeysPruned {
		result.RowsPruned[table] += rows // #7420 key sidecars
	}
	result.Skipped[ChunkedProgressSkippedReason]++
	// The same rows land in PredrainedSkippedRows so the pass names its
	// pre-Begin output for generations it did not prune.
	result.PredrainedSkippedRows += chunk.rows()
	if age := now.Sub(target.SupersededAt); age > result.OldestEligibleAge {
		result.OldestEligibleAge = age
	}
}

// prescreenOwnFacts runs the own-fact pre-screen (#7334 fix 2): one grouped,
// unlocked count over fact_records before the heavyweight row count.
// Generations missing from the result count as zero.
func (s GenerationRetentionStore) prescreenOwnFacts(
	ctx context.Context,
	tx db.Transaction,
	candidates []Candidate,
) (map[string]int64, error) {
	ownFacts := make(map[string]int64, len(candidates))
	for _, candidate := range candidates {
		ownFacts[candidate.GenerationID] = 0
	}
	rows, err := tx.QueryContext(ctx, statements.PrescreenOwnRows, retentionGenerationIDs(candidates))
	if err != nil {
		return nil, fmt.Errorf("generation retention: pre-screen own facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var generationID string
		var count int64
		if err := rows.Scan(&generationID, &count); err != nil {
			return nil, fmt.Errorf("generation retention: scan pre-screen: %w", err)
		}
		ownFacts[generationID] = count
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("generation retention: pre-screen own facts: %w", err)
	}
	return ownFacts, nil
}
