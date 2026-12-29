// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	pkgowner "github.com/eshu-hq/eshu/go/internal/contract/pkg/owner"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	producerstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/code/producers"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListActivePackageOwnershipFactsFirstQuery loads the first page of active
// package-registry identity, ownership, and publication correlation facts
// through the partial index fact_records_package_ownership_active_idx inside a
// MATERIALIZED CTE with no inner LIMIT (#11082).
const ListActivePackageOwnershipFactsFirstQuery = `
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

// ListActivePackageOwnershipFactsCursorQuery loads subsequent keyset pages of
// active package-registry identity, ownership, and publication correlation
// facts strictly past the (observed_at, fact_id) cursor.
const ListActivePackageOwnershipFactsCursorQuery = `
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
// identity facts plus reducer-owned ownership and publication correlation facts
// across package-registry scopes, keyset-paginated on (observed_at, fact_id).
func ListActivePackageOwnershipFacts(ctx context.Context, env Env) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActivePackageOwnershipFactsPage(ctx, env, cursorObservedAt, cursorFactID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, page...)
		if len(page) < pgshared.ListFactsByKindPageSize {
			return loaded, nil
		}

		last := page[len(page)-1]
		observedAt := last.ObservedAt.UTC()
		cursorObservedAt = &observedAt
		cursorFactID = last.FactID
	}
}

func listActivePackageOwnershipFactsPage(
	ctx context.Context,
	env Env,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	query := ListActivePackageOwnershipFactsFirstQuery
	args := []any{pgshared.ListFactsByKindPageSize}
	if cursorObservedAt != nil {
		query = ListActivePackageOwnershipFactsCursorQuery
		args = []any{
			cursorObservedAt.UTC(),
			cursorFactID,
			pgshared.ListFactsByKindPageSize,
		}
	}

	rows, err := env.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active package ownership facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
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
// indexed repositories.
func ListActiveInTreeManifestOwners(ctx context.Context, env Env) ([]pkgowner.OwnerDeclaration, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	rows, err := producerstore.New(env.DB).ListActiveManifestOwnerDeclarations(ctx)
	if err != nil {
		return nil, err
	}
	declarations := make([]pkgowner.OwnerDeclaration, 0, len(rows))
	for _, row := range rows {
		declarations = append(declarations, pkgowner.OwnerDeclaration{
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

// ListScopeCodeImportFileFactsFirstPageQuery loads the first page of projected
// code-import file facts for one scope generation with LIMIT applied before
// LATERAL payload detoasting (#13008).
const ListScopeCodeImportFileFactsFirstPageQuery = codeImportFileSelectColsSQL + `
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

// ListScopeCodeImportFileTailKeysQuery lists remaining file fact IDs past the
// first page cursor for bounded primary-key hydration.
const ListScopeCodeImportFileTailKeysQuery = `
SELECT fact_id
FROM fact_records
WHERE scope_id = $1
  AND generation_id = $2
  AND (domain_family = 'code' OR domain_family IS NULL)
  AND fact_kind = 'file'
  AND (observed_at, fact_id) > ($3::timestamptz, $4::text)
ORDER BY observed_at ASC, fact_id ASC
`

// HydrateScopeCodeImportFileFactsByIDsQuery hydrates one bounded chunk of
// projected code-import file facts by fact_id with scope and generation guards.
const HydrateScopeCodeImportFileFactsByIDsQuery = codeImportFileSelectColsSQL + `
FROM fact_records AS f` + codeImportFileSingleDetoastJoinSQL + `
WHERE (f.domain_family = 'code' OR f.domain_family IS NULL)
  AND f.fact_id = ANY($1::text[])
  AND (f.scope_id || '') = $2
  AND (f.generation_id || '') = $3
ORDER BY f.observed_at ASC, f.fact_id ASC
`

// ListScopeCodeImportFileFactsWithPageSize loads one scope generation's "file"
// facts with SQL-projected code-import payloads using pageSize for the initial
// page and tail hydration chunk bound.
func ListScopeCodeImportFileFactsWithPageSize(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return nil, nil
	}
	if pageSize <= 0 {
		pageSize = pgshared.ListFactsByKindPageSize
	}

	firstPage, err := listScopeCodeImportFileFactsFirstPage(ctx, env, scopeID, generationID, pageSize)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < pageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := listScopeCodeImportFileTailKeys(ctx, env, scopeID, generationID, last.ObservedAt.UTC(), last.FactID)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := slices.Clone(firstPage)
	for start := 0; start < len(tailIDs); start += pageSize {
		end := min(start+pageSize, len(tailIDs))
		chunk, err := hydrateScopeCodeImportFileFactsByIDs(ctx, env, tailIDs[start:end], scopeID, generationID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}
	return loaded, nil
}

func listScopeCodeImportFileFactsFirstPage(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	rows, err := env.DB.QueryContext(ctx, ListScopeCodeImportFileFactsFirstPageQuery, scopeID, generationID, pageSize)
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

func listScopeCodeImportFileTailKeys(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	afterObservedAt time.Time,
	afterFactID string,
) ([]string, error) {
	rows, err := env.DB.QueryContext(ctx, ListScopeCodeImportFileTailKeysQuery, scopeID, generationID, afterObservedAt.UTC(), afterFactID)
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

func hydrateScopeCodeImportFileFactsByIDs(
	ctx context.Context,
	env Env,
	factIDs []string,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	rows, err := env.DB.QueryContext(ctx, HydrateScopeCodeImportFileFactsByIDsQuery, factIDs, scopeID, generationID)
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
