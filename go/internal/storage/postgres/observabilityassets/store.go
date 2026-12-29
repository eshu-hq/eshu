// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassets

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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

const upsertBatchSize = 500

// ErrTransactionRequired reports a Store built over a non-transactional DB handle.
var ErrTransactionRequired = errors.New("observability assets store requires a transactional database")

// Store persists current-state observability asset rows into
// observability_assets_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store over database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

// ProbeScope answers the #12436 zero-refresh probe for one scope
// generation in a single read: whether the scope owns any observability_assets_current row, and
// whether generationID is superseded by a different active generation. The
// reducer calls it while it holds the scope's conflict lease: only that
// lease writes these rows, so no row can appear before the handler finishes
// (a scope-retirement cascade can only remove rows, which leaves nothing to
// prune). It reads outside a transaction and takes no lock.
func (s *Store) ProbeScope(ctx context.Context, scopeID, generationID string) (ScopeProbe, error) {
	if s == nil || s.DB == nil {
		return ScopeProbe{}, fmt.Errorf("observability assets store database is required")
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return ScopeProbe{}, fmt.Errorf("observability assets scope probe requires scope_id and generation_id")
	}
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "observability_assets.scope_probe"), scopeProbeSQL, scopeID)
	if err != nil {
		return ScopeProbe{}, fmt.Errorf("probe observability assets rows for scope %s: %w", scopeID, err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return ScopeProbe{}, fmt.Errorf("iterate observability assets scope probe: %w", err)
		}
		return ScopeProbe{}, fmt.Errorf("observability assets scope probe returned no row")
	}
	var (
		exists bool
		active sql.NullString
	)
	if err := rows.Scan(&exists, &active); err != nil {
		return ScopeProbe{}, fmt.Errorf("scan observability assets scope probe: %w", err)
	}
	if err := rows.Err(); err != nil {
		return ScopeProbe{}, fmt.Errorf("iterate observability assets scope probe: %w", err)
	}
	probe := ScopeProbe{HasRows: exists}
	if active.Valid {
		probe.ActiveGenerationID = strings.TrimSpace(active.String)
	}
	probe.Superseded = probe.ActiveGenerationID != "" && probe.ActiveGenerationID != generationID
	return probe, nil
}

