// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"go.opentelemetry.io/otel/trace"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/maint/backstop"
	phasecontract "github.com/eshu-hq/eshu/go/internal/contract/phase"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	activefacts "github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/active"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// LatestProducerIdentityActivationAtSQL reads the newest active producer
// identity generation timestamp for backstop epoch gating.
var LatestProducerIdentityActivationAtSQL = `
SELECT MAX(activity_at)
FROM (
    SELECT MAX(COALESCE(generation.activated_at, generation.ingested_at, generation.observed_at)) AS activity_at
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.status = 'active'
     AND (scope.active_generation_id = generation.generation_id OR scope.active_generation_id IS NULL)
    WHERE EXISTS (
        SELECT 1
        FROM fact_records AS fact
        WHERE fact.scope_id = generation.scope_id
          AND fact.generation_id = generation.generation_id
          AND ` + activefacts.IdentityFactFilterSQL + `
          AND (fact.domain_family IN ('cloud_infra', 'code', 'kubernetes_runtime') OR fact.domain_family IS NULL)
          AND fact.is_tombstone = FALSE
    )
    UNION ALL
    SELECT MAX(COALESCE(generation.activated_at, generation.ingested_at, generation.observed_at)) AS activity_at
    FROM ingestion_scopes AS scope
    JOIN scope_generations AS generation
      ON generation.scope_id = scope.scope_id
     AND generation.status = 'active'
     AND (scope.active_generation_id = generation.generation_id OR scope.active_generation_id IS NULL)
    WHERE scope.source_system = 'oci_registry'
) AS identity_activity
`

// loadBackstopShardWindowSQL derives active repository partitions from
// backfill.ActiveRepositoryGenerationsQuery so a repo_id DISTINCT ON collision
// loser is excluded identically to BackfillAllRelationshipEvidence and
// targeted maintenance (#11942 F7), preventing repeat missing_phase churn.
var loadBackstopShardWindowSQL = `
WITH canonical_active_repos AS (
` + backfill.ActiveRepositoryGenerationsQuery + `
),
shard_scopes AS (
    SELECT DISTINCT
        canonical.scope_id,
        canonical.generation_id
    FROM canonical_active_repos AS canonical
    WHERE mod(abs(hashtext(canonical.scope_id)::bigint), $1::bigint) = $2::bigint
      AND canonical.scope_id > $3
    ORDER BY canonical.scope_id ASC
    LIMIT $4
)
SELECT
    p.scope_id,
    p.generation_id,
    phase.committed_at AS phase_committed_at,
    EXISTS (
        SELECT 1
        FROM deferred_maintenance_reopen_owed AS owed
        WHERE owed.scope_id = p.scope_id
          AND owed.generation_id = p.generation_id
          AND owed.domain IN ('deployment_mapping', 'code_import_repo_edge')
    ) AS reopen_owed,
    memo.catalog_fingerprint AS memo_fingerprint,
    idx.scope_id IS NOT NULL AS argocd_indexed,
    COALESCE(idx.has_argocd_manifest, FALSE) AS has_argocd_manifest,
    GREATEST(gen.observed_at, gen.ingested_at, gen.activated_at, idx.updated_at) AS argocd_freshness_at
FROM shard_scopes AS p
LEFT JOIN scope_generations AS gen
  ON gen.generation_id = p.generation_id
 AND gen.scope_id = p.scope_id
LEFT JOIN graph_projection_phase_state AS phase
  ON phase.scope_id = p.scope_id
 AND phase.acceptance_unit_id = p.scope_id
 AND phase.source_run_id = p.generation_id
 AND phase.generation_id = p.generation_id
 AND phase.keyspace = $5
 AND phase.phase = $6
LEFT JOIN deferred_backfill_partition_memo AS memo
  ON memo.scope_id = p.scope_id
 AND memo.generation_id = p.generation_id
LEFT JOIN argocd_manifest_scope_index AS idx
  ON idx.scope_id = p.scope_id
 AND idx.generation_id = p.generation_id
ORDER BY p.scope_id ASC
`

// defaultBackstopRelationshipRepairBatchSize caps how many drifted partitions
// RepairPartitions hands to one RunDeferredRelationshipMaintenanceForPartitions
// call (#12533), preventing a 64-partition window from merging ~128 anchors
// into one inbound load and sharing one inbound byte budget across the shard.
const defaultBackstopRelationshipRepairBatchSize = 8

