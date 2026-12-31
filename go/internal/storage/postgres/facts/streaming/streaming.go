// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package streaming

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	payloadstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// FactBatchSize is the number of rows per multi-row INSERT batch (500).
const FactBatchSize = pgshared.FactBatchSize

// ColumnsPerFactRow is the column count in the fact_records INSERT.
const ColumnsPerFactRow = pgshared.ColumnsPerFactRow

var schemaVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

// FactUpsertStats summarizes one streaming fact persistence pass without
// retaining the full generation in memory.
type FactUpsertStats struct {
	Rows    int
	Batches int
}

// ValidateFactEnvelope checks required envelope timestamps, schema version,
// and source confidence before persistence.
func ValidateFactEnvelope(envelope facts.Envelope) error {
	observedAt := envelope.ObservedAt.UTC()
	if observedAt.IsZero() {
		return fmt.Errorf("fact %q observed_at must not be zero", envelope.FactID)
	}
	if !schemaVersionPattern.MatchString(payloadstore.EmptyToDefault(envelope.SchemaVersion, "0.0.0")) {
		return fmt.Errorf("fact %q schema_version must be semantic version", envelope.FactID)
	}
	if envelope.SourceConfidence != "" {
		if err := facts.ValidateSourceConfidence(envelope.SourceConfidence); err != nil {
			return fmt.Errorf("fact %q source_confidence: %w", envelope.FactID, err)
		}
	}

	return nil
}

// DeduplicateEnvelopes removes duplicate fact_ids, keeping the highest fencing
// token (last occurrence wins on ties).
func DeduplicateEnvelopes(envelopes []facts.Envelope) []facts.Envelope {
	if len(envelopes) == 0 {
		return envelopes
	}
	seen := make(map[string]int, len(envelopes))
	for i, e := range envelopes {
		if previous, ok := seen[e.FactID]; !ok || e.FencingToken >= envelopes[previous].FencingToken {
			seen[e.FactID] = i
		}
	}
	if len(seen) == len(envelopes) {
		return envelopes
	}
	deduped := make([]facts.Envelope, 0, len(seen))
	for i, e := range envelopes {
		if seen[e.FactID] == i {
			deduped = append(deduped, e)
		}
	}
	return deduped
}

// UpsertFactBatchReturningAccepted inserts one batch of facts and reports
// which fact_ids the batch may derive downstream evidence from. A fact_id is
// "accepted" when its row is brand new, when its fencing_token cleared the
// UpsertFactBatchSuffix WHERE guard and rewrote the row, or when the guard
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
// for RETURNING-absent rows is resolved by SelectUnchangedFactIDs on the same
// transaction, conservatively: a row that no longer matches the incoming
// envelope (a concurrent winner, a delete) stays excluded. Callers that derive
// downstream evidence from a batch (UpsertStreamingFacts's afterBatch) MUST
// filter the batch down to this accepted set before deriving anything from
// it, or a fenced-out envelope's stale payload leaks into repository-catalog
// and relationship-evidence derivation even though its fact_records row was
// correctly protected.
func UpsertFactBatchReturningAccepted(
	ctx context.Context,
	database db.ExecQueryer,
	batch []facts.Envelope,
) (map[string]struct{}, error) {
	accepted, conflicts, err := UpsertFactBatchClassified(ctx, database, batch)
	if err != nil {
		return nil, err
	}
	if len(conflicts) > 0 {
		return nil, NewFactIDOwnerConflictError(conflicts[0].IncomingScopeID, conflicts[0].IncomingGenerationID, conflicts)
	}
	return accepted, nil
}

// UpsertFactBatchClassified is UpsertFactBatchReturningAccepted that also
// reports the batch's owner conflicts: facts whose fact_id is held by another
// scope or generation, which the FactOwnerGuardClause skipped (#11203). They
// are excluded from the accepted set. Detection rides the statement that
// already classifies RETURNING-absent rows, so it adds no round trip and runs
// only when a row is absent from RETURNING, never for an all-accepted batch.
func UpsertFactBatchClassified(
	ctx context.Context,
	database db.ExecQueryer,
	batch []facts.Envelope,
) (map[string]struct{}, []FactIDOwnerConflict, error) {
	if len(batch) == 0 {
		return nil, nil, nil
	}

	query, args, err := BuildUpsertFactBatchQuery(UpsertFactBatchSuffixReturningFactID, batch)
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
	split, err := SelectUnchangedFactIDs(ctx, database, missing)
	if err != nil {
		return nil, nil, err
	}
	for factID := range split.Unchanged {
		accepted[factID] = struct{}{}
	}

	return accepted, split.Conflicts, nil
}

