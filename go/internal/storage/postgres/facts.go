// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/payload"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

var schemaVersionPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)

const (
	// factBatchSize is the number of rows per multi-row INSERT batch.
	// 500 rows * 18 columns = 9000 parameters per query, well under the
	// Postgres limit of 65535. This reduces 91k facts from 91k round trips
	// to ~184 queries.
	factBatchSize = 500

	// columnsPerFactRow is the number of columns in the fact_records INSERT:
	// the 17 content columns plus domain_family (#11944) appended last. The
	// conflict clause deliberately leaves domain_family out of DO UPDATE SET
	// (it is a pure function of fact_kind), so a cross-family kind change on
	// an existing row fails closed on the 506 CHECK instead of moving leaves.
	columnsPerFactRow = 18
)

// factUpsertStats summarizes one streaming fact persistence pass without
// retaining the full generation in memory.
type factUpsertStats struct {
	Rows    int
	Batches int
}

const countFactsQuery = `SELECT COUNT(*) FROM fact_records WHERE scope_id = $1 AND generation_id = $2`

// FactStore persists and loads fact records from Postgres.
type FactStore struct {
	database      db.ExecQueryer
	identityCache *IdentityEpochCache
	// fleetShared coalesces concurrent duplicate fleet-wide fact loads
	// (container-image SLSA actives, repository catalog) across reducer
	// workers (#9697). It retains nothing, so sharing never serves stale
	// truth; a nil group keeps zero-value test wiring on the direct path.
	fleetShared *sharedFleetLoadGroup
	instruments *telemetry.Instruments
	logger      *slog.Logger
	// lsnReader, when set, routes bounded heavy supply-chain reads to an
	// LSN-fenced streaming standby with transparent primary fallback (#11938).
	lsnReader db.LSNFencedReader
	// impactStaticSnapshot freezes the static-evidence snapshot for the
	// checkpoint-retry path (lane #9299); base fleetShared kept above.
	impactStaticSnapshot bool
}

// NewFactStore constructs a Postgres-backed fact store without identity caching.
// Use NewFactStoreWithIdentityCache to enable the identity-fact epoch cache.
func NewFactStore(database db.ExecQueryer) *FactStore {
	return &FactStore{database: database, fleetShared: newSharedFleetLoadGroup()}
}

// NewFactStoreWithIdentityCache constructs a Postgres-backed fact store with
// the identity-fact epoch cache enabled.
func NewFactStoreWithIdentityCache(database db.ExecQueryer, cache *IdentityEpochCache) *FactStore {
	return &FactStore{database: database, identityCache: cache, fleetShared: newSharedFleetLoadGroup()}
}

// WithInstruments returns a copy that records manifest tag outcomes on the
// active code-call-symbol loads.
func (s FactStore) WithInstruments(instruments *telemetry.Instruments) *FactStore {
	s.instruments = instruments
	return &s
}

// Instruments returns the telemetry instruments this store records on, or nil
// when the wiring left them unset and every recorded signal is skipped.
func (s FactStore) Instruments() *telemetry.Instruments {
	return s.instruments
}

// Logger returns the logger this store writes one line per delta-base union
// decision with, or nil when the wiring left it unset and the log is skipped.
func (s FactStore) Logger() *slog.Logger {
	return s.logger
}

// WithLSNFencedReader returns a copy whose bounded heavy supply-chain reads
// route through reader when not already pinned inside an outer snapshot (#11938).
func (s FactStore) WithLSNFencedReader(reader db.LSNFencedReader) *FactStore {
	s.lsnReader = reader
	return &s
}

// LSNFencedReader returns the optional LSN-fenced standby reader wired on this
// store, or nil when all reads stay on the primary.
func (s FactStore) LSNFencedReader() db.LSNFencedReader {
	return s.lsnReader
}

