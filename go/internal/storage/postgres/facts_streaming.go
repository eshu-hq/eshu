// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// upsertFactBatch inserts one batch of facts using a multi-row INSERT query.
//
// It has no RETURNING, so the factOwnerGuardClause (#11203) protects an owner
// row here but cannot report a skipped foreign write. It has no production
// caller (TestUpsertFactBatchHasNoProductionCaller pins that); a caller that
// needs the report uses upsertFactBatchClassified, as upsertStreamingFacts does.
func upsertFactBatch(ctx context.Context, database db.ExecQueryer, batch []facts.Envelope) error {
	if len(batch) == 0 {
		return nil
	}

	query, args, err := buildUpsertFactBatchQuery(upsertFactBatchSuffix, batch)
	if err != nil {
		return err
	}

	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert fact batch (%d facts): %w", len(batch), err)
	}

	return nil
}

// upsertFactBatchReturningAccepted inserts one batch of facts and reports
// which fact_ids the batch may derive downstream evidence from. A fact_id is
// "accepted" when its row is brand new, when its fencing_token cleared the
// upsertFactBatchSuffix WHERE guard and rewrote the row, or when the guard
// skipped it as unchanged (issue #10873: the stored row already equals the
// incoming envelope on every guarded column, so derivation from the envelope
// is identical to derivation from a rewritten row). A fact_id whose incoming
// fencing_token lost that guard is fenced out and is absent from the returned
// set.
//
// This is the only atomic way to learn acceptance: Postgres evaluates the
// RETURNING clause per row at the same commit-visible instant as the guard
// itself, so there is no read-then-decide window for a concurrent batch to
// invalidate (issue #4444 review, codex P1 — reading fencing_token separately
// before or after the write would race). The unchanged-vs-fenced-out split
// for RETURNING-absent rows is resolved by selectUnchangedFactIDs on the same
// transaction, conservatively: a row that no longer matches the incoming
// envelope (a concurrent winner, a delete) stays excluded. Callers that derive
// downstream evidence from a batch (upsertStreamingFacts's afterBatch) MUST
// filter the batch down to this accepted set before deriving anything from
// it, or a fenced-out envelope's stale payload leaks into repository-catalog
// and relationship-evidence derivation even though its fact_records row was
// correctly protected.
func upsertFactBatchReturningAccepted(
	ctx context.Context,
	database db.ExecQueryer,
	batch []facts.Envelope,
) (map[string]struct{}, error) {
	accepted, conflicts, err := upsertFactBatchClassified(ctx, database, batch)
	if err != nil {
		return nil, err
	}
	if len(conflicts) > 0 {
		return nil, newFactIDOwnerConflictError(conflicts[0].IncomingScopeID, conflicts[0].IncomingGenerationID, conflicts)
	}
	return accepted, nil
}

// upsertFactBatchClassified is upsertFactBatchReturningAccepted that also
// reports the batch's owner conflicts: facts whose fact_id is held by another
// scope or generation, which the factOwnerGuardClause skipped (#11203). They
// are excluded from the accepted set. Detection rides the statement that
// already classifies RETURNING-absent rows, so it adds no round trip and runs
// only when a row is absent from RETURNING, never for an all-accepted batch.
func upsertFactBatchClassified(
	ctx context.Context,
	database db.ExecQueryer,
	batch []facts.Envelope,
) (map[string]struct{}, []factIDOwnerConflict, error) {
	if len(batch) == 0 {
		return nil, nil, nil
	}

	query, args, err := buildUpsertFactBatchQuery(upsertFactBatchSuffixReturningFactID, batch)
	if err != nil {
		return nil, nil, err
	}

	rows, err := database.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, nil, fmt.Errorf("upsert fact batch returning accepted (%d facts): %w", len(batch), err)
	}
	defer func() { _ = rows.Close() }()

	accepted := make(map[string]struct{}, len(batch))
	for rows.Next() {
		var factID string
		if err := rows.Scan(&factID); err != nil {
			return nil, nil, fmt.Errorf("scan accepted fact_id: %w", err)
		}
		accepted[factID] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("upsert fact batch returning accepted rows: %w", err)
	}
	if len(accepted) == len(batch) {
		return accepted, nil, nil
	}

	// The guard makes RETURNING-absence ambiguous: a missing fact_id was
	// either fenced out or skipped as unchanged. Admit the unchanged ones so
	// an identical replay still feeds afterBatch; fenced-out rows stay
	// excluded. Callers pass deduplicated batches, so a missing id is never a
	// collapsed in-batch duplicate.
	var missing []facts.Envelope
	seen := make(map[string]struct{}, len(batch)-len(accepted))
	for _, envelope := range batch {
		if _, ok := accepted[envelope.FactID]; ok {
			continue
		}
		if _, dup := seen[envelope.FactID]; dup {
			continue
		}
		seen[envelope.FactID] = struct{}{}
		missing = append(missing, envelope)
	}
	// One statement splits the RETURNING-absent ids three ways: unchanged
	// (admitted so an identical replay still feeds afterBatch), held by another
	// scope or generation (the owner guard skipped them; reported, never
	// admitted), and fenced out (excluded).
	split, err := selectUnchangedFactIDs(ctx, database, missing)
	if err != nil {
		return nil, nil, err
	}
	for factID := range split.Unchanged {
		accepted[factID] = struct{}{}
	}

	return accepted, split.Conflicts, nil
}

