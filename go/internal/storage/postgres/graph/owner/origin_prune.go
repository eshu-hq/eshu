// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"fmt"
)

// Pruning is split in two, and both halves walk the table once in
// (leg, fact_id) keyset order: pagePruneKeys reads one 500-key page
// off the primary key, the delete re-probes exactly those keys, and
// the cursor advances past the PAGE tail (not the deleted tail), so
// live rows are visited once and one steady-state pass is O(N)
// instead of rescanning from the top per delete batch. Each delete
// statement judges only its own 500 keys against the live
// ingestion_scopes/scope_generations or fact_records primary keys
// in its own snapshot — there is no cross-batch stale scope
// snapshot, so a generation activated concurrently is never pruned
// by an older view, and no two-column join estimate can collapse
// the whole table into one nested-loop anti join. Query-time
// active and grant checks already hide stale rows; pruning bounds
// table growth.
//
// Both deletes join ONLY the exact (leg, fact_id) page keys.
// Carrying redundant paired ANY predicates on leg and fact_id
// alongside that join instead tricks the pre-ANALYZE PG18 planner
// into cloud_resource_origin_inputs_match_idx: a full match_idx
// scan on custom plans and a per-key full-leg scan on the cached
// generic plan. The parallel unnest pair alone probes
// cloud_resource_origin_inputs_pkey on both plan shapes.
const cloudResourceOriginGenerationPruneSQL = `
DELETE FROM cloud_resource_origin_inputs AS i
USING (SELECT k.leg, k.fact_id
       FROM unnest($1::text[], $2::text[]) AS k(leg, fact_id)) AS keys
WHERE i.leg = keys.leg
  AND i.fact_id = keys.fact_id
  AND NOT EXISTS (
      SELECT 1 FROM ingestion_scopes AS scope
      JOIN scope_generations AS generation
        ON generation.scope_id = scope.scope_id
       AND generation.generation_id = scope.active_generation_id
       AND generation.status = 'active'
      WHERE scope.scope_id = i.scope_id
        AND scope.active_generation_id = i.generation_id
  )`

const cloudResourceOriginPruneKeysSQL = `
SELECT leg, fact_id
FROM cloud_resource_origin_inputs
WHERE (leg, fact_id) > ($1, $2)
ORDER BY leg, fact_id
LIMIT $3`

// cloudResourceOriginFactPruneSQL is the same keyed delete shape
// with a fact_records_pkey existence probe per paged key.
const cloudResourceOriginFactPruneSQL = `
DELETE FROM cloud_resource_origin_inputs AS i
USING (SELECT k.leg, k.fact_id
       FROM unnest($1::text[], $2::text[]) AS k(leg, fact_id)) AS keys
WHERE i.leg = keys.leg
  AND i.fact_id = keys.fact_id
  AND NOT EXISTS (
      SELECT 1 FROM fact_records AS f
      WHERE f.fact_id = i.fact_id
        -- Keep scope_id/generation_id non-indexable so pre-ANALYZE
        -- single-scope tables still probe fact_records_pkey rather than
        -- scanning fact_records_scope_generation_idx per key.
        AND f.scope_id IS NOT DISTINCT FROM i.scope_id
        AND f.generation_id IS NOT DISTINCT FROM i.generation_id
        AND (
            (i.leg IN ('identity_uid', 'identity_raw')
             AND f.fact_kind = 'reducer_cloud_resource_identity'
             AND NULLIF(btrim(f.payload->>'management_origin'), '') IS NOT NULL)
            OR
            (i.leg IN ('tfstate_scan', 'tfstate_arn', 'tfstate_mc')
             AND f.fact_kind = 'terraform_state_resource'
             AND COALESCE(NULLIF(btrim(f.payload->>'mode'), ''), 'managed') = 'managed')
        )
  )`

func (m CloudResourceOriginMaterializer) pruneStale(ctx context.Context) (int64, error) {
	generationPruned, err := m.pruneWalk(ctx, cloudResourceOriginGenerationPruneSQL, "generation")
	if err != nil {
		return 0, err
	}
	factPruned, err := m.pruneWalk(ctx, cloudResourceOriginFactPruneSQL, "fact")
	if err != nil {
		return 0, err
	}
	return generationPruned + factPruned, nil
}

// pruneWalk pages the whole table once in (leg, fact_id) keyset
// order, applying one keyed delete per page. The cursor advances
// past the page tail whether or not its rows were deleted, so live
// rows ahead of stale ones never make the walk rescan or stop early.
func (m CloudResourceOriginMaterializer) pruneWalk(ctx context.Context, deleteSQL, kind string) (int64, error) {
	var total int64
	cursorLeg, cursorFact := "", ""
	for {
		keys, err := m.pagePruneKeys(ctx, cursorLeg, cursorFact)
		if err != nil {
			return 0, err
		}
		if len(keys) == 0 {
			return total, nil
		}
		legs := make([]string, 0, len(keys))
		factIDs := make([]string, 0, len(keys))
		for _, key := range keys {
			legs = append(legs, key.leg)
			factIDs = append(factIDs, key.factID)
		}
		res, err := m.DB.ExecContext(ctx, deleteSQL, legs, factIDs)
		if err != nil {
			return 0, fmt.Errorf("prune cloud resource origin inputs by %s: %w", kind, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count %s-pruned cloud resource origin inputs: %w", kind, err)
		}
		total += n
		last := keys[len(keys)-1]
		cursorLeg, cursorFact = last.leg, last.factID
		if len(keys) < cloudResourceOriginPageSize {
			return total, nil
		}
	}
}

type cloudResourceOriginInputKey struct {
	leg    string
	factID string
}

func (m CloudResourceOriginMaterializer) pagePruneKeys(ctx context.Context, cursorLeg, cursorFact string) ([]cloudResourceOriginInputKey, error) {
	rows, err := m.DB.QueryContext(ctx, cloudResourceOriginPruneKeysSQL, cursorLeg, cursorFact, cloudResourceOriginPageSize)
	if err != nil {
		return nil, fmt.Errorf("page cloud resource origin input keys after (%q, %q): %w", cursorLeg, cursorFact, err)
	}
	defer func() { _ = rows.Close() }()
	keys := make([]cloudResourceOriginInputKey, 0, cloudResourceOriginPageSize)
	for rows.Next() {
		var key cloudResourceOriginInputKey
		if err := rows.Scan(&key.leg, &key.factID); err != nil {
			return nil, fmt.Errorf("scan cloud resource origin input key: %w", err)
		}
		keys = append(keys, key)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud resource origin input keys: %w", err)
	}
	return keys, nil
}
