// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore

import (
	"context"
	"fmt"
)

// Pruning is split in two. The generation prune deletes rows whose
// (scope_id, generation_id) is no longer the scope's active generation
// without ever probing fact_records. The fact prune then walks the
// surviving rows once in (leg, fact_id) keyset order, carrying its
// cursor across batches so a steady-state pass probes each row's fact
// exactly once instead of rescanning the whole table per 500-row
// delete batch. Query-time active and grant checks already hide stale
// rows; pruning bounds table growth.
const cloudResourceOriginGenerationPruneSQL = `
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
    )
    ORDER BY i.leg, i.fact_id
    LIMIT 500
)`

const cloudResourceOriginPruneKeysSQL = `
SELECT leg, fact_id
FROM cloud_resource_origin_inputs
WHERE (leg, fact_id) > ($1, $2)
ORDER BY leg, fact_id
LIMIT $3`

const cloudResourceOriginFactPruneSQL = `
DELETE FROM cloud_resource_origin_inputs AS i
WHERE i.fact_id = ANY($1::text[])
  AND NOT EXISTS (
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
  )`

func (m CloudResourceOriginMaterializer) pruneStale(ctx context.Context) (int64, error) {
	var total int64
	for {
		res, err := m.DB.ExecContext(ctx, cloudResourceOriginGenerationPruneSQL)
		if err != nil {
			return 0, fmt.Errorf("prune cloud resource origin inputs by generation: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count generation-pruned cloud resource origin inputs: %w", err)
		}
		total += n
		if n < cloudResourceOriginPageSize {
			break
		}
	}
	cursorLeg, cursorFact := "", ""
	for {
		keys, err := m.pagePruneKeys(ctx, cursorLeg, cursorFact)
		if err != nil {
			return 0, err
		}
		if len(keys) == 0 {
			return total, nil
		}
		factIDs := make([]string, 0, len(keys))
		seen := make(map[string]struct{}, len(keys))
		for _, key := range keys {
			if _, ok := seen[key.factID]; !ok {
				seen[key.factID] = struct{}{}
				factIDs = append(factIDs, key.factID)
			}
		}
		res, err := m.DB.ExecContext(ctx, cloudResourceOriginFactPruneSQL, factIDs)
		if err != nil {
			return 0, fmt.Errorf("prune cloud resource origin inputs by fact: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return 0, fmt.Errorf("count fact-pruned cloud resource origin inputs: %w", err)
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