// buildUpsertFactBatchQuery renders the shared multi-row INSERT values list
// and argument slice for one fact batch, then appends suffix (either
// upsertFactBatchSuffix or upsertFactBatchSuffixReturningFactID) to select the
// plain or RETURNING-aware statement shape from the same row encoding.
func buildUpsertFactBatchQuery(suffix string, batch []facts.Envelope) (string, []any, error) {
	args := make([]any, 0, len(batch)*columnsPerFactRow)
	var values strings.Builder

	for i, envelope := range batch {
		if err := validateFactEnvelope(envelope); err != nil {
			return "", nil, err
		}

		guarded, err := guardedFactValuesFor(envelope)
		if err != nil {
			return "", nil, err
		}

		observedAt := envelope.ObservedAt.UTC()

		if i > 0 {
			values.WriteString(", ")
		}
		offset := i * columnsPerFactRow
		fmt.Fprintf(
			&values,
			"($%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d, $%d::jsonb, $%d)",
			offset+1, offset+2, offset+3, offset+4, offset+5,
			offset+6, offset+7, offset+8, offset+9, offset+10,
			offset+11, offset+12, offset+13, offset+14, offset+15,
			offset+16, offset+17, offset+18,
		)

		args = append(
			args,
			envelope.FactID,
			envelope.ScopeID,
			envelope.GenerationID,
			guarded.factKind,
			guarded.stableFactKey,
			guarded.schemaVersion,
			guarded.collectorKind,
			guarded.fencingToken,
			guarded.sourceConfidence,
			guarded.sourceSystem,
			guarded.sourceFactKey,
			guarded.sourceURI,
			guarded.sourceRecordID,
			observedAt,
			observedAt,
			guarded.isTombstone,
			guarded.payloadJSON,
			guarded.domainFamily,
		)
	}

	return upsertFactBatchPrefix + values.String() + suffix, args, nil
}

const upsertFactBatchPrefix = `INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, source_uri, source_record_id,
    observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES `

// factOwnerGuardClause is the #11203 owner guard inside upsertFactBatchSuffix's
// conflict WHERE. fact_records is keyed on fact_id alone and the DO UPDATE SET
// list never changes scope_id or generation_id, so without this clause a write
// from another scope or generation passed the fencing and unchanged guards and
// replaced the owner row's payload while the row kept the owner's identity. With
// it, a row held by another scope or generation is skipped: it is absent from
// RETURNING and upsertFactBatchReturningAccepted reports it as an owner
// conflict instead of admitting it. It compares the two NOT NULL key columns on
// the row the conflict probe already fetched, so it adds no index or lookup.
// Kept a separate constant so the cost benchmark can derive the pre-#11203
// statement from the shipped one instead of hand-copying it.
const (
	factOwnerGuardClauseScopeLeg      = "\n  AND fact_records.scope_id = EXCLUDED.scope_id"
	factOwnerGuardClauseGenerationLeg = "\n  AND fact_records.generation_id = EXCLUDED.generation_id"
	factOwnerGuardClause              = factOwnerGuardClauseScopeLeg + factOwnerGuardClauseGenerationLeg
)

