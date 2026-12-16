// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factwrite

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// BatchInsertPrefix opens the writer-local bulk insert that sends N fact
// rows in a single round-trip using unnest. It is intentionally separate from
// canonicalReducerFactInsertQuery (the shared single-row statement) so the many
// per-row callers of that query are not disturbed; the column list, conflict
// key, and ON CONFLICT update set otherwise mirror it so a batched writer
// produces the same fact rows a per-row loop would.
//
// # Why fencing_token is written here (#5847)
//
// The column exists so that two passes colliding on one fact_id can be RANKED.
// It is written at BIRTH, as the last column ($16), rather than being left to
// the table's DEFAULT 0: a row resting at 0 makes the conflict guard below inert
// for its own domain, because `0 <= EXCLUDED.fencing_token` holds for every
// incoming pass, so the guard would admit stale content unconditionally while
// the domain looked fenced. Stamping on the insert is what gives the guard
// something to compare against.
//
// Only container_image_identity opts in today. It needs the ranking because it
// sits in the bootstrap correlation reopen slice
// (go/cmd/bootstrap-index/bootstrap_pipeline.go), so its intent is deliberately
// replayed once the cross-scope OCI generation activates — and the reducer queue
// does not order those replays for it. The queue's in-flight exclusion requires
// a LIVE lease (go/internal/storage/postgres/reducer_queue_batch_query.go) while
// the base predicate re-admits an item whose claim_until has already passed, and
// lease expiry IS the stalled-worker case, since heartbeat loss is quarantined
// only after Handle returns (reducer/service.go). So a worker that loaded
// evidence, stalled past its lease, and landed after the worker that overtook it
// is a reachable shape, and without the guard its poorer payload wins.
//
// The column is appended last rather than interleaved at its table position so
// the existing $1..$15 bind mapping — which IS the column contract this
// statement is reviewed on — is untouched by the addition. domain_family
// (#11944) follows the same rule one step later: appended after fencing_token
// at $17 so the $1..$16 mapping stays untouched, and kept out of the DO UPDATE
// SET list because it is a pure function of fact_kind.
//
// # Why the conflict clause is guarded rather than merged
//
// The conflict update is gated on `fact_records.fencing_token <=
// EXCLUDED.fencing_token`, so a stale pass's upsert is rejected WHOLE — content
// columns included — rather than being merged into the existing row.
//
// Raising only the token (`fencing_token = GREATEST(existing, excluded)`) with
// the content columns assigned unconditionally protects the token and nothing
// else, and that combination is worse than no fence at all. This domain's
// current fact identity embeds only (scope_id, generation_id, image_ref), while
// source_revision, source_revision_provenance, build_provenance_repository_ids
// and evidence_fact_ids are payload-only and are filled in by cross-scope
// enrichment (applyCIRunDigestRevision/applySLSADigestRevision) whose visibility
// depends on which generations are active at load time. Outcome is payload too,
// so passes that disagree on either classification or enrichment still collide
// on the same fact_id with DIFFERENT payloads. A pass that read before the
// CI/SLSA generation activated carries a poorer one. Let the stalled pass
// overwrite the content while GREATEST keeps the fresher token, and the row
// advertises a freshness its payload does not have. Measured on Postgres 16 by
// TestReducerFactBatchInsertRejectsStaleContentUpsertLive, which is red on the
// GREATEST form.
//
// `<=`, not `<`. A retry, a redelivery, or a second chunk of the same pass
// carries the SAME watermark, because the watermark is the evidence-read time
// and a pass reads its evidence once; `<` would discard all of them while
// reporting success. With the guard in place an explicit GREATEST would be dead
// text — no path can lower a token, so the surviving value is always the larger.
//
// The guard is inert for the six callers that never opted in: they bind 0 and
// their rows sit at the column default 0, so `0 <= 0` holds and the update
// proceeds exactly as before. That is a property of the SQL rather than of the
// arguments, so it is proven against real Postgres by
// TestReducerFactBatchInsertStaysInertForUnfencedWritersLive rather than
// asserted.
//
// The guard clause itself is the same one upsertFactBatchSuffix
// (go/internal/storage/postgres/facts_streaming.go, #4444) uses to fence the
// collector ingest path into this same table. The PAIRING differs, and the
// difference is worth naming rather than glossing. There the guard is issued
// through upsertFactBatchReturningAccepted, whose RETURNING reads back the
// fact_ids the guard actually accepted, because that path derives downstream
// work from the write and a fenced-out row must not feed it (#4444, codex P1).
// Here the guard is taken WITHOUT that readback: nothing downstream is derived
// from which rows this insert accepted, and a fenced-out row is one the guard
// rejected precisely because a FRESHER row already occupies that fact_id.
//
// What the missing readback does cost is legibility. A pass fenced out in WHOLE
// still reports CanonicalWrites=N, which is byte-identical to a pass that landed
// normally. The rows are right either way; the summary cannot tell an operator
// which of the two happened. Adding the readback here would need its own live
// proof and its own concurrency argument, so it is stated rather than assumed
// away.
const BatchInsertPrefix = `
INSERT INTO fact_records (
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    collector_kind,
    source_confidence,
    source_system,
    source_fact_key,
    source_uri,
    source_record_id,
    observed_at,
    ingested_at,
    is_tombstone,
    payload,
    fencing_token,
    domain_family
)
`

