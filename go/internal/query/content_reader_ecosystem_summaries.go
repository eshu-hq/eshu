// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// repositoriesCoverageSummarySQL reads the pre-computed coverage rollup for a
// bounded set of repositories in one statement.
const repositoriesCoverageSummarySQL = `
	SELECT repo_id, file_count, entity_count, file_indexed_at, entity_indexed_at, languages, entity_types
	FROM repository_content_coverage_summaries
	WHERE repo_id = ANY($1)
`

// repositoriesFileCoverageSQL is the live-aggregate fallback for repositories
// without a rollup row: one grouped pass over every requested repository at
// once, never one statement per repository.
const repositoriesFileCoverageSQL = `
	SELECT repo_id, coalesce(language, 'unknown') AS language, count(*) AS file_count, max(indexed_at) AS indexed_at
	FROM content_files
	WHERE repo_id = ANY($1)
	GROUP BY repo_id, coalesce(language, 'unknown')
	ORDER BY repo_id, file_count DESC, language ASC
`

// repositoriesEntityCoverageSQL is the entity half of the live-aggregate
// fallback, with the same one-statement-for-the-whole-set shape.
const repositoriesEntityCoverageSQL = `
	SELECT repo_id, entity_type, count(*) AS entity_count, max(indexed_at) AS indexed_at
	FROM content_entities
	WHERE repo_id = ANY($1)
	GROUP BY repo_id, entity_type
	ORDER BY repo_id, entity_count DESC, entity_type ASC
`

// RepositoriesCoverage returns content coverage for a bounded set of
// repositories in at most three statements: one rollup read for the whole
// set, plus one grouped file pass and one grouped entity pass covering only
// the repositories the rollup missed. It never issues a statement per
// repository, so the ecosystem dependency graph stays free of N+1 summary
// reads at fleet scale. The caller passes only repository ids it has already
// proven visible to the caller, and every statement here is bounded to that
// exact set through repo_id = ANY($1).
func (cr *ContentReader) RepositoriesCoverage(
	ctx context.Context, repoIDs []string,
) (map[string]RepositoryContentCoverage, error) {
	coverages := make(map[string]RepositoryContentCoverage, len(repoIDs))
	if cr == nil || cr.db == nil || len(repoIDs) == 0 {
		return coverages, nil
	}
	ids := dedupeRepositoryIDs(repoIDs)
	if len(ids) == 0 {
		return coverages, nil
	}

	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repositories_coverage"),
			attribute.String("db.sql.table", "repository_content_coverage_summaries"),
			attribute.Int("eshu.repositories_coverage.repo_count", len(ids)),
		),
	)
	defer span.End()

	if err := cr.queryRepositoriesCoverageSummaries(ctx, ids, coverages); err != nil {
		span.RecordError(err)
		return nil, err
	}
	missing := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, found := coverages[id]; !found {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 {
		return coverages, nil
	}
	span.SetAttributes(
		attribute.String("db.sql.table", "content_files,content_entities"),
		attribute.Int("eshu.repositories_coverage.rollup_miss_count", len(missing)),
	)
	for _, id := range missing {
		coverages[id] = RepositoryContentCoverage{
			Available:   true,
			Languages:   make([]RepositoryLanguageCount, 0),
			EntityTypes: make([]RepositoryEntityTypeCount, 0),
		}
	}
	if err := cr.queryRepositoriesFileCoverage(ctx, missing, coverages); err != nil {
		span.RecordError(err)
		return nil, err
	}
	if err := cr.queryRepositoriesEntityCoverage(ctx, missing, coverages); err != nil {
		span.RecordError(err)
		return nil, err
	}
	return coverages, nil
}