const upsertFactBatchSuffix = `
ON CONFLICT (domain_family, fact_id) DO UPDATE SET
    fact_kind = EXCLUDED.fact_kind,
    stable_fact_key = EXCLUDED.stable_fact_key,
    schema_version = EXCLUDED.schema_version,
    collector_kind = EXCLUDED.collector_kind,
    fencing_token = EXCLUDED.fencing_token,
    source_confidence = EXCLUDED.source_confidence,
    source_system = EXCLUDED.source_system,
    source_fact_key = EXCLUDED.source_fact_key,
    source_uri = EXCLUDED.source_uri,
    source_record_id = EXCLUDED.source_record_id,
    observed_at = EXCLUDED.observed_at,
    ingested_at = EXCLUDED.ingested_at,
    is_tombstone = EXCLUDED.is_tombstone,
    payload = EXCLUDED.payload
WHERE fact_records.fencing_token <= EXCLUDED.fencing_token` + factOwnerGuardClause + `
  AND (
    fact_records.fact_kind IS DISTINCT FROM EXCLUDED.fact_kind
    OR fact_records.stable_fact_key IS DISTINCT FROM EXCLUDED.stable_fact_key
    OR fact_records.schema_version IS DISTINCT FROM EXCLUDED.schema_version
    OR fact_records.collector_kind IS DISTINCT FROM EXCLUDED.collector_kind
    OR fact_records.fencing_token IS DISTINCT FROM EXCLUDED.fencing_token
    OR fact_records.source_confidence IS DISTINCT FROM EXCLUDED.source_confidence
    OR fact_records.source_system IS DISTINCT FROM EXCLUDED.source_system
    OR fact_records.source_fact_key IS DISTINCT FROM EXCLUDED.source_fact_key
    OR fact_records.source_uri IS DISTINCT FROM EXCLUDED.source_uri
    OR fact_records.source_record_id IS DISTINCT FROM EXCLUDED.source_record_id
    OR fact_records.is_tombstone IS DISTINCT FROM EXCLUDED.is_tombstone
    OR fact_records.payload IS DISTINCT FROM EXCLUDED.payload
  )
`

// upsertFactBatchSuffixReturningFactID is upsertFactBatchSuffix with a
// RETURNING clause appended. Postgres only reports RETURNING rows for the
// subset of a multi-row INSERT ... ON CONFLICT DO UPDATE statement whose
// guard rewrote the row (a fresh INSERT always returns its row; a DO UPDATE
// whose WHERE predicate is false — fenced out by #4444 or skipped as
// unchanged by #10873 — returns nothing for it). The unchanged-vs-fenced-out
// split is resolved by selectUnchangedFactIDs (see
// upsertFactBatchReturningAccepted); reading fencing_token separately before
// or after the write would race against concurrent batches (issue #4444
// review, codex P1). Kept as a distinct constant (not the default shape) so
// the hot, heavily-tested non-streaming upsertFactBatch path (upsertFacts,
// which has no downstream derived-evidence consumer) keeps its existing plain
// ExecContext call and query-shape test contracts unchanged; only
// upsertStreamingFacts, which does derive downstream evidence, needs the
// accepted-row identity.
const upsertFactBatchSuffixReturningFactID = upsertFactBatchSuffix + `
RETURNING fact_id
`