// BuildUpsertFactBatchQuery renders the shared multi-row INSERT values list
// and argument slice for one fact batch, then appends suffix (either
// UpsertFactBatchSuffix or UpsertFactBatchSuffixReturningFactID) to select the
// plain or RETURNING-aware statement shape from the same row encoding.
func BuildUpsertFactBatchQuery(suffix string, batch []facts.Envelope) (string, []any, error) {
	args := make([]any, 0, len(batch)*ColumnsPerFactRow)
	var query strings.Builder
	query.WriteString(UpsertFactBatchPrefix)

	for i, envelope := range batch {
		if err := ValidateFactEnvelope(envelope); err != nil {
			return "", nil, err
		}

		guarded, err := GuardedFactValuesFor(envelope)
		if err != nil {
			return "", nil, err
		}

		observedAt := envelope.ObservedAt.UTC()

		if i > 0 {
			query.WriteString(", ")
		}
		offset := i * ColumnsPerFactRow
		fmt.Fprintf(
			&query,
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
			guarded.FactKind,
			guarded.StableFactKey,
			guarded.SchemaVersion,
			guarded.CollectorKind,
			guarded.FencingToken,
			guarded.SourceConfidence,
			guarded.SourceSystem,
			guarded.SourceFactKey,
			guarded.SourceURI,
			guarded.SourceRecordID,
			observedAt,
			observedAt,
			guarded.IsTombstone,
			guarded.PayloadJSON,
			guarded.DomainFamily,
		)
	}

	query.WriteString(suffix)
	return query.String(), args, nil
}

// UpsertFactBatchPrefix is the multi-row INSERT prefix for fact_records.
const UpsertFactBatchPrefix = `INSERT INTO fact_records (
    fact_id, scope_id, generation_id, fact_kind, stable_fact_key,
    schema_version, collector_kind, fencing_token, source_confidence,
    source_system, source_fact_key, source_uri, source_record_id,
    observed_at, ingested_at, is_tombstone, payload, domain_family
) VALUES `

// FactOwnerGuardClause is the #11203 owner guard inside UpsertFactBatchSuffix's
// conflict WHERE. fact_records is keyed on fact_id alone and the DO UPDATE SET
// list never changes scope_id or generation_id, so without this clause a write
// from another scope or generation passed the fencing and unchanged guards and
// replaced the owner row's payload while the row kept the owner's identity. With
// it, a row held by another scope or generation is skipped: it is absent from
// RETURNING and UpsertFactBatchReturningAccepted reports it as an owner
// conflict instead of admitting it. It compares the two NOT NULL key columns on
// the row the conflict probe already fetched, so it adds no index or lookup.
// Kept a separate constant so the cost benchmark can derive the pre-#11203
// statement from the shipped one instead of hand-copying it.
const (
	FactOwnerGuardClauseScopeLeg      = "\n  AND fact_records.scope_id = EXCLUDED.scope_id"
	FactOwnerGuardClauseGenerationLeg = "\n  AND fact_records.generation_id = EXCLUDED.generation_id"
	FactOwnerGuardClause              = "\n  AND fact_records.scope_id = EXCLUDED.scope_id" +
		"\n  AND fact_records.generation_id = EXCLUDED.generation_id"
)