func dedupeRepositoryIDs(repoIDs []string) []string {
	seen := make(map[string]struct{}, len(repoIDs))
	ids := make([]string, 0, len(repoIDs))
	for _, id := range repoIDs {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	return ids
}

func (cr *ContentReader) queryRepositoriesCoverageSummaries(
	ctx context.Context, ids []string, coverages map[string]RepositoryContentCoverage,
) error {
	rows, err := cr.db.QueryContext(ctx, repositoriesCoverageSummarySQL, array.StringArray(ids))
	if err != nil {
		if isUndefinedTableError(err) {
			return nil
		}
		return fmt.Errorf("query repositories coverage summaries: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			repoID          string
			fileCount       int64
			entityCount     int64
			fileIndexedAt   sql.NullTime
			entityIndexedAt sql.NullTime
			languagesRaw    []byte
			entityTypesRaw  []byte
		)
		if err := rows.Scan(
			&repoID, &fileCount, &entityCount, &fileIndexedAt, &entityIndexedAt, &languagesRaw, &entityTypesRaw,
		); err != nil {
			return fmt.Errorf("scan repositories coverage summary row: %w", err)
		}
		coverage, err := decodeRepositoryCoverageSummary(
			fileCount, entityCount, fileIndexedAt, entityIndexedAt, languagesRaw, entityTypesRaw,
		)
		if err != nil {
			return err
		}
		coverages[repoID] = coverage
	}
	if err := rows.Err(); err != nil {
		if isUndefinedTableError(err) {
			return nil
		}
		return fmt.Errorf("iterate repositories coverage summary rows: %w", err)
	}
	return nil
}

func decodeRepositoryCoverageSummary(
	fileCount, entityCount int64,
	fileIndexedAt, entityIndexedAt sql.NullTime,
	languagesRaw, entityTypesRaw []byte,
) (RepositoryContentCoverage, error) {
	var decodedLanguages []repositoryCoverageLanguageJSON
	if len(languagesRaw) > 0 {
		if err := json.Unmarshal(languagesRaw, &decodedLanguages); err != nil {
			return RepositoryContentCoverage{}, fmt.Errorf("decode summary languages: %w", err)
		}
	}
	languages := make([]RepositoryLanguageCount, 0, len(decodedLanguages))
	for _, item := range decodedLanguages {
		languages = append(languages, RepositoryLanguageCount{Language: item.Language, FileCount: item.FileCount})
	}
	var decodedEntityTypes []repositoryCoverageEntityTypeJSON
	if len(entityTypesRaw) > 0 {
		if err := json.Unmarshal(entityTypesRaw, &decodedEntityTypes); err != nil {
			return RepositoryContentCoverage{}, fmt.Errorf("decode summary entity types: %w", err)
		}
	}
	entityTypes := make([]RepositoryEntityTypeCount, 0, len(decodedEntityTypes))
	for _, item := range decodedEntityTypes {
		entityTypes = append(entityTypes, RepositoryEntityTypeCount{EntityType: item.EntityType, Count: item.Count})
	}
	coverage := RepositoryContentCoverage{
		Available:   true,
		FileCount:   int(fileCount),
		EntityCount: int(entityCount),
		Languages:   languages,
		EntityTypes: entityTypes,
	}
	if fileIndexedAt.Valid {
		coverage.FileIndexedAt = fileIndexedAt.Time.UTC()
	}
	if entityIndexedAt.Valid {
		coverage.EntityIndexedAt = entityIndexedAt.Time.UTC()
	}
	return coverage, nil
}

func (cr *ContentReader) queryRepositoriesFileCoverage(
	ctx context.Context, ids []string, coverages map[string]RepositoryContentCoverage,
) error {
	rows, err := cr.db.QueryContext(ctx, repositoriesFileCoverageSQL, array.StringArray(ids))
	if err != nil {
		return fmt.Errorf("query repositories file coverage distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var repoID string
		var language RepositoryLanguageCount
		var groupIndexedAt sql.NullTime
		if err := rows.Scan(&repoID, &language.Language, &language.FileCount, &groupIndexedAt); err != nil {
			return fmt.Errorf("scan repositories language row: %w", err)
		}
		coverage := coverages[repoID]
		coverage.Languages = append(coverage.Languages, language)
		coverage.FileCount += language.FileCount
		if groupIndexedAt.Valid && groupIndexedAt.Time.After(coverage.FileIndexedAt) {
			coverage.FileIndexedAt = groupIndexedAt.Time.UTC()
		}
		coverages[repoID] = coverage
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate repositories language rows: %w", err)
	}
	return nil
}

func (cr *ContentReader) queryRepositoriesEntityCoverage(
	ctx context.Context, ids []string, coverages map[string]RepositoryContentCoverage,
) error {
	rows, err := cr.db.QueryContext(ctx, repositoriesEntityCoverageSQL, array.StringArray(ids))
	if err != nil {
		return fmt.Errorf("query repositories entity type distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var repoID string
		var entityType RepositoryEntityTypeCount
		var groupIndexedAt sql.NullTime
		if err := rows.Scan(&repoID, &entityType.EntityType, &entityType.Count, &groupIndexedAt); err != nil {
			return fmt.Errorf("scan repositories entity type row: %w", err)
		}
		coverage := coverages[repoID]
		coverage.EntityTypes = append(coverage.EntityTypes, entityType)
		coverage.EntityCount += entityType.Count
		if groupIndexedAt.Valid && groupIndexedAt.Time.After(coverage.EntityIndexedAt) {
			coverage.EntityIndexedAt = groupIndexedAt.Time.UTC()
		}
		coverages[repoID] = coverage
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("iterate repositories entity type rows: %w", err)
	}
	return nil
}
