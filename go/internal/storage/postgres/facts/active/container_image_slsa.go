// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// ListActiveContainerImageSLSAFactsQuery loads active attestation.statement,
// attestation.slsa_provenance, and attestation.signature_verification facts
// across SBOM-attestation-owned scopes using keyset pagination.
const ListActiveContainerImageSLSAFactsQuery = `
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
    COALESCE(fact.source_uri, ''),
    COALESCE(fact.source_record_id, ''),
    fact.observed_at,
    fact.is_tombstone,
    fact.payload
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind IN (
        'attestation.statement',
        'attestation.slsa_provenance',
        'attestation.signature_verification'
      )
  AND fact.source_system = 'sbom_attestation'
  AND fact.is_tombstone = FALSE
  AND (fact.domain_family = 'supply_chain' OR fact.domain_family IS NULL)
  AND generation.status = 'active'
  AND (
    $1::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($1::timestamptz, $2::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $3
`

// LoadActiveContainerImageSLSAFactsUncached performs the paginated active SLSA
// and signature-verification fact load without in-process coalescing.
func LoadActiveContainerImageSLSAFactsUncached(ctx context.Context, env Env) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActiveContainerImageSLSAFactsPage(ctx, env, cursorObservedAt, cursorFactID)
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

func listActiveContainerImageSLSAFactsPage(
	ctx context.Context,
	env Env,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	rows, err := env.DB.QueryContext(
		ctx,
		ListActiveContainerImageSLSAFactsQuery,
		cursor,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("list active container image SLSA facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active container image SLSA facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active container image SLSA facts: %w", err)
	}

	return loaded, nil
}

// ListScopeContainerImageContentEntityFactsFirstPageQuery loads the first page
// of scope-local git content_entity rows declaring container_images metadata,
// anchored on fact_records_identity_epoch_scope_gen_idx via IdentityFactFilterSQL.
const ListScopeContainerImageContentEntityFactsFirstPageQuery = `
WITH candidates AS MATERIALIZED (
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
    WHERE fact.scope_id = $1
      AND fact.generation_id = $2
      AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
      AND ` + IdentityFactFilterSQL + `
      AND fact.is_tombstone = FALSE
)
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    source_uri,
    source_record_id,
    observed_at,
    is_tombstone,
    payload
FROM candidates
WHERE fact_kind = 'content_entity'
  AND source_system = 'git'
  AND (
    payload->'entity_metadata' ? 'container_images'
    OR payload->'metadata' ? 'container_images'
  )
ORDER BY observed_at ASC, fact_id ASC
LIMIT $3
`

// ListScopeContainerImageContentEntityTailKeysQuery lists remaining scope-local
// git content_entity fact IDs past the first page cursor for PK hydration.
const ListScopeContainerImageContentEntityTailKeysQuery = `
WITH candidates AS MATERIALIZED (
    SELECT
        fact.fact_id,
        fact.fact_kind,
        fact.source_system,
        fact.observed_at,
        fact.payload
    FROM fact_records AS fact
    WHERE fact.scope_id = $1
      AND fact.generation_id = $2
      AND (fact.domain_family = 'code' OR fact.domain_family IS NULL)
      AND ` + IdentityFactFilterSQL + `
      AND fact.is_tombstone = FALSE
)
SELECT fact_id
FROM candidates
WHERE fact_kind = 'content_entity'
  AND source_system = 'git'
  AND (
    payload->'entity_metadata' ? 'container_images'
    OR payload->'metadata' ? 'container_images'
  )
  AND (observed_at, fact_id) > ($3::timestamptz, $4::text)
ORDER BY observed_at ASC, fact_id ASC
`

// HydrateScopeContainerImageContentEntityFactsByIDsQuery hydrates one bounded
// chunk of scope-local git content_entity rows by fact_id.
const HydrateScopeContainerImageContentEntityFactsByIDsQuery = `
SELECT
    fact_id,
    scope_id,
    generation_id,
    fact_kind,
    stable_fact_key,
    schema_version,
    collector_kind,
    fencing_token,
    source_confidence,
    source_system,
    source_fact_key,
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM fact_records
WHERE (domain_family = 'code' OR domain_family IS NULL)
  AND fact_id = ANY($1::text[])
  AND (scope_id || '') = $2
  AND (generation_id || '') = $3
ORDER BY observed_at ASC, fact_id ASC
`

// ListScopeContainerImageContentEntityFactsWithPageSize loads non-tombstoned
// git content_entity facts for one scope generation declaring container_images
// metadata, bounded by pageSize per query.
func ListScopeContainerImageContentEntityFactsWithPageSize(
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

	firstPage, err := listScopeContainerImageContentEntityFactsFirstPage(ctx, env, scopeID, generationID, pageSize)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < pageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := listScopeContainerImageContentEntityTailKeys(ctx, env, scopeID, generationID, last.ObservedAt.UTC(), last.FactID)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := slices.Clone(firstPage)
	for start := 0; start < len(tailIDs); start += pageSize {
		end := min(start+pageSize, len(tailIDs))
		chunk, err := hydrateScopeContainerImageContentEntityFactsByIDs(ctx, env, tailIDs[start:end], scopeID, generationID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}
	return loaded, nil
}

func listScopeContainerImageContentEntityFactsFirstPage(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	rows, err := env.DB.QueryContext(ctx, ListScopeContainerImageContentEntityFactsFirstPageQuery, scopeID, generationID, pageSize)
	if err != nil {
		return nil, fmt.Errorf("list scope container image content entity facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list scope container image content entity facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list scope container image content entity facts: %w", err)
	}
	return loaded, nil
}

func listScopeContainerImageContentEntityTailKeys(
	ctx context.Context,
	env Env,
	scopeID string,
	generationID string,
	afterObservedAt time.Time,
	afterFactID string,
) ([]string, error) {
	rows, err := env.DB.QueryContext(ctx, ListScopeContainerImageContentEntityTailKeysQuery, scopeID, generationID, afterObservedAt.UTC(), afterFactID)
	if err != nil {
		return nil, fmt.Errorf("list scope container image content entity tail keys: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var factIDs []string
	for rows.Next() {
		var factID string
		if scanErr := rows.Scan(&factID); scanErr != nil {
			return nil, fmt.Errorf("list scope container image content entity tail keys: %w", scanErr)
		}
		factIDs = append(factIDs, factID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list scope container image content entity tail keys: %w", err)
	}
	return factIDs, nil
}

func hydrateScopeContainerImageContentEntityFactsByIDs(
	ctx context.Context,
	env Env,
	factIDs []string,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	rows, err := env.DB.QueryContext(ctx, HydrateScopeContainerImageContentEntityFactsByIDsQuery, factIDs, scopeID, generationID)
	if err != nil {
		return nil, fmt.Errorf("hydrate scope container image content entity facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, len(factIDs))
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("hydrate scope container image content entity facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("hydrate scope container image content entity facts: %w", err)
	}
	return loaded, nil
}