// upsertStreamingFacts reads fact envelopes from a channel and persists them
// in batched multi-row INSERT statements. Each batch inserts up to
// factBatchSize rows (500), matching the non-streaming path. Envelopes are
// deduplicated within each batch to avoid Postgres SQLSTATE 21000 on
// ON CONFLICT DO UPDATE. Cross-batch duplicates are resolved by fencing token,
// not commit order: upsertFactBatchSuffix's
// "WHERE fact_records.fencing_token <= EXCLUDED.fencing_token" guard (issue
// #4444) makes the higher-fencing-token fact win regardless of which batch's
// INSERT commits last, so an out-of-order or retried stale batch cannot
// resurrect a fact a newer batch already superseded.
//
// The write itself uses upsertFactBatchReturningAccepted, not upsertFactBatch:
// afterBatch derives repository-catalog and relationship-evidence side
// effects from the batch (see IngestionStore.commitScopeGeneration's afterBatch
// closure in ingestion.go), so this function MUST NOT hand it envelopes whose
// fact_records write was fenced out — that would let a stale batch's payload
// leak into derived graph truth even though its own row was correctly
// protected (issue #4444 review, codex P1). filterAcceptedEnvelopes narrows
// each batch to the accepted subset before every afterBatch call.
//
// Per-envelope validation ensures scope_id and generation_id match the
// expected values, replacing the upfront validateProjectionInput check
// that the slice-based path used.
//
// After each batch is committed, the batch slice is zeroed so Payload maps
// (which contain content_body strings — raw file source) become GC-eligible
// immediately rather than after the entire generation commits.
func upsertStreamingFacts(
	ctx context.Context,
	database db.ExecQueryer,
	factStream <-chan facts.Envelope,
	scopeID string,
	generationID string,
	afterBatch func([]facts.Envelope, int) error,
) (factUpsertStats, error) {
	var stats factUpsertStats
	if database == nil {
		return stats, fmt.Errorf("fact store database is required")
	}
	if factStream == nil {
		return stats, nil
	}

	batch := make([]facts.Envelope, 0, factBatchSize)

	for envelope := range factStream {
		if envelope.ScopeID != scopeID {
			return stats, fmt.Errorf(
				"fact %q scope_id %q does not match scope %q",
				envelope.FactID, envelope.ScopeID, scopeID,
			)
		}
		if envelope.GenerationID != generationID {
			return stats, fmt.Errorf(
				"fact %q generation_id %q does not match generation %q",
				envelope.FactID, envelope.GenerationID, generationID,
			)
		}

		batch = append(batch, envelope)

		if len(batch) >= factBatchSize {
			batch = deduplicateEnvelopes(batch)
			accepted, conflicts, err := upsertFactBatchClassified(ctx, database, batch)
			if err != nil {
				return stats, err
			}
			if len(conflicts) > 0 {
				return stats, newFactIDOwnerConflictError(scopeID, generationID, conflicts)
			}
			stats.Rows += len(batch)
			stats.Batches++
			if afterBatch != nil {
				if err := afterBatch(filterAcceptedEnvelopes(batch, accepted), len(batch)); err != nil {
					return stats, err
				}
			}
			for i := range batch {
				batch[i] = facts.Envelope{}
			}
			batch = batch[:0]
		}
	}

	// Flush remaining
	if len(batch) > 0 {
		batch = deduplicateEnvelopes(batch)
		accepted, conflicts, err := upsertFactBatchClassified(ctx, database, batch)
		if err != nil {
			return stats, err
		}
		if len(conflicts) > 0 {
			return stats, newFactIDOwnerConflictError(scopeID, generationID, conflicts)
		}
		stats.Rows += len(batch)
		stats.Batches++
		if afterBatch != nil {
			if err := afterBatch(filterAcceptedEnvelopes(batch, accepted), len(batch)); err != nil {
				return stats, err
			}
		}
	}

	return stats, nil
}

// filterAcceptedEnvelopes returns the subset of batch whose fact_id is in
// accepted, preserving batch order. A fact_id fenced out by
// upsertFactBatchSuffixReturningFactID's WHERE guard is absent from accepted
// and therefore contributes nothing to afterBatch's downstream repository
// catalog and relationship-evidence derivation (issue #4444 review, codex
// P1). Without this filter, a stale batch that lost the fact_records write
// race would still leak its stale payload into that derived evidence.
//
// Callers MUST pass a batch that already went through deduplicateEnvelopes
// (both upsertStreamingFacts call sites do), so batch has no duplicate
// fact_id values and the len(accepted) == len(batch) fast path below is a
// valid "every row accepted" check rather than an undercount from collapsed
// duplicates.
func filterAcceptedEnvelopes(batch []facts.Envelope, accepted map[string]struct{}) []facts.Envelope {
	if len(accepted) == len(batch) {
		return batch // common case: every row in the batch was accepted
	}
	if len(accepted) == 0 {
		return nil
	}
	filtered := make([]facts.Envelope, 0, len(accepted))
	for _, envelope := range batch {
		if _, ok := accepted[envelope.FactID]; ok {
			filtered = append(filtered, envelope)
		}
	}
	return filtered
}
