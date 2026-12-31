// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// ReplaceClusterOwnership applies one cluster generation's ownership rows
// in a single transaction: it takes the ownership cluster advisory lock
// (lockOwnershipClusterSQL), skips the write whole when another generation is
// the scope's active generation (mirroring ReplaceClusterGeneration),
// batch-upserts the desired rows, retracts stale rows in
// kubernetes_live_object_ownership_current, and then acquires lockClusterSQL
// (preserving the strict lockOwnershipClusterSQL -> lockClusterSQL lock order)
// to propagate desired owning_repo_id values and clear stale ones in
// kubernetes_live_objects_current.owning_repo_id. A complete write deletes
// every row of the scope and cluster outside the desired set (and clears
// non-desired live objects), which also covers a same-generation reopen that
// lost ownership; a non-complete write deletes and clears only observed
// objects outside the desired set. Retrying the same write converges.
func (s *Store) ReplaceClusterOwnership(ctx context.Context, write OwnershipGenerationWrite) (OwnershipWriteResult, error) {
	if s == nil || s.DB == nil {
		return OwnershipWriteResult{}, fmt.Errorf("kubernetes live object ownership store database is required")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	write.ClusterID = strings.TrimSpace(write.ClusterID)
	if write.ScopeID == "" || write.GenerationID == "" || write.ClusterID == "" {
		return OwnershipWriteResult{}, fmt.Errorf("kubernetes live object ownership write requires scope_id, generation_id, and cluster_id")
	}
	rows, err := normalizeOwnershipRows(write.ClusterID, write.Rows)
	if err != nil {
		return OwnershipWriteResult{}, err
	}
	observed := normalizeObservedIDs(write.ObservedObjectIDs)
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return OwnershipWriteResult{}, ErrTransactionRequired
	}
	txCtx := db.WithQuerySummary(ctx, "kubernetes_live_object_ownership.replace_cluster_ownership")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return OwnershipWriteResult{}, fmt.Errorf("begin kubernetes_live_object_ownership_current transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(txCtx, lockOwnershipClusterSQL, write.ClusterID); err != nil {
		return OwnershipWriteResult{}, fmt.Errorf("lock kubernetes_live_object_ownership_current cluster: %w", err)
	}
	activeID, err := activeGeneration(txCtx, tx, write.ScopeID)
	if err != nil {
		return OwnershipWriteResult{}, err
	}
	if activeID != "" && activeID != write.GenerationID {
		return OwnershipWriteResult{Superseded: true}, nil
	}
	var result OwnershipWriteResult
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		affected, err := execOwnershipUpsertBatch(txCtx, tx, write, rows[start:end])
		if err != nil {
			return OwnershipWriteResult{}, err
		}
		result.Written += affected
	}
	desired := make(array.StringArray, len(rows))
	for i, r := range rows {
		desired[i] = r.ObjectID
	}
	pruned, err := execOwnershipPrune(txCtx, tx, write, observed, desired)
	if err != nil {
		return OwnershipWriteResult{}, err
	}
	result.Pruned = pruned
	if err := syncLiveObjectsOwnership(txCtx, tx, write, rows, observed, desired); err != nil {
		return OwnershipWriteResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return OwnershipWriteResult{}, fmt.Errorf("commit kubernetes_live_object_ownership_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// normalizeOwnershipRows validates, sorts deterministically by object then
// content, and deduplicates by object_id keeping the first sorted row, so
// one statement never updates a key twice.
func normalizeOwnershipRows(clusterID string, rows []OwnershipRow) ([]OwnershipRow, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	clean := make([]OwnershipRow, 0, len(rows))
	for _, r := range rows {
		r.ClusterID = strings.TrimSpace(r.ClusterID)
		r.ObjectID = strings.TrimSpace(r.ObjectID)
		r.OwningRepoID = strings.TrimSpace(r.OwningRepoID)
		r.OwnershipSource = strings.TrimSpace(r.OwnershipSource)
		r.GitOpsApplicationUID = strings.TrimSpace(r.GitOpsApplicationUID)
		if r.ObjectID == "" {
			return nil, fmt.Errorf("kubernetes live object ownership row requires object_id")
		}
		if r.ClusterID != clusterID {
			return nil, fmt.Errorf("kubernetes live object ownership row %q cluster_id %q does not match generation cluster_id %q", r.ObjectID, r.ClusterID, clusterID)
		}
		if r.OwningRepoID == "" {
			return nil, fmt.Errorf("kubernetes live object ownership row %q requires owning_repo_id", r.ObjectID)
		}
		switch r.OwnershipSource {
		case OwnershipSourceBindsLiveWorkload, OwnershipSourceGitOpsDeploysFrom, OwnershipSourceDeploysFrom:
		default:
			return nil, fmt.Errorf("kubernetes live object ownership row %q has invalid ownership_source %q", r.ObjectID, r.OwnershipSource)
		}
		clean = append(clean, r)
	}
	sort.Slice(clean, func(i, j int) bool {
		a, b := clean[i], clean[j]
		if a.ObjectID != b.ObjectID {
			return a.ObjectID < b.ObjectID
		}
		if a.OwnershipSource != b.OwnershipSource {
			return ownershipSourceRank(a.OwnershipSource) < ownershipSourceRank(b.OwnershipSource)
		}
		if a.OwningRepoID != b.OwningRepoID {
			return a.OwningRepoID < b.OwningRepoID
		}
		return a.GitOpsApplicationUID < b.GitOpsApplicationUID
	})
	out := clean[:0]
	for _, r := range clean {
		if len(out) > 0 && out[len(out)-1].ObjectID == r.ObjectID {
			continue
		}
		out = append(out, r)
	}
	return out, nil
}

// ownershipSourceRank orders duplicate rows for one object: the strongest
// evidence (a unique live-workload binding) wins deterministically.
func ownershipSourceRank(source string) int {
	switch source {
	case OwnershipSourceBindsLiveWorkload:
		return 0
	case OwnershipSourceGitOpsDeploysFrom:
		return 1
	default:
		return 2
	}
}

func normalizeObservedIDs(ids []string) array.StringArray {
	seen := map[string]struct{}{}
	out := array.StringArray{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func execOwnershipUpsertBatch(ctx context.Context, exec db.Executor, write OwnershipGenerationWrite, batch []OwnershipRow) (int64, error) {
	objects := make(array.StringArray, len(batch))
	repos := make(array.StringArray, len(batch))
	sources := make(array.StringArray, len(batch))
	apps := make(array.StringArray, len(batch))
	for i, r := range batch {
		objects[i] = r.ObjectID
		repos[i] = r.OwningRepoID
		sources[i] = r.OwnershipSource
		apps[i] = r.GitOpsApplicationUID
	}
	res, err := exec.ExecContext(ctx, upsertOwnershipSQL, write.ClusterID, write.ScopeID, write.GenerationID, objects, repos, sources, apps)
	if err != nil {
		return 0, fmt.Errorf("upsert kubernetes_live_object_ownership_current batch (%d rows): %w", len(batch), err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read kubernetes_live_object_ownership_current upsert row count: %w", err)
	}
	return affected, nil
}

func execOwnershipPrune(ctx context.Context, exec db.Executor, write OwnershipGenerationWrite, observed, desired array.StringArray) (int64, error) {
	query, args := pruneOwnershipObservedSQL, []any{write.ScopeID, write.ClusterID, observed, desired}
	if write.Complete {
		query, args = pruneOwnershipCompleteSQL, []any{write.ScopeID, write.ClusterID, desired}
	} else if len(observed) == 0 {
		return 0, nil
	}
	res, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, fmt.Errorf("prune kubernetes_live_object_ownership_current rows (complete=%v): %w", write.Complete, err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read kubernetes_live_object_ownership_current prune row count: %w", err)
	}
	return pruned, nil
}

// syncLiveObjectsOwnership propagates the committed ownership set into
// kubernetes_live_objects_current.owning_repo_id under lockClusterSQL. Lock
// order is strictly lockOwnershipClusterSQL -> lockClusterSQL;
// ReplaceClusterGeneration acquires only lockClusterSQL, so no lock cycle is
// possible.
func syncLiveObjectsOwnership(
	ctx context.Context,
	exec db.Executor,
	write OwnershipGenerationWrite,
	rows []OwnershipRow,
	observed, desired array.StringArray,
) error {
	if len(rows) == 0 && !write.Complete && len(observed) == 0 {
		return nil
	}
	if _, err := exec.ExecContext(ctx, lockClusterSQL, write.ClusterID); err != nil {
		return fmt.Errorf("lock kubernetes_live_objects_current cluster for ownership sync: %w", err)
	}
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		batch := rows[start:end]
		objects := make(array.StringArray, len(batch))
		repos := make(array.StringArray, len(batch))
		for i, r := range batch {
			objects[i] = r.ObjectID
			repos[i] = r.OwningRepoID
		}
		if _, err := exec.ExecContext(ctx, syncLiveObjectsOwnershipSQL, write.ClusterID, objects, repos); err != nil {
			return fmt.Errorf("sync kubernetes_live_objects_current owning_repo_id batch (%d rows): %w", len(batch), err)
		}
	}
	query, args := clearLiveObjectsOwnershipObservedSQL, []any{write.ScopeID, write.ClusterID, observed, desired}
	if write.Complete {
		query, args = clearLiveObjectsOwnershipCompleteSQL, []any{write.ScopeID, write.ClusterID, desired}
	} else if len(observed) == 0 {
		return nil
	}
	if _, err := exec.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("clear stale kubernetes_live_objects_current owning_repo_id (complete=%v): %w", write.Complete, err)
	}
	return nil
}
