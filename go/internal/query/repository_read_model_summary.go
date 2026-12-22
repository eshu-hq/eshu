// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query //nolint:dirgate // B3 stayer for #6060: methods on the root ContentReader must live in package query; the shared read model moved to querycontract (now its repository leaf).

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// RepositoryReadModelSummary is the Postgres read-model fast path for a
// repository's workload names, deployment-platform materialization count,
// and dependency count. Repository context uses the count-only port for the
// concrete reader and uses this summary only for legacy stores.
//
// It is an alias onto the querycontract/repository leaf so the shared
// ContentStore double can name it from outside this package (#6060). See the
// leaf declaration for the Available fallback obligation.
type RepositoryReadModelSummary = repository.RepositoryReadModelSummary

type repositoryReadModelSummaryStore interface {
	RepositoryReadModelSummary(context.Context, string) (RepositoryReadModelSummary, error)
}

func loadRepositoryReadModelSummary(ctx context.Context, content ContentStore, repoID string) *RepositoryReadModelSummary {
	return repository.LoadRepositoryReadModelSummary(ctx, content, repoID)
}

// RepositoryReadModelSummary resolves repoID's scope ID, workload names,
// platform materialization count, and dependency count from Postgres,
// returning Available=false (rather than an error) when the repository has
// no scope and no dependencies to summarize. It is the read-model fast path
// repositoryReadModelSummaryStore exposes to loadRepositoryReadModelSummary;
// callers that get a nil summary back fall through to the Neo4j graph-count
// path instead.
func (cr *ContentReader) RepositoryReadModelSummary(ctx context.Context, repoID string) (RepositoryReadModelSummary, error) {
	if cr == nil || cr.db == nil || repoID == "" {
		return RepositoryReadModelSummary{}, nil
	}
	scopeID, err := cr.repositoryScopeID(ctx, repoID)
	if err != nil {
		return RepositoryReadModelSummary{}, err
	}

	workloadNames, err := cr.repositoryWorkloadNames(ctx, scopeID)
	if err != nil {
		return RepositoryReadModelSummary{}, err
	}
	platformCount, err := cr.repositoryPlatformMaterializationCount(ctx, scopeID)
	if err != nil {
		return RepositoryReadModelSummary{}, err
	}
	dependencyCount, err := cr.repositoryDependencyCount(ctx, repoID)
	if err != nil {
		return RepositoryReadModelSummary{}, err
	}
	return RepositoryReadModelSummary{
		Available:       scopeID != "" || dependencyCount > 0,
		WorkloadNames:   workloadNames,
		PlatformCount:   platformCount,
		DependencyCount: dependencyCount,
	}, nil
}

// RepositoryReadModelCounts reads only the platform and dependency scalars
// needed by repository context. It keeps the full name summary for story and
// entity callers, and preserves the same availability rule.
func (cr *ContentReader) RepositoryReadModelCounts(ctx context.Context, repoID string) (repository.RepositoryReadModelCounts, error) {
	if cr == nil || cr.db == nil || repoID == "" {
		return repository.RepositoryReadModelCounts{}, nil
	}
	tracer := cr.tracer
	if tracer == nil {
		tracer = otel.Tracer("eshu/go/internal/query")
	}
	ctx, span := tracer.Start(ctx, "postgres.query", trace.WithAttributes(
		attribute.String("db.system", "postgresql"),
		attribute.String("db.operation", "repository_context_counts"),
	))
	defer span.End()
	scopeID, err := cr.repositoryScopeID(ctx, repoID)
	if err != nil {
		span.RecordError(err)
		return repository.RepositoryReadModelCounts{}, err
	}
	platformCount, err := cr.repositoryPlatformMaterializationCount(ctx, scopeID)
	if err != nil {
		span.RecordError(err)
		return repository.RepositoryReadModelCounts{}, err
	}
	dependencyCount, err := cr.repositoryDependencyCount(ctx, repoID)
	if err != nil {
		span.RecordError(err)
		return repository.RepositoryReadModelCounts{}, err
	}
	return repository.RepositoryReadModelCounts{
		Available:       scopeID != "" || dependencyCount > 0,
		PlatformCount:   platformCount,
		DependencyCount: dependencyCount,
	}, nil
}

func (cr *ContentReader) repositoryScopeID(ctx context.Context, repoID string) (string, error) {
	var scopeID string
	err := cr.db.QueryRowContext(ctx, `
		SELECT scope_id
		FROM ingestion_scopes
		WHERE scope_kind = 'repository'
		  AND (
			scope_id = $1 OR
			source_key = $1 OR
			payload->>'repo_id' = $1 OR
			payload->>'id' = $1
		  )
		ORDER BY scope_id
		LIMIT 1
	`, repoID).Scan(&scopeID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("query repository scope id: %w", err)
	}
	return scopeID, nil
}

