// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/manifestdep"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"
)

// The first page and the cursor pages are separate statements on purpose,
// mirroring listFactsByKindQuery/listFactsByKindCursorQuery (facts_filtered.go
// #6154): folding both cases into one statement with `$1 IS NULL OR
// (observed_at, fact_id) > (...)` demotes the comparison to a filter under a
// generic plan -- where these statements land, because the services prepare
// them through database/sql -- and, with the generation-driven nested-loop
// plan the join form invites, every page rescans the corpus once per active
// generation (#11082).
//
// Both statements drive from fact_records through the partial index
// fact_records_package_ownership_active_idx (migration 327) inside a
// MATERIALIZED CTE with no inner LIMIT: the CTE holds every matching row past
// the cursor in (observed_at, fact_id) order, the outer join keeps the active
// generation's rows, and the outer LIMIT takes one page. MATERIALIZED is
// load-bearing, not decoration: without it Postgres flattens the CTE back
// into the generation-driven nested loop (60.7ms vs 7.5ms per page on the
// #11082 fixture) and the partial index goes unused. Omitting the inner LIMIT
// is a correctness requirement, not a tuning choice: the Go loop below stops
// on a short post-join page, so a pre-join LIMIT would silently drop every
// active row past the truncated pre-join set (#11082 arm C measured 204 of
// 1200 rows before stopping).
const listActivePackageOwnershipFactsFirstQuery = `
WITH matching AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.fact_kind,
        fact.stable_fact_key,
        fact.schema_version,
        fact.collector_kind,
        fact.fencing_token,
        fact.source_confidence,
        fact.source_system,
        fact.source_fact_key,
        COALESCE(fact.source_uri, '') AS source_uri,
        COALESCE(fact.source_record_id, '') AS source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind IN (
        'package_registry.package',
        'reducer_package_ownership_correlation',
        'reducer_package_publication_correlation'
      )
      AND fact.is_tombstone = FALSE
    ORDER BY fact.observed_at ASC, fact.fact_id ASC
)
SELECT
    matching.fact_id,
    matching.scope_id,
    matching.generation_id,
    matching.fact_kind,
    matching.stable_fact_key,
    matching.schema_version,
    matching.collector_kind,
    matching.fencing_token,
    matching.source_confidence,
    matching.source_system,
    matching.source_fact_key,
    matching.source_uri,
    matching.source_record_id,
    matching.observed_at,
    matching.is_tombstone,
    matching.payload
FROM matching
JOIN ingestion_scopes AS scope
  ON scope.scope_id = matching.scope_id
 AND scope.active_generation_id = matching.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = matching.scope_id
 AND generation.generation_id = matching.generation_id
WHERE generation.status = 'active'
ORDER BY matching.observed_at ASC, matching.fact_id ASC
LIMIT $1
`

const listActivePackageOwnershipFactsCursorQuery = `
WITH matching AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.scope_id,
        fact.generation_id,
        fact.fact_kind,
        fact.stable_fact_key,
        fact.schema_version,
        fact.collector_kind,
        fact.fencing_token,
        fact.source_confidence,
        fact.source_system,
        fact.source_fact_key,
        COALESCE(fact.source_uri, '') AS source_uri,
        COALESCE(fact.source_record_id, '') AS source_record_id,
        fact.observed_at,
        fact.is_tombstone,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.fact_kind IN (
        'package_registry.package',
        'reducer_package_ownership_correlation',
        'reducer_package_publication_correlation'
      )
      AND fact.is_tombstone = FALSE
      AND (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
    ORDER BY fact.observed_at ASC, fact.fact_id ASC
)
SELECT
    matching.fact_id,
    matching.scope_id,
    matching.generation_id,
    matching.fact_kind,
    matching.stable_fact_key,
    matching.schema_version,
    matching.collector_kind,
    matching.fencing_token,
    matching.source_confidence,
    matching.source_system,
    matching.source_fact_key,
    matching.source_uri,
    matching.source_record_id,
    matching.observed_at,
    matching.is_tombstone,
    matching.payload
FROM matching
JOIN ingestion_scopes AS scope
  ON scope.scope_id = matching.scope_id
 AND scope.active_generation_id = matching.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = matching.scope_id
 AND generation.generation_id = matching.generation_id
WHERE generation.status = 'active'
  AND (matching.observed_at, matching.fact_id) > ($1::timestamptz, $2::text)
ORDER BY matching.observed_at ASC, matching.fact_id ASC
LIMIT $3
`

