// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package lockstore

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ReducerWorkItemScopeFenceLockNamespace namespaces the per-scope transaction
// advisory locks shared between ReducerQueue.Enqueue (shared mode) and the
// retirement/refinalize fences (exclusive mode). Postgres advisory locks share
// one global keyspace, so the namespace keeps these per-scope locks disjoint
// from unrelated advisory-lock families.
const ReducerWorkItemScopeFenceLockNamespace = "reducer_work_item_scope_fence"

// ReducerWorkItemScopeFenceExclusiveLocksSQL acquires transaction-level
// exclusive advisory locks for every scope_id in $1 in array order. Callers
// must pass SortedUniqueScopeIDs(scopeIDs) so Postgres acquires locks strictly
// in ascending C-byte order across concurrent transactions, preventing
// lock-order deadlocks.
const ReducerWorkItemScopeFenceExclusiveLocksSQL = `SELECT count(*) FROM (
	SELECT pg_advisory_xact_lock(hashtext('` + ReducerWorkItemScopeFenceLockNamespace + `'), hashtext(s.scope_id))
	FROM unnest($1::text[]) AS s(scope_id)
) AS locked`

// SortedUniqueScopeIDs returns the distinct, non-empty scope IDs sorted in
// ascending C-byte order (Go sort.Strings). Passing this slice to both shared
// enqueue locks and exclusive fence locks enforces one global lock order.
func SortedUniqueScopeIDs(scopeIDs []string) []string {
	seen := make(map[string]struct{}, len(scopeIDs))
	ordered := make([]string, 0, len(scopeIDs))
	for _, scopeID := range scopeIDs {
		if scopeID == "" {
			continue
		}
		if _, ok := seen[scopeID]; ok {
			continue
		}
		seen[scopeID] = struct{}{}
		ordered = append(ordered, scopeID)
	}
	sort.Strings(ordered)
	return ordered
}

// AcquireReducerWorkItemScopeFenceExclusiveLocks acquires the per-scope
// exclusive transaction advisory locks for scopeIDs in deterministic sorted
// order. It is a no-op when scopeIDs contains no non-empty IDs.
func AcquireReducerWorkItemScopeFenceExclusiveLocks(
	ctx context.Context,
	database db.Executor,
	scopeIDs []string,
) error {
	ordered := SortedUniqueScopeIDs(scopeIDs)
	if len(ordered) == 0 {
		return nil
	}
	if _, err := database.ExecContext(ctx, ReducerWorkItemScopeFenceExclusiveLocksSQL, ordered); err != nil {
		return fmt.Errorf("acquire reducer work item scope fence locks: %w", err)
	}
	return nil
}
