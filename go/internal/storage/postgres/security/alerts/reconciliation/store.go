// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reconciliation

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

const upsertBatchSize = 500

// Store persists reducer-derived security-alert reconciliation rows into
// security_alert_reconciliations_current.
type Store struct {
	DB db.ExecQueryer
}

// NewStore builds a Store backed by database.
func NewStore(database db.ExecQueryer) *Store {
	return &Store{DB: database}
}

type scopeGenerationKey struct {
	scopeID      string
	generationID string
}

type scopeGenerationGroup struct {
	key  scopeGenerationKey
	rows []Row
}

// UpsertGenerationRows atomically upserts reconciliation rows per
// (scope_id, generation_id) under a per-scope advisory lock, skips superseded
// generations, and prunes superseded generations once the active generation
// writes. Concurrent partitions of the same (scope_id, generation_id) converge
// cleanly because pruning only removes generation_id <> active.
func (s *Store) UpsertGenerationRows(ctx context.Context, rows []Row) (WriteResult, error) {
	if s == nil || s.DB == nil {
		return WriteResult{}, fmt.Errorf("security alert reconciliation store database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return WriteResult{}, ErrTransactionRequired
	}
	if len(rows) == 0 {
		return WriteResult{}, nil
	}
	groups, err := normalizeAndGroupRows(rows)
	if err != nil {
		return WriteResult{}, err
	}

	var total WriteResult
	for _, group := range groups {
		upserted, pruned, superseded, err := upsertScopeGroup(ctx, beginner, group)
		if err != nil {
			return WriteResult{}, err
		}
		total.Upserted += upserted
		total.PrunedSuperseded += pruned
		if superseded {
			total.SupersededScopes++
		}
	}
	return total, nil
}

// PruneSupersededGenerations removes superseded generations' rows for scopeID
// when generationID is the scope's recorded active generation. If another
// generation is active or no active generation is recorded, zero rows are
// deleted.
func (s *Store) PruneSupersededGenerations(ctx context.Context, scopeID, generationID string) (int64, error) {
	if s == nil || s.DB == nil {
		return 0, fmt.Errorf("security alert reconciliation store database is required")
	}
	beginner, ok := s.DB.(db.Beginner)
	if !ok {
		return 0, ErrTransactionRequired
	}
	scopeID = strings.TrimSpace(scopeID)
	generationID = strings.TrimSpace(generationID)
	if scopeID == "" || generationID == "" {
		return 0, fmt.Errorf("security alert reconciliation prune requires scope_id and generation_id")
	}

	txCtx := db.WithQuerySummary(ctx, "security_alert_reconciliations.prune_superseded_generations")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return 0, fmt.Errorf("begin security_alert_reconciliations_current prune transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()
	if _, err := tx.ExecContext(txCtx, lockScopeSQL, scopeID); err != nil {
		return 0, fmt.Errorf("lock security_alert_reconciliations_current scope: %w", err)
	}
	active, err := activeGeneration(txCtx, tx, scopeID)
	if err != nil {
		return 0, err
	}
	if active != generationID {
		return 0, nil
	}
	pruned, err := execPruneSuperseded(txCtx, tx, scopeID, generationID)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit security_alert_reconciliations_current prune transaction: %w", err)
	}
	committed = true
	return pruned, nil
}

func upsertScopeGroup(
	ctx context.Context,
	beginner db.Beginner,
	group scopeGenerationGroup,
) (upserted int64, pruned int64, superseded bool, err error) {
	txCtx := db.WithQuerySummary(ctx, "security_alert_reconciliations.upsert_generation_rows")
	tx, err := beginner.Begin(txCtx)
	if err != nil {
		return 0, 0, false, fmt.Errorf("begin security_alert_reconciliations_current transaction: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.ExecContext(txCtx, lockScopeSQL, group.key.scopeID); err != nil {
		return 0, 0, false, fmt.Errorf("lock security_alert_reconciliations_current scope: %w", err)
	}
	active, err := activeGeneration(txCtx, tx, group.key.scopeID)
	if err != nil {
		return 0, 0, false, err
	}
	if active != "" && active != group.key.generationID {
		return 0, 0, true, nil
	}

	for start := 0; start < len(group.rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(group.rows))
		affected, err := execUpsertBatch(txCtx, tx, group.rows[start:end])
		if err != nil {
			return 0, 0, false, err
		}
		upserted += affected
	}

	if active == group.key.generationID {
		pruned, err = execPruneSuperseded(txCtx, tx, group.key.scopeID, group.key.generationID)
		if err != nil {
			return 0, 0, false, err
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, 0, false, fmt.Errorf("commit security_alert_reconciliations_current transaction: %w", err)
	}
	committed = true
	return upserted, pruned, false, nil
}

func activeGeneration(ctx context.Context, q db.Queryer, scopeID string) (string, error) {
	rows, err := q.QueryContext(ctx, activeGenerationSQL, scopeID)
	if err != nil {
		return "", fmt.Errorf("read security alert scope active generation: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", fmt.Errorf("iterate security alert scope active generation: %w", err)
		}
		return "", nil
	}
	var active sql.NullString
	if err := rows.Scan(&active); err != nil {
		return "", fmt.Errorf("scan security alert scope active generation: %w", err)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate security alert scope active generation: %w", err)
	}
	if !active.Valid {
		return "", nil
	}
	return strings.TrimSpace(active.String), nil
}

func execUpsertBatch(ctx context.Context, exec db.Executor, batch []Row) (int64, error) {
	n := len(batch)
	scopes := make(array.StringArray, n)
	gens := make(array.StringArray, n)
	factIDs := make(array.StringArray, n)
	providers := make(array.StringArray, n)
	alertIDs := make(array.StringArray, n)
	alertNums := make(array.StringArray, n)
	provRepos := make(array.StringArray, n)
	payloadScopes := make(array.StringArray, n)
	repoIDs := make(array.StringArray, n)
	pkgIDs := make(array.StringArray, n)
	provStates := make(array.StringArray, n)
	statuses := make(array.StringArray, n)
	freshnesses := make(array.StringArray, n)
	coverages := make(array.StringArray, n)
	cveJSON := make(array.StringArray, n)
	ghsaJSON := make(array.StringArray, n)
	observedAt := make(array.StringArray, n)
	ingestedAt := make(array.StringArray, n)

	for i, r := range batch {
		scopes[i] = r.ScopeID
		gens[i] = r.GenerationID
		factIDs[i] = r.FactID
		providers[i] = r.Provider
		alertIDs[i] = r.ProviderAlertID
		alertNums[i] = r.ProviderAlertNumber
		provRepos[i] = r.ProviderRepositoryID
		payloadScopes[i] = r.PayloadScopeID
		repoIDs[i] = r.RepositoryID
		pkgIDs[i] = r.PackageID
		provStates[i] = r.ProviderState
		statuses[i] = r.ReconciliationStatus
		freshnesses[i] = r.SourceFreshness
		coverages[i] = r.CollectionCoverageState
		encodedCVEs, _ := json.Marshal(r.CVEIDs)
		encodedGHSAs, _ := json.Marshal(r.GHSAIDs)
		cveJSON[i] = string(encodedCVEs)
		ghsaJSON[i] = string(encodedGHSAs)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
		ingestedAt[i] = r.IngestedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := exec.ExecContext(
		ctx,
		upsertBatchSQL,
		scopes,
		gens,
		factIDs,
		providers,
		alertIDs,
		alertNums,
		provRepos,
		payloadScopes,
		repoIDs,
		pkgIDs,
		provStates,
		statuses,
		freshnesses,
		coverages,
		cveJSON,
		ghsaJSON,
		observedAt,
		ingestedAt,
	)
	if err != nil {
		return 0, fmt.Errorf("upsert security_alert_reconciliations_current batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read security_alert_reconciliations_current upsert row count: %w", err)
	}
	return affected, nil
}

func execPruneSuperseded(ctx context.Context, exec db.Executor, scopeID, generationID string) (int64, error) {
	res, err := exec.ExecContext(ctx, pruneSupersededGenerationsSQL, scopeID, generationID)
	if err != nil {
		return 0, fmt.Errorf("prune superseded security_alert_reconciliations_current rows: %w", err)
	}
	pruned, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read security_alert_reconciliations_current prune row count: %w", err)
	}
	return pruned, nil
}

func normalizeAndGroupRows(rows []Row) ([]scopeGenerationGroup, error) {
	type rowKey struct {
		scopeID      string
		generationID string
		factID       string
	}
	dedup := make(map[rowKey]Row, len(rows))
	for _, r := range rows {
		n, err := normalizeRow(r)
		if err != nil {
			return nil, err
		}
		dedup[rowKey{scopeID: n.ScopeID, generationID: n.GenerationID, factID: n.FactID}] = n
	}

	byGroup := make(map[scopeGenerationKey][]Row)
	for _, r := range dedup {
		key := scopeGenerationKey{scopeID: r.ScopeID, generationID: r.GenerationID}
		byGroup[key] = append(byGroup[key], r)
	}

	keys := make([]scopeGenerationKey, 0, len(byGroup))
	for key := range byGroup {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].scopeID != keys[j].scopeID {
			return keys[i].scopeID < keys[j].scopeID
		}
		return keys[i].generationID < keys[j].generationID
	})

	groups := make([]scopeGenerationGroup, 0, len(keys))
	for _, key := range keys {
		groupRows := byGroup[key]
		sort.Slice(groupRows, func(i, j int) bool {
			return groupRows[i].FactID < groupRows[j].FactID
		})
		groups = append(groups, scopeGenerationGroup{key: key, rows: groupRows})
	}
	return groups, nil
}

