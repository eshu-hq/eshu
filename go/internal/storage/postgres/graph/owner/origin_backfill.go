// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

// CloudResourceOriginInputsKey names the graph_node_owner_backfill_state
// marker for the #12444 cloud_resource_origin_inputs materializer. Readers
// use the origin-inputs query path only once both this marker and
// CloudResourceStampBackfillKey exist; a future input shape change needs a
// new key so populated installs re-run the materializer before readers
// trust the new legs.
const CloudResourceOriginInputsKey = "cloud_resource_origin_inputs:v1"

// cloudResourceOriginPageSize bounds one materializer page of source facts.
const cloudResourceOriginPageSize = 500

const cloudResourceOriginPageSQL = `
SELECT f.fact_id
FROM fact_records AS f
JOIN ingestion_scopes AS scope
  ON scope.scope_id = f.scope_id
 AND scope.active_generation_id = f.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = f.generation_id
 AND generation.status = 'active'
WHERE f.fact_kind IN ('reducer_cloud_resource_identity', 'terraform_state_resource')
  AND f.fact_id > $1
ORDER BY f.fact_id
LIMIT $2`

// cloudResourceOriginUpsertSQL expands one page of source facts into the
// five origin legs. Identity legs require a non-blank management_origin
// (the legacy origin predicates); tfstate legs require managed mode (the
// satellite has no mode column, so mode is materialization-time, with the
// repair prune deleting legs whose fact flips to data mode). Tombstone is
// carried, not filtered, so a tombstone flip updates in place.
var cloudResourceOriginUpsertSQL = `
INSERT INTO cloud_resource_origin_inputs
    (leg, match_key, fact_id, scope_id, generation_id, management_origin,
     config_repo_id, observed_at, is_tombstone, updated_at)
SELECT leg, match_key, fact_id, scope_id, generation_id, management_origin,
       config_repo_id, observed_at, is_tombstone, $2
FROM (
    SELECT 'identity_uid' AS leg,
           NULLIF(btrim(f.payload->>'cloud_resource_uid'), '') AS match_key,
           f.fact_id, f.scope_id, f.generation_id,
           NULLIF(btrim(f.payload->>'management_origin'), '') AS management_origin,
           '' AS config_repo_id, f.observed_at, f.is_tombstone
    FROM fact_records AS f
    WHERE f.fact_id = ANY($1::text[])
      AND f.fact_kind = 'reducer_cloud_resource_identity'
      AND NULLIF(btrim(f.payload->>'cloud_resource_uid'), '') IS NOT NULL
      AND NULLIF(btrim(f.payload->>'management_origin'), '') IS NOT NULL
    UNION ALL
    SELECT 'identity_raw',
           ` + migrations.CloudResourceIdentityRawIdentitySQL("f.") + `,
           f.fact_id, f.scope_id, f.generation_id,
           NULLIF(btrim(f.payload->>'management_origin'), ''),
           '', f.observed_at, f.is_tombstone
    FROM fact_records AS f
    WHERE f.fact_id = ANY($1::text[])
      AND f.fact_kind = 'reducer_cloud_resource_identity'
      AND btrim(COALESCE(f.payload->>'raw_identity', '')) <> ''
      AND NULLIF(btrim(f.payload->>'management_origin'), '') IS NOT NULL
    UNION ALL
    SELECT 'tfstate_scan',
           ` + migrations.CloudTFStateScanKeySQL("f") + `,
           f.fact_id, f.scope_id, f.generation_id, NULL,
           ` + migrations.CloudTFStateConfigRepoSQL("f.") + `,
           f.observed_at, f.is_tombstone
    FROM fact_records AS f
    WHERE f.fact_id = ANY($1::text[])
      AND f.fact_kind = 'terraform_state_resource'
      AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed'
      AND (` + migrations.CloudTFStateScanKeySQL("f") + `) IS NOT NULL
    UNION ALL
    SELECT 'tfstate_arn',
           f.payload->'attributes'->>'arn',
           f.fact_id, f.scope_id, f.generation_id, NULL,
           ` + migrations.CloudTFStateConfigRepoSQL("f.") + `,
           f.observed_at, f.is_tombstone
    FROM fact_records AS f
    WHERE f.fact_id = ANY($1::text[])
      AND f.fact_kind = 'terraform_state_resource'
      AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed'
      AND btrim(COALESCE(f.payload->'attributes'->>'arn', '')) <> ''
    UNION ALL
    SELECT 'tfstate_mc',
           ` + migrations.CloudTFStateIdentitySQL("f") + `,
           f.fact_id, f.scope_id, f.generation_id, NULL,
           ` + migrations.CloudTFStateConfigRepoSQL("f.") + `,
           f.observed_at, f.is_tombstone
    FROM fact_records AS f
    WHERE f.fact_id = ANY($1::text[])
      AND f.fact_kind = 'terraform_state_resource'
      AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed'
      AND ` + migrations.CloudTFStateMultiCloudPredicateSQL("f") + `
      AND (` + migrations.CloudTFStateIdentitySQL("f") + `) IS NOT NULL
) AS legs
WHERE match_key IS NOT NULL
ON CONFLICT (leg, fact_id) DO UPDATE SET
    match_key = EXCLUDED.match_key,
    scope_id = EXCLUDED.scope_id,
    generation_id = EXCLUDED.generation_id,
    management_origin = EXCLUDED.management_origin,
    config_repo_id = EXCLUDED.config_repo_id,
    observed_at = EXCLUDED.observed_at,
    is_tombstone = EXCLUDED.is_tombstone,
    updated_at = EXCLUDED.updated_at
WHERE (cloud_resource_origin_inputs.match_key,
       cloud_resource_origin_inputs.scope_id,
       cloud_resource_origin_inputs.generation_id,
       cloud_resource_origin_inputs.management_origin,
       cloud_resource_origin_inputs.config_repo_id,
       cloud_resource_origin_inputs.observed_at,
       cloud_resource_origin_inputs.is_tombstone)
      IS DISTINCT FROM
      (EXCLUDED.match_key, EXCLUDED.scope_id, EXCLUDED.generation_id,
       EXCLUDED.management_origin, EXCLUDED.config_repo_id,
       EXCLUDED.observed_at, EXCLUDED.is_tombstone)`