// repositoryWorkloadNamesSQL resolves the scope's workload names from the
// repository fact's payload name, gated on live workload identity (#7384 Q2).
// Workload_identity follow-up keys are `workload:` plus the repository ID, so
// stripping the key prefix would report an id (`repository:r_<hex>`) as a
// name. The join returns the repository fact payload name instead -- never a
// `repository:r_...` id -- and no rows (empty, not a fallback) when the
// repository fact is tombstoned or absent. The workload-identity side keeps
// the fact_records_workload_names_scope_idx predicate; the repository side
// probes a handful of same-scope rows through
// fact_records_scope_generation_idx, so no new index is warranted.
const repositoryWorkloadNamesSQL = `
	SELECT DISTINCT repo.payload->>'name'
	FROM fact_records AS wid
	JOIN fact_records AS repo
	  ON repo.scope_id = $1
	 AND repo.fact_kind = 'repository'
	 AND repo.domain_family = 'code'
	 AND NOT repo.is_tombstone
	WHERE wid.scope_id = $1
	  AND wid.fact_kind = 'reducer_workload_identity'
	  AND wid.domain_family = 'reducer_derived'
	  AND NOT wid.is_tombstone
	  AND repo.payload->>'name' IS NOT NULL
	ORDER BY 1
`

func (cr *ContentReader) repositoryWorkloadNames(ctx context.Context, scopeID string) ([]string, error) {
	if scopeID == "" {
		return nil, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repository_workload_names"),
			attribute.String("db.sql.table", "fact_records"),
		),
	)
	defer span.End()

	rows, err := cr.db.QueryContext(ctx, repositoryWorkloadNamesSQL, scopeID)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("query repository workload names: %w", err)
	}
	defer func() { _ = rows.Close() }()

	names := make([]string, 0)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("scan repository workload name: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("iterate repository workload names: %w", err)
	}
	return names, nil
}

func (cr *ContentReader) repositoryPlatformMaterializationCount(ctx context.Context, scopeID string) (int, error) {
	if scopeID == "" {
		return 0, nil
	}
	var count int
	err := cr.db.QueryRowContext(ctx, `
		SELECT count(DISTINCT entity_key)
		FROM fact_records,
		     jsonb_array_elements_text(coalesce(payload->'entity_keys', '[]'::jsonb)) AS entity_key
		WHERE scope_id = $1
		  AND fact_kind = 'reducer_platform_materialization'
		  AND domain_family = 'reducer_derived'
		  AND NOT is_tombstone
	`, scopeID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("query repository platform materialization count: %w", err)
	}
	return count, nil
}

// repositoryDependencyCountSQL counts the distinct dependency targets of one
// source repository from the active relationship generation only.
// resolved_relationships is append-only, so rows of a superseded, pending, or
// purged generation stay on disk; joining relationship_generations on
// status = 'active' is the same current-truth predicate the repository
// relationship and deployment-evidence read models use (#10824). A generation
// whose relationship_generations row is deleted has nothing to join, so its
// resolved rows count as zero; no code deletes those rows yet (#10820 adds the
// purge). resolved_relationships stays index-led through
// resolved_relationships_source_repo_idx on (source_repo_id, generation_id,
// relationship_type), and the generation side is index-led through the partial
// covering index relationship_generations_active_generation_idx on
// (generation_id, scope) WHERE status = 'active' (migration 546, #10825).
// The type list is the #10826 single source
// (repository.RepositoryDependencyRelationshipSQLList), so this count agrees
// with the relationship read model and every graph fallback, including
// CORRELATES_DEPLOYABLE_UNIT. It is a var because the list is built from that
// fragment; the live plan proof still explains the exact shipped statement.
var repositoryDependencyCountSQL = `
	SELECT count(DISTINCT r.target_repo_id)
	FROM resolved_relationships AS r
	JOIN relationship_generations AS g
	  ON g.generation_id = r.generation_id
	WHERE g.status = 'active'
	  AND r.source_repo_id = $1
	  AND r.relationship_type IN (
` + repository.RepositoryDependencyRelationshipSQLList() + `
	  )
`

func (cr *ContentReader) repositoryDependencyCount(ctx context.Context, repoID string) (int, error) {
	var count int
	err := cr.db.QueryRowContext(ctx, repositoryDependencyCountSQL, repoID).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("query repository dependency count: %w", err)
	}
	return count, nil
}
