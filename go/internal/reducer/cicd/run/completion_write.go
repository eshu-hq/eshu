// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package run

import (
	"context"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	factwrite "github.com/eshu-hq/eshu/go/internal/reducer/facts/write"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// listStoredCICDRunCorrelationRowsQuery reads the rows a write is about to
// overwrite, by fact id, inside the write transaction. Tombstones are
// returned so a revived row counts as a change. Argument: $1 the fact ids.
const listStoredCICDRunCorrelationRowsQuery = `
SELECT fact_id, is_tombstone, payload
FROM fact_records
WHERE fact_id = ANY($1::text[])
`

// listPriorGenerationCICDRunCorrelationRowsQuery reads up to $3 live
// reducer_ci_cd_run_correlation rows from the immediately preceding activated
// generation of $1 before $2, distinguishing a true no-op empty pass (first
// empty generation, or empty pass following an already-empty generation even
// while older generations' rows remain retained) from a deletion pass whose
// immediately preceding consumer-visible generation held correlations (#12876).
// Arguments: $1 scope_id, $2 generation_id, $3 row limit (MaxCrossScopeTargetingKeys+1).
const listPriorGenerationCICDRunCorrelationRowsQuery = `
WITH current_gen AS (
	SELECT status,
	       COALESCE(activated_at, ingested_at) AS cutoff_at,
	       ingested_at AS current_ingested_at,
	       superseded_at AS current_superseded_at
	FROM scope_generations
	WHERE scope_id = $1
	  AND generation_id = $2
),
prior_gen AS (
	SELECT g.generation_id
	FROM scope_generations AS g
	LEFT JOIN current_gen AS cur ON TRUE
	WHERE g.scope_id = $1
	  AND g.generation_id <> $2
	  AND g.status IN ('active', 'superseded')
	  AND g.activated_at IS NOT NULL
	  AND (
		  cur.status IS NULL
		  OR (cur.status = 'active' AND g.status = 'superseded')
		  OR (cur.status = 'pending' AND g.status IN ('active', 'superseded'))
		  OR (
			  g.status = 'superseded'
			  AND (COALESCE(g.superseded_at, g.activated_at), g.activated_at, g.ingested_at, g.generation_id)
				< (COALESCE(cur.current_superseded_at, cur.cutoff_at), cur.cutoff_at, cur.current_ingested_at, $2)
		  )
	  )
	ORDER BY
		CASE WHEN g.status = 'active' THEN 0 ELSE 1 END,
		g.superseded_at DESC NULLS LAST,
		g.activated_at DESC,
		g.ingested_at DESC,
		g.generation_id DESC
	LIMIT 1
)
SELECT f.fact_id, f.is_tombstone, f.payload
FROM fact_records AS f
JOIN prior_gen AS pg ON pg.generation_id = f.generation_id
WHERE f.scope_id = $1
  AND f.fact_kind = 'reducer_ci_cd_run_correlation'
  AND f.is_tombstone = FALSE
ORDER BY f.observed_at DESC, f.fact_id ASC
LIMIT $3
`

// writeWithVerdict upserts rows in one transaction that first reads the rows
// they overwrite and returns whether a consumer-read field changed. When the
// write changed something and the pass carries a completion-owed recorder,
// the marker is recorded in the same transaction, fenced on the pass's lease,
// so the marker exists exactly when the changed rows committed.
func (w PostgresCICDRunCorrelationWriter) writeWithVerdict(
	ctx context.Context,
	write CICDRunCorrelationWrite,
	rows []factwrite.Row,
) (bool, *reducercontract.CrossScopeChangedKeys, error) {
	tx, err := w.Beginner.Begin(ctx)
	if err != nil {
		return false, nil, fmt.Errorf("begin ci/cd run correlation write: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	newRows := make(map[string]newCompletionRow, len(rows))
	factIDs := make([]string, 0, len(rows))
	for _, row := range rows {
		payload, err := payloadstore.UnmarshalFactPayload([]byte(row.Payload))
		if err != nil {
			return false, nil, fmt.Errorf("decode ci/cd run correlation payload: %w", err)
		}
		artDigest, imgRef, repoID := completionRowKeys(payload)
		newRows[row.FactID] = newCompletionRow{
			digest:         completionDigest(payload),
			artifactDigest: artDigest,
			imageRef:       imgRef,
			repositoryID:   repoID,
		}
		factIDs = append(factIDs, row.FactID)
	}
	var (
		changed     bool
		changedKeys *reducercontract.CrossScopeChangedKeys
	)
	if len(factIDs) > 0 {
		stored, err := readStoredCICDRunCorrelationRows(ctx, tx, listStoredCICDRunCorrelationRowsQuery, factIDs)
		if err != nil {
			return false, nil, err
		}
		changed, changedKeys = completionChangedWithKeys(newRows, stored)
	} else {
		const priorLimit = reducercontract.MaxCrossScopeTargetingKeys + 1
		stored, err := readStoredCICDRunCorrelationRows(ctx, tx, listPriorGenerationCICDRunCorrelationRowsQuery, write.ScopeID, write.GenerationID, priorLimit)
		if err != nil {
			return false, nil, err
		}
		if len(stored) > reducercontract.MaxCrossScopeTargetingKeys {
			changed = true
			changedKeys = reducercontract.BuildCrossScopeChangedKeys(nil, nil, nil, true)
		} else {
			changed, changedKeys = completionChangedWithKeys(newRows, stored)
		}
	}

	if err := factwrite.BatchInsertFacts(ctx, tx, rows); err != nil {
		return false, nil, fmt.Errorf("write ci/cd run correlation fact: %w", err)
	}
	if changed && w.CompletionOwed != nil {
		if err := w.CompletionOwed.Recorder(write.IntentID, write.ClaimedAt).RecordCompletionOwed(ctx, tx); err != nil {
			return false, nil, fmt.Errorf("record ci/cd completion owed: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return false, nil, fmt.Errorf("commit ci/cd run correlation write: %w", err)
	}
	return changed, changedKeys, nil
}

// readStoredCICDRunCorrelationRows executes one stored-row lookup query inside
// the write transaction and decodes each row's consumer-read digest and
// cross-scope targeting keys.
func readStoredCICDRunCorrelationRows(
	ctx context.Context,
	tx db.Transaction,
	query string,
	args ...any,
) (map[string]storedCompletionRow, error) {
	result, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("read stored ci/cd run correlations: %w", err)
	}
	defer func() { _ = result.Close() }()
	stored := map[string]storedCompletionRow{}
	for result.Next() {
		var (
			factID    string
			tombstone bool
			raw       []byte
		)
		if err := result.Scan(&factID, &tombstone, &raw); err != nil {
			return nil, fmt.Errorf("scan stored ci/cd run correlation: %w", err)
		}
		payload, err := payloadstore.UnmarshalFactPayload(raw)
		if err != nil {
			return nil, fmt.Errorf("decode stored ci/cd run correlation %s: %w", factID, err)
		}
		artDigest, imgRef, repoID := completionRowKeys(payload)
		stored[factID] = storedCompletionRow{
			tombstone:      tombstone,
			digest:         completionDigest(payload),
			artifactDigest: artDigest,
			imageRef:       imgRef,
			repositoryID:   repoID,
		}
	}
	if err := result.Err(); err != nil {
		return nil, fmt.Errorf("read stored ci/cd run correlations: %w", err)
	}
	return stored, nil
}

// claimedAtOf returns the intent's claim identity, or the zero time.
func claimedAtOf(intent reducercontract.Intent) time.Time {
	if intent.ClaimedAt == nil {
		return time.Time{}
	}
	return intent.ClaimedAt.UTC()
}

// completionSubSignals adds the changed verdict to the result sub-signals so
// the ack can gate the completion event, and counts an unchanged pass on
// eshu_dp_cross_scope_completion_suppressed_total. A write with no verdict
// adds nothing, so the ack emits.
func (h CICDRunCorrelationHandler) completionSubSignals(
	ctx context.Context,
	write CICDRunCorrelationWriteResult,
	signals map[string]float64,
) map[string]float64 {
	if write.CompletionChanged == nil {
		return signals
	}
	if signals == nil {
		signals = map[string]float64{}
	}
	if *write.CompletionChanged {
		signals[CompletionChangedSignal] = 1
		return signals
	}
	signals[CompletionChangedSignal] = 0
	if h.Instruments != nil && h.Instruments.CrossScopeCompletionSuppressed != nil {
		h.Instruments.CrossScopeCompletionSuppressed.Add(ctx, 1, metric.WithAttributes(
			telemetry.AttrDomain(string(reducercontract.DomainCICDRunCorrelation)),
		))
	}
	return signals
}