// ListActivePackageOwnershipFacts loads active, non-tombstoned package-registry
// identity facts plus the reducer-owned ownership and publication correlation
// facts across package-registry scopes. The code-import repo-edge reducer domain
// uses this as the bounded cross-scope owner catalog: it joins import
// coordinates to owning repositories through the same (ecosystem, name) key the
// package-consumption path uses, so a git-scope projection can resolve owners
// without scanning the file corpus.
//
// The query is bounded by the active package-registry generation (the three
// listed fact kinds only) and keyset-paginated on (observed_at, fact_id) exactly
// like the sibling active readers; it never touches `file` facts, so it does not
// regress the broad active-file-scan invariant.
//
// Observability Evidence: the code-import repo-edge completion log carries
// file-load vs ownership-load durations and the ownership row count
// (code_import_repo_edge_handler.go logCompleted), and the handler span
// carries the same three attributes, so the next ownership-load hang names
// its load without pg archaeology (#11082). No new metric family is added.
func (s FactStore) ListActivePackageOwnershipFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := s.listActivePackageOwnershipFactsPage(ctx, cursorObservedAt, cursorFactID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < listFactsByKindPageSize {
			return loaded, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func (s FactStore) listActivePackageOwnershipFactsPage(
	ctx context.Context,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	// Separate first-page and cursor statements keep the row comparison a
	// plain index qual under the generic plan database/sql prepares
	// (facts_filtered.go #6154); see the const comments for why the CTE must
	// stay MATERIALIZED with no inner LIMIT.
	query := listActivePackageOwnershipFactsFirstQuery
	args := []any{listFactsByKindPageSize}
	if cursorObservedAt != nil {
		query = listActivePackageOwnershipFactsCursorQuery
		args = []any{
			cursorObservedAt.UTC(),
			cursorFactID,
			listFactsByKindPageSize,
		}
	}

	rows, err := s.database.QueryContext(
		ctx,
		query,
		args...,
	)
	if err != nil {
		return nil, fmt.Errorf("list active package ownership facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, listFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active package ownership facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active package ownership facts: %w", err)
	}

	return loaded, nil
}

// ListActiveInTreeManifestOwners loads active in-tree package manifest owner
// declarations (package.json, pom.xml, composer.json, pyproject.toml) across
// indexed repositories so first-party manifest dependencies resolve to
// repo-to-repo DEPENDS_ON edges without an external package-registry collector
// (issue #12707).
func (s FactStore) ListActiveInTreeManifestOwners(ctx context.Context) ([]manifestdep.OwnerDeclaration, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	rows, err := producerstore.New(s.database).ListActiveManifestOwnerDeclarations(ctx)
	if err != nil {
		return nil, err
	}
	declarations := make([]manifestdep.OwnerDeclaration, 0, len(rows))
	for _, row := range rows {
		declarations = append(declarations, manifestdep.OwnerDeclaration{
			RepoID:       row.RepoID,
			Ecosystem:    row.Ecosystem,
			PackageName:  row.PackageName,
			RelativePath: row.RelativePath,
		})
	}
	return declarations, nil
}

// codeImportFileProjectedPayloadSQL narrows valid codegraph "file" payloads in
// PostgreSQL to the fields code_import_repo_edge consumes (#12994, #13008):
// repo_id, relative_path, optional language, parsed_file_data->'imports', and
// manifest variables. LATERAL detoasts f.payload once per returned row;
// malformed payloads fall through verbatim via d.payload.
const codeImportFileProjectedPayloadSQL = `
    CASE
        WHEN jsonb_typeof(d.payload) = 'object'
         AND jsonb_typeof(top.repo_id) = 'string'
         AND jsonb_typeof(top.relative_path) = 'string'
         AND (top.language IS NULL OR jsonb_typeof(top.language) = 'string')
         AND (top.graph_id IS NULL OR jsonb_typeof(top.graph_id) = 'string')
         AND (top.graph_kind IS NULL OR jsonb_typeof(top.graph_kind) = 'string')
         AND (top.is_dependency IS NULL OR jsonb_typeof(top.is_dependency) = 'boolean')
         AND jsonb_typeof(top.parsed_file_data) = 'object'
        THEN jsonb_strip_nulls(jsonb_build_object(
            'repo_id', top.repo_id,
            'relative_path', top.relative_path,
            'language', top.language,
            'parsed_file_data', jsonb_strip_nulls(jsonb_build_object(
                'imports', top.parsed_file_data->'imports',
                'variables', CASE
                    WHEN (top.relative_path #>> '{}') ~* '(^([[:space:]]|\u0085|\u00a0|\u1680|[\u2000-\u200a]|\u2028|\u2029|\u202f|\u205f|\u3000)*|[/\\])(pac[k\u212a]age\.json|pom\.xml|composer\.json|pyproject\.toml)([/\\[:space:]]|\u0085|\u00a0|\u1680|[\u2000-\u200a]|\u2028|\u2029|\u202f|\u205f|\u3000)*$'
                    THEN top.parsed_file_data->'variables'
                    ELSE NULL
                END
            ))
        ))
        ELSE d.payload
    END`

const codeImportFileSelectColsSQL = `
SELECT
    f.fact_id, f.scope_id, f.generation_id, f.fact_kind,
    f.stable_fact_key, f.schema_version, f.collector_kind,
    f.fencing_token, f.source_confidence, f.source_system,
    f.source_fact_key, COALESCE(f.source_uri, ''),
    COALESCE(f.source_record_id, ''), f.observed_at, f.is_tombstone,` + codeImportFileProjectedPayloadSQL

const codeImportFileSingleDetoastJoinSQL = `
CROSS JOIN LATERAL (SELECT f.payload #> '{}' AS payload OFFSET 0) AS d
CROSS JOIN LATERAL jsonb_to_record(
    CASE WHEN jsonb_typeof(d.payload) = 'object' THEN d.payload ELSE '{}'::jsonb END
) AS top(
    repo_id jsonb, relative_path jsonb, language jsonb,
    graph_id jsonb, graph_kind jsonb, is_dependency jsonb,
    parsed_file_data jsonb
)`

// All three statements match (domain_family = 'code' OR domain_family IS NULL):
// pre-524 unpartitioned tables keep unbackfilled NULL rows; post-524 tables
// prune strictly to fact_records_code (domain_family TEXT NOT NULL, no default
// partition). First page applies LIMIT $3 before LATERAL so only the returned
// page is detoasted (#13008).
const listScopeCodeImportFileFactsFirstPageQuery = codeImportFileSelectColsSQL + `
FROM (
    SELECT fact_id, scope_id, generation_id, fact_kind,
        stable_fact_key, schema_version, collector_kind,
        fencing_token, source_confidence, source_system,
        source_fact_key, source_uri, source_record_id,
        observed_at, is_tombstone, payload
    FROM fact_records
    WHERE scope_id = $1
      AND generation_id = $2
      AND (domain_family = 'code' OR domain_family IS NULL)
      AND fact_kind = 'file'
    ORDER BY observed_at ASC, fact_id ASC
    LIMIT $3
) AS f` + codeImportFileSingleDetoastJoinSQL + `
ORDER BY f.observed_at ASC, f.fact_id ASC
`

const listScopeCodeImportFileTailKeysQuery = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND (domain_family = 'code' OR domain_family IS NULL)
  AND fact_kind = 'file'
  AND (observed_at, fact_id) > ($3::timestamptz, $4::text)
ORDER BY observed_at ASC, fact_id ASC
`

const hydrateScopeCodeImportFileFactsByIDsQuery = codeImportFileSelectColsSQL + `
FROM fact_records AS f` + codeImportFileSingleDetoastJoinSQL + `
WHERE (f.domain_family = 'code' OR f.domain_family IS NULL)
  AND f.fact_id = ANY($1::text[])
  AND (f.scope_id || '') = $2
  AND (f.generation_id || '') = $3
ORDER BY f.observed_at ASC, f.fact_id ASC
`

// ListScopeCodeImportFileFacts loads one scope generation's "file" facts with
// payloads projected in SQL to the fields code_import_repo_edge consumes
// (#12994). Small generations finish in one query; larger generations reuse the
// #12963 O(N) tail-keys + bounded PK hydration pattern so large monorepos avoid
// shipping hundreds of megabytes of unrelated AST buckets or O(N^2) rescans.
func (s FactStore) ListScopeCodeImportFileFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeCodeImportFileFactsWithPageSize(ctx, scopeID, generationID, listFactsByKindPageSize)
}

func (s FactStore) listScopeCodeImportFileFactsWithPageSize(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return nil, nil
	}
	if pageSize <= 0 {
		pageSize = listFactsByKindPageSize
	}

	firstPage, err := s.listScopeCodeImportFileFactsFirstPage(ctx, scopeID, generationID, pageSize)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < pageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := s.listScopeCodeImportFileTailKeys(ctx, scopeID, generationID, last.ObservedAt.UTC(), last.FactID)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := slices.Clone(firstPage)
	for start := 0; start < len(tailIDs); start += pageSize {
		end := min(start+pageSize, len(tailIDs))
		chunk, err := s.hydrateScopeCodeImportFileFactsByIDs(ctx, tailIDs[start:end], scopeID, generationID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}
	return loaded, nil
}

func (s FactStore) listScopeCodeImportFileFactsFirstPage(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, listScopeCodeImportFileFactsFirstPageQuery, scopeID, generationID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("list scope code import file facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list scope code import file facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list scope code import file facts: %w", err)
	}
	return loaded, nil
}

func (s FactStore) listScopeCodeImportFileTailKeys(
	ctx context.Context,
	scopeID string,
	generationID string,
	afterObservedAt time.Time,
	afterFactID string,
) ([]string, error) {
	rows, err := s.database.QueryContext(ctx, listScopeCodeImportFileTailKeysQuery, scopeID, generationID, afterObservedAt.UTC(), afterFactID)
	if err != nil {
		return nil, fmt.Errorf("list scope code import file tail keys: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var factIDs []string
	for rows.Next() {
		var factID string
		if scanErr := rows.Scan(&factID); scanErr != nil {
			return nil, fmt.Errorf("list scope code import file tail keys: %w", scanErr)
		}
		factIDs = append(factIDs, factID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list scope code import file tail keys: %w", err)
	}
	return factIDs, nil
}

func (s FactStore) hydrateScopeCodeImportFileFactsByIDs(
	ctx context.Context,
	factIDs []string,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, hydrateScopeCodeImportFileFactsByIDsQuery, factIDs, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("hydrate scope code import file facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, len(factIDs))
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("hydrate scope code import file facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("hydrate scope code import file facts: %w", err)
	}
	return loaded, nil
}