// BatchInsertSource is the SELECT that unnests the per-column arrays bound by
// ChunkArgs into rows. It is a separate constant from the prefix and the
// conflict clause so a caller can compose a different tail around it — not
// BatchInsertVersionedQuery, which is one monolithic statement literal that
// uses none of these fragments, but the reducer root's completed-cutover
// container-image-identity writer
// (container_image_identity_writer_atomic.go, reached through
// the fact-write stanza of compat_decode.go), whose
// containerImageIdentityCompletedCutoverWriteQuery and
// containerImageIdentityCompletedCutoverPublishOnlyQuery both interleave a
// `WHERE EXISTS (SELECT 1 FROM current_claim)` guard between this SELECT and
// BatchInsertConflict and append `RETURNING 1` inside a CTE.
const BatchInsertSource = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    collector_kind,
    source_confidence,
    source_system,
    source_fact_key,
    source_uri,
    source_record_id,
    observed_at,
    ingested_at,
    is_tombstone,
    payload::jsonb,
    fencing_token,
    domain_family
FROM unnest(
    $1::text[],
    $2::text[],
    $3::text[],
    $4::text[],
    $5::text[],
    $6::text[],
    $7::text[],
    $8::text[],
    $9::text[],
    $10::text[],
    $11::text[],
    $12::timestamptz[],
    $13::timestamptz[],
    $14::bool[],
    $15::text[],
    $16::bigint[],
    $17::text[]
) AS t(
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    collector_kind,
    source_confidence,
    source_system,
    source_fact_key,
    source_uri,
    source_record_id,
    observed_at,
    ingested_at,
    is_tombstone,
    payload,
    fencing_token,
    domain_family
)
`

// BatchInsertConflict is the ON CONFLICT clause that makes a re-run idempotent.
// It updates on fact_id and is guarded by the fencing-token comparison, so a
// late-arriving older write cannot overwrite a newer one, and by the scope owner
// leg (#11213), so a write can only change a row of its own scope. The owner leg
// follows the fencing predicate, which stays first and verbatim; there is no
// generation leg, so an id stable across generations keeps updating its row.
// A skipped row is absent from the rows affected; resolveShortfall tells a stale
// write from a foreign-held row and reports the latter as an OwnerConflictError.
const BatchInsertConflict = `
ON CONFLICT (domain_family, fact_id) DO UPDATE SET
    fact_kind         = EXCLUDED.fact_kind,
    stable_fact_key   = EXCLUDED.stable_fact_key,
    collector_kind    = EXCLUDED.collector_kind,
    source_confidence = EXCLUDED.source_confidence,
    source_system     = EXCLUDED.source_system,
    source_fact_key   = EXCLUDED.source_fact_key,
    source_uri        = EXCLUDED.source_uri,
    source_record_id  = EXCLUDED.source_record_id,
    observed_at       = EXCLUDED.observed_at,
    ingested_at       = EXCLUDED.ingested_at,
    is_tombstone      = EXCLUDED.is_tombstone,
    payload           = EXCLUDED.payload,
    fencing_token     = EXCLUDED.fencing_token