// RelationshipBackstopStore implements backstop.Store over Postgres (#11942 Stage 2B).
type RelationshipBackstopStore struct {
	database        db.ExecQueryer
	ingestion       pgingestion.IngestionStore
	tracer          trace.Tracer
	instruments     *telemetry.Instruments
	now             func() time.Time
	repairBatchSize int
	runTargeted     func(ctx context.Context, owed []pgingestion.OwedPartition) (targeted.TargetedMaintenanceResult, error)
}

// NewRelationshipBackstopStore constructs a Postgres-backed sharded backstop store.
func NewRelationshipBackstopStore(
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) *RelationshipBackstopStore {
	// The targeted maintenance pass resolves terraform_remote_state reads
	// through the backfill seam, so the ingestion store carries the
	// reducer caller alongside the sweep instruments (#10102).
	ingestion := pgingestion.NewIngestionStore(database)
	ingestion.Instruments = instruments
	ingestion.TerraformBackendCaller = tfstate.TerraformBackendCallerReducer
	return &RelationshipBackstopStore{
		database:    database,
		ingestion:   ingestion,
		tracer:      tracer,
		instruments: instruments,
		now:         time.Now,
	}
}

// LoadCorpusState loads the current catalog fingerprint and latest producer
// identity activation timestamp once per backstop sweep.
func (s *RelationshipBackstopStore) LoadCorpusState(ctx context.Context) (backstop.CorpusState, error) {
	if s == nil || s.database == nil {
		return backstop.CorpusState{}, fmt.Errorf("relationship backstop store database is required")
	}
	catalog, _, err := backfill.LoadRepositoryCatalog(ctx, s.database)
	if err != nil {
		return backstop.CorpusState{}, fmt.Errorf("load repository catalog for backstop: %w", err)
	}
	params, _ := backfill.BuildDeferredScopedFactQueryParams(catalog)
	state := backstop.CorpusState{
		CurrentCatalogFP: backfill.DeferredCatalogFingerprint(params),
	}
	identityAt, err := queryBackstopNullTime(ctx, s.database, LatestProducerIdentityActivationAtSQL)
	if err != nil {
		return backstop.CorpusState{}, fmt.Errorf("query latest producer identity activation for backstop: %w", err)
	}
	state.LatestProducerIdentityActivation = identityAt
	return state, nil
}