// cloudResourceOriginPruneSQL deletes one page of input rows whose source
// generation is no longer active or whose source fact no longer qualifies
// for its leg family (origin blanked, tfstate mode flipped to data, fact
// deleted). Query-time active and grant checks already hide such rows;
// pruning bounds table growth.
const cloudResourceOriginPruneSQL = `
DELETE FROM cloud_resource_origin_inputs
WHERE (leg, fact_id) IN (
    SELECT i.leg, i.fact_id
    FROM cloud_resource_origin_inputs AS i
    WHERE NOT EXISTS (
        SELECT 1 FROM ingestion_scopes AS scope
        JOIN scope_generations AS generation
          ON generation.scope_id = scope.scope_id
         AND generation.generation_id = scope.active_generation_id
         AND generation.status = 'active'
        WHERE scope.scope_id = i.scope_id
          AND scope.active_generation_id = i.generation_id
    ) OR NOT EXISTS (
        SELECT 1 FROM fact_records AS f
        WHERE f.fact_id = i.fact_id
          AND f.scope_id = i.scope_id
          AND f.generation_id = i.generation_id
          AND (
              (i.leg IN ('identity_uid', 'identity_raw')
               AND f.fact_kind = 'reducer_cloud_resource_identity'
               AND NULLIF(btrim(f.payload->>'management_origin'), '') IS NOT NULL)
              OR
              (i.leg IN ('tfstate_scan', 'tfstate_arn', 'tfstate_mc')
               AND f.fact_kind = 'terraform_state_resource'
               AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed')
          )
    )
    ORDER BY i.leg, i.fact_id
    LIMIT 500
)`