WHERE fact_records.fencing_token <= EXCLUDED.fencing_token
  AND fact_records.scope_id = EXCLUDED.scope_id
`

// BatchInsertQuery is the composed statement the unversioned batch writer
// issues: prefix, source SELECT, then the conflict clause.
const BatchInsertQuery = BatchInsertPrefix +
	BatchInsertSource +
	BatchInsertConflict

// BatchSize bounds how many fact rows are sent per unnest statement.
// The unversioned insert binds 17 columns per row, domain_family last at $17;
// the versioned one binds 18, interleaving schema_version at position 6 and
// carrying domain_family at $18. So 1000 rows consumes at most 18000 bind
// parameters, well under Postgres' 65535 parameter ceiling, while keeping each
// statement large enough to amortise round-trip cost. The bound also caps
// per-statement memory and lock footprint for a single scope.
const BatchSize = 1000

// Row is one canonical fact-record row for a batched insert. The
// field order and types mirror the positional arguments of
// canonicalReducerFactInsertQuery so a batched writer is a drop-in replacement
// for the per-row loop it replaces.
type Row struct {
	FactID           string
	ScopeID          string
	GenerationID     string
	FactKind         string
	StableFactKey    string
	CollectorKind    string
	SourceConfidence string
	SourceSystem     string
	SourceFactKey    string
	SourceURI        *string
	SourceRecordID   *string
	ObservedAt       time.Time
	IngestedAt       time.Time
	IsTombstone      bool
	Payload          string
	// FencingToken is the row's write-ordering watermark, carried on the INSERT
	// so the conflict guard has something to rank a colliding pass against.
	// Leave it zero unless the domain's intent can be replayed by two workers
	// holding different views of the evidence; see BatchInsertQuery
	// for why 0 is not a safe resting state for one that can.
	FencingToken int64
}

// DedupeRowsByFactID collapses rows sharing a fact_id to a single
// row carrying the LAST occurrence's value, reproducing the per-row loop's
// last-write-wins upsert semantics. A single `unnest` INSERT ... ON CONFLICT
// (fact_id) DO UPDATE statement rejects a batch that carries the same conflict
// key twice (Postgres: "ON CONFLICT DO UPDATE command cannot affect row a second
// time"), which would fail the writer and wedge the leased projection intent
// into an infinite retry (the #2809/#2855 failure class). The per-row loop this
// batching replaces issued one statement per row and upserted duplicates
// silently, last write winning; deduping to the last occurrence reproduces that
// exact final `fact_records` state without the poison-pill statement.
func DedupeRowsByFactID[T any](rows []T, factID func(T) string) []T {
	if len(rows) < 2 {
		return rows
	}
	lastIdx := make(map[string]int, len(rows))
	for i, row := range rows {
		lastIdx[factID(row)] = i
	}
	if len(lastIdx) == len(rows) {
		return rows
	}
	out := make([]T, 0, len(lastIdx))
	for i, row := range rows {
		if lastIdx[factID(row)] == i {
			out = append(out, row)
		}
	}
	return out
}

// BatchInsertFacts upserts rows in bounded chunks of BatchSize
// using BatchInsertQuery. It issues ceil(len(rows)/batchSize)
// ExecContext calls instead of one per row, so a scope with N rows costs
// O(N/batchSize) round-trips rather than O(N). Each chunk is a single statement;
// callers that need all chunks committed atomically must pass a transaction as
// db. Rows sharing a fact_id are deduped to their last occurrence
// (last-write-wins) to match the per-row loop and avoid the ON CONFLICT
// double-affect error. An empty rows slice issues no statements.
func BatchInsertFacts(
	ctx context.Context,
	db Execer,
	rows []Row,
) error {
	rows = DedupeRowsByFactID(rows, func(r Row) string { return r.FactID })
	for start := 0; start < len(rows); start += BatchSize {
		end := start + BatchSize
		if end > len(rows) {
			end = len(rows)
		}
		if err := ExecChunk(ctx, db, rows[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// ExecChunk sends one bounded chunk as a single unnest statement.
//
// This and execVersionedChunk are deliberately kept as separate,
// explicit parallel functions rather than unified behind a shared helper. Each
// mirrors one distinct positional query, and the two do not even share an
// arity: the unversioned insert binds 17 columns, with domain_family appended
// last at $17; the versioned insert binds 18, interleaving schema_version at
// position 6 and shifting every later parameter by one, so domain_family lands
// at $18 instead. Different arity, different mapping, is precisely the shape a
// shared builder would silently get wrong — and the array order here IS the
// column↔bind-parameter contract this change was reviewed on. Collapsing
// them behind a generic argument builder would hide that mapping and reintroduce
// exactly the column-misplacement risk this change was reviewed against on the
// governed-fact path, for no runtime benefit; the duplication is intentional.
func ExecChunk(
	ctx context.Context,
	db Execer,
	chunk []Row,
) error {
	args, err := ChunkArgs(chunk)
	if err != nil {
		return err
	}
	result, err := db.ExecContext(
		ctx,
		BatchInsertQuery,
		args...,
	)
	if err != nil {
		return fmt.Errorf("batch insert reducer facts: %w", err)
	}
	return resolveShortfall(ctx, result, WriterBatch, ownerRowsOf(chunk), probeFor(db))
}

// ChunkArgs flattens one chunk into the positional arguments the batch
// statement expects: one array per column, in the column order the INSERT
// declares. The argument count must equal the statement's placeholder count —
// nothing in the type system enforces that, and a mismatch surfaces only on a
// non-empty batch. domain_family is resolved per row through
// facts.DomainFamilyForFactKind before any argument is built, so an unmapped
// kind fails the whole chunk here with zero statements executed rather than
// reaching Postgres, where the 506 CHECK would raise 22023 mid-batch instead.
func ChunkArgs(chunk []Row) ([]any, error) {
	n := len(chunk)
	factIDs := make([]string, n)
	scopeIDs := make([]string, n)
	generationIDs := make([]string, n)
	factKinds := make([]string, n)
	stableKeys := make([]string, n)
	collectorKinds := make([]string, n)
	sourceConfidences := make([]string, n)
	sourceSystems := make([]string, n)
	sourceFactKeys := make([]string, n)
	sourceURIs := make([]*string, n)
	sourceRecordIDs := make([]*string, n)
	observedAts := make([]time.Time, n)
	ingestedAts := make([]time.Time, n)
	isTombstones := make([]bool, n)
	payloads := make([]string, n)
	fencingTokens := make([]int64, n)
	domainFamilies := make([]string, n)

	for i, row := range chunk {
		domainFamily, err := facts.DomainFamilyForFactKind(row.FactKind)
		if err != nil {
			return nil, fmt.Errorf("resolve domain family for fact %q: %w", row.FactID, err)
		}
		factIDs[i] = row.FactID
		scopeIDs[i] = row.ScopeID
		generationIDs[i] = row.GenerationID
		factKinds[i] = row.FactKind
		stableKeys[i] = row.StableFactKey
		collectorKinds[i] = row.CollectorKind
		sourceConfidences[i] = row.SourceConfidence
		sourceSystems[i] = row.SourceSystem
		sourceFactKeys[i] = row.SourceFactKey
		sourceURIs[i] = row.SourceURI
		sourceRecordIDs[i] = row.SourceRecordID
		observedAts[i] = row.ObservedAt
		ingestedAts[i] = row.IngestedAt
		isTombstones[i] = row.IsTombstone
		payloads[i] = row.Payload
		fencingTokens[i] = row.FencingToken
		domainFamilies[i] = domainFamily
	}

	return []any{
		factIDs,
		scopeIDs,
		generationIDs,
		factKinds,
		stableKeys,
		collectorKinds,
		sourceConfidences,
		sourceSystems,
		sourceFactKeys,
		sourceURIs,
		sourceRecordIDs,
		observedAts,
		ingestedAts,
		isTombstones,
		payloads,
		fencingTokens,
		domainFamilies,
	}, nil
}
