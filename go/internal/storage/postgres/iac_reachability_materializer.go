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

// listActiveIaCContentPathsSQL is Pass 1 of the streaming materializer: it
// fetches no file bodies, so path-only artifact discovery retains zero file
// content bytes in RAM.
const listActiveIaCContentPathsSQL = `
SELECT repo_id, relative_path
FROM content_files
WHERE iac_relevant IS TRUE
   OR lower(relative_path) LIKE '%.tf'
   OR lower(relative_path) LIKE '%.hcl'
   OR lower(relative_path) LIKE '%.yaml'
   OR lower(relative_path) LIKE '%.yml'
   OR lower(relative_path) LIKE '%jenkinsfile%'
ORDER BY repo_id, relative_path
`

// listActiveIaCContentFilesSQL is Pass 2: file bodies stream row by row with
// Compose definitions first, so every Compose service is discovered before
// any non-Compose file that references it is scanned. The ORDER BY key is the
// exact basename predicate behind iacreachability.IsComposePath
// (compose.yaml|yml / docker-compose.yaml|yml), never a substring match: a
// merely compose-named referencing file (for example
// .github/workflows/compose-ci.yaml) must stream after the definitions it
// can reference, or its references are dropped as unknown.
const listActiveIaCContentFilesSQL = `
SELECT repo_id, relative_path, content
FROM content_files
WHERE iac_relevant IS TRUE
   OR lower(relative_path) LIKE '%.tf'
   OR lower(relative_path) LIKE '%.hcl'
   OR lower(relative_path) LIKE '%.yaml'
   OR lower(relative_path) LIKE '%.yml'
   OR lower(relative_path) LIKE '%jenkinsfile%'
ORDER BY (CASE WHEN lower(relative_path) ~ '(^|/)(docker-)?compose\.(yaml|yml)$' THEN 0 ELSE 1 END), repo_id, relative_path
`