// CountFacts returns the number of facts for a scope generation without loading them.
//
// For a pending delta generation with a live active prior generation (fast-path
// candidate), it returns only generationID's own fact count so small PR deltas
// never block behind the large-generation semaphore. For an active/rebuild
// delta generation (or one without a live active prior generation), it returns
// the chain union upper bound (sum across [F, D1, ..., Dk]) and fails closed
// with DeltaBaseMissingError when the chain base is missing.
func (s FactStore) CountFacts(ctx context.Context, scopeID, generationID string) (int, error) {
	if s.database == nil {
		return 0, fmt.Errorf("fact store database is required")
	}
	target, err := s.readDeltaUnionTarget(ctx, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	if !target.needsChainResolution() {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	if target.status == string(scope.GenerationStatusPending) &&
		target.activeGenerationID != "" &&
		target.activeGenerationID != generationID {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	chain, wantUnion, err := s.resolveDeltaChainForTarget(ctx, scopeID, generationID, target)
	if err != nil {
		return 0, err
	}
	if !wantUnion {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	total := 0
	for _, link := range chain {
		n, err := s.countFactsGeneration(ctx, scopeID, link.generationID)
		if err != nil {
			return 0, err
		}
		total += n
	}
	return total, nil
}

// countFactsGeneration runs countFactsQuery for one (scope, generation).
func (s FactStore) countFactsGeneration(ctx context.Context, scopeID, generationID string) (int, error) {
	rows, err := s.database.QueryContext(ctx, countFactsQuery, scopeID, generationID)
	if err != nil {
		return 0, fmt.Errorf("count facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var count int
	if rows.Next() {
		if err := rows.Scan(&count); err != nil {
			return 0, fmt.Errorf("count facts scan: %w", err)
		}
	}
	return count, rows.Err()
}

// successorGuardCountQuery sizes one generation for the #7926
// successor-emptiness backstop in a single index-only pass over
// fact_records_scope_generation_idx (#8750): the rows a collector stream can
// replace, every row, and the file rows. Reducer domains write
// reducer_-prefixed facts into the source generation after it activates; no
// collector stream carries them, so counting them inflated the prior and
// refused ordinary successors. File rows include tombstones so the count
// matches successorGuardAnchorFilePathsQuery row for row; a full generation,
// the only kind sized by files, carries no file tombstones.
const successorGuardCountQuery = `
SELECT COUNT(*) FILTER (WHERE ` + linksfreshnessstore.ExcludeReducerDerivedKinds + `),
       COUNT(*),
       COUNT(*) FILTER (WHERE fact_kind = 'file')
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
`

// guardFactCounts is one generation's size as the backstop sees it.
type guardFactCounts struct {
	// Collector counts the rows a collector stream emits: every row except
	// reducer-derived ones.
	Collector int
	// Total counts every row, reducer-derived ones included.
	Total int
	// Files counts the file rows.
	Files int
}

func (c guardFactCounts) add(other guardFactCounts) guardFactCounts {
	return guardFactCounts{
		Collector: c.Collector + other.Collector,
		Total:     c.Total + other.Total,
		Files:     c.Files + other.Files,
	}
}

// countGuardFacts sizes one generation for the backstop. A delta generation
// with a projected chain reports the sum across [F, D1, ..., Dk] and unioned
// true; a delta whose base/chain is missing returns
// projector.DeltaBaseMissingError so the caller can size it on its own rows
// (#8362).
func (s FactStore) countGuardFacts(ctx context.Context, scopeID, generationID string) (guardFactCounts, bool, error) {
	if s.database == nil {
		return guardFactCounts{}, false, fmt.Errorf("fact store database is required")
	}
	chain, _, wantUnion, err := s.resolveDeltaUnionChain(ctx, scopeID, generationID)
	if err != nil {
		return guardFactCounts{}, false, err
	}
	own, err := s.countGuardFactsGeneration(ctx, scopeID, generationID)
	if err != nil || !wantUnion {
		return own, false, err
	}
	total := own
	for _, link := range chain[:len(chain)-1] {
		priorCounts, err := s.countGuardFactsGeneration(ctx, scopeID, link.generationID)
		if err != nil {
			return guardFactCounts{}, false, err
		}
		total = total.add(priorCounts)
	}
	return total, true, nil
}

// countGuardFactsGeneration runs successorGuardCountQuery for one
// (scope, generation), with no delta-union resolution.
func (s FactStore) countGuardFactsGeneration(ctx context.Context, scopeID, generationID string) (guardFactCounts, error) {
	rows, err := s.database.QueryContext(ctx, successorGuardCountQuery, scopeID, generationID)
	if err != nil {
		return guardFactCounts{}, fmt.Errorf("count guard facts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var counts guardFactCounts
	if rows.Next() {
		if err := rows.Scan(&counts.Collector, &counts.Total, &counts.Files); err != nil {
			return guardFactCounts{}, fmt.Errorf("count guard facts scan: %w", err)
		}
	}
	return counts, rows.Err()
}

// UpsertFacts persists fact envelopes into fact_records.
func (s FactStore) UpsertFacts(ctx context.Context, envelopes []facts.Envelope) error {
	return upsertFacts(ctx, s.database, envelopes)
}

// LoadFacts loads one claimed generation's facts, overlaid on its union base
// for a delta (see ListFacts). The gate and replay loaders use it; the
// projector uses LoadProjectionFacts, which also names the base.
func (s FactStore) LoadFacts(
	ctx context.Context,
	work projector.ScopeGenerationWork,
) ([]facts.Envelope, error) {
	return s.ListFacts(ctx, work.Scope.ScopeID, work.Generation.GenerationID)
}

// LoadProjectionFacts satisfies the projector fact-store contract. For a
// pending delta generation with a live active prior generation and no
// cross-file Helm/Flux canonical triggers, it verifies chain metadata without
// reading base fact_records rows and returns the O(changed) fast-path facts.
// Otherwise (active rebuild, no live active prior generation, or cross-file
// Helm/Flux delta), it loads and folds the full chain [F, D1, ..., Dk].
func (s FactStore) LoadProjectionFacts(
	ctx context.Context,
	work projector.ScopeGenerationWork,
) (projector.ProjectionFacts, error) {
	return s.loadUnionWithMode(ctx, work.Scope.ScopeID, work.Generation.GenerationID, work.Generation.Status, true)
}

// ListFacts loads fact envelopes for one scope generation.
//
// When the generation is a delta with a projected base full generation (or
// incremental chain), the load always returns the full chain-aware union
// (never the projector fast path) so ifa, replay, and rebuild callers observe
// the complete repository tree. Base rows keep their own generation id. A delta
// whose base/chain is missing fails closed with projector.DeltaBaseMissingError
// and loads nothing.
func (s FactStore) ListFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	loaded, err := s.loadUnion(ctx, scopeID, generationID)
	if err != nil {
		return nil, err
	}
	return loaded.Facts, nil
}

// loadUnion always runs the full chain-aware union (used by ListFacts and
// LoadFacts).
func (s FactStore) loadUnion(
	ctx context.Context,
	scopeID string,
	generationID string,
) (projector.ProjectionFacts, error) {
	return s.loadUnionWithMode(ctx, scopeID, generationID, "", false)
}

func (s FactStore) loadUnionWithMode(
	ctx context.Context,
	scopeID string,
	generationID string,
	workStatus scope.GenerationStatus,
	allowFastPath bool,
) (projector.ProjectionFacts, error) {
	if s.database == nil {
		return projector.ProjectionFacts{}, fmt.Errorf("fact store database is required")
	}

	loaded, err := s.listFactsGeneration(ctx, scopeID, generationID)
	if err != nil {
		return projector.ProjectionFacts{}, err
	}
	target, err := s.readDeltaUnionTarget(ctx, scopeID, generationID)
	if err != nil {
		s.recordDeltaUnion(ctx, scopeID, generationID, deltaUnionCommits{}, projector.DeltaUnionResolveFailed, 0, len(loaded), 0)
		return projector.ProjectionFacts{}, err
	}
	if !target.needsChainResolution() {
		return projector.ProjectionFacts{Facts: loaded}, nil
	}
	chain, wantUnion, err := s.resolveDeltaChainForTarget(ctx, scopeID, generationID, target)
	if err != nil {
		var baseMissing *projector.DeltaBaseMissingError
		if errors.As(err, &baseMissing) {
			s.recordDeltaUnionRefused(ctx, scopeID, generationID, target.commits, len(loaded))
		} else {
			s.recordDeltaUnion(ctx, scopeID, generationID, target.commits, projector.DeltaUnionResolveFailed, 0, len(loaded), 0)
		}
		return projector.ProjectionFacts{}, err
	}
	if !wantUnion {
		return projector.ProjectionFacts{Facts: loaded}, nil
	}

	isChained := target.commits.chained() || len(chain) > 2
	livePendingWithActive := allowFastPath &&
		workStatus == scope.GenerationStatusPending &&
		target.status == string(scope.GenerationStatusPending) &&
		target.activeGenerationID != "" &&
		target.activeGenerationID != generationID

	if livePendingWithActive {
		deltaScope := facts.ParseDeltaScope(loaded)
		if !deltaScope.IsDelta {
			if s.logger != nil {
				s.logger.WarnContext(ctx, "projector delta fast path scope mismatch: pending delta carries no delta_generation repository fact; refusing before any write",
					slog.String("scope_id", scopeID),
					slog.String("generation_id", generationID),
					slog.Int("delta_fact_count", len(loaded)),
				)
			}
			s.recordDeltaUnion(ctx, scopeID, generationID, target.commits, projector.DeltaUnionScopeMismatch, 0, len(loaded), len(loaded))
			return projector.ProjectionFacts{
				Facts:        loaded,
				UnionOutcome: projector.DeltaUnionScopeMismatch,
				UnionChained: isChained,
			}, nil
		}
		if !projector.RequiresDeltaUnionForCrossFileCanonical(loaded) {
			s.recordDeltaUnion(ctx, scopeID, generationID, target.commits, projector.DeltaUnionFastPath, 0, len(loaded), len(loaded))
			return projector.ProjectionFacts{
				Facts:          loaded,
				UnionOutcome:   projector.DeltaUnionFastPath,
				UnionChained:   isChained,
				FastPath:       true,
				ProjectionMode: telemetry.DeltaProjectionModeFastPath,
			}, nil
		}
		merged, outcome, err := s.listFactsUnionChain(ctx, scopeID, generationID, chain, target.commits, loaded, projector.DeltaUnionCrossFileFallback)
		if err != nil {
			return projector.ProjectionFacts{}, err
		}
		return projector.ProjectionFacts{
			Facts:                  merged,
			UnionBaseGenerationID:  chain[0].generationID,
			UnionBaseGenerationIDs: priorChainGenerationIDs(chain),
			UnionOutcome:           outcome,
			UnionChained:           isChained,
			ProjectionMode:         telemetry.DeltaProjectionModeUnionCrossFileFallback,
		}, nil
	}

	successOutcome := projector.DeltaUnionBaseFound
	projectionMode := ""
	if allowFastPath {
		projectionMode = telemetry.DeltaProjectionModeUnionRebuild
		if workStatus == scope.GenerationStatusActive ||
			target.status == string(scope.GenerationStatusActive) ||
			(workStatus == scope.GenerationStatusPending && (target.activeGenerationID == "" || target.activeGenerationID == generationID)) {
			successOutcome = projector.DeltaUnionRebuild
		}
	}
	merged, outcome, err := s.listFactsUnionChain(ctx, scopeID, generationID, chain, target.commits, loaded, successOutcome)
	if err != nil {
		return projector.ProjectionFacts{}, err
	}
	return projector.ProjectionFacts{
		Facts:                  merged,
		UnionBaseGenerationID:  chain[0].generationID,
		UnionBaseGenerationIDs: priorChainGenerationIDs(chain),
		UnionOutcome:           outcome,
		UnionChained:           isChained,
		ProjectionMode:         projectionMode,
	}, nil
}

func priorChainGenerationIDs(chain []deltaChainLink) []string {
	if len(chain) <= 1 {
		return nil
	}
	ids := make([]string, 0, len(chain)-1)
	for _, link := range chain[:len(chain)-1] {
		ids = append(ids, link.generationID)
	}
	return ids
}

// backfill.ScanFactEnvelope lives in the backfill package as ScanFactEnvelope: the
// deferred-backfill fact loaders are its primary consumers and the root fact
// families share it through that seam (issue #7794).

// upsertFacts persists fact envelopes using batched multi-row INSERT statements.
// Each batch inserts up to factBatchSize rows in a single query, reducing
// 91k facts from 91k round trips to ~184 queries. This is critical for memory
// because a slow consumer causes streaming workers to pile up generations.
//
// Envelopes are deduplicated by fact_id before batching because Postgres
// rejects ON CONFLICT DO UPDATE when the same key appears twice in a single
// multi-row INSERT. The highest fencing token wins; ties keep the last
// occurrence to preserve the zero/equal-token overwrite semantics of the old
// N+1 pattern.
func upsertFacts(ctx context.Context, database db.ExecQueryer, envelopes []facts.Envelope) error {
	if database == nil {
		return fmt.Errorf("fact store database is required")
	}

	envelopes = deduplicateEnvelopes(envelopes)

	for i := 0; i < len(envelopes); i += factBatchSize {
		end := i + factBatchSize
		if end > len(envelopes) {
			end = len(envelopes)
		}
		if err := upsertFactBatch(ctx, database, envelopes[i:end]); err != nil {
			return err
		}
	}

	return nil
}

// deduplicateEnvelopes removes duplicate fact_ids, keeping the envelope with
// the highest fencing token. When tokens tie, the last occurrence wins to
// preserve the overwrite semantics of the old N+1 INSERT pattern and the
// common zero-token collector path.
//
// Production batches normally carry one token for every envelope in a claim
// epoch; cross-batch ordering is still guarded in SQL by
// upsertFactBatchSuffix's fencing predicate. Comparing the token here closes
// the remaining in-memory case before a multi-row INSERT can collapse a newer
// duplicate out of the batch.
func deduplicateEnvelopes(envelopes []facts.Envelope) []facts.Envelope {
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
		return envelopes // no duplicates
	}
	deduped := make([]facts.Envelope, 0, len(seen))
	for i, e := range envelopes {
		if seen[e.FactID] == i {
			deduped = append(deduped, e)
		}
	}
	return deduped
}

func validateFactEnvelope(envelope facts.Envelope) error {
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
