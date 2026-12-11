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

// cloudResourceOriginActiveScopesSQL lists every scope whose active
// generation is status='active', in scope_id order. The materializer
// pages facts inside one (scope_id, generation_id) at a time so each
// scope slice rides fact_records_scope_generation_idx and every
// active origin fact is fetched exactly once per pass. The previous
// global fact_id keyset re-probed the scope and generation joins for
// every fact row on every page (O(N^2/500)).
const cloudResourceOriginActiveScopesSQL = `
SELECT scope.scope_id, scope.active_generation_id
FROM ingestion_scopes AS scope
JOIN scope_generations AS generation
  ON generation.scope_id = scope.scope_id
 AND generation.generation_id = scope.active_generation_id
 AND generation.status = 'active'
ORDER BY scope.scope_id`

// cloudResourceOriginScopeFactsSQL reads every fact id of one kind in
// one active (scope, generation) in a single bitmap pass over
// fact_records_scope_generation_idx (scope_id, generation_id,
// fact_kind, ...), ordered for deterministic chunking in Go. The
// materializer chunks the ids into upsert pages itself, so no fact is
// fetched twice and no page query ever rescans fact_records under a
// fact_id keyset (migration 229's index is partial on unrelated kinds
// and cannot serve these legs).
const cloudResourceOriginScopeFactsSQL = `
SELECT f.fact_id
FROM fact_records AS f
WHERE f.fact_kind = $1
  AND f.scope_id = $2
  AND f.generation_id = $3
ORDER BY f.fact_id`

// cloudResourceOriginFactKinds is the per-scope slice order. One kind
// per slice keeps the predicate an exact prefix of
// fact_records_scope_generation_idx.
var cloudResourceOriginFactKinds = []string{
	"reducer_cloud_resource_identity",
	"terraform_state_resource",
}

// cloudResourceOriginLegsForKind returns the legs one fact kind can
// emit: identity facts own the two identity legs, tfstate facts the
// three tfstate legs, and an unknown (mixed) kind owns all five so
// no previously materialized leg escapes reconciliation.
func cloudResourceOriginLegsForKind(kind string) []string {
	switch kind {
	case "reducer_cloud_resource_identity":
		return []string{"identity_uid", "identity_raw"}
	case "terraform_state_resource":
		return []string{"tfstate_scan", "tfstate_arn", "tfstate_mc"}
	default:
		return []string{
			"identity_uid", "identity_raw",
			"tfstate_scan", "tfstate_arn", "tfstate_mc",
		}
	}
}

// cloudResourceOriginCandidateKeys expands one page's fact ids
// against only its kind's legs into the parallel (leg, fact_id)
// arrays the reconciled delete joins on the satellite PK.
func cloudResourceOriginCandidateKeys(kind string, factIDs []string) ([]string, []string) {
	legs := cloudResourceOriginLegsForKind(kind)
	candLegs := make([]string, 0, len(legs)*len(factIDs))
	candFactIDs := make([]string, 0, len(legs)*len(factIDs))
	for _, factID := range factIDs {
		for _, leg := range legs {
			candLegs = append(candLegs, leg)
			candFactIDs = append(candFactIDs, factID)
		}
	}
	return candLegs, candFactIDs
}

// cloudResourceOriginUpsertSQL expands one page of source facts into the
// five origin legs and, in the same statement, deletes any previously
// materialized leg for those facts that this page no longer emits.
// Without the reconciled delete, an in-place fact_records payload update
// that narrows a fact (raw_identity blanked, attributes.arn dropped,
// mode flipped to data) leaves the orphaned leg behind until the fact
// itself disappears. Identity legs require a non-blank
// management_origin but store the RAW cloud_resource_uid and
// management_origin values: readers equality-match them against the
// raw jsonb expressions indexed by migrations 118/468/470, and trim
// only in SELECT output, so a whitespace-padded input behaves
// identically on the legacy and stamped paths. Tfstate legs
// require managed mode (the satellite has no mode column, so mode is
// materialization-time). Tombstone is carried, not filtered, so a
// tombstone flip updates in place. The reconciled delete joins the
// parallel candidate (leg, fact_id) arrays in $3/$4 — the page's
// fact ids expanded against only its kind's legs by
// cloudResourceOriginCandidateKeys — on the (leg, fact_id) PK. A
// paired ANY on leg/fact_id instead tricks the pre-ANALYZE planner
// into cloud_resource_origin_inputs_match_idx on both custom and
// generic plans. Returns (rows upserted, rows reconciled away).
var cloudResourceOriginUpsertSQL = `
WITH emitted AS MATERIALIZED (
    SELECT 'identity_uid' AS leg,
           f.payload->>'cloud_resource_uid' AS match_key,
           f.fact_id, f.scope_id, f.generation_id,
           f.payload->>'management_origin' AS management_origin,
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
           f.payload->>'management_origin',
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
), upserted AS (
INSERT INTO cloud_resource_origin_inputs
    (leg, match_key, fact_id, scope_id, generation_id, management_origin,
     config_repo_id, observed_at, is_tombstone, updated_at)
SELECT leg, match_key, fact_id, scope_id, generation_id, management_origin,
       config_repo_id, observed_at, is_tombstone, $2
FROM emitted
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
       EXCLUDED.observed_at, EXCLUDED.is_tombstone)
RETURNING leg
), reconciled AS (
DELETE FROM cloud_resource_origin_inputs AS existing
USING (SELECT k.leg, k.fact_id
       FROM unnest($3::text[], $4::text[]) AS k(leg, fact_id)) AS keys
WHERE existing.leg = keys.leg
  AND existing.fact_id = keys.fact_id
  AND NOT EXISTS (
      SELECT 1 FROM emitted AS e
      WHERE e.leg = existing.leg
        AND e.fact_id = existing.fact_id
        AND e.match_key IS NOT NULL
  )
RETURNING existing.leg
)
SELECT (SELECT count(*)::bigint FROM upserted),
       (SELECT count(*)::bigint FROM reconciled)`

