// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// upsertBatchSize bounds one UNNEST upsert statement's row count.
const upsertBatchSize = 500

// ErrTransactionRequired reports a Store built over a database that cannot
// open a transaction. The lock, upsert, deletion, and prune must commit
// atomically, so the store refuses to run them one statement at a time.
var ErrTransactionRequired = errors.New("kubernetes live objects store requires a transactional database")

// Store persists live Kubernetes object rows into
// kubernetes_live_objects_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// ReplaceClusterGeneration applies one cluster scope generation in a single
// transaction: it takes the cluster advisory lock, upserts every object under
// the fencing guard, removes tombstoned objects under the same guard, and,
// only when write.Complete is true, prunes this scope's rows for the cluster
// that the generation did not observe. A partial generation never prunes. A
// write whose generation is no longer the scope's active generation when the
// lock is held changes nothing and reports Superseded.
// Retrying the same write converges to the same rows.
func (s *Store) ReplaceClusterGeneration(ctx context.Context, write GenerationWrite) (WriteResult, error) {
	if s == nil || s.DB == nil {
		return WriteResult{}, fmt.Errorf("kubernetes live objects store database is required")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	write.ClusterID = strings.TrimSpace(write.ClusterID)
	if write.ScopeID == "" || write.GenerationID == "" || write.ClusterID == "" {
		return WriteResult{}, fmt.Errorf("kubernetes live objects write requires scope_id, generation_id, and cluster_id")
	}
	objects, err := normalizeObjects(write.ClusterID, write.Objects)
	if err != nil {
		return WriteResult{}, err
	}
	if err := validateDeletions(write.Deletions); err != nil {
		return WriteResult{}, err
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return WriteResult{}, ErrTransactionRequired
	}

	txCtx := db.WithQuerySummary(ctx, "kubernetes_live_objects.replace_cluster_generation")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return WriteResult{}, fmt.Errorf("begin kubernetes_live_objects_current transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(txCtx, lockClusterSQL, write.ClusterID); err != nil {
		return WriteResult{}, fmt.Errorf("lock kubernetes_live_objects_current cluster: %w", err)
	}
	superseded, err := generationSuperseded(txCtx, tx, write.ScopeID, write.GenerationID)
	if err != nil {
		return WriteResult{}, err
	}
	if superseded {
		return WriteResult{Superseded: true, PruneStatus: PruneStatusSuperseded, StaleSkipped: int64(len(objects))}, nil
	}
	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(objects); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(objects))
		affected, err := execUpsertBatch(txCtx, tx, write, objects[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.Upserted += affected
	}
	result.StaleSkipped = int64(len(objects)) - result.Upserted
	if len(write.Deletions) > 0 {
		deleted, err := execDeletions(txCtx, tx, write.ClusterID, write.Deletions)
		if err != nil {
			return WriteResult{}, err
		}
		result.Deleted = deleted
	}
	if write.Complete {
		pruned, status, err := execPrune(txCtx, tx, write, objects)
		if err != nil {
			return WriteResult{}, err
		}
		result.Pruned = pruned
		result.PruneStatus = status
	}

	if err := tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit kubernetes_live_objects_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// normalizeObjects validates identity, deduplicates by object_id keeping the
// row that wins the fencing rule (so one statement never updates a key twice),
// and sorts by object_id so batches touch keys in a stable order.
func normalizeObjects(clusterID string, objects []Object) ([]Object, error) {
	if len(objects) == 0 {
		return nil, nil
	}
	byID := make(map[string]Object, len(objects))
	for _, obj := range objects {
		obj.ObjectID = strings.TrimSpace(obj.ObjectID)
		obj.ClusterID = strings.TrimSpace(obj.ClusterID)
		if obj.ObjectID == "" {
			return nil, fmt.Errorf("kubernetes live object requires object_id")
		}
		if obj.ClusterID != clusterID {
			return nil, fmt.Errorf("kubernetes live object %q cluster_id %q does not match generation cluster_id %q", obj.ObjectID, obj.ClusterID, clusterID)
		}
		if obj.ObservedAt.IsZero() {
			return nil, fmt.Errorf("kubernetes live object %q requires observed_at", obj.ObjectID)
		}
		if existing, ok := byID[obj.ObjectID]; ok && !newerThan(obj.FencingToken, obj.ObservedAt, existing.FencingToken, existing.ObservedAt) {
			continue
		}
		byID[obj.ObjectID] = obj
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ordered := make([]Object, 0, len(ids))
	for _, id := range ids {
		ordered = append(ordered, byID[id])
	}
	return ordered, nil
}

// newerThan applies the table's fencing rule to two candidate writes.
func newerThan(token int64, observed time.Time, otherToken int64, otherObserved time.Time) bool {
	if token != otherToken {
		return token > otherToken
	}
	return !observed.Before(otherObserved)
}

func validateDeletions(deletions []Deletion) error {
	for _, d := range deletions {
		if strings.TrimSpace(d.ObjectID) == "" {
			return fmt.Errorf("kubernetes live object deletion requires object_id")
		}
		if d.ObservedAt.IsZero() {
			return fmt.Errorf("kubernetes live object deletion %q requires observed_at", d.ObjectID)
		}
	}
	return nil
}

func execUpsertBatch(ctx context.Context, exec db.Executor, write GenerationWrite, batch []Object) (int64, error) {
	cols := make([]array.StringArray, 29)
	for i := range cols {
		cols[i] = make(array.StringArray, len(batch))
	}
	for i, o := range batch {
		labels, err := marshalJSON(o.Labels, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal labels for %s: %w", o.ObjectID, err)
		}
		summary, err := marshalJSON(o.MetadataSummary, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal metadata_summary for %s: %w", o.ObjectID, err)
		}
		values := []string{
			o.ObjectID, o.ClusterID, write.ScopeID, write.GenerationID, strconv.FormatInt(o.FencingToken, 10),
			o.Namespace, o.Kind, o.APIVersion, o.GroupVersionResource, o.Name,
			o.UID, o.ServiceAccount, o.NodeName, o.PodPhase, optionalInt(o.DesiredReplicas),
			optionalInt(o.ReadyReplicas), optionalInt(o.AvailableReplicas), labels, jsonStrings(o.ImageRefs), jsonStrings(o.Hostnames),
			jsonStrings(o.LBHostnames), o.ArgoCDApp, o.OwningRepoID, o.WorkloadID, o.Environment,
			o.NodeInstanceType, o.ObservationSource, summary, o.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
		for c, v := range values {
			cols[c][i] = v
		}
	}
	args := make([]any, len(cols))
	for i := range cols {
		args[i] = cols[i]
	}
	res, err := exec.ExecContext(ctx, upsertObjectsSQL, args...)
	if err != nil {
		return 0, fmt.Errorf("upsert kubernetes_live_objects_current batch (%d rows): %w", len(batch), err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read kubernetes_live_objects_current upsert row count: %w", err)
	}
	return affected, nil
}

func execDeletions(ctx context.Context, exec db.Executor, clusterID string, deletions []Deletion) (int64, error) {
	ids := make(array.StringArray, len(deletions))
	tokens := make(array.StringArray, len(deletions))
	observed := make(array.StringArray, len(deletions))
	for i, d := range deletions {
		ids[i] = strings.TrimSpace(d.ObjectID)
		tokens[i] = strconv.FormatInt(d.FencingToken, 10)
		observed[i] = d.ObservedAt.UTC().Format(time.RFC3339Nano)
	}
	res, err := exec.ExecContext(ctx, deleteTombstonesSQL, clusterID, ids, tokens, observed)
	if err != nil {
		return 0, fmt.Errorf("delete tombstoned kubernetes_live_objects_current rows: %w", err)
	}
	return res.RowsAffected()
}

func execPrune(ctx context.Context, tx db.ExecQueryer, write GenerationWrite, objects []Object) (int64, string, error) {
	watermark := write.PruneWatermark
	if watermark.IsZero() {
		found, ok, err := generationWatermark(ctx, tx, write.ScopeID, write.GenerationID)
		if err != nil {
			return 0, "", err
		}
		if !ok {
			return 0, PruneStatusNoWatermark, nil
		}
		watermark = found
	}
	ids := make(array.StringArray, len(objects))
	for i, o := range objects {
		ids[i] = o.ObjectID
	}
	res, err := tx.ExecContext(ctx, pruneAbsentObjectsSQL, write.ScopeID, write.ClusterID, ids, write.FencingToken, watermark.UTC())
	if err != nil {
		return 0, "", fmt.Errorf("prune absent kubernetes_live_objects_current rows: %w", err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, "", fmt.Errorf("read kubernetes_live_objects_current prune row count: %w", err)
	}
	return pruned, PruneStatusApplied, nil
}

// generationSuperseded reports whether the scope has an active generation
// other than generationID. A scope with no active generation (or no scope
// row) is not superseded; the scope_id foreign key rejects an unknown scope.
func generationSuperseded(ctx context.Context, q db.Queryer, scopeID, generationID string) (bool, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return false, fmt.Errorf("read kubernetes live scope active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return false, rows.Err()
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return false, fmt.Errorf("scan kubernetes live scope active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	activeID := strings.TrimSpace(active.String)
	return active.Valid && activeID != "" && activeID != generationID, nil
}

func generationWatermark(ctx context.Context, q db.Queryer, scopeID, generationID string) (time.Time, bool, error) {
	rows, err := q.QueryContext(ctx, generationWatermarkSQL, scopeID, generationID)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read kubernetes live generation watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return time.Time{}, false, rows.Err()
	}
	var observed time.Time
	if err := rows.Scan(&observed); err != nil {
		return time.Time{}, false, fmt.Errorf("scan kubernetes live generation watermark: %w", err)
	}
	return observed, !observed.IsZero(), rows.Err()
}

func optionalInt(v *int32) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(int64(*v), 10)
}

func jsonStrings(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

func marshalJSON(value any, empty string) (string, error) {
	switch v := value.(type) {
	case map[string]string:
		if len(v) == 0 {
			return empty, nil
		}
	case map[string]any:
		if len(v) == 0 {
			return empty, nil
		}
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}
