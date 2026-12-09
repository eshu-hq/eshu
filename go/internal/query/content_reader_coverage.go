// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/repository"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// repositoryCoverageSummarySQL is the O(1) primary-key lookup against the
// pre-computed per-repository coverage rollup table (migration 468, #12420).
const repositoryCoverageSummarySQL = `
		SELECT
			file_count,
			entity_count,
			file_indexed_at,
			entity_indexed_at,
			languages,
			entity_types
		FROM repository_content_coverage_summaries
		WHERE repo_id = $1
	`

// insertRepositoryCoverageSummaryWriteThroughSQL populates a missing rollup row
// on a cold fallback read when a primary writer is attached (#12420). It uses
// ON CONFLICT DO NOTHING so a cold miss from a lagging read replica or
// concurrent read can never overwrite an authoritative ContentWriter.Write
// rollup.
const insertRepositoryCoverageSummaryWriteThroughSQL = `
		INSERT INTO repository_content_coverage_summaries (
			repo_id,
			file_count,
			entity_count,
			file_indexed_at,
			entity_indexed_at,
			languages,
			entity_types,
			updated_at
		) VALUES ($1, $2, $3, $4, $5, $6::jsonb, $7::jsonb, NOW())
		ON CONFLICT (repo_id) DO NOTHING
	`

// repositoryFileCoverageSQL collapses the earlier three content_files passes
// (count, max(indexed_at), GROUP BY language) into a single grouped scan on
// rollup misses (#12420).
const repositoryFileCoverageSQL = `
		SELECT coalesce(language, 'unknown') AS language, count(*) AS file_count, max(indexed_at) AS indexed_at
		FROM content_files
		WHERE repo_id = $1
		GROUP BY coalesce(language, 'unknown')
		ORDER BY file_count DESC, language ASC
	`

// repositoryEntityCoverageSQL is the single grouped pass over one repository's
// content_entities rows that RepositoryCoverage derives the entity total, the
// newest indexed_at, and the type distribution from (#7126).
const repositoryEntityCoverageSQL = `
		SELECT entity_type, count(*) as entity_count, max(indexed_at) as indexed_at
		FROM content_entities
		WHERE repo_id = $1
		GROUP BY entity_type
		ORDER BY entity_count DESC, entity_type
	`

// repositoryLanguageCoverageSQL is shared by full and context-only coverage so
// the file-count buckets keep the same language and ordering semantics.
const repositoryLanguageCoverageSQL = `
		SELECT coalesce(language, 'unknown') as language, count(*) as file_count
		FROM content_files
		WHERE repo_id = $1
		GROUP BY language
		ORDER BY file_count DESC
	`

type repositoryCoverageLanguageJSON struct {
	Language  string `json:"language"`
	FileCount int    `json:"file_count"`
}

type repositoryCoverageEntityTypeJSON struct {
	EntityType string `json:"entity_type"`
	Count      int    `json:"count"`
}

// RepositoryCoverage returns content-store coverage for one repository.
// It checks the pre-computed repository_content_coverage_summaries rollup first
// (O(1) PK lookup, #12420) and falls back to one collapsed grouped pass over
// content_files plus one grouped pass over content_entities when no rollup row
// exists yet.
func (cr *ContentReader) RepositoryCoverage(ctx context.Context, repoID string) (RepositoryContentCoverage, error) {
	if cr == nil || cr.db == nil {
		return RepositoryContentCoverage{}, nil
	}

	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repository_coverage"),
			attribute.String("db.sql.table", "repository_content_coverage_summaries"),
		),
	)
	defer span.End()

	if summary, found, err := cr.queryRepositoryCoverageSummary(ctx, repoID); err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("query repository coverage summary: %w", err)
	} else if found {
		span.SetAttributes(attribute.String("eshu.repository_coverage.source", "rollup_summary"))
		return summary, nil
	}

	span.SetAttributes(
		attribute.String("db.sql.table", "content_files,content_entities"),
		attribute.String("eshu.repository_coverage.source", "live_aggregate"),
	)

	var coverage RepositoryContentCoverage
	coverage.Available = true

	fileRows, err := cr.db.QueryContext(ctx, repositoryFileCoverageSQL, repoID)
	if err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("query file coverage distribution: %w", err)
	}
	defer func() { _ = fileRows.Close() }()

	languages := make([]RepositoryLanguageCount, 0)
	var fileIndexedAt time.Time
	for fileRows.Next() {
		var language RepositoryLanguageCount
		var groupIndexedAt sql.NullTime
		if err := fileRows.Scan(&language.Language, &language.FileCount, &groupIndexedAt); err != nil {
			span.RecordError(err)
			return RepositoryContentCoverage{}, fmt.Errorf("scan language row: %w", err)
		}
		languages = append(languages, language)
		coverage.FileCount += language.FileCount
		if groupIndexedAt.Valid && groupIndexedAt.Time.After(fileIndexedAt) {
			fileIndexedAt = groupIndexedAt.Time
		}
	}
	if err := fileRows.Err(); err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("iterate language rows: %w", err)
	}
	coverage.Languages = languages
	if !fileIndexedAt.IsZero() {
		coverage.FileIndexedAt = fileIndexedAt.UTC()
	}

	// One grouped pass over the repository's content_entities rows yields the
	// type distribution, and the total and newest indexed_at are derived from
	// its groups. The earlier shape ran three separate whole-repository scans
	// (count, max(indexed_at), GROUP BY entity_type), which dominated the
	// repository story on large repositories (#7126).
	entityRows, err := cr.db.QueryContext(ctx, repositoryEntityCoverageSQL, repoID)
	if err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("query entity type distribution: %w", err)
	}
	defer func() { _ = entityRows.Close() }()

	entityTypes := make([]RepositoryEntityTypeCount, 0)
	var entityIndexedAt time.Time
	for entityRows.Next() {
		var entityType RepositoryEntityTypeCount
		var groupIndexedAt sql.NullTime
		if err := entityRows.Scan(&entityType.EntityType, &entityType.Count, &groupIndexedAt); err != nil {
			span.RecordError(err)
			return RepositoryContentCoverage{}, fmt.Errorf("scan entity type row: %w", err)
		}
		entityTypes = append(entityTypes, entityType)
		coverage.EntityCount += entityType.Count
		if groupIndexedAt.Valid && groupIndexedAt.Time.After(entityIndexedAt) {
			entityIndexedAt = groupIndexedAt.Time
		}
	}
	if err := entityRows.Err(); err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("iterate entity type rows: %w", err)
	}
	coverage.EntityTypes = entityTypes
	if !entityIndexedAt.IsZero() {
		coverage.EntityIndexedAt = entityIndexedAt.UTC()
	}

	cr.writeCoverageSummaryBestEffort(ctx, span, repoID, coverage)
	return coverage, nil
}

