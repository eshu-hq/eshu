// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// searchEntityContentPage searches one repository's cached entity snippets.
//
// The pattern bind is pre-escaped to a LIKE literal (#10604): the shipped
// predicate has no ESCAPE clause and Postgres reads backslash as its default
// escape, so this bind is what keeps %, _, and \ literal.
func (cr *ContentReader) searchEntityContentPage(
	ctx context.Context,
	repoID string,
	pattern string,
	limit int,
	offset int,
) ([]EntityContent, error) {
	return cr.searchEntityContentScoped(ctx, "search_entity_content_page", pattern, "repo_id = $1 AND source_cache ILIKE '%' || $2 || '%'", []any{repoID, querycontract.EscapeLikeLiteral(pattern)}, limit, offset, true)
}

// searchEntityContentInRepos searches cached snippets for an explicit repository set.
//
// The pattern bind is pre-escaped to a LIKE literal (#10604); see
// searchEntityContentPage for why the default escape is load-bearing here.
func (cr *ContentReader) searchEntityContentInRepos(
	ctx context.Context,
	repoIDs []string,
	pattern string,
	limit int,
	offset int,
) ([]EntityContent, error) {
	return cr.searchEntityContentScoped(ctx, "search_entity_content_in_repos", pattern, "repo_id = ANY(string_to_array($1, E'\\x1f')) AND source_cache ILIKE '%' || $2 || '%'", []any{strings.Join(repoIDs, "\x1f"), querycontract.EscapeLikeLiteral(pattern)}, limit, offset, false)
}

// searchEntityContentScoped executes a bounded entity-content query using a
// fixed WHERE fragment selected by the caller.
func (cr *ContentReader) searchEntityContentScoped(
	ctx context.Context,
	operation string,
	pattern string,
	where string,
	args []any,
	limit int,
	offset int,
	unprepared bool,
) (results []EntityContent, err error) {
	start := time.Now()
	patternClass := scopedSearchPatternClass(pattern)
	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", operation),
			attribute.String("db.sql.table", "content_entities"),
		),
	)
	defer span.End()
	defer func() {
		recordScopedSearch(ctx, cr.instruments, cr.unscoped.logger, span, operation, scopedSearchScopeClass(operation), patternClass, start, len(results), err, limit, offset)
	}()

	limitArg := len(args) + 1
	offsetArg := len(args) + 2
	// #nosec G201 -- `where` is a compile-time literal string chosen by the caller (e.g. "repo_id = $1 AND source_cache ILIKE '%' || $2 || '%'"); limitArg/offsetArg are integers; no user data concatenated into SQL
	query := fmt.Sprintf(`
		SELECT entity_id, repo_id, relative_path, entity_type, entity_name,
		       start_line, end_line, coalesce(language, ''), coalesce(source_cache, ''),
		       metadata
		FROM content_entities
		WHERE %s
		ORDER BY repo_id, relative_path, start_line, entity_id
		LIMIT $%d OFFSET $%d
	`, where, limitArg, offsetArg)
	args = append(args, limit, offset)
	if unprepared {
		// The scoped page varies sharply by repository and search pattern. A
		// cached named statement can switch to a generic plan that scans the
		// corpus-wide trigram index even when the first page is in one repo.
		// pgx consumes this mode before SQL binds; placeholders stay $1..$4.
		args = append([]any{pgx.QueryExecModeExec}, args...)
	}
	rows, err := cr.db.QueryContext(ctx, query, args...)
	if err != nil {
		err = contentSubstringIndexReadError(err)
		span.RecordError(err)
		return nil, fmt.Errorf("search paged entity content: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var entity EntityContent
		var rawMetadata []byte
		if err := rows.Scan(&entity.EntityID, &entity.RepoID, &entity.RelativePath, &entity.EntityType, &entity.EntityName, &entity.StartLine, &entity.EndLine, &entity.Language, &entity.SourceCache, &rawMetadata); err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("scan paged entity search result: %w", err)
		}
		entity.Metadata, err = decodeEntityMetadata(rawMetadata)
		if err != nil {
			span.RecordError(err)
			return nil, fmt.Errorf("scan paged entity search result: %w", err)
		}
		results = append(results, entity)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return results, err
	}
	return results, nil
}
