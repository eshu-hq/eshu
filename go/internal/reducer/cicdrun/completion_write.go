// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cicdrun

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"go.opentelemetry.io/otel/metric"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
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

// listScopeLiveCICDRunCorrelationRowsQuery reads up to $2 live
// reducer_ci_cd_run_correlation rows for a scope when a pass writes zero rows,
// distinguishing a true no-op empty pass (zero prior live rows) from a
// deletion pass whose prior generation(s) held correlations (#12876).
// Arguments: $1 scope_id, $2 row limit (MaxCrossScopeTargetingKeys+1).
const listScopeLiveCICDRunCorrelationRowsQuery = `
SELECT fact_id, is_tombstone, payload
FROM fact_records
WHERE scope_id = $1
  AND fact_kind = 'reducer_ci_cd_run_correlation'
  AND is_tombstone = FALSE
ORDER BY observed_at DESC, fact_id ASC
LIMIT $2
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
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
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
		stored, err := readStoredCICDRunCorrelationRows(ctx, tx, listScopeLiveCICDRunCorrelationRowsQuery, write.ScopeID, priorLimit)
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
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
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