func (cr *ContentReader) queryRepositoryCoverageSummary(
	ctx context.Context,
	repoID string,
) (RepositoryContentCoverage, bool, error) {
	var (
		fileCount       int64
		entityCount     int64
		fileIndexedAt   sql.NullTime
		entityIndexedAt sql.NullTime
		languagesRaw    []byte
		entityTypesRaw  []byte
	)
	err := cr.db.QueryRowContext(ctx, repositoryCoverageSummarySQL, repoID).Scan(
		&fileCount,
		&entityCount,
		&fileIndexedAt,
		&entityIndexedAt,
		&languagesRaw,
		&entityTypesRaw,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) || isUndefinedTableError(err) {
			return RepositoryContentCoverage{}, false, nil
		}
		return RepositoryContentCoverage{}, false, err
	}

	var decodedLanguages []repositoryCoverageLanguageJSON
	if len(languagesRaw) > 0 {
		if err := json.Unmarshal(languagesRaw, &decodedLanguages); err != nil {
			return RepositoryContentCoverage{}, false, fmt.Errorf("decode summary languages: %w", err)
		}
	}
	languages := make([]RepositoryLanguageCount, 0, len(decodedLanguages))
	for _, item := range decodedLanguages {
		languages = append(languages, RepositoryLanguageCount{
			Language:  item.Language,
			FileCount: item.FileCount,
		})
	}

	var decodedEntityTypes []repositoryCoverageEntityTypeJSON
	if len(entityTypesRaw) > 0 {
		if err := json.Unmarshal(entityTypesRaw, &decodedEntityTypes); err != nil {
			return RepositoryContentCoverage{}, false, fmt.Errorf("decode summary entity types: %w", err)
		}
	}
	entityTypes := make([]RepositoryEntityTypeCount, 0, len(decodedEntityTypes))
	for _, item := range decodedEntityTypes {
		entityTypes = append(entityTypes, RepositoryEntityTypeCount{
			EntityType: item.EntityType,
			Count:      item.Count,
		})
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
	return coverage, true, nil
}