func normalizeRow(r Row) (Row, error) {
	r.ScopeID = strings.TrimSpace(r.ScopeID)
	r.GenerationID = strings.TrimSpace(r.GenerationID)
	r.FactID = strings.TrimSpace(r.FactID)
	r.Provider = strings.TrimSpace(r.Provider)
	r.ProviderAlertID = strings.TrimSpace(r.ProviderAlertID)
	r.ProviderAlertNumber = strings.TrimSpace(r.ProviderAlertNumber)
	r.ProviderRepositoryID = strings.TrimSpace(r.ProviderRepositoryID)
	r.PayloadScopeID = strings.TrimSpace(r.PayloadScopeID)
	r.RepositoryID = strings.TrimSpace(r.RepositoryID)
	r.PackageID = strings.TrimSpace(r.PackageID)
	r.ProviderState = strings.TrimSpace(r.ProviderState)
	r.ReconciliationStatus = strings.TrimSpace(r.ReconciliationStatus)
	r.SourceFreshness = strings.TrimSpace(r.SourceFreshness)
	r.CollectionCoverageState = strings.TrimSpace(r.CollectionCoverageState)
	if r.ScopeID == "" || r.GenerationID == "" || r.FactID == "" {
		return Row{}, fmt.Errorf("security alert reconciliation row requires scope_id, generation_id, and fact_id")
	}
	if r.ObservedAt.IsZero() || r.IngestedAt.IsZero() {
		return Row{}, fmt.Errorf("security alert reconciliation row %q requires observed_at and ingested_at", r.FactID)
	}
	r.CVEIDs = uniqueSortedNonEmpty(r.CVEIDs)
	r.GHSAIDs = uniqueSortedNonEmpty(r.GHSAIDs)
	return r, nil
}

func uniqueSortedNonEmpty(values []string) []string {
	if len(values) == 0 {
		return []string{}
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		if _, ok := seen[trimmed]; ok {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	sort.Strings(out)
	return out
}