// listDeferredIaCComposeFilesSQL re-reads exactly the Compose files deferred
// during Pass 2, by (repo_id, relative_path) pair, so the pass retains only
// those tiny path pairs across the row loop and zero file bodies.
const listDeferredIaCComposeFilesSQL = `
SELECT cf.repo_id, cf.relative_path, cf.content
FROM content_files AS cf
JOIN UNNEST($1::text[], $2::text[]) AS wanted(repo_id, relative_path)
  ON wanted.repo_id = cf.repo_id
 AND wanted.relative_path = cf.relative_path
ORDER BY cf.repo_id, cf.relative_path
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
	// repos is handed to the StreamAnalyzer by reference: the analyzer reads
	// Options.Repos only inside Finalize, so entries copied in after content
	// streaming (once NeedsRepoMetadata is known) are seen there.
	repos := map[string]iacreachability.RepoMetadata{}
	stream := iacreachability.NewStreamAnalyzer(iacreachability.Options{
		IncludeAmbiguous: true,
		Repos:            repos,
	})

	repoCount, hasCompose, err := discoverActiveIaCContentPaths(ctx, s.database, activeGenerations, stream)
	if err != nil {
		return fmt.Errorf("discover active IaC content paths: %w", err)
	}

	needsRepoMetadata := false
	if repoCount > 0 {
		needsRepoMetadata, err = streamActiveIaCContentFiles(ctx, s.database, activeGenerations, stream, hasCompose)
		if err != nil {
			return fmt.Errorf("load active IaC content files: %w", err)
		}
	}

	if needsRepoMetadata && ctx.Err() == nil {
		loaded, err := loadActiveRepositoryMetadata(ctx, s.database, activeGenerations)
		if err != nil {
			return fmt.Errorf("load active repository metadata for IaC reachability: %w", err)
		}
		for repoID, metadata := range loaded {
			repos[repoID] = metadata
		}
	}

	analyzedRows, err := stream.Finalize(ctx)
	if err != nil {
		return fmt.Errorf("analyze IaC reachability: %w", err)
	}
	materializedRows := iacReachabilityRowsForActiveGenerations(analyzedRows, activeGenerations, s.now())
	if err := iacstore.NewIaCReachabilityStore(s.database).Upsert(ctx, materializedRows); err != nil {
		return fmt.Errorf("upsert IaC reachability rows: %w", err)
	}

	duration := time.Since(start).Seconds()
	if instruments != nil {
		instruments.IaCReachabilityMaterializationDuration.Record(ctx, duration)
		recordIaCReachabilityRows(ctx, instruments, materializedRows)
	}
	s.logIaCReachabilityMaterialized(ctx, duration, repoCount, len(materializedRows))
	return nil
}

// discoverActiveIaCContentPaths is Pass 1: it discovers path-only artifacts
// from (repo_id, relative_path) rows without fetching or retaining any file
// bodies, and reports how many distinct active repositories carry relevant
// files plus whether any Compose definitions exist in the corpus.
func discoverActiveIaCContentPaths(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
	stream *iacreachability.StreamAnalyzer,
) (repoCount int, hasCompose bool, err error) {
	if queryer == nil || len(activeGenerations) == 0 {
		return 0, false, nil
	}

	rows, err := queryer.QueryContext(ctx, listActiveIaCContentPathsSQL)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = rows.Close() }()

	seenRepos := make(map[string]struct{})
	for rows.Next() {
		var repoID, relativePath string
		if err := rows.Scan(&repoID, &relativePath); err != nil {
			return 0, false, err
		}
		if _, ok := activeGenerations[repoID]; !ok {
			continue
		}
		if !iacreachability.RelevantFile(relativePath) {
			continue
		}
		seenRepos[repoID] = struct{}{}
		if iacreachability.IsComposePath(relativePath) {
			hasCompose = true
		}
		stream.DiscoverPath(repoID, relativePath)
	}
	if err := rows.Err(); err != nil {
		return 0, false, err
	}
	return len(seenRepos), hasCompose, nil
}

// deferredComposeRef identifies one Compose file deferred during Pass 2 by
// path pair only: the pass retains zero file bodies for deferred files and
// re-reads their content after the row loop closes.
type deferredComposeRef struct {
	repoID       string
	relativePath string
}

// streamActiveIaCContentFiles is Pass 2: file bodies stream one row at a
// time into the analyzer and are released as soon as AddFile returns, so the
// pass retains no file content across rows. Compose definitions (ordered
// first by the SQL) are discovered before anything that can reference their
// services; a Compose file that itself issues `docker compose` commands is
// deferred (by path pair only) until every Compose definition has been
// discovered, because its references may name services defined in a Compose
// file that streams later, then re-read by exact path pair.
// It reports whether any scanned file needs cross-repository metadata.
func streamActiveIaCContentFiles(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
	stream *iacreachability.StreamAnalyzer,
	hasCompose bool,
) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	rows, err := queryer.QueryContext(ctx, listActiveIaCContentFilesSQL)
	if err != nil {
		return false, err
	}
	rowsClosed := false
	defer func() {
		if !rowsClosed {
			_ = rows.Close()
		}
	}()

	needsRepoMetadata := false
	var deferredCompose []deferredComposeRef
	for rows.Next() {
		var repoID, relativePath, content string
		if err := rows.Scan(&repoID, &relativePath, &content); err != nil {
			return false, err
		}
		if _, ok := activeGenerations[repoID]; !ok {
			continue
		}
		if !iacreachability.RelevantFile(relativePath) {
			continue
		}
		file := iacreachability.File{
			RepoID:       repoID,
			RelativePath: relativePath,
			Content:      content,
		}
		if !needsRepoMetadata && iacreachability.NeedsRepoMetadata(map[string][]iacreachability.File{repoID: {file}}) {
			needsRepoMetadata = true
		}
		if iacreachability.IsComposePath(relativePath) {
			stream.DiscoverComposeFile(file)
			if hasCompose && (strings.Contains(content, "docker compose") || strings.Contains(content, "docker-compose")) {
				deferredCompose = append(deferredCompose, deferredComposeRef{repoID: repoID, relativePath: relativePath})
				continue
			}
		}
		if err := stream.AddFile(ctx, file); err != nil {
			return false, err
		}
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	rowsClosed = true

	if len(deferredCompose) > 0 {
		if err := addDeferredIaCComposeFiles(ctx, queryer, activeGenerations, stream, deferredCompose); err != nil {
			return false, err
		}
	}
	return needsRepoMetadata, nil
}

// addDeferredIaCComposeFiles re-reads the Compose files deferred during
// Pass 2 by exact (repo_id, relative_path) pair and feeds each one to the
// analyzer as its row streams in, retaining no file body across rows. It
// runs only after the Pass 2 rows are closed, when every Compose definition
// has been discovered.
func addDeferredIaCComposeFiles(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
	stream *iacreachability.StreamAnalyzer,
	deferred []deferredComposeRef,
) error {
	repoIDs := make([]string, 0, len(deferred))
	relativePaths := make([]string, 0, len(deferred))
	for _, ref := range deferred {
		repoIDs = append(repoIDs, ref.repoID)
		relativePaths = append(relativePaths, ref.relativePath)
	}
	rows, err := queryer.QueryContext(ctx, listDeferredIaCComposeFilesSQL, pgarray.Of(repoIDs), pgarray.Of(relativePaths))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var repoID, relativePath, content string
		if err := rows.Scan(&repoID, &relativePath, &content); err != nil {
			return err
		}
		if _, ok := activeGenerations[repoID]; !ok {
			continue
		}
		if !iacreachability.RelevantFile(relativePath) {
			continue
		}
		file := iacreachability.File{
			RepoID:       repoID,
			RelativePath: relativePath,
			Content:      content,
		}
		if err := stream.AddFile(ctx, file); err != nil {
			return err
		}
	}
	return rows.Err()
}

func loadActiveRepositoryMetadata(
	ctx context.Context,
	queryer db.Queryer,
	activeGenerations map[string]backfill.RepositoryGenerationIdentity,
) (map[string]iacreachability.RepoMetadata, error) {
	if len(activeGenerations) == 0 {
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