func (cr *ContentReader) writeCoverageSummaryBestEffort(
	ctx context.Context,
	span trace.Span,
	repoID string,
	coverage RepositoryContentCoverage,
) {
	if cr.coverageSummaryWriter == nil || (coverage.FileCount == 0 && coverage.EntityCount == 0) {
		return
	}
	langs := make([]repositoryCoverageLanguageJSON, 0, len(coverage.Languages))
	for _, item := range coverage.Languages {
		langs = append(langs, repositoryCoverageLanguageJSON{
			Language:  item.Language,
			FileCount: item.FileCount,
		})
	}
	entityTypes := make([]repositoryCoverageEntityTypeJSON, 0, len(coverage.EntityTypes))
	for _, item := range coverage.EntityTypes {
		entityTypes = append(entityTypes, repositoryCoverageEntityTypeJSON{
			EntityType: item.EntityType,
			Count:      item.Count,
		})
	}
	langsJSON, err := json.Marshal(langs)
	if err != nil {
		recordCoverageWriteThroughFailure(span, "marshal_error", "")
		return
	}
	entityTypesJSON, err := json.Marshal(entityTypes)
	if err != nil {
		recordCoverageWriteThroughFailure(span, "marshal_error", "")
		return
	}
	var fileIndexedAt any
	if !coverage.FileIndexedAt.IsZero() {
		fileIndexedAt = coverage.FileIndexedAt.UTC()
	}
	var entityIndexedAt any
	if !coverage.EntityIndexedAt.IsZero() {
		entityIndexedAt = coverage.EntityIndexedAt.UTC()
	}
	// Best-effort write-through: ignore read-only replica, lock, or migration
	// errors so read requests never fail on cache population, while emitting
	// sanitized diagnostic span attributes/events for operators.
	if _, err := cr.coverageSummaryWriter.ExecContext(
		ctx,
		insertRepositoryCoverageSummaryWriteThroughSQL,
		repoID,
		int64(coverage.FileCount),
		int64(coverage.EntityCount),
		fileIndexedAt,
		entityIndexedAt,
		string(langsJSON),
		string(entityTypesJSON),
	); err != nil {
		errClass, sqlState := classifyCoverageWriteThroughError(err)
		recordCoverageWriteThroughFailure(span, errClass, sqlState)
	}
}

func classifyCoverageWriteThroughError(err error) (string, string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		return "pg_error", pgErr.Code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline_exceeded", ""
	}
	if errors.Is(err, context.Canceled) {
		return "canceled", ""
	}
	return "exec_error", ""
}

func recordCoverageWriteThroughFailure(span trace.Span, errClass, sqlState string) {
	if span == nil {
		return
	}
	attrs := []attribute.KeyValue{
		attribute.Bool("eshu.repository_coverage.write_through_failed", true),
		attribute.String("eshu.repository_coverage.write_through_error_class", errClass),
	}
	eventAttrs := []attribute.KeyValue{
		attribute.String("error_class", errClass),
	}
	if sqlState != "" {
		attrs = append(attrs, attribute.String("db.postgresql.sqlstate", sqlState))
		eventAttrs = append(eventAttrs, attribute.String("db.postgresql.sqlstate", sqlState))
	}
	span.SetAttributes(attrs...)
	span.AddEvent("repository_coverage_write_through_failed", trace.WithAttributes(eventAttrs...))
}

func isUndefinedTableError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "42P01"
}

// RepositoryContextCoverage returns the file summary repository context uses.
// It avoids the entity aggregate needed by full RepositoryCoverage; the file
// count is the sum of the grouped file-language counts from the same rows.
func (cr *ContentReader) RepositoryContextCoverage(ctx context.Context, repoID string) (RepositoryContentCoverage, error) {
	if cr == nil || cr.db == nil {
		return RepositoryContentCoverage{}, nil
	}

	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repository_context_coverage"),
			attribute.String("db.sql.table", "content_files"),
		),
	)
	defer span.End()

	rows, err := cr.db.QueryContext(ctx, repositoryLanguageCoverageSQL, repoID)
	if err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("query context language distribution: %w", err)
	}
	defer func() { _ = rows.Close() }()

	coverage := RepositoryContentCoverage{Available: true, Languages: make([]RepositoryLanguageCount, 0)}
	for rows.Next() {
		var language RepositoryLanguageCount
		if err := rows.Scan(&language.Language, &language.FileCount); err != nil {
			span.RecordError(err)
			return RepositoryContentCoverage{}, fmt.Errorf("scan context language row: %w", err)
		}
		coverage.FileCount += language.FileCount
		coverage.Languages = append(coverage.Languages, language)
	}
	if err := rows.Err(); err != nil {
		span.RecordError(err)
		return RepositoryContentCoverage{}, fmt.Errorf("iterate context language rows: %w", err)
	}
	return coverage, nil
}

// RepositoryFilesLastIndexedAt returns the newest content_files.indexed_at for
// one repository, or the zero time when it has no indexed files. It is one
// single-statement read of content_files rows (the (repo_id, relative_path)
// primary key bounds the scan to the repository) and never touches
// content_entities, so the dead-code investigation can report a freshness
// timestamp without the entity aggregate full RepositoryCoverage runs (#7525).
func (cr *ContentReader) RepositoryFilesLastIndexedAt(ctx context.Context, repoID string) (time.Time, error) {
	if cr == nil || cr.db == nil {
		return time.Time{}, nil
	}

	ctx, span := cr.tracer.Start(
		ctx, "postgres.query",
		trace.WithAttributes(
			attribute.String("db.system", "postgresql"),
			attribute.String("db.operation", "repository_files_last_indexed_at"),
			attribute.String("db.sql.table", "content_files"),
		),
	)
	defer span.End()

	indexedAt, err := repository.QueryMaxIndexedAtWithRowQueryer(ctx, cr.db, repository.CoverageContentFilesTable, repoID)
	if err != nil {
		span.RecordError(err)
		return time.Time{}, fmt.Errorf("query content file indexed_at: %w", err)
	}
	return indexedAt, nil
}
