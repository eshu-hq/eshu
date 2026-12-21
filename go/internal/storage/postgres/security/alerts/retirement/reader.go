// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/scope/org/shard"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// CandidatesQuery returns the security-alert scopes owned by instance ($1 via
// payload->>'instance_id') or belonging to one of the listed org target bases
// ($2 via parent_scope_id or scope_id) that still hold an active non-retired
// generation and are absent from the planned set ($3).
//
// Joining scope_generations by primary key filters out scopes whose active
// generation already carries shard.RetirementFreshnessHint ($4), so already
// retired repository targets, renamed targets, and org shards are never
// re-enqueued. Joining security_alert_target_read_states by primary key keeps
// the #9019 skip for org collections with repositories_total = 0 (which hold
// no alert facts). The three scope predicates combine over
// ingestion_scopes_security_alert_active_idx (migration 544),
// ingestion_scopes_parent_idx, and ingestion_scopes_pkey without sequentially
// scanning ingestion_scopes. $5 bounds the rows. It is exported so live plan
// proofs can EXPLAIN the exact statement.
const CandidatesQuery = `
SELECT scope.scope_id
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS gen
  ON gen.generation_id = scope.active_generation_id
LEFT JOIN security_alert_target_read_states AS state
  ON state.generation_id = scope.active_generation_id
WHERE (
    ($1 <> '' AND scope.payload->>'instance_id' = $1)
    OR (
        cardinality($2::text[]) > 0
        AND (scope.parent_scope_id = ANY($2::text[]) OR scope.scope_id = ANY($2::text[]))
    )
)
  AND scope.scope_id <> ALL($3::text[])
  AND scope.collector_kind = 'security_alert'
  AND scope.active_generation_id IS NOT NULL
  AND COALESCE(gen.freshness_hint, '') <> $4
  AND (state.generation_id IS NULL OR state.repositories_total <> 0)
ORDER BY scope.scope_id
LIMIT $5`

// Reader reads retirement candidates for the coordinator's security-alert
// planner. It satisfies the planner's ShardScopeReader port.
type Reader struct {
	queryer db.Queryer
}

// NewReader returns a Reader over queryer.
func NewReader(queryer db.Queryer) *Reader {
	return &Reader{queryer: queryer}
}

// RetirementCandidates returns at most limit active non-retired security-alert
// scope ids owned by instanceID or belonging to baseScopeIDs that are not in
// plannedScopeIDs, ordered by scope id. Empty instanceID with no bases issues
// no query. A query or row error is returned, never answered with an empty
// list: an empty list means nothing needs retiring.
func (r *Reader) RetirementCandidates(
	ctx context.Context,
	instanceID string,
	baseScopeIDs []string,
	plannedScopeIDs []string,
	limit int,
) ([]string, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" && len(baseScopeIDs) == 0 {
		return nil, nil
	}
	if limit <= 0 {
		return nil, fmt.Errorf("security alert retirement candidate limit must be positive, got %d", limit)
	}
	if baseScopeIDs == nil {
		baseScopeIDs = []string{}
	}
	if plannedScopeIDs == nil {
		plannedScopeIDs = []string{}
	}
	rows, err := r.queryer.QueryContext(
		ctx,
		CandidatesQuery,
		instanceID,
		array.Of(baseScopeIDs),
		array.Of(plannedScopeIDs),
		shard.RetirementFreshnessHint,
		limit,
	)
	if err != nil {
		return nil, fmt.Errorf("read security alert retirement candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]string, 0, limit)
	for rows.Next() {
		var scopeID string
		if err := rows.Scan(&scopeID); err != nil {
			return nil, fmt.Errorf("scan security alert retirement candidate: %w", err)
		}
		out = append(out, scopeID)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read security alert retirement candidate rows: %w", err)
	}
	return out, nil
}
