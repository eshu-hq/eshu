// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudposture

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// AccountMetadataStore persists and queries cloud_account_metadata_current.
type AccountMetadataStore struct {
	DB db.ExecQueryer
}

// NewAccountMetadataStore builds an AccountMetadataStore over database.
func NewAccountMetadataStore(database db.ExecQueryer) *AccountMetadataStore {
	return &AccountMetadataStore{DB: database}
}

// ReplaceScopeGeneration applies one scope generation atomically into
// cloud_account_metadata_current with generation-aware fencing and optional
// complete-generation pruning. When a row's Environment is empty, it is
// derived deterministically via ClassifyAccountEnvironment.
func (s *AccountMetadataStore) ReplaceScopeGeneration(ctx context.Context, write AccountMetadataGenerationWrite) (WriteResult, error) {
	if s == nil {
		return WriteResult{}, fmt.Errorf("account metadata store is nil")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	rows, err := normalizeAccountMetadataRows(write.ScopeID, write.GenerationID, write.Rows)
	if err != nil {
		return WriteResult{}, err
	}

	sg, err := beginScopeGenerationTx(
		ctx, s.DB,
		"cloud_account_metadata.replace_scope_generation",
		"cloud_account_metadata_current",
		write.ScopeID, write.GenerationID,
	)
	if err != nil {
		return WriteResult{}, err
	}
	if sg.superseded {
		return WriteResult{
			Superseded:   true,
			PruneStatus:  PruneStatusSuperseded,
			StaleSkipped: int64(len(rows)),
		}, nil
	}
	committed := false
	defer func() {
		if !committed {
			_ = sg.tx.Rollback()
		}
	}()

	result := WriteResult{PruneStatus: PruneStatusNotComplete}
	for start := 0; start < len(rows); start += upsertBatchSize {
		end := min(start+upsertBatchSize, len(rows))
		affected, err := execUpsertAccountMetadataBatch(sg.ctx, sg.tx, rows[start:end])
		if err != nil {
			return WriteResult{}, err
		}
		result.Upserted += affected
	}
	result.StaleSkipped = int64(len(rows)) - result.Upserted

	if write.Complete {
		fence, err := resolvePruneFence(
			sg.ctx, sg.tx, write.ScopeID, write.GenerationID,
			write.HasFencingToken, write.FencingToken, write.PruneWatermark,
			sg.activeID == write.GenerationID,
		)
		if err != nil {
			return WriteResult{}, err
		}
		if fence.skip {
			result.PruneStatus = PruneStatusSkipped
		} else {
			res, err := execPruneAccountMetadata(sg.ctx, sg.tx, write.ScopeID, rows, fence)
			if err != nil {
				return WriteResult{}, fmt.Errorf("prune absent cloud_account_metadata_current rows: %w", err)
			}
			pruned, err := res.RowsAffected()
			if err != nil {
				return WriteResult{}, fmt.Errorf("read cloud_account_metadata_current prune row count: %w", err)
			}
			result.Pruned = pruned
			result.PruneStatus = PruneStatusApplied
			result.PruneFenceSource = fence.source
		}
	}

	if err := sg.tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit cloud_account_metadata_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// List returns bounded account metadata rows matching filter in deterministic
// order.
func (s *AccountMetadataStore) List(ctx context.Context, filter AccountMetadataFilter) ([]AccountMetadataRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("account metadata store database is required")
	}
	query, args := buildAccountMetadataListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_account_metadata.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_account_metadata_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []AccountMetadataRow
	for rows.Next() {
		var r AccountMetadataRow
		var tagsRaw []byte
		if err := rows.Scan(
			&r.ScopeID, &r.Provider, &r.AccountID, &r.Alias, &r.Environment,
			&r.OrgUnitID, &r.OrgUnitPath, &r.Status, &tagsRaw, &r.GenerationID,
			&r.FencingToken, &r.ObservedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_account_metadata_current row: %w", err)
		}
		tags, err := parseJSONStringMap(tagsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_account_metadata_current tags for %s: %w", r.AccountID, err)
		}
		r.Tags = tags
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_account_metadata_current rows: %w", err)
	}
	return out, nil
}

// GetByAccountID looks up the freshest row for (provider, accountID) within
// optional scopeIDs, ordered by (observed_at DESC, fencing_token DESC,
// generation_id COLLATE "C" DESC, scope_id ASC, provider ASC) so cross-scope
// winners rank by freshness before the per-generation fencing token (#13563).
// Returns (AccountMetadataRow{}, false, nil) immediately when accountID is blank.
func (s *AccountMetadataStore) GetByAccountID(ctx context.Context, scopeIDs []string, provider, accountID string) (AccountMetadataRow, bool, error) {
	if s == nil || s.DB == nil {
		return AccountMetadataRow{}, false, fmt.Errorf("account metadata store database is required")
	}
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return AccountMetadataRow{}, false, nil
	}
	query, args := buildAccountMetadataGetByAccountIDSQL(scopeIDs, provider, accountID)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_account_metadata.get_by_account_id"), query, args...)
	if err != nil {
		return AccountMetadataRow{}, false, fmt.Errorf("query cloud_account_metadata_current by account_id: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return AccountMetadataRow{}, false, fmt.Errorf("iterate cloud_account_metadata_current row: %w", err)
		}
		return AccountMetadataRow{}, false, nil
	}
	var r AccountMetadataRow
	var tagsRaw []byte
	if err := rows.Scan(
		&r.ScopeID, &r.Provider, &r.AccountID, &r.Alias, &r.Environment,
		&r.OrgUnitID, &r.OrgUnitPath, &r.Status, &tagsRaw, &r.GenerationID,
		&r.FencingToken, &r.ObservedAt, &r.UpdatedAt,
	); err != nil {
		return AccountMetadataRow{}, false, fmt.Errorf("scan cloud_account_metadata_current row: %w", err)
	}
	if err := rows.Err(); err != nil {
		return AccountMetadataRow{}, false, fmt.Errorf("iterate cloud_account_metadata_current row: %w", err)
	}
	tags, err := parseJSONStringMap(tagsRaw)
	if err != nil {
		return AccountMetadataRow{}, false, fmt.Errorf("decode cloud_account_metadata_current tags for %s: %w", r.AccountID, err)
	}
	r.Tags = tags
	return r, true, nil
}