// LoadShardWindow loads one cursor-bounded window of active repository partitions
// for shardID without scanning fact_records payloads.
func (s *RelationshipBackstopStore) LoadShardWindow(
	ctx context.Context, shardID, shardCount int, cursor string, limit int,
) (backstop.WindowSnapshot, error) {
	if s == nil || s.database == nil {
		return backstop.WindowSnapshot{}, fmt.Errorf("relationship backstop store database is required")
	}
	if shardCount <= 0 {
		shardCount = backstop.DefaultShardCount
	}
	if limit <= 0 {
		limit = backstop.DefaultWindowLimit
	}
	rows, err := s.database.QueryContext(
		ctx, loadBackstopShardWindowSQL, shardCount, shardID, cursor, limit+1,
		string(phasecontract.KeyspaceCrossRepoEvidence), string(phasecontract.PhaseBackwardEvidenceCommitted),
	)
	if err != nil {
		return backstop.WindowSnapshot{}, fmt.Errorf("query shard %d window: %w", shardID, err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]backstop.DriftCandidate, 0, limit+1)
	for rows.Next() {
		var (
			scopeID, generationID          string
			committedAt, argoFreshnessAt   sql.NullTime
			reopenOwed, argoIndexed, argoM bool
			memoFP                         sql.NullString
		)
		if scanErr := rows.Scan(&scopeID, &generationID, &committedAt, &reopenOwed, &memoFP, &argoIndexed, &argoM, &argoFreshnessAt); scanErr != nil {
			return backstop.WindowSnapshot{}, fmt.Errorf("scan shard %d window row: %w", shardID, scanErr)
		}
		candidate := backstop.DriftCandidate{
			Partition:         backstop.Partition{ScopeID: scopeID, GenerationID: generationID},
			ReopenOwed:        reopenOwed,
			ArgoCDIndexed:     argoIndexed,
			HasArgoCDManifest: argoM,
		}
		if committedAt.Valid {
			t := committedAt.Time.UTC()
			candidate.PhaseCommittedAt = &t
		}
		if argoFreshnessAt.Valid {
			t := argoFreshnessAt.Time.UTC()
			candidate.ArgoCDFreshnessAt = &t
		}
		if memoFP.Valid {
			fp := memoFP.String
			candidate.MemoFingerprint = &fp
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return backstop.WindowSnapshot{}, fmt.Errorf("iterate shard %d window rows: %w", shardID, err)
	}
	hasMore := len(candidates) > limit
	if hasMore {
		candidates = candidates[:limit]
	}
	return backstop.WindowSnapshot{Partitions: candidates, HasMore: hasMore}, nil
}

// RepairPartitions runs targeted maintenance solely for relationshipDrifted
// partitions and independently checks changed-evidence/freshness drift across
// allWindow correlation items without invoking ArgoCD probes at steady state.
func (s *RelationshipBackstopStore) RepairPartitions(
	ctx context.Context,
	corpusState backstop.CorpusState,
	relationshipDrifted []backstop.Partition,
	allWindow []backstop.Partition,
) (backstop.RepairResult, error) {
	if s == nil || s.database == nil {
		return backstop.RepairResult{}, fmt.Errorf("relationship backstop store database is required")
	}
	var out backstop.RepairResult
	affectedByTargeted := make(map[backfill.ScopeGenerationPartition]struct{})
	if len(relationshipDrifted) > 0 {
		batchSize := s.repairBatchSize
		if batchSize <= 0 {
			batchSize = defaultBackstopRelationshipRepairBatchSize
		}
		runTargeted := s.runTargeted
		if runTargeted == nil {
			runTargeted = func(ctx context.Context, owed []pgingestion.OwedPartition) (targeted.TargetedMaintenanceResult, error) {
				return s.ingestion.RunDeferredRelationshipMaintenanceForPartitions(ctx, s.tracer, s.instruments, owed)
			}
		}
		for start := 0; start < len(relationshipDrifted); start += batchSize {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			end := start + batchSize
			if end > len(relationshipDrifted) {
				end = len(relationshipDrifted)
			}
			owed := make([]pgingestion.OwedPartition, 0, end-start)
			for _, p := range relationshipDrifted[start:end] {
				owed = append(owed, pgingestion.OwedPartition{ScopeID: p.ScopeID, GenerationID: p.GenerationID})
			}
			res, err := runTargeted(ctx, owed)
			if err != nil {
				return out, fmt.Errorf("run targeted relationship maintenance for drifted partitions: %w", err)
			}
			out.RelationshipPublished += res.Published
			for _, p := range res.Affected {
				affectedByTargeted[backfill.ScopeGenerationPartition{ScopeID: p.ScopeID, GenerationID: p.GenerationID}] = struct{}{}
			}
		}
	}

	windowScopes := make([]string, 0, len(allWindow))
	for _, p := range allWindow {
		windowScopes = append(windowScopes, p.ScopeID)
	}
	if _, err := RetractOrphanedSupersededCrossRepoDependencies(
		ctx, s.database, windowScopes, s.instruments, s.now(),
	); err != nil {
		return out, err
	}

	remaining := make([]backfill.ScopeGenerationPartition, 0, len(allWindow))
	for _, p := range allWindow {
		key := backfill.ScopeGenerationPartition{ScopeID: p.ScopeID, GenerationID: p.GenerationID}
		if _, alreadyReopened := affectedByTargeted[key]; alreadyReopened {
			continue
		}
		remaining = append(remaining, key)
	}
	sort.Slice(remaining, func(i, j int) bool {
		if remaining[i].ScopeID != remaining[j].ScopeID {
			return remaining[i].ScopeID < remaining[j].ScopeID
		}
		return remaining[i].GenerationID < remaining[j].GenerationID
	})
	if len(remaining) == 0 {
		return out, nil
	}

	reopened, err := s.reopenCorrelationDriftForPartitions(ctx, remaining)
	if err != nil {
		return out, err
	}
	out.ReopenedByDomain = reopened
	return out, nil
}

func (s *RelationshipBackstopStore) reopenCorrelationDriftForPartitions(
	ctx context.Context,
	partitions []backfill.ScopeGenerationPartition,
) (map[string]int, error) {
	queries := pgingestion.TargetedProductionQueries()
	domains := pgingestion.CrossScopeCorrelationReopenDomains()

	hasDrift := false
	for _, domain := range domains {
		ids, err := s.listCorrelationDriftCandidates(ctx, s.database, queries, domain, partitions)
		if err != nil {
			return nil, fmt.Errorf("probe %s correlation drift: %w", domain, err)
		}
		if len(ids) > 0 {
			hasDrift = true
			break
		}
	}
	if !hasDrift {
		return nil, nil
	}

	beginner, ok := s.database.(db.Beginner)
	if !ok {
		return nil, errors.New("relationship backstop correlation reopen requires db.Beginner")
	}
	tx, err := beginner.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin backstop correlation reopen tx: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	queue := reducerqueue.NewReducerQueue(tx, "", 0)
	queue.Now = s.now
	reopenedByDomain := make(map[string]int)
	var totalTransitioned int64
	for _, domain := range domains {
		ids, err := s.listCorrelationDriftCandidates(ctx, tx, queries, domain, partitions)
		if err != nil {
			return nil, fmt.Errorf("list %s correlation drift in tx: %w", domain, err)
		}
		if len(ids) == 0 {
			continue
		}
		sort.Strings(ids)
		n, err := queue.ReopenSucceededBatch(ctx, ids, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			return nil, fmt.Errorf("reopen %s correlation drift items: %w", domain, err)
		}
		if n > 0 {
			reopenedByDomain[domain] = int(n)
			totalTransitioned += n
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit backstop correlation reopen tx: %w", err)
	}
	committed = true
	telemetry.RecordReducerRequeue(ctx, s.instruments, telemetry.RequeueReasonMaintenanceReopen, totalTransitioned)
	return reopenedByDomain, nil
}

func (s *RelationshipBackstopStore) listCorrelationDriftCandidates(
	ctx context.Context,
	queryer db.Queryer,
	queries targeted.Queries,
	domain string,
	partitions []backfill.ScopeGenerationPartition,
) ([]string, error) {
	scopeIDs, generationIDs := backstopPartitionColumns(partitions)
	switch domain {
	case string(reducercontract.DomainDeployableUnitCorrelation):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.DeployableUnit, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducercontract.DomainWorkloadMaterialization):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.WorkloadMaterialization, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducercontract.DomainServiceCatalogCorrelation):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.ServiceCatalogCorrelation, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducercontract.DomainContainerImageIdentity):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.ContainerImageIdentity, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducercontract.DomainAWSCloudRuntimeDrift):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.AWSCloudRuntimeDrift, domain, scopeIDs, generationIDs, backfill.ScanAWSDriftReopenCandidates)
	case string(reducercontract.DomainKubernetesTopologyMaterialization):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.KubernetesTopologyMaterialization, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducercontract.DomainKubernetesCorrelationMaterialization):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.KubernetesCorrelationMaterialization, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	default:
		return nil, fmt.Errorf("unsupported backstop correlation domain %q", domain)
	}
}

func queryChangedCandidatesForBackstop(
	ctx context.Context,
	queryer db.Queryer,
	query, domain string,
	scopeIDs, generationIDs []string,
	scan func(db.Rows) ([]string, int, error),
) ([]string, error) {
	rows, err := queryer.QueryContext(
		ctx,
		query,
		domain,
		array.StringArray(scopeIDs),
		array.StringArray(generationIDs),
	)
	if err != nil {
		return nil, fmt.Errorf("query %s candidates: %w", domain, err)
	}
	ids, _, err := scan(rows)
	return ids, err
}

func queryBackstopNullTime(ctx context.Context, queryer db.Queryer, query string) (*time.Time, error) {
	rows, err := queryer.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, rows.Err()
	}
	var ts sql.NullTime
	if err := rows.Scan(&ts); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if !ts.Valid {
		return nil, nil
	}
	val := ts.Time.UTC()
	return &val, nil
}

func backstopPartitionColumns(partitions []backfill.ScopeGenerationPartition) ([]string, []string) {
	scopes := make([]string, 0, len(partitions))
	gens := make([]string, 0, len(partitions))
	for _, p := range partitions {
		scopes = append(scopes, p.ScopeID)
		gens = append(gens, p.GenerationID)
	}
	return scopes, gens
}