// UpsertFactBatchSuffix is the conflict/fencing/unchanged-skip suffix for fact_records upserts.
const UpsertFactBatchSuffix = `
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
WHERE fact_records.fencing_token <= EXCLUDED.fencing_token` + FactOwnerGuardClause + `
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

// UpsertFactBatchSuffixReturningFactID is UpsertFactBatchSuffix with a
// RETURNING clause appended. Postgres only reports RETURNING rows for the
// subset of a multi-row INSERT ... ON CONFLICT DO UPDATE statement whose
// guard rewrote the row (a fresh INSERT always returns its row; a DO UPDATE
// whose WHERE predicate is false — fenced out by #4444 or skipped as
// unchanged by #10873 — returns nothing for it). The unchanged-vs-fenced-out
// split is resolved by SelectUnchangedFactIDs (see
// UpsertFactBatchReturningAccepted); reading fencing_token separately before
// or after the write would race against concurrent batches (issue #4444
// review, codex P1). Kept as a distinct constant (not the default shape) so
// the hot, heavily-tested non-streaming upsertFactBatch path (upsertFacts,
// which has no downstream derived-evidence consumer) keeps its existing plain
// ExecContext call and query-shape test contracts unchanged; only
// UpsertStreamingFacts, which does derive downstream evidence, needs the
// accepted-row identity.
const UpsertFactBatchSuffixReturningFactID = UpsertFactBatchSuffix + `
RETURNING fact_id
`

// UpsertStreamingFacts reads fact envelopes from a channel and persists them
// in batched multi-row INSERT statements. Each batch inserts up to
// FactBatchSize rows (500), matching the non-streaming path. Envelopes are
// deduplicated within each batch to avoid Postgres SQLSTATE 21000 on
// ON CONFLICT DO UPDATE. Cross-batch duplicates are resolved by fencing token,
// not commit order: UpsertFactBatchSuffix's
// "WHERE fact_records.fencing_token <= EXCLUDED.fencing_token" guard (issue
// #4444) makes the higher-fencing-token fact win regardless of which batch's
// INSERT commits last, so an out-of-order or retried stale batch cannot
// resurrect a fact a newer batch already superseded.
//
// The write itself uses UpsertFactBatchClassified, not upsertFactBatch:
// afterBatch derives repository-catalog and relationship-evidence side
// effects from the batch (see IngestionStore.commitScopeGeneration's afterBatch
// closure in ingestion/store.go), so this function MUST NOT hand it envelopes
// whose fact_records write was fenced out — that would let a stale batch's
// payload leak into derived graph truth even though its own row was correctly
// protected (issue #4444 review, codex P1). FilterAcceptedEnvelopes narrows
// each batch to the accepted subset before every afterBatch call.
//
// Per-envelope validation ensures scope_id and generation_id match the
// expected values, replacing the upfront validateProjectionInput check
// that the slice-based path used.
//
// After each batch is committed, the batch slice is zeroed so Payload maps
// (which contain content_body strings — raw file source) become GC-eligible
// immediately rather than after the entire generation commits.
func UpsertStreamingFacts(
	ctx context.Context,
	database db.ExecQueryer,
	factStream <-chan facts.Envelope,
	scopeID string,
	generationID string,
	afterBatch func([]facts.Envelope, int) error,
) (FactUpsertStats, error) {
	var stats FactUpsertStats
	if database == nil {
		return stats, fmt.Errorf("fact store database is required")
	}
	if factStream == nil {
		return stats, nil
	}

	batch := make([]facts.Envelope, 0, FactBatchSize)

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

		if len(batch) >= FactBatchSize {
			batch = DeduplicateEnvelopes(batch)
			accepted, conflicts, err := UpsertFactBatchClassified(ctx, database, batch)
			if err != nil {
				return stats, err
			}
			if len(conflicts) > 0 {
				return stats, NewFactIDOwnerConflictError(scopeID, generationID, conflicts)
			}
			stats.Rows += len(batch)
			stats.Batches++
			if afterBatch != nil {
				if err := afterBatch(FilterAcceptedEnvelopes(batch, accepted), len(batch)); err != nil {
					return stats, err
				}
			}
			for i := range batch {
				batch[i] = facts.Envelope{}
			}
			batch = batch[:0]
		}
	}

	if len(batch) > 0 {
		batch = DeduplicateEnvelopes(batch)
		accepted, conflicts, err := UpsertFactBatchClassified(ctx, database, batch)
		if err != nil {
			return stats, err
		}
		if len(conflicts) > 0 {
			return stats, NewFactIDOwnerConflictError(scopeID, generationID, conflicts)
		}
		stats.Rows += len(batch)
		stats.Batches++
		if afterBatch != nil {
			if err := afterBatch(FilterAcceptedEnvelopes(batch, accepted), len(batch)); err != nil {
				return stats, err
			}
		}
	}

	return stats, nil
}

// FilterAcceptedEnvelopes returns the subset of batch whose fact_id is in
// accepted, preserving batch order. A fact_id fenced out by
// UpsertFactBatchSuffixReturningFactID's WHERE guard is absent from accepted
// and therefore contributes nothing to afterBatch's downstream repository
// catalog and relationship-evidence derivation (issue #4444 review, codex
// P1). Without this filter, a stale batch that lost the fact_records write
// race would still leak its stale payload into that derived evidence.
//
// Callers MUST pass a batch that already went through DeduplicateEnvelopes
// (both UpsertStreamingFacts call sites do), so batch has no duplicate
// fact_id values and the len(accepted) == len(batch) fast path below is a
// valid "every row accepted" check rather than an undercount from collapsed
// duplicates.
func FilterAcceptedEnvelopes(batch []facts.Envelope, accepted map[string]struct{}) []facts.Envelope {
	if len(accepted) == len(batch) {
		return batch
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
