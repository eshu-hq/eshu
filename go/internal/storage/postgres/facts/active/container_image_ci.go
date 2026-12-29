// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

const (
	listActiveContainerImageCIRunArmSQL      = `fact.fact_kind = 'ci.run' AND fact.source_system = 'ci_cd_run'`
	listActiveContainerImageCIArtifactArmSQL = `fact.fact_kind = 'ci.artifact' AND fact.source_system = 'ci_cd_run'
        AND fact.payload->>'artifact_type' = 'container_image'`
)

// ListActiveContainerImageCIFactsFilterSQL composes the ci.run and container
// image ci.artifact arms matching migration 081's partial index predicate.
const ListActiveContainerImageCIFactsFilterSQL = `(
    (` + listActiveContainerImageCIRunArmSQL + `)
    OR (` + listActiveContainerImageCIArtifactArmSQL + `)
  )`

// ListActiveContainerImageCIRunRepositoryFilterSQL is the unqualified partial
// index predicate matching migration 082
// (fact_records_active_container_image_ci_run_repository_idx).
const ListActiveContainerImageCIRunRepositoryFilterSQL = `fact_kind = 'ci.run'
      AND source_system = 'ci_cd_run'
      AND is_tombstone = FALSE`

const listActiveContainerImageCIRunRepositoryFilterSQLQualified = `fact.fact_kind = 'ci.run'
      AND fact.source_system = 'ci_cd_run'
      AND fact.is_tombstone = FALSE`

// ListActiveContainerImageCIFactsQuery pushes the owning repository down into
// Postgres as a two-branch UNION ALL over a MATERIALIZED owned_runs CTE so
// ci.run drives off migration 082 and ci.artifact joins back on scope/run keys.
const ListActiveContainerImageCIFactsQuery = `
WITH owned_runs AS MATERIALIZED (
    SELECT
        fact.scope_id,
        fact.payload->>'provider' AS provider,
        fact.payload->>'run_id' AS run_id,
        COALESCE(NULLIF(fact.payload->>'run_attempt', ''), '1') AS run_attempt
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE ` + listActiveContainerImageCIRunRepositoryFilterSQLQualified + `
      AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)
      AND generation.status = 'active'
      AND fact.payload->>'repository_id' = $1
),
candidates AS (
    SELECT
        fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
        fact.stable_fact_key, fact.schema_version, fact.collector_kind,
        fact.fencing_token, fact.source_confidence, fact.source_system,
        fact.source_fact_key, fact.source_uri, fact.source_record_id,
        fact.observed_at, fact.is_tombstone, fact.payload
    FROM fact_records AS fact
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE ` + listActiveContainerImageCIRunRepositoryFilterSQLQualified + `
      AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)
      AND generation.status = 'active'
      AND fact.payload->>'repository_id' = $1

    UNION ALL

    SELECT
        fact.fact_id, fact.scope_id, fact.generation_id, fact.fact_kind,
        fact.stable_fact_key, fact.schema_version, fact.collector_kind,
        fact.fencing_token, fact.source_confidence, fact.source_system,
        fact.source_fact_key, fact.source_uri, fact.source_record_id,
        fact.observed_at, fact.is_tombstone, fact.payload
    FROM fact_records AS fact
    JOIN owned_runs
      ON owned_runs.scope_id = fact.scope_id
     AND owned_runs.provider = fact.payload->>'provider'
     AND owned_runs.run_id = fact.payload->>'run_id'
     AND owned_runs.run_attempt = COALESCE(NULLIF(fact.payload->>'run_attempt', ''), '1')
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = fact.scope_id
     AND scope.active_generation_id = fact.generation_id
    JOIN scope_generations AS generation
      ON generation.scope_id = fact.scope_id
     AND generation.generation_id = fact.generation_id
    WHERE ` + listActiveContainerImageCIArtifactArmSQL + `
      AND (fact.domain_family = 'kubernetes_runtime' OR fact.domain_family IS NULL)
      AND fact.is_tombstone = FALSE
      AND generation.status = 'active'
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
    COALESCE(source_uri, ''),
    COALESCE(source_record_id, ''),
    observed_at,
    is_tombstone,
    payload
FROM candidates
WHERE (
    $2::timestamptz IS NULL
    OR (observed_at, fact_id) > ($2::timestamptz, $3::text)
  )
ORDER BY observed_at ASC, fact_id ASC
LIMIT $4
`

// ListActiveContainerImageCIFacts loads active ci.run and container-image
// ci.artifact facts owned by ownerRepositoryID. A blank ownerRepositoryID
// returns immediately without querying.
func ListActiveContainerImageCIFacts(ctx context.Context, env Env, ownerRepositoryID string) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	if ownerRepositoryID == "" {
		return nil, nil
	}

	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActiveContainerImageCIFactsPage(ctx, env, ownerRepositoryID, cursorObservedAt, cursorFactID)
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

func listActiveContainerImageCIFactsPage(
	ctx context.Context,
	env Env,
	ownerRepositoryID string,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	rows, err := env.DB.QueryContext(
		ctx,
		ListActiveContainerImageCIFactsQuery,
		ownerRepositoryID,
		cursor,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	)
	if err != nil {
		return nil, fmt.Errorf("list active container image CI facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanFactEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active container image CI facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active container image CI facts: %w", err)
	}

	return loaded, nil
}