func buildAccountMetadataGetByAccountIDSQL(scopeIDs []string, provider, accountID string) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, provider, account_id, alias, environment,
    org_unit_id, org_unit_path, status, tags, generation_id,
    fencing_token, observed_at, updated_at
FROM cloud_account_metadata_current
WHERE account_id = $1`)
	args := []any{strings.TrimSpace(accountID)}
	appendEqCond(&b, &args, "provider", provider)
	if len(scopeIDs) > 0 {
		args = append(args, array.StringArray(scopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	b.WriteString(` ORDER BY observed_at DESC, fencing_token DESC, generation_id COLLATE "C" DESC, scope_id ASC, provider ASC LIMIT 1`)
	return b.String(), args
}

func buildAccountMetadataListSQL(f AccountMetadataFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, provider, account_id, alias, environment,
    org_unit_id, org_unit_path, status, tags, generation_id,
    fencing_token, observed_at, updated_at
FROM cloud_account_metadata_current
WHERE TRUE`)
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(&b, &args, "provider", f.Provider)
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "environment", f.Environment)
	appendPartialEqCond(&b, &args, "org_unit_id", f.OrgUnitID)

	b.WriteString(" ORDER BY account_id, provider, scope_id")
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

type accountKey struct {
	provider  string
	accountID string
}

