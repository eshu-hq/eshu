// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package active

import (
	"context"
	"fmt"
	"time"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/facts/overlay"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// ListActiveJVMReachabilityFactsQuery loads active Java/Kotlin/Scala file
// facts matching repository IDs and API package prefixes.
const ListActiveJVMReachabilityFactsQuery = `
WITH api_packages AS (
	SELECT LOWER(BTRIM(api_package)) AS api_package
	FROM UNNEST($2::text[]) AS api_package(api_package)
	WHERE BTRIM(api_package) <> ''
)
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
WHERE fact.domain_family = 'code'
  AND fact.fact_kind = 'file'
  AND fact.source_system = 'git'
  AND fact.is_tombstone = FALSE
  AND generation.status = 'active'
  AND fact.payload->>'repo_id' = ANY($1::text[])
  AND (
      LOWER(COALESCE(fact.payload->'parsed_file_data'->>'lang', '')) IN ('java', 'kotlin', 'scala')
      OR fact.payload->>'relative_path' LIKE '%.java'
      OR fact.payload->>'relative_path' LIKE '%.kt'
      OR fact.payload->>'relative_path' LIKE '%.kts'
      OR fact.payload->>'relative_path' LIKE '%.scala'
      OR fact.payload->>'relative_path' LIKE '%.sc'
  )
  AND EXISTS (
      SELECT 1
      FROM api_packages
      WHERE EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'imports') = 'array'
                THEN fact.payload->'parsed_file_data'->'imports'
                ELSE '[]'::jsonb
              END
          ) AS item(value)
          CROSS JOIN LATERAL (
              VALUES
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'source', ''), '/', '.'), '#', '.'), ' ', '.'))),
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'name', ''), '/', '.'), '#', '.'), ' ', '.'))),
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'full_import_name', ''), '/', '.'), '#', '.'), ' ', '.')))
          ) AS extracted(jvm_reachability_value)
          WHERE jvm_reachability_value = api_package
             OR jvm_reachability_value LIKE api_package || '.%'
             OR jvm_reachability_value LIKE '%.' || api_package || '.%'
      )
      OR EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'function_calls') = 'array'
                THEN fact.payload->'parsed_file_data'->'function_calls'
                ELSE '[]'::jsonb
              END
          ) AS item(value)
          CROSS JOIN LATERAL (
              VALUES
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'full_name', ''), '/', '.'), '#', '.'), ' ', '.'))),
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'inferred_obj_type', ''), '/', '.'), '#', '.'), ' ', '.'))),
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'name', ''), '/', '.'), '#', '.'), ' ', '.')))
          ) AS extracted(jvm_reachability_value)
          WHERE jvm_reachability_value = api_package
             OR jvm_reachability_value LIKE api_package || '.%'
             OR jvm_reachability_value LIKE '%.' || api_package || '.%'
      )
      OR EXISTS (
          SELECT 1
          FROM jsonb_array_elements(
              CASE
                WHEN jsonb_typeof(fact.payload->'parsed_file_data'->'function_calls_scip') = 'array'
                THEN fact.payload->'parsed_file_data'->'function_calls_scip'
                ELSE '[]'::jsonb
              END
          ) AS item(value)
          CROSS JOIN LATERAL (
              VALUES
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'callee_symbol', ''), '/', '.'), '#', '.'), ' ', '.'))),
                (LOWER(REPLACE(REPLACE(REPLACE(COALESCE(item.value->>'callee_name', ''), '/', '.'), '#', '.'), ' ', '.')))
          ) AS extracted(jvm_reachability_value)
          WHERE jvm_reachability_value = api_package
             OR jvm_reachability_value LIKE api_package || '.%'
             OR jvm_reachability_value LIKE '%.' || api_package || '.%'
      )
  )
  AND (
    $3::timestamptz IS NULL
    OR (fact.observed_at, fact.fact_id) > ($3::timestamptz, $4::text)
  )
ORDER BY fact.observed_at ASC, fact.fact_id ASC
LIMIT $5
`

// JVMReachabilityDeltaOverlayScopeParam binds the candidate base generation
// IDs in the derived base text ($1-$5 are repositories, API packages, keyset
// cursor, and page size).
const JVMReachabilityDeltaOverlayScopeParam = 6

func jvmReachabilityDeltaOverlayTelemetry(instruments *telemetry.Instruments) overlay.Telemetry {
	sink := overlay.Telemetry{
		Read:      "jvm_reachability",
		Subject:   "JVM reachability read",
		SpanEvent: "jvm_reachability_read.delta_union",
	}
	if instruments != nil {
		sink.Counter = instruments.JVMReachabilityReadDeltaUnion
	}
	return sink
}

// ListActiveJVMReachabilityFacts loads active Java/Kotlin/Scala parser and
// SCIP file facts for repositories with Maven or Gradle package evidence,
// overlaying delta-active scopes onto their base full generations under one
// read-only repeatable-read snapshot.
func ListActiveJVMReachabilityFacts(
	ctx context.Context,
	env Env,
	filter contractsupply.JVMReachabilityFactFilter,
) ([]facts.Envelope, error) {
	if env.DB == nil {
		return nil, fmt.Errorf("fact store database is required")
	}
	filter.RepositoryIDs = pgshared.CleanStringFilterValues(filter.RepositoryIDs)
	filter.APIPackages = pgshared.CleanStringFilterValues(filter.APIPackages)
	if len(filter.RepositoryIDs) == 0 || len(filter.APIPackages) == 0 {
		return nil, nil
	}

	baseQuery, err := overlay.DeriveBaseQuery(
		ListActiveJVMReachabilityFactsQuery, JVMReachabilityDeltaOverlayScopeParam,
	)
	if err != nil {
		return nil, err
	}
	query, err := ProtectedImpactStaticFactSQL(env.StaticSnapshot, ListActiveJVMReachabilityFactsQuery)
	if err != nil {
		return nil, err
	}
	if baseQuery, err = ProtectedImpactStaticFactSQL(env.StaticSnapshot, baseQuery); err != nil {
		return nil, err
	}
	sink := jvmReachabilityDeltaOverlayTelemetry(env.Instruments)
	var loaded []facts.Envelope
	err = overlay.WithSnapshot(ctx, env.overlayEnv(), func(snapshot *overlay.Snapshot) error {
		snapEnv := snapshot.Env()
		active, err := listJVMReachabilityFactPages(ctx, snapEnv.DB, query, filter.RepositoryIDs, filter.APIPackages, nil)
		if err != nil {
			return err
		}
		targets, err := snapshot.DeltaTargets(ctx)
		if err != nil {
			overlay.RecordFailure(ctx, sink)
			return err
		}
		var base []facts.Envelope
		if baseGenerations, runBase := overlay.BaseGenerations(targets); runBase {
			base, err = listJVMReachabilityFactPages(ctx, snapEnv.DB, baseQuery, filter.RepositoryIDs, filter.APIPackages, baseGenerations)
			if err != nil {
				overlay.RecordFailure(ctx, sink)
				return err
			}
		}
		loaded, err = overlay.Base(ctx, snapEnv, sink, targets, active, base)
		return err
	})
	if err != nil {
		return nil, err
	}
	return loaded, nil
}

func listJVMReachabilityFactPages(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	repositoryIDs []string,
	apiPackages []string,
	baseGenerationIDs []string,
) ([]facts.Envelope, error) {
	var loaded []facts.Envelope
	var cursorObservedAt *time.Time
	var cursorFactID string
	for {
		page, err := listActiveJVMReachabilityFactsPage(
			ctx,
			queryer,
			query,
			repositoryIDs,
			apiPackages,
			baseGenerationIDs,
			cursorObservedAt,
			cursorFactID,
		)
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

func listActiveJVMReachabilityFactsPage(
	ctx context.Context,
	queryer db.Queryer,
	query string,
	repositoryIDs []string,
	apiPackages []string,
	baseGenerationIDs []string,
	cursorObservedAt *time.Time,
	cursorFactID string,
) ([]facts.Envelope, error) {
	var cursor any
	if cursorObservedAt != nil {
		cursor = cursorObservedAt.UTC()
	}

	args := []any{
		repositoryIDs,
		apiPackages,
		cursor,
		cursorFactID,
		pgshared.ListFactsByKindPageSize,
	}
	if baseGenerationIDs != nil {
		args = append(args, baseGenerationIDs)
	}
	rows, err := queryer.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list active JVM reachability facts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	loaded := make([]facts.Envelope, 0, pgshared.ListFactsByKindPageSize)
	for rows.Next() {
		envelope, scanErr := backfill.ScanTypedFileEnvelope(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("list active JVM reachability facts: %w", scanErr)
		}
		loaded = append(loaded, envelope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list active JVM reachability facts: %w", err)
	}
	return loaded, nil
}
