// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gomodules

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The holder statement (#11197) finds the scopes holding an active finding
// support for the repository, on
// supply_chain_impact_finding_supports_repository_idx. It embedded the
// supports readiness predicate until #12921 retired that gate: supports are
// unconditionally ready since migration 358 write-stopped finding facts, so
// the statement now reads the holders directly. Parameters are $1
// (repository) and $2 (the fenced scope).
//
// The table holds live finding facts only, so no tombstone predicate applies,
// and the empty repository id it stores for a finding without one never
// matches a repository id. Holders are found by repository, not by CVE, so no
// osv-to-CVE alias mapping is needed. Over-reopening is safe: a pass
// re-derives its own findings from active supports.
//
// The holders come back in the lock order of their supply_chain_impact work
// item at the active generation, work_item_id COLLATE "C" (#11147). The fence
// reopens every holder in this one transaction, and a reopen locks a holder's
// dead-letter row, which the admin replay, the recovery drain, and poison
// recovery lock in that same order. Scope-id order is not the same order: the
// work item id replaces ':' and '/' with '_'. A holder with no item takes no
// row lock (it is enqueued), so it sorts last. The statement takes no row lock
// itself.
const fenceHolderStatement = `SELECT holder.scope_id
	FROM (
	    SELECT candidate.scope_id, item.lock_key
	    FROM (
	        SELECT DISTINCT support.scope_id, scope.active_generation_id
	        FROM supply_chain_impact_finding_supports AS support
	        JOIN ingestion_scopes AS scope
	          ON scope.scope_id = support.scope_id
	         AND scope.active_generation_id = support.generation_id
	        WHERE support.repository_id = $1
	          AND support.repository_id <> ''
	          AND support.scope_id <> $2
	    ) AS candidate
	    LEFT JOIN LATERAL (
	        SELECT min(work.work_item_id COLLATE "C") AS lock_key
	        FROM fact_work_items AS work
	        WHERE work.scope_id = candidate.scope_id
	          AND work.generation_id = candidate.active_generation_id
	          AND work.stage = 'reducer'
	          AND work.domain = 'supply_chain_impact'
	    ) AS item ON TRUE
	) AS holder
	ORDER BY holder.lock_key COLLATE "C" NULLS LAST, holder.scope_id COLLATE "C"`

// HolderStatement returns the fence's holder statement.
func HolderStatement() string {
	return fenceHolderStatement
}

// readHolderScopes runs the holder statement and returns the holders. It reads
// every row and closes the rows before returning, because the reopen runs on
// the same transaction.
func readHolderScopes(
	ctx context.Context,
	tx db.Transaction,
	repositoryID, scopeID string,
) ([]string, error) {
	rows, err := tx.QueryContext(ctx, HolderStatement(), repositoryID, scopeID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var holders []string
	for rows.Next() {
		var holder string
		if err := rows.Scan(&holder); err != nil {
			return nil, fmt.Errorf("scan holder: %w", err)
		}
		holders = append(holders, holder)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return holders, nil
}
