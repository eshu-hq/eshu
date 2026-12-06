// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/backstop"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill/targeted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const latestBackstopCorpusActivitySQL = `
SELECT (
    SELECT GREATEST(observed_at, ingested_at, COALESCE(activated_at, observed_at))
    FROM scope_generations
    WHERE status IN ('pending', 'active')
    ORDER BY GREATEST(observed_at, ingested_at, COALESCE(activated_at, observed_at)) DESC
    LIMIT 1
)
`

var latestProducerIdentityActivationAtSQL = `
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
          AND ` + identityFactFilterSQL + `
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

const loadBackstopShardWindowSQL = `
WITH shard_scopes AS (
    SELECT
        scope.scope_id,
        COALESCE(scope.active_generation_id, latest_gen.generation_id) AS generation_id
    FROM ingestion_scopes AS scope
    JOIN LATERAL (
        SELECT generation.generation_id
        FROM scope_generations AS generation
        WHERE generation.scope_id = scope.scope_id
        ORDER BY generation.ingested_at DESC, generation.generation_id DESC
        LIMIT 1
    ) AS latest_gen ON TRUE
    WHERE (scope.scope_kind NOT IN (` + backfill.ExcludedNonRelationshipScopeKindsSQL + `) OR scope.scope_kind IS NULL)
      AND COALESCE(scope.active_generation_id, latest_gen.generation_id) IS NOT NULL
      AND EXISTS (
          SELECT 1
          FROM fact_records AS repo_fact
          WHERE repo_fact.scope_id = scope.scope_id
            AND repo_fact.generation_id = COALESCE(scope.active_generation_id, latest_gen.generation_id)
            AND repo_fact.fact_kind = 'repository'
            AND repo_fact.is_tombstone = FALSE
            AND COALESCE(
                NULLIF(BTRIM(repo_fact.payload->>'repo_id'), ''),
                NULLIF(BTRIM(repo_fact.payload->>'graph_id'), ''),
                NULLIF(BTRIM(repo_fact.payload->>'name'), ''),
                ''
            ) <> ''
      )
      AND mod(abs(hashtext(scope.scope_id)::bigint), $1::bigint) = $2::bigint
      AND scope.scope_id > $3
    ORDER BY scope.scope_id ASC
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
    COALESCE(idx.has_argocd_manifest, FALSE) AS has_argocd_manifest
FROM shard_scopes AS p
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

var kubernetesCorrelationReopenAfterQuery = targeted.DeriveQueryAtMarker(
	backfill.ListSucceededReducerWorkItemsByDomainQuery,
	targeted.CorrelationReopenStageMarker,
	targeted.CorrelationReopenPartitionConjunct+"  AND work.updated_at < $4\n",
)

// RelationshipBackstopStore implements backstop.Store over Postgres (#11942 Stage 2B).
type RelationshipBackstopStore struct {
	database    db.ExecQueryer
	ingestion   IngestionStore
	tracer      trace.Tracer
	instruments *telemetry.Instruments
	now         func() time.Time
}

// NewRelationshipBackstopStore constructs a Postgres-backed sharded backstop store.
func NewRelationshipBackstopStore(
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) *RelationshipBackstopStore {
	return &RelationshipBackstopStore{
		database:    database,
		ingestion:   NewIngestionStore(database),
		tracer:      tracer,
		instruments: instruments,
		now:         time.Now,
	}
}

// LoadCorpusState loads the current catalog fingerprint and latest corpus/identity
// activity timestamps once per backstop sweep.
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
	activityAt, err := queryBackstopNullTime(ctx, s.database, latestBackstopCorpusActivitySQL)
	if err != nil {
		return backstop.CorpusState{}, fmt.Errorf("query latest corpus activity for backstop: %w", err)
	}
	state.LatestCorpusActivityAt = activityAt
	identityAt, err := queryBackstopNullTime(ctx, s.database, latestProducerIdentityActivationAtSQL)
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
		string(gpphase.KeyspaceCrossRepoEvidence), string(gpphase.PhaseBackwardEvidenceCommitted),
	)
	if err != nil {
		return backstop.WindowSnapshot{}, fmt.Errorf("query shard %d window: %w", shardID, err)
	}
	defer func() { _ = rows.Close() }()

	candidates := make([]backstop.DriftCandidate, 0, limit+1)
	for rows.Next() {
		var (
			scopeID, generationID          string
			committedAt                    sql.NullTime
			reopenOwed, argoIndexed, argoM bool
			memoFP                         sql.NullString
		)
		if scanErr := rows.Scan(&scopeID, &generationID, &committedAt, &reopenOwed, &memoFP, &argoIndexed, &argoM); scanErr != nil {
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
		owed := make([]OwedPartition, 0, len(relationshipDrifted))
		for _, p := range relationshipDrifted {
			owed = append(owed, OwedPartition{ScopeID: p.ScopeID, GenerationID: p.GenerationID})
		}
		res, err := s.ingestion.RunDeferredRelationshipMaintenanceForPartitions(ctx, s.tracer, s.instruments, owed)
		if err != nil {
			return out, fmt.Errorf("run targeted relationship maintenance for drifted partitions: %w", err)
		}
		out.RelationshipPublished = res.Published
		for _, p := range res.Affected {
			affectedByTargeted[backfill.ScopeGenerationPartition{ScopeID: p.ScopeID, GenerationID: p.GenerationID}] = struct{}{}
		}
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

	reopened, err := s.reopenCorrelationDriftForPartitions(ctx, corpusState, remaining)
	if err != nil {
		return out, err
	}
	out.ReopenedByDomain = reopened
	return out, nil
}

func (s *RelationshipBackstopStore) reopenCorrelationDriftForPartitions(
	ctx context.Context,
	corpusState backstop.CorpusState,
	partitions []backfill.ScopeGenerationPartition,
) (map[string]int, error) {
	queries := targetedProductionQueries()
	domains := CrossScopeCorrelationReopenDomains()

	hasDrift := false
	for _, domain := range domains {
		ids, err := s.listCorrelationDriftCandidates(ctx, s.database, queries, corpusState.LatestProducerIdentityActivation, domain, partitions)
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

	queue := ReducerQueue{database: tx, Now: s.now}
	reopenedByDomain := make(map[string]int)
	var totalTransitioned int64
	for _, domain := range domains {
		ids, err := s.listCorrelationDriftCandidates(ctx, tx, queries, corpusState.LatestProducerIdentityActivation, domain, partitions)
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
	latestIdentityActivation *time.Time,
	domain string,
	partitions []backfill.ScopeGenerationPartition,
) ([]string, error) {
	scopeIDs, generationIDs := backstopPartitionColumns(partitions)
	switch domain {
	case string(reducer.DomainDeployableUnitCorrelation):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.DeployableUnit, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducer.DomainWorkloadMaterialization):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.WorkloadMaterialization, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducer.DomainServiceCatalogCorrelation):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.ServiceCatalogCorrelation, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducer.DomainContainerImageIdentity):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.ContainerImageIdentity, domain, scopeIDs, generationIDs, backfill.ScanDeployableUnitReopenCandidates)
	case string(reducer.DomainAWSCloudRuntimeDrift):
		return queryChangedCandidatesForBackstop(ctx, queryer, queries.AWSCloudRuntimeDrift, domain, scopeIDs, generationIDs, backfill.ScanAWSDriftReopenCandidates)
	case string(reducer.DomainKubernetesCorrelationMaterialization):
		if latestIdentityActivation == nil {
			return nil, nil
		}
		rows, err := queryer.QueryContext(
			ctx,
			kubernetesCorrelationReopenAfterQuery,
			domain,
			array.StringArray(scopeIDs),
			array.StringArray(generationIDs),
			latestIdentityActivation.UTC(),
		)
		if err != nil {
			return nil, fmt.Errorf("query %s candidates: %w", domain, err)
		}
		return scanWorkItemIDs(rows)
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

func scanWorkItemIDs(rows db.Rows) ([]string, error) {
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan work_item_id: %w", err)
		}
		if strings.TrimSpace(id) != "" {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate work_item_ids: %w", err)
	}
	return ids, nil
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
