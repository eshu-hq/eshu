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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
)

const listActiveContainerImageSLSAFactsQuery = `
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

// ListActiveContainerImageSLSAFacts loads active attestation.statement,
// attestation.slsa_provenance, and attestation.signature_verification facts
// across SBOM-attestation-owned scopes (#5456 PR #5707 P1-b). The reducer's
// container_image_identity domain uses this as the cross-scope bridge to the
// SLSA provenance evidence: those facts are written by the SBOM-attestation
// collector in its own scope, a different scope than the OCI registry
// manifest (or Git/CI evidence) most container_image_identity refreshes run
// against, so a refresh triggered by any of those OTHER sources still needs
// to see currently-active SLSA evidence for the same digest. Without this,
// the slsa_provenance_commit identity tier could only ever apply within a
// same-scope refresh and would regress back to a weaker tier on the next
// independent OCI-only refresh.
//
// Mirrors ListActiveRepositoryFacts (facts_active_repository.go): a simple
// paginated cross-scope loader with its own dedicated partial index
// (fact_records_active_container_image_slsa_idx, migrations/075), no
// epoch-cache/fingerprint machinery — the identity-fact epoch cache
// (identity_epoch_cache.go) is reserved for the OCI/AWS/Azure/GCP/
// content_entity family this is deliberately kept separate from, so this
// change carries no risk to that cache's drift-locked partial-index
// contract (identity_epoch_cache_contract_test.go).
func (s FactStore) ListActiveContainerImageSLSAFacts(ctx context.Context) ([]facts.Envelope, error) {
	if s.database == nil {
		return nil, fmt.Errorf("fact store database is required")
	}

	// #9697: concurrent workers racing the same fleet-wide set share the
	// leader's single pass; the group retains nothing, so truth stays exact.
	res, err := s.fleetShared.doResult(ctx, sharedFleetLoadKeyContainerImageSLSA,
		func(ctx context.Context) (fleetLoadResult, error) {
			rows, err := s.loadActiveContainerImageSLSAFactsUncached(ctx)
			return fleetLoadResult{rows: rows}, err
		})
	if err != nil {
		return nil, err
	}
	return res.rows, nil
}

// loadActiveContainerImageSLSAFactsUncached performs the paginated load without sharing.
func (s FactStore) loadActiveContainerImageSLSAFactsUncached(ctx context.Context) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := s.listActiveContainerImageSLSAFactsPage(ctx, cursorObservedAt, cursorFactID)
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

func (s FactStore) listActiveContainerImageSLSAFactsPage(
	ctx context.Context,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	rows, err := s.database.QueryContext(
		ctx,
		listActiveContainerImageSLSAFactsQuery,
		cursor,
		cursorFactID,
		listFactsByKindPageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("list active container image SLSA facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, listFactsByKindPageSize)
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

// listScopeContainerImageContentEntityFactsFirstPageQuery and
// listScopeContainerImageContentEntityTailKeysQuery load scope-local git
// content_entity rows carrying container_images metadata through the existing
// migration 418 partial index fact_records_identity_epoch_scope_gen_idx
// (#12993, zero new fact_records JSONB indexes per #12922).
//
// Inside WITH candidates AS MATERIALIZED (...), matching the exact verbatim
// 7-arm identityFactFilterSQL + is_tombstone = FALSE predicate lets PostgreSQL
// prove the entire filter from fact_records_identity_epoch_scope_gen_idx with
// zero JSONB filter evaluation on the index scan, beating the non-partial
// (scope_id, generation_id, observed_at, fact_id) index even at height 3 on
// freshly committed unanalyzed generations across generic, auto, and custom
// plans. The outer CTE Scan narrows the tiny candidate set to git
// content_entity rows; scopes with < pageSize matches finish in one query, and
// larger scopes hydrate tail fact_ids in bounded PK chunks.
const listScopeContainerImageContentEntityFactsFirstPageQuery = `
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
      AND ` + identityFactFilterSQL + `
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

const listScopeContainerImageContentEntityTailKeysQuery = `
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
      AND ` + identityFactFilterSQL + `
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

const hydrateScopeContainerImageContentEntityFactsByIDsQuery = `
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

// ListScopeContainerImageContentEntityFacts loads non-tombstoned git
// content_entity facts for one scope generation that declare container_images
// metadata, anchored on fact_records_identity_epoch_scope_gen_idx (#12993).
func (s FactStore) ListScopeContainerImageContentEntityFacts(
	ctx context.Context,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	return s.listScopeContainerImageContentEntityFactsWithPageSize(ctx, scopeID, generationID, listFactsByKindPageSize)
}

func (s FactStore) listScopeContainerImageContentEntityFactsWithPageSize(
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

	firstPage, err := s.listScopeContainerImageContentEntityFactsFirstPage(ctx, scopeID, generationID, pageSize)
	if err != nil {
		return nil, err
	}
	if len(firstPage) < pageSize {
		return firstPage, nil
	}

	last := firstPage[len(firstPage)-1]
	tailIDs, err := s.listScopeContainerImageContentEntityTailKeys(ctx, scopeID, generationID, last.ObservedAt.UTC(), last.FactID)
	if err != nil {
		return nil, err
	}
	if len(tailIDs) == 0 {
		return firstPage, nil
	}

	loaded := slices.Clone(firstPage)
	for start := 0; start < len(tailIDs); start += pageSize {
		end := min(start+pageSize, len(tailIDs))
		chunk, err := s.hydrateScopeContainerImageContentEntityFactsByIDs(ctx, tailIDs[start:end], scopeID, generationID)
		if err != nil {
			return nil, err
		}
		loaded = append(loaded, chunk...)
	}
	return loaded, nil
}

func (s FactStore) listScopeContainerImageContentEntityFactsFirstPage(
	ctx context.Context,
	scopeID string,
	generationID string,
	pageSize int,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, listScopeContainerImageContentEntityFactsFirstPageQuery, scopeID, generationID, pageSize)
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

func (s FactStore) listScopeContainerImageContentEntityTailKeys(
	ctx context.Context,
	scopeID string,
	generationID string,
	afterObservedAt time.Time,
	afterFactID string,
) ([]string, error) {
	rows, err := s.database.QueryContext(ctx, listScopeContainerImageContentEntityTailKeysQuery, scopeID, generationID, afterObservedAt.UTC(), afterFactID)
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

func (s FactStore) hydrateScopeContainerImageContentEntityFactsByIDs(
	ctx context.Context,
	factIDs []string,
	scopeID string,
	generationID string,
) ([]facts.Envelope, error) {
	rows, err := s.database.QueryContext(ctx, hydrateScopeContainerImageContentEntityFactsByIDsQuery, factIDs, scopeID, generationID)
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