// CloudResourceOriginInputsComplete reports whether the #12444 origin
// inputs materializer marker exists (one primary-key probe, per request).
func CloudResourceOriginInputsComplete(ctx context.Context, queryer db.Queryer) (bool, error) {
	if queryer == nil {
		return false, fmt.Errorf("cloud resource origin inputs queryer is required")
	}
	rows, err := queryer.QueryContext(ctx, cloudResourceStampBackfillCompleteSQL, CloudResourceOriginInputsKey)
	if err != nil {
		return false, fmt.Errorf("check cloud resource origin inputs completion: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var complete bool
	if err := rows.Scan(&complete); err != nil {
		return false, fmt.Errorf("scan cloud resource origin inputs completion: %w", err)
	}
	return complete, nil
}

// CloudResourceOriginMaterializeResult reports what one Run did.
type CloudResourceOriginMaterializeResult struct {
	AlreadyComplete bool
	RowsUpserted    int64
	RowsPruned      int64
	Pages           int
	Duration        time.Duration
}

// CloudResourceOriginMaterializer expands active-generation identity and
// tfstate facts into cloud_resource_origin_inputs, then records
// CloudResourceOriginInputsKey. Every page upsert is idempotent and the
// marker insert is ON CONFLICT DO NOTHING, so several reducer replicas may
// run it at once. A marker-present Run is the periodic repair: it re-runs
// the active pass (picking up new generations) and prunes rows whose
// generation is no longer active. Freshness: origin reflects inputs as of
// the last completed pass; active-generation and grant checks stay
// query-time, so lag can only delay adoption of a new generation's inputs,
// never resurrect a superseded generation or cross a grant.
type CloudResourceOriginMaterializer struct {
	DB     db.ExecQueryer
	Logger *slog.Logger
	Now    func() time.Time
}

// Run materializes every active origin fact in fact_id keyset pages,
// prunes stale rows, and records the marker only after a full pass.
func (m CloudResourceOriginMaterializer) Run(ctx context.Context) (CloudResourceOriginMaterializeResult, error) {
	if m.DB == nil {
		return CloudResourceOriginMaterializeResult{}, fmt.Errorf("cloud resource origin materializer database is required")
	}
	started := time.Now()
	complete, err := CloudResourceOriginInputsComplete(ctx, m.DB)
	if err != nil {
		return CloudResourceOriginMaterializeResult{}, err
	}
	now := time.Now().UTC()
	if m.Now != nil {
		now = m.Now().UTC()
	}
	result := CloudResourceOriginMaterializeResult{AlreadyComplete: complete}
	afterFact := ""
	for {
		factIDs, err := m.pageFactIDs(ctx, afterFact)
		if err != nil {
			return CloudResourceOriginMaterializeResult{}, err
		}
		if len(factIDs) == 0 {
			break
		}
		upserted, err := m.upsertPage(ctx, factIDs, now)
		if err != nil {
			return CloudResourceOriginMaterializeResult{}, err
		}
		result.Pages++
		result.RowsUpserted += upserted
		afterFact = factIDs[len(factIDs)-1]
		if len(factIDs) < cloudResourceOriginPageSize {
			break
		}
	}
	pruned, err := m.pruneStale(ctx)
	if err != nil {
		return CloudResourceOriginMaterializeResult{}, err
	}
	result.RowsPruned = pruned
	if !complete {
		if _, err := m.DB.ExecContext(ctx, cloudResourceStampMarkSQL, CloudResourceOriginInputsKey, now); err != nil {
			return CloudResourceOriginMaterializeResult{}, fmt.Errorf("mark cloud resource origin inputs complete: %w", err)
		}
	}
	result.Duration = time.Since(started)
	logger := m.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if complete {
		if result.RowsUpserted > 0 || result.RowsPruned > 0 {
			logger.InfoContext(ctx, "cloud resource origin inputs repaired post-marker rows",
				"event_name", "cloud_resource_origin.materialize.post_marker_repair",
				"pages", result.Pages,
				"rows_upserted", result.RowsUpserted,
				"rows_pruned", result.RowsPruned,
				"duration_seconds", result.Duration.Seconds(),
			)
		}
		return result, nil
	}
	logger.InfoContext(ctx, "cloud resource origin inputs materialized",
		"event_name", "cloud_resource_origin.materialize",
		"pages", result.Pages,
		"rows_upserted", result.RowsUpserted,
		"rows_pruned", result.RowsPruned,
		"duration_seconds", result.Duration.Seconds(),
	)
	return result, nil
}

func (m CloudResourceOriginMaterializer) pageFactIDs(ctx context.Context, afterFact string) ([]string, error) {
	rows, err := m.DB.QueryContext(ctx, cloudResourceOriginPageSQL, afterFact, cloudResourceOriginPageSize)
	if err != nil {
		return nil, fmt.Errorf("page cloud resource origin facts after %q: %w", afterFact, err)
	}
	defer func() { _ = rows.Close() }()
	ids := make([]string, 0, cloudResourceOriginPageSize)
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scan cloud resource origin fact id: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource origin fact ids: %w", err)
	}
	return ids, nil
}

func (m CloudResourceOriginMaterializer) upsertPage(ctx context.Context, factIDs []string, now time.Time) (int64, error) {
	res, err := m.DB.ExecContext(ctx, cloudResourceOriginUpsertSQL, factIDs, now)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud resource origin inputs after %q: %w", factIDs[0], err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("count upserted cloud resource origin inputs: %w", err)
	}
	return n, nil
}

func (m CloudResourceOriginMaterializer) pruneStale(ctx context.Context) (int64, error) {
	var total int64
	for {
		res, err := m.DB.ExecContext(ctx, cloudResourceOriginPruneSQL)
		if err != nil {
			return 0, fmt.Errorf("prune cloud resource origin inputs: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count pruned cloud resource origin inputs: %w", err)
		}
		total += n
		if n < cloudResourceOriginPageSize {
			return total, nil
		}
	}
}