// ReplaceScopeGeneration applies one scope generation atomically inside a
// single transaction guarded by the per-scope advisory lock.
func (s *Store) ReplaceScopeGeneration(ctx context.Context, write GenerationWrite) (WriteResult, error) {
	if s == nil || s.DB == nil {
		return WriteResult{}, fmt.Errorf("observability assets store database is required")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	if write.ScopeID == "" || write.GenerationID == "" {
		return WriteResult{}, fmt.Errorf("observability assets write requires scope_id and generation_id")
	}
	assets, err := normalizeAssets(write.Assets, write.GenerationID)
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

	txCtx := db.WithQuerySummary(ctx, "observability_assets.replace_scope_generation")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return WriteResult{}, fmt.Errorf("begin observability_assets_current transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(txCtx, lockScopeSQL, write.ScopeID); err != nil {
		return WriteResult{}, fmt.Errorf("lock observability_assets_current scope: %w", err)
	}
	activeID, err := activeGeneration(txCtx, tx, write.ScopeID)
	if err != nil {
		return WriteResult{}, err
	}
	if activeID != "" && activeID != write.GenerationID {
		return WriteResult{
			Superseded:   true,
			PruneStatus:  PruneStatusSuperseded,
			StaleSkipped: int64(len(assets)),
		}, nil
	}

	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(assets); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(assets))
		affected, err := execUpsertBatch(txCtx, tx, write, assets[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.Upserted += affected
	}
	result.StaleSkipped = int64(len(assets)) - result.Upserted

	if len(write.Deletions) > 0 {
		deleted, err := execDeletions(txCtx, tx, write.ScopeID, write.GenerationID, write.Deletions)
		if err != nil {
			return WriteResult{}, err
		}
		result.Deleted = deleted
	}
	if write.Complete {
		pruned, status, source, err := execPrune(txCtx, tx, write, assets, activeID == write.GenerationID)
		if err != nil {
			return WriteResult{}, err
		}
		result.Pruned = pruned
		result.PruneStatus = status
		result.PruneFenceSource = source
	}

	if err := tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit observability_assets_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

func normalizeAssets(assets []Asset, generationID string) ([]Asset, error) {
	if len(assets) == 0 {
		return nil, nil
	}
	byID := make(map[string]Asset, len(assets))
	for _, a := range assets {
		a.AssetID = strings.TrimSpace(a.AssetID)
		a.AssetKind = strings.TrimSpace(a.AssetKind)
		if a.AssetID == "" {
			return nil, fmt.Errorf("observability asset requires asset_id")
		}
		if a.AssetKind == "" {
			return nil, fmt.Errorf("observability asset %q requires asset_kind", a.AssetID)
		}
		if a.ObservedAt.IsZero() {
			return nil, fmt.Errorf("observability asset %q requires observed_at", a.AssetID)
		}
		a.GenerationID = rowFence(a.GenerationID, a.FencingToken, a.ObservedAt, generationID).GenerationID
		if existing, ok := byID[a.AssetID]; ok && !fenceWinsOrEqual(
			rowFence(a.GenerationID, a.FencingToken, a.ObservedAt, generationID),
			rowFence(existing.GenerationID, existing.FencingToken, existing.ObservedAt, generationID)) {
			continue
		}
		byID[a.AssetID] = a
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	ordered := make([]Asset, 0, len(ids))
	for _, id := range ids {
		ordered = append(ordered, byID[id])
	}
	return ordered, nil
}

// rowFence builds the generation-aware fence for one candidate row. An
// empty generationID resolves to the write's generation, so a row binds
// its own fact's generation when the caller stamps one.
func rowFence(generationID string, token int64, observedAt time.Time, writeGenerationID string) fenced.Fence {
	return fenced.Fence{
		GenerationID: strings.TrimSpace(generationID),
		Token:        token,
		ObservedAt:   observedAt,
	}.OrGeneration(writeGenerationID)
}

// fenceWinsOrEqual reports whether incoming outranks or equals existing
// under the generation-aware fence, so an identical replay replaces the
// prior candidate and converges.
func fenceWinsOrEqual(incoming, existing fenced.Fence) bool {
	return !existing.After(incoming)
}

func validateDeletions(deletions []Deletion) error {
	for _, d := range deletions {
		if strings.TrimSpace(d.AssetID) == "" {
			return fmt.Errorf("observability asset deletion requires asset_id")
		}
		if d.ObservedAt.IsZero() {
			return fmt.Errorf("observability asset deletion %q requires observed_at", d.AssetID)
		}
	}
	return nil
}

func execUpsertBatch(ctx context.Context, exec db.Executor, write GenerationWrite, batch []Asset) (int64, error) {
	cols := make([]array.StringArray, 25)
	for i := range cols {
		cols[i] = make(array.StringArray, len(batch))
	}
	for i, a := range batch {
		labels, err := marshalJSON(a.Labels, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal labels for %s: %w", a.AssetID, err)
		}
		summary, err := marshalJSON(a.MetadataSummary, "{}")
		if err != nil {
			return 0, fmt.Errorf("marshal metadata_summary for %s: %w", a.AssetID, err)
		}
		values := []string{
			write.ScopeID, a.AssetID, a.GenerationID, strconv.FormatInt(a.FencingToken, 10), a.AssetKind,
			a.Provider, a.SourceClass, a.SourceInstanceID, a.ProviderObjectUID, a.Title,
			a.Name, a.FolderTitle, a.ServiceName, a.Namespace, a.Environment,
			a.ClusterName, a.State, a.Severity, a.SanitizedURL, jsonStrings(a.Tags),
			jsonStrings(a.DatasourceUIDs), jsonStrings(a.ReferencedMetrics), labels, summary, a.ObservedAt.UTC().Format(time.RFC3339Nano),
		}
		for c, v := range values {
			cols[c][i] = v
		}
	}
	args := make([]any, len(cols))
	for i := range cols {
		args[i] = cols[i]
	}
	res, err := exec.ExecContext(ctx, upsertAssetsSQL, args...)
	if err != nil {
		return 0, fmt.Errorf("upsert observability_assets_current batch (%d rows): %w", len(batch), err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read observability_assets_current upsert row count: %w", err)
	}
	return affected, nil
}

func execDeletions(ctx context.Context, exec db.Executor, scopeID string, generationID string, deletions []Deletion) (int64, error) {
	ids := make(array.StringArray, len(deletions))
	gens := make(array.StringArray, len(deletions))
	tokens := make(array.StringArray, len(deletions))
	observed := make(array.StringArray, len(deletions))
	for i, d := range deletions {
		ids[i] = strings.TrimSpace(d.AssetID)
		gens[i] = rowFence(d.GenerationID, d.FencingToken, d.ObservedAt, generationID).GenerationID
		tokens[i] = strconv.FormatInt(d.FencingToken, 10)
		observed[i] = d.ObservedAt.UTC().Format(time.RFC3339Nano)
	}
	res, err := exec.ExecContext(ctx, deleteTombstonesSQL, scopeID, ids, gens, tokens, observed)
	if err != nil {
		return 0, fmt.Errorf("delete tombstoned observability_assets_current rows: %w", err)
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read observability_assets_current tombstone row count: %w", err)
	}
	return deleted, nil
}

func execPrune(ctx context.Context, tx db.ExecQueryer, write GenerationWrite, assets []Asset, active bool) (int64, string, string, error) {
	watermark := write.PruneWatermark
	if watermark.IsZero() {
		found, ok, err := generationWatermark(ctx, tx, write.ScopeID, write.GenerationID)
		if err != nil {
			return 0, "", "", err
		}
		if !ok {
			return 0, PruneStatusNoWatermark, "", nil
		}
		watermark = found
	}
	ids := make(array.StringArray, len(assets))
	for i, a := range assets {
		ids[i] = a.AssetID
	}
	token, source := write.FencingToken, PruneFenceSourceWrite
	if !write.HasFencingToken && write.FencingToken <= 0 {
		fence, ok, err := generationCommitFence(ctx, tx, write.ScopeID, write.GenerationID)
		if err != nil {
			return 0, "", "", err
		}
		token, source = fence, PruneFenceSourceCommitFence
		if !ok {
			if !active {
				return 0, PruneStatusNotActive, "", nil
			}
			source = PruneFenceSourceWatermarkOnly
		}
	}
	query, args := pruneAbsentAssetsSQL, []any{write.ScopeID, ids, write.GenerationID, token, watermark.UTC()}
	if source == PruneFenceSourceWatermarkOnly {
		query, args = pruneAbsentAssetsByWatermarkSQL, []any{write.ScopeID, ids, watermark.UTC()}
	}
	res, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, "", "", fmt.Errorf("prune absent observability_assets_current rows (%s): %w", source, err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, "", "", fmt.Errorf("read observability_assets_current prune row count: %w", err)
	}
	return pruned, PruneStatusApplied, source, nil
}

func generationCommitFence(ctx context.Context, q db.Queryer, scopeID, generationID string) (int64, bool, error) {
	rows, err := q.QueryContext(ctx, generationCommitFenceSQL, generationID, scopeID)
	if err != nil {
		return 0, false, fmt.Errorf("read observability assets commit fence: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, false, fmt.Errorf("iterate observability assets commit fence: %w", err)
		}
		return 0, false, nil
	}
	var fence sql.NullInt64
	if err := rows.Scan(&fence); err != nil {
		return 0, false, fmt.Errorf("scan observability assets commit fence: %w", err)
	}
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("iterate observability assets commit fence: %w", err)
	}
	return fence.Int64, fence.Valid, nil
}

func activeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read observability assets active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate observability assets active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan observability assets active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate observability assets active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

func generationWatermark(ctx context.Context, q db.Queryer, scopeID, generationID string) (time.Time, bool, error) {
	rows, err := q.QueryContext(ctx, generationWatermarkSQL, scopeID, generationID)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("read observability assets generation watermark: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return time.Time{}, false, fmt.Errorf("iterate observability assets generation watermark: %w", err)
		}
		return time.Time{}, false, nil
	}
	var observed time.Time
	if err := rows.Scan(&observed); err != nil {
		return time.Time{}, false, fmt.Errorf("scan observability assets generation watermark: %w", err)
	}
	if err := rows.Err(); err != nil {
		return time.Time{}, false, fmt.Errorf("iterate observability assets generation watermark: %w", err)
	}
	return observed, !observed.IsZero(), nil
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