func execPruneAccountMetadata(ctx context.Context, tx db.Transaction, scopeID string, keep []AccountMetadataRow, fence pruneFence) (sql.Result, error) {
	n := len(keep)
	providers := make([]string, n)
	accounts := make([]string, n)
	for i, r := range keep {
		providers[i] = r.Provider
		accounts[i] = r.AccountID
	}
	if fence.hasToken {
		return tx.ExecContext(ctx, pruneAbsentAccountMetadataSQL,
			scopeID, array.StringArray(providers), array.StringArray(accounts),
			fence.generationID, fence.token, fence.watermark,
		)
	}
	return tx.ExecContext(ctx, pruneAbsentAccountMetadataByWatermarkSQL,
		scopeID, array.StringArray(providers), array.StringArray(accounts),
		fence.watermark,
	)
}

func normalizeAccountMetadataRows(scopeID, generationID string, in []AccountMetadataRow) ([]AccountMetadataRow, error) {
	byKey := make(map[accountKey]AccountMetadataRow, len(in))
	for i, r := range in {
		r.ScopeID = scopeID
		r.GenerationID = rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID).GenerationID
		r.Provider = strings.TrimSpace(r.Provider)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.Alias = strings.TrimSpace(r.Alias)
		r.OrgUnitID = strings.TrimSpace(r.OrgUnitID)
		r.OrgUnitPath = strings.TrimSpace(r.OrgUnitPath)
		r.Status = strings.TrimSpace(r.Status)
		r.Environment = strings.TrimSpace(r.Environment)
		if r.Provider == "" || r.AccountID == "" {
			return nil, fmt.Errorf("account metadata row %d missing required provider or account_id", i)
		}
		if r.ObservedAt.IsZero() {
			return nil, fmt.Errorf("account metadata row %d missing observed_at", i)
		}
		if r.Environment == "" {
			r.Environment = ClassifyAccountEnvironment(r.Alias, r.OrgUnitPath, r.Tags)
		}
		switch r.Environment {
		case AccountEnvProd, AccountEnvNonProd, AccountEnvUnknown:
		default:
			return nil, fmt.Errorf("account metadata row %d invalid environment %q", i, r.Environment)
		}
		r.ObservedAt = r.ObservedAt.UTC()
		key := accountKey{r.Provider, r.AccountID}
		if prev, ok := byKey[key]; ok && !fenceWinsOrEqual(
			rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID),
			rowFence(prev.GenerationID, prev.FencingToken, prev.ObservedAt, generationID)) {
			continue
		}
		byKey[key] = r
	}
	out := make([]AccountMetadataRow, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].AccountID < out[j].AccountID
	})
	return out, nil
}

func execUpsertAccountMetadataBatch(ctx context.Context, tx db.Transaction, batch []AccountMetadataRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	providers := make([]string, n)
	accountIDs := make([]string, n)
	aliases := make([]string, n)
	envs := make([]string, n)
	orgUnitIDs := make([]string, n)
	orgUnitPaths := make([]string, n)
	statuses := make([]string, n)
	tagsJSON := make([]string, n)
	generationIDs := make([]string, n)
	fencingTokens := make([]string, n)
	observedAt := make([]string, n)

	for i, r := range batch {
		scopeIDs[i] = r.ScopeID
		providers[i] = r.Provider
		accountIDs[i] = r.AccountID
		aliases[i] = r.Alias
		envs[i] = r.Environment
		orgUnitIDs[i] = r.OrgUnitID
		orgUnitPaths[i] = r.OrgUnitPath
		statuses[i] = r.Status
		tagsJSON[i] = marshalStringMapJSON(r.Tags)
		generationIDs[i] = r.GenerationID
		fencingTokens[i] = strconv.FormatInt(r.FencingToken, 10)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, upsertAccountMetadataSQL,
		array.StringArray(scopeIDs), array.StringArray(providers), array.StringArray(accountIDs),
		array.StringArray(aliases), array.StringArray(envs), array.StringArray(orgUnitIDs),
		array.StringArray(orgUnitPaths), array.StringArray(statuses), array.StringArray(tagsJSON),
		array.StringArray(generationIDs), array.StringArray(fencingTokens), array.StringArray(observedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud_account_metadata_current batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_account_metadata_current upsert row count: %w", err)
	}
	return affected, nil
}
