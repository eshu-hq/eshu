// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres //nolint:dirgate // #6693 checklist step 47 moves this file to ingestion/ (methods on IngestionStore); it now sits beside the sibling iac/ leaf this PR creates

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"sort"
	"strings"
	"time"

	pgarray "github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/iac"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/iacreachability"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const listActiveIaCContentFilesSQL = `
SELECT repo_id, relative_path, content
FROM content_files
WHERE iac_relevant IS TRUE
   OR lower(relative_path) LIKE '%.tf'
   OR lower(relative_path) LIKE '%.hcl'
   OR lower(relative_path) LIKE '%.yaml'
   OR lower(relative_path) LIKE '%.yml'
   OR lower(relative_path) LIKE '%jenkinsfile%'
ORDER BY repo_id, relative_path
`

const listActiveRepositoryMetadataSQL = `
SELECT DISTINCT ON (repo_id)
    repo_id,
    name,
    repo_slug,
    remote_url
FROM (
    SELECT
        COALESCE(
            NULLIF(BTRIM(fact.payload->>'repo_id'), ''),
            NULLIF(BTRIM(fact.payload->>'graph_id'), ''),
            NULLIF(BTRIM(fact.payload->>'name'), ''),
            ''
        ) AS repo_id,
        COALESCE(BTRIM(fact.payload->>'name'), '') AS name,
        COALESCE(BTRIM(fact.payload->>'repo_slug'), '') AS repo_slug,
        COALESCE(BTRIM(fact.payload->>'remote_url'), '') AS remote_url,
        fact.observed_at,
        fact.fact_id
    FROM fact_records AS fact
    JOIN UNNEST($1::text[], $2::text[]) AS active(scope_id, generation_id)
      ON active.scope_id = fact.scope_id
     AND active.generation_id = fact.generation_id
    WHERE fact.fact_kind = 'repository'
      AND fact.is_tombstone IS FALSE
      AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
) AS fact
WHERE repo_id <> ''
ORDER BY repo_id, observed_at DESC, fact_id DESC
`

// MaterializeIaCReachability writes corpus-wide IaC usage rows for the active
// repository generations after source-local content projection has drained.
func (s IngestionStore) MaterializeIaCReachability(
	ctx context.Context,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) error {
	if s.database == nil {
		return fmt.Errorf("ingestion store db is required")
	}

	start := time.Now()
	if tracer != nil {
		var span trace.Span
		ctx, span = tracer.Start(ctx, telemetry.SpanIaCReachabilityMaterialization)
		defer span.End()
	}

	activeGenerations, err := backfill.LoadActiveRepositoryGenerations(ctx, s.database)
	if err != nil {
		return fmt.Errorf("load active repository generations for IaC reachability: %w", err)
	}
	filesByRepo, err := loadActiveIaCContentFiles(ctx, s.database, activeGenerations)
	if err != nil {
		return fmt.Errorf("load active IaC content files: %w", err)
	}

	opts := iacreachability.Options{IncludeAmbiguous: true}
	if ctx.Err() == nil && iacreachability.NeedsRepoMetadata(filesByRepo) {
		repos, err := loadActiveRepositoryMetadata(ctx, s.database, activeGenerations)
		if err != nil {
			return fmt.Errorf("load active repository metadata for IaC reachability: %w", err)
		}
		opts.Repos = repos
	}

	analyzedRows, err := iacreachability.AnalyzeContext(ctx, filesByRepo, opts)
	if err != nil {
		return fmt.Errorf("analyze IaC reachability: %w", err)
	}
	materializedRows := iacReachabilityRowsForActiveGenerations(analyzedRows, activeGenerations, s.now())
	if err := iacstore.NewIaCReachabilityStore(s.database).Upsert(ctx, materializedRows); err != nil {
		return err
	}

	duration := time.Since(start).Seconds()
	if instruments != nil {
		instruments.IaCReachabilityMaterializationDuration.Record(ctx, duration)
		recordIaCReachabilityRows(ctx, instruments, materializedRows)
	}
	s.logIaCReachabilityMaterialized(ctx, duration, len(filesByRepo), len(materializedRows))
	return nil
}

func loadActiveIaCContentFiles(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
) (map[string][]iacreachability.File, error) {
	if queryer == nil || len(activeGenerations) == 0 {
		return nil, nil
	}

	rows, err := queryer.QueryContext(ctx, listActiveIaCContentFilesSQL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	filesByRepo := make(map[string][]iacreachability.File)
	for rows.Next() {
		var repoID, relativePath, content string
		if err := rows.Scan(&repoID, &relativePath, &content); err != nil {
			return nil, err
		}
		if _, ok := activeGenerations[repoID]; !ok {
			continue
		}
		if !iacreachability.RelevantFile(relativePath) {
			continue
		}
		filesByRepo[repoID] = append(filesByRepo[repoID], iacreachability.File{
			RepoID:       repoID,
			RelativePath: relativePath,
			Content:      content,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return filesByRepo, nil
}

func loadActiveRepositoryMetadata(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
) (map[string]iacreachability.RepoMetadata, error) {
	if queryer == nil || len(activeGenerations) == 0 {
		return nil, nil
	}

	repoIDs := make([]string, 0, len(activeGenerations))
	for repoID := range activeGenerations {
		repoIDs = append(repoIDs, repoID)
	}
	sort.Strings(repoIDs)

	scopeIDs := make([]string, 0, len(repoIDs))
	generationIDs := make([]string, 0, len(repoIDs))
	for _, repoID := range repoIDs {
		identity := activeGenerations[repoID]
		scopeIDs = append(scopeIDs, identity.ScopeID)
		generationIDs = append(generationIDs, identity.GenerationID)
	}

	rows, err := queryer.QueryContext(ctx, listActiveRepositoryMetadataSQL, pgarray.Of(scopeIDs), pgarray.Of(generationIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	result := make(map[string]iacreachability.RepoMetadata, len(activeGenerations))
	for rows.Next() {
		var repoID, name, repoSlug, remoteURL string
		if err := rows.Scan(&repoID, &name, &repoSlug, &remoteURL); err != nil {
			return nil, err
		}
		repoID = strings.TrimSpace(repoID)
		if repoID == "" {
			continue
		}
		if _, ok := activeGenerations[repoID]; !ok {
			continue
		}
		result[repoID] = iacreachability.RepoMetadata{
			Name:      strings.TrimSpace(name),
			RepoSlug:  strings.TrimSpace(repoSlug),
			RemoteURL: strings.TrimSpace(remoteURL),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func iacReachabilityRowsForActiveGenerations(
	rows []iacreachability.Row,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
	now time.Time,
) []iacstore.IaCReachabilityRow {
	result := make([]iacstore.IaCReachabilityRow, 0, len(rows))
	for _, row := range rows {
		identity, ok := activeGenerations[row.RepoID]
		if !ok {
			continue
		}
		result = append(result, iacstore.IaCReachabilityRow{
			ScopeID:      identity.ScopeID,
			GenerationID: identity.GenerationID,
			RepoID:       row.RepoID,
			Family:       row.Family,
			ArtifactPath: row.ArtifactPath,
			ArtifactName: row.ArtifactName,
			Reachability: iacstore.IaCReachability(row.Reachability),
			Finding:      iacstore.IaCFinding(row.Finding),
			Confidence:   row.Confidence,
			Evidence:     append([]string(nil), row.Evidence...),
			Limitations:  append([]string(nil), row.Limitations...),
			ObservedAt:   now,
			UpdatedAt:    now,
		})
	}
	return result
}

func recordIaCReachabilityRows(
	ctx context.Context,
	instruments *telemetry.Instruments,
	rows []iacstore.IaCReachabilityRow,
) {
	counts := map[iacstore.IaCReachability]int64{}
	for _, row := range rows {
		counts[row.Reachability]++
	}
	for reachability, count := range counts {
		instruments.IaCReachabilityRows.Add(ctx, count, metric.WithAttributes(
			telemetry.AttrOutcome(string(reachability)),
		))
	}
}

func (s IngestionStore) logIaCReachabilityMaterialized(
	ctx context.Context,
	duration float64,
	repositoryCount int,
	rowCount int,
) {
	attrs := []any{
		slog.Int("repository_count", repositoryCount),
		slog.Int("row_count", rowCount),
		slog.Float64("duration_seconds", duration),
		telemetry.PhaseAttr(telemetry.PhaseProjection),
	}
	if s.Logger != nil {
		s.Logger.InfoContext(ctx, "iac reachability materialized", attrs...)
		return
	}
	log.Printf(
		"iac_reachability_materialized repository_count=%d row_count=%d duration_s=%.2f",
		repositoryCount,
		rowCount,
		duration,
	)
}
