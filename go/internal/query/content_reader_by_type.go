// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/query/repository"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// ListRepoEntitiesByType returns indexed entities for one repository filtered
// to a single content entity_type. The limit applies to the TYPE-FILTERED row
// set (that narrower budget is the point: a repo-wide ListRepoEntities can push
// late-sorting rows of a rare type past its LIMIT and silently drop them).
//
// ORDER BY carries entity_id as a tiebreaker after relative_path, start_line
// so a truncated fetch (see fetchK8sResourceCandidates in
// content_relationships.go) drops a reproducible, deterministic set of rows
// instead of leaving which rows land past LIMIT to Postgres's unspecified
// tiebreak order among rows with equal relative_path/start_line.
func (cr *ContentReader) ListRepoEntitiesByType(ctx context.Context, repoID, entityType string, limit int) ([]EntityContent, error) {
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "list_repo_entities_by_type"),
			attribute.String("db.sql.table", "content_entities"),
		),
	)
	defer span.End()

	if limit <= 0 {
		limit = 500
	}

	rows, err := cr.db.QueryContext(ctx, `
		SELECT entity_id, repo_id, relative_path, entity_type, entity_name,
		       start_line, end_line, coalesce(language, ''), coalesce(source_cache, ''),
		       metadata
		FROM content_entities
		WHERE repo_id = $1 AND entity_type = $2
		ORDER BY relative_path, start_line, entity_id
		LIMIT $3
	`, repoID, entityType, limit)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("list repo entities by type: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanEntityContentRows(rows, span, "scan repo entity by type")
}

// ListRepoEntitiesByTypes returns indexed entities for one repository
// filtered to a SET of content entity_type values in one query
// (`entity_type = ANY($2::text[])`). Like ListRepoEntitiesByType, the LIMIT applies
// to the TYPE-FILTERED row set, not the repo's total entity count: a caller
// bounding a multi-type family (for example the repository infrastructure
// panel's K8sResource/TerraformResource/ArgoCDApplication/... set) needs its
// truncation signal to mean "more entities of one of THESE types exist past
// the bound," not "this repo has more content entities of ANY type than the
// bound" -- the #5764 P1 review finding that inverted the defect #5764 was
// fixing: queryRepoInfrastructureFromContent used to call the untyped
// ListRepoEntities, so its returned truncated bool reported the repo's total
// entity count crossing repositoryInfrastructureEntityLimit (true for nearly
// every real repository) while every infrastructure entity was actually
// present.
//
// ORDER BY carries entity_id as a tiebreaker after relative_path, start_line,
// mirroring ListRepoEntitiesByType, so a truncated fetch drops a
// reproducible, deterministic set of rows.
func (cr *ContentReader) ListRepoEntitiesByTypes(ctx context.Context, repoID string, entityTypes []string, limit int) ([]EntityContent, error) {
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "list_repo_entities_by_types"),
			attribute.String("db.sql.table", "content_entities"),
		),
	)
	defer span.End()

	if len(entityTypes) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = 500
	}

	rows, err := cr.db.QueryContext(ctx, `
		SELECT entity_id, repo_id, relative_path, entity_type, entity_name,
		       start_line, end_line, coalesce(language, ''), coalesce(source_cache, ''),
		       metadata
		FROM content_entities
		WHERE repo_id = $1 AND entity_type = ANY($2::text[])
		ORDER BY relative_path, start_line, entity_id
		LIMIT $3
	`, repoID, array.Of(entityTypes), limit)
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("list repo entities by types: %w", err)
	}
	defer func() { _ = rows.Close() }()

	return scanEntityContentRows(rows, span, "scan repo entity by types")
}

// scanEntityContentRows scans content_entities query rows (entity_id,
// repo_id, relative_path, entity_type, entity_name, start_line, end_line,
// language, source_cache, metadata, in that column order) into EntityContent
// values, decoding each row's metadata JSONB. The caller owns rows.Close().
// On a scan or decode error, span.RecordError is invoked and the returned
// error is wrapped with errContext so callers keep a distinct message per
// query site. Shared by ListRepoEntities, ListRepoEntitiesByType, and
// ListRepoEntitiesByTypes, which scan an identical column shape.
func scanEntityContentRows(rows db.Rows, span trace.Span, errContext string) ([]EntityContent, error) {
	var results []EntityContent
	for rows.Next() {
		var e EntityContent
		var rawMetadata []byte
		if err := rows.Scan(&e.EntityID, &e.RepoID, &e.RelativePath, &e.EntityType,
			&e.EntityName, &e.StartLine, &e.EndLine, &e.Language, &e.SourceCache, &rawMetadata); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("%s: %w", errContext, err)
		}
		metadata, err := decodeEntityMetadata(rawMetadata)
		if err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("%s: %w", errContext, err)
		}
		e.Metadata = metadata
		results = append(results, e)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return results, err
	}
	return results, nil
}

// The repository list role summary (#12678) reads infra families through
// this optional port; the assertion keeps the concrete reader wired to it.
var _ repository.RepositoryEntityTypePresenceStore = (*ContentReader)(nil)

// RepositoryEntityTypePresence returns, for each of repoIDs, the subset of
// entityTypes it holds at least one content entity of. It is one grouped
// statement over the repository list page (at most the list page limit of
// ids), so its output is bounded by len(repoIDs) x len(entityTypes) rows.
// Empty input returns an empty map without a query.
//
// It runs with pgx.QueryExecModeCacheDescribe so PostgreSQL plans it with the
// bound arrays on every call. With the values visible, PostgreSQL 18 answers
// from an index-only skip scan of content_entities_repo_language_type_idx that
// touches only the asked types; the cached generic plan, which the planner
// costs lower and adopts after five executions, scans every page repository's
// entities through content_entities_repo_idx instead (synthetic 2M-row
// table, 500 repositories: about 8 ms custom versus about 175 ms generic).
func (cr *ContentReader) RepositoryEntityTypePresence(ctx context.Context, repoIDs, entityTypes []string) (map[string][]string, error) {
	presence := make(map[string][]string, len(repoIDs))
	if cr == nil || cr.db == nil || len(repoIDs) == 0 || len(entityTypes) == 0 {
		return presence, nil
	}
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repository_entity_type_presence"),
			attribute.String("db.sql.table", "content_entities"),
			attribute.Int("eshu.repository_count", len(repoIDs)),
		),
	)
	defer span.End()

	rows, err := cr.db.QueryContext(ctx, `
		SELECT repo_id, entity_type
		FROM content_entities
		WHERE repo_id = ANY($1::text[]) AND entity_type = ANY($2::text[])
		GROUP BY repo_id, entity_type
		ORDER BY repo_id, entity_type
	`, pgx.QueryExecModeCacheDescribe, array.Of(repoIDs), array.Of(entityTypes))
	if err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("repository entity type presence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var repoID, entityType string
		if err := rows.Scan(&repoID, &entityType); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("scan repository entity type presence: %w", err)
		}
		presence[repoID] = append(presence[repoID], entityType)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return nil, fmt.Errorf("iterate repository entity type presence: %w", err)
	}
	return presence, nil
}