// cloudResourceOriginMarkSQL records the materializer marker on the
// first pass and refreshes completed_at on every later successful
// repair pass, so the marker doubles as the last-success freshness
// signal: an operator (or alert) can read one row to tell a stalled
// repair loop from a healthy one after initial completion.
const cloudResourceOriginMarkSQL = `
INSERT INTO graph_node_owner_backfill_state (backfill_key, completed_at)
VALUES ($1, $2)
ON CONFLICT (backfill_key) DO UPDATE SET completed_at = EXCLUDED.completed_at`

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
	scopes, err := m.activeScopes(ctx)
	if err != nil {
		return CloudResourceOriginMaterializeResult{}, err
	}
	for _, scope := range scopes {
		for _, kind := range cloudResourceOriginFactKinds {
			factIDs, err := m.scopeFactIDs(ctx, kind, scope)
			if err != nil {
				return CloudResourceOriginMaterializeResult{}, err
			}
			for start := 0; start < len(factIDs); start += cloudResourceOriginPageSize {
				page := factIDs[start:min(start+cloudResourceOriginPageSize, len(factIDs))]
				upserted, reconciled, err := m.upsertPage(ctx, kind, page, now)
				if err != nil {
					return CloudResourceOriginMaterializeResult{}, err
				}
				result.Pages++
				result.RowsUpserted += upserted
				result.RowsPruned += reconciled
			}
		}
	}
	pruned, err := m.pruneStale(ctx)
	if err != nil {
		return CloudResourceOriginMaterializeResult{}, err
	}
	result.RowsPruned += pruned
	// Recorded on the first pass; refreshed on every successful repair
	// pass as the last-success freshness signal.
	if _, err := m.DB.ExecContext(ctx, cloudResourceOriginMarkSQL, CloudResourceOriginInputsKey, now); err != nil {
		return CloudResourceOriginMaterializeResult{}, fmt.Errorf("mark cloud resource origin inputs complete: %w", err)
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

type cloudResourceOriginActiveScope struct {
	scopeID      string
	generationID string
}

func (m CloudResourceOriginMaterializer) activeScopes(ctx context.Context) ([]cloudResourceOriginActiveScope, error) {
	rows, err := m.DB.QueryContext(ctx, cloudResourceOriginActiveScopesSQL)
	if err != nil {
		return nil, fmt.Errorf("list active scopes for cloud resource origin inputs: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var scopes []cloudResourceOriginActiveScope
	for rows.Next() {
		var scope cloudResourceOriginActiveScope
		if err := rows.Scan(&scope.scopeID, &scope.generationID); err != nil {
			return nil, fmt.Errorf("scan active scope for cloud resource origin inputs: %w", err)
		}
		scopes = append(scopes, scope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active scopes for cloud resource origin inputs: %w", err)
	}
	return scopes, nil
}

func (m CloudResourceOriginMaterializer) scopeFactIDs(ctx context.Context, kind string, scope cloudResourceOriginActiveScope) ([]string, error) {
	rows, err := m.DB.QueryContext(ctx, cloudResourceOriginScopeFactsSQL, kind, scope.scopeID, scope.generationID)
	if err != nil {
		return nil, fmt.Errorf("list cloud resource origin facts for scope %q kind %q: %w", scope.scopeID, kind, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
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

func (m CloudResourceOriginMaterializer) upsertPage(ctx context.Context, kind string, factIDs []string, now time.Time) (int64, int64, error) {
	candLegs, candFactIDs := cloudResourceOriginCandidateKeys(kind, factIDs)
	rows, err := m.DB.QueryContext(ctx, cloudResourceOriginUpsertSQL, factIDs, now, candLegs, candFactIDs)
	if err != nil {
		return 0, 0, fmt.Errorf("upsert cloud resource origin inputs after %q: %w", factIDs[0], err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, 0, fmt.Errorf("upsert cloud resource origin inputs after %q: %w", factIDs[0], err)
		}
		return 0, 0, fmt.Errorf("upsert cloud resource origin inputs after %q: no count row", factIDs[0])
	}
	var upserted, reconciled int64
	if err := rows.Scan(&upserted, &reconciled); err != nil {
		return 0, 0, fmt.Errorf("scan upserted cloud resource origin input counts: %w", err)
	}
	return upserted, reconciled, nil
}
