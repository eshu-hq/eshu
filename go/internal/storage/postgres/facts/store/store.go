// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltachain"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/deltaunion"
	factcicd "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/cicd"
	ssmhostfacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/ssmhost"
	factstreaming "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/streaming"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"github.com/eshu-hq/eshu/go/internal/contract/projector"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// factBatchSize is the number of rows per multi-row INSERT batch.
	// 500 rows * 18 columns = 9000 parameters per query, well under the
	// Postgres limit of 65535. This reduces 91k facts from 91k round trips
	// to ~184 queries.
	factBatchSize = pgshared.FactBatchSize

	// columnsPerFactRow is the number of columns in the fact_records INSERT.
	columnsPerFactRow = pgshared.ColumnsPerFactRow
)

const countFactsQuery = `SELECT COUNT(*) FROM fact_records WHERE scope_id = $1 AND generation_id = $2`

// FactStore persists and loads fact records from Postgres.
type FactStore struct {
	database      db.ExecQueryer
	identityCache *liveness.IdentityEpochCache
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
func NewFactStoreWithIdentityCache(database db.ExecQueryer, cache *liveness.IdentityEpochCache) *FactStore {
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

// WithLogger returns a copy that logs one line per delta-base union decision.
// A nil logger disables the log; instruments and spans are unaffected.
func (s FactStore) WithLogger(logger *slog.Logger) *FactStore {
	s.logger = logger
	return &s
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
	target, err := deltachain.ReadTarget(ctx, s.database, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	if !target.NeedsChainResolution() {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	if target.Status == string(scope.GenerationStatusPending) &&
		target.ActiveGenerationID != "" &&
		target.ActiveGenerationID != generationID {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	chain, wantUnion, err := pgshared.ResolveDeltaChainForTarget(ctx, s.database, s.logger, scopeID, generationID, target)
	if err != nil {
		return 0, err
	}
	if !wantUnion {
		return s.countFactsGeneration(ctx, scopeID, generationID)
	}
	total := 0
	for _, link := range chain {
		n, err := s.countFactsGeneration(ctx, scopeID, link.GenerationID)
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
) (projector.ProjectionFacts[facts.Envelope], error) {
	return s.loadUnionWithMode(ctx, work.Scope.ScopeID, work.Generation.GenerationID, work.Generation.Status, true)
}

// LoadProjectionFactsFullUnion loads work via the full delta chain union
// (bypassing the fast path), used when the canonical graph lacks the
// predecessor repository (e.g. after a graph wipe or cold rebuild).
func (s FactStore) LoadProjectionFactsFullUnion(
	ctx context.Context,
	work projector.ScopeGenerationWork,
) (projector.ProjectionFacts[facts.Envelope], error) {
	return s.loadUnionWithMode(ctx, work.Scope.ScopeID, work.Generation.GenerationID, work.Generation.Status, false)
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
) (projector.ProjectionFacts[facts.Envelope], error) {
	return s.loadUnionWithMode(ctx, scopeID, generationID, "", false)
}

func (s FactStore) loadUnionWithMode(
	ctx context.Context,
	scopeID string,
	generationID string,
	workStatus scope.GenerationStatus,
	allowFastPath bool,
) (projector.ProjectionFacts[facts.Envelope], error) {
	if s.database == nil {
		return projector.ProjectionFacts[facts.Envelope]{}, fmt.Errorf("fact store database is required")
	}

	loaded, err := s.listFactsGeneration(ctx, scopeID, generationID)
	if err != nil {
		return projector.ProjectionFacts[facts.Envelope]{}, err
	}
	target, err := deltachain.ReadTarget(ctx, s.database, scopeID, generationID)
	if err != nil {
		deltaunion.RecordDecision(ctx, s.instruments, s.logger, scopeID, generationID, deltachain.Commits{}, projector.DeltaUnionResolveFailed, 0, len(loaded), 0)
		return projector.ProjectionFacts[facts.Envelope]{}, err
	}
	if !target.NeedsChainResolution() {
		return projector.ProjectionFacts[facts.Envelope]{Facts: loaded}, nil
	}
	chain, wantUnion, err := pgshared.ResolveDeltaChainForTarget(ctx, s.database, s.logger, scopeID, generationID, target)
	if err != nil {
		var baseMissing *projector.DeltaBaseMissingError
		if errors.As(err, &baseMissing) {
			deltaunion.RecordRefused(ctx, s.instruments, s.logger, scopeID, generationID, target.Commits, len(loaded))
		} else {
			deltaunion.RecordDecision(ctx, s.instruments, s.logger, scopeID, generationID, target.Commits, projector.DeltaUnionResolveFailed, 0, len(loaded), 0)
		}
		return projector.ProjectionFacts[facts.Envelope]{}, err
	}
	if !wantUnion {
		return projector.ProjectionFacts[facts.Envelope]{Facts: loaded}, nil
	}

	isChained := target.Commits.Chained() || len(chain) > 2
	predecessorMatchesActive := len(chain) >= 2 && chain[len(chain)-2].GenerationID == target.ActiveGenerationID
	livePendingWithActive := allowFastPath &&
		workStatus == scope.GenerationStatusPending &&
		target.Status == string(scope.GenerationStatusPending) &&
		target.ActiveGenerationID != "" &&
		target.ActiveGenerationID != generationID &&
		predecessorMatchesActive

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
			deltaunion.RecordDecision(ctx, s.instruments, s.logger, scopeID, generationID, target.Commits, projector.DeltaUnionScopeMismatch, 0, len(loaded), len(loaded))
			return projector.ProjectionFacts[facts.Envelope]{
				Facts:        loaded,
				UnionOutcome: projector.DeltaUnionScopeMismatch,
				UnionChained: isChained,
			}, nil
		}
		if !facts.RequiresDeltaUnionForCrossFileCanonical(loaded) {
			if err := deltaunion.EnsureFastPathPriorFactsPresent(ctx, s.database, s.instruments, s.logger, scopeID, generationID, chain, target.Commits, len(loaded)); err != nil {
				return projector.ProjectionFacts[facts.Envelope]{}, err
			}
			deltaunion.RecordDecision(ctx, s.instruments, s.logger, scopeID, generationID, target.Commits, projector.DeltaUnionFastPath, 0, len(loaded), len(loaded))
			return projector.ProjectionFacts[facts.Envelope]{
				Facts:          loaded,
				UnionOutcome:   projector.DeltaUnionFastPath,
				UnionChained:   isChained,
				FastPath:       true,
				ProjectionMode: telemetry.DeltaProjectionModeFastPath,
			}, nil
		}
		merged, outcome, err := deltaunion.ListFactsUnionChain(ctx, s.listFactsGeneration, s.instruments, s.logger, scopeID, generationID, chain, target.Commits, loaded, projector.DeltaUnionCrossFileFallback)
		if err != nil {
			return projector.ProjectionFacts[facts.Envelope]{}, err
		}
		return projector.ProjectionFacts[facts.Envelope]{
			Facts:                  merged,
			UnionBaseGenerationID:  chain[0].GenerationID,
			UnionBaseGenerationIDs: deltachain.PriorGenerationIDs(chain),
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
			target.Status == string(scope.GenerationStatusActive) ||
			(workStatus == scope.GenerationStatusPending && (target.ActiveGenerationID == "" || target.ActiveGenerationID == generationID || !predecessorMatchesActive)) {
			successOutcome = projector.DeltaUnionRebuild
		}
	}
	merged, outcome, err := deltaunion.ListFactsUnionChain(ctx, s.listFactsGeneration, s.instruments, s.logger, scopeID, generationID, chain, target.Commits, loaded, successOutcome)
	if err != nil {
		return projector.ProjectionFacts[facts.Envelope]{}, err
	}
	return projector.ProjectionFacts[facts.Envelope]{
		Facts:                  merged,
		UnionBaseGenerationID:  chain[0].GenerationID,
		UnionBaseGenerationIDs: deltachain.PriorGenerationIDs(chain),
		UnionOutcome:           outcome,
		UnionChained:           isChained,
		ProjectionMode:         projectionMode,
	}, nil
}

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

	envelopes = factstreaming.DeduplicateEnvelopes(envelopes)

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

// upsertFactBatch inserts one batch of facts using a multi-row INSERT query.
// It has no RETURNING, so factstreaming.FactOwnerGuardClause (#11203) protects
// an owner row here but cannot report a skipped foreign write. It has no
// production caller (TestUpsertFactBatchHasNoProductionCaller pins that); a
// caller that needs the report uses factstreaming.UpsertFactBatchClassified,
// as factstreaming.UpsertStreamingFacts does.
func upsertFactBatch(ctx context.Context, database db.ExecQueryer, batch []facts.Envelope) error {
	if len(batch) == 0 {
		return nil
	}

	query, args, err := factstreaming.BuildUpsertFactBatchQuery(factstreaming.UpsertFactBatchSuffix, batch)
	if err != nil {
		return err
	}

	if _, err := database.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("upsert fact batch (%d facts): %w", len(batch), err)
	}

	return nil
}

func (s FactStore) listFactsGeneration(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return liveness.ListFactsGeneration(ctx, s.database, scopeID, generationID)
}

// ListCICDRunFactsForRunKeys returns the latest retained run-scoped evidence
// for exact provider/run/attempt keys. See facts/cicd.ListCICDRunFactsForRunKeys.
func (s FactStore) ListCICDRunFactsForRunKeys(
	ctx context.Context,
	scopeID string,
	targetGenerationID string,
	providers []string,
	runIDs []string,
	runAttempts []string,
	artifactTombstoneKeys []string,
) ([]facts.Envelope, error) {
	return factcicd.ListCICDRunFactsForRunKeys(
		ctx,
		s.database,
		scopeID,
		targetGenerationID,
		providers,
		runIDs,
		runAttempts,
		artifactTombstoneKeys,
	)
}

// ListCICDRunFactsForScopePatch returns the latest older normal run snapshot
// and later retained patch evidence. See facts/cicd.ListCICDRunFactsForScopePatch.
func (s FactStore) ListCICDRunFactsForScopePatch(
	ctx context.Context,
	scopeID string,
	targetGenerationID string,
	providers []string,
	runIDs []string,
	runAttempts []string,
) ([]facts.Envelope, error) {
	return factcicd.ListCICDRunFactsForScopePatch(
		ctx,
		s.database,
		scopeID,
		targetGenerationID,
		providers,
		runIDs,
		runAttempts,
	)
}

// ListSSMHostFactEnvelopes loads last-complete-capture SSM host envelopes for
// the given EC2 instance IDs. See facts/ssmhost.ListSSMHostFactEnvelopes.
func (s FactStore) ListSSMHostFactEnvelopes(
	ctx context.Context,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	return ssmhostfacts.ListSSMHostFactEnvelopes(ctx, s.database, instanceIDs, limit)
}
