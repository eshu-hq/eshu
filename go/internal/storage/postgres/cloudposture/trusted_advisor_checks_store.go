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

// TrustedAdvisorStore persists and queries cloud_trusted_advisor_checks_current
// and cloud_trusted_advisor_resources_current.
type TrustedAdvisorStore struct {
	DB db.ExecQueryer
}

// NewTrustedAdvisorStore builds a TrustedAdvisorStore over database.
func NewTrustedAdvisorStore(database db.ExecQueryer) *TrustedAdvisorStore {
	return &TrustedAdvisorStore{DB: database}
}

// ReplaceChecksScopeGeneration applies one scope generation atomically into
// cloud_trusted_advisor_checks_current with generation-aware fencing and optional
// complete-generation pruning.
func (s *TrustedAdvisorStore) ReplaceChecksScopeGeneration(ctx context.Context, write TrustedAdvisorCheckGenerationWrite) (WriteResult, error) {
	if s == nil {
		return WriteResult{}, fmt.Errorf("trusted advisor store is nil")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	rows, err := normalizeTACheckRows(write.ScopeID, write.GenerationID, write.Rows)
	if err != nil {
		return WriteResult{}, err
	}

	sg, err := beginScopeGenerationTx(
		ctx, s.DB,
		"cloud_trusted_advisor_checks.replace_scope_generation",
		"cloud_trusted_advisor_checks_current",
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
		affected, err := execUpsertTAChecksBatch(sg.ctx, sg.tx, rows[start:end])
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
			res, err := execPruneTAChecks(sg.ctx, sg.tx, write.ScopeID, rows, fence)
			if err != nil {
				return WriteResult{}, fmt.Errorf("prune absent cloud_trusted_advisor_checks_current rows: %w", err)
			}
			pruned, err := res.RowsAffected()
			if err != nil {
				return WriteResult{}, fmt.Errorf("read cloud_trusted_advisor_checks_current prune row count: %w", err)
			}
			result.Pruned = pruned
			result.PruneStatus = PruneStatusApplied
			result.PruneFenceSource = fence.source
		}
	}

	if err := sg.tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit cloud_trusted_advisor_checks_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// ListChecks returns bounded Trusted Advisor check rows matching filter in
// deterministic order.
func (s *TrustedAdvisorStore) ListChecks(ctx context.Context, filter TrustedAdvisorCheckFilter) ([]TrustedAdvisorCheckRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("trusted advisor store database is required")
	}
	query, args := buildTACheckListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_trusted_advisor_checks.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_trusted_advisor_checks_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []TrustedAdvisorCheckRow
	for rows.Next() {
		var r TrustedAdvisorCheckRow
		var pillarsRaw []byte
		var lastUpdated sql.NullTime
		if err := rows.Scan(
			&r.ScopeID, &r.Provider, &r.DedupKey, &r.AccountID, &r.Region,
			&r.CheckID, &r.RecommendationARN, &r.Name, &r.Status, &r.Source,
			&r.AWSService, &r.Category, &pillarsRaw, &r.Description, &r.RecommendedAction,
			&r.ErrorCount, &r.WarningCount, &r.OKCount, &r.SuppressedCount, &r.ConsoleURL,
			&lastUpdated, &r.GenerationID, &r.FencingToken, &r.ObservedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_trusted_advisor_checks_current row: %w", err)
		}
		pillars, err := parseJSONStringSlice(pillarsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_trusted_advisor_checks_current pillars for %s: %w", r.DedupKey, err)
		}
		r.Pillars = pillars
		r.LastUpdatedAt = nullTimePtr(lastUpdated)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_trusted_advisor_checks_current rows: %w", err)
	}
	return out, nil
}

func buildTACheckListSQL(f TrustedAdvisorCheckFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, provider, dedup_key, account_id, region,
    check_id, recommendation_arn, name, status, source,
    aws_service, category, to_json(pillars), description, recommended_action,
    error_count, warning_count, ok_count, suppressed_count, console_url,
    last_updated_at, generation_id, fencing_token, observed_at, updated_at
FROM cloud_trusted_advisor_checks_current
WHERE TRUE`)
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "check_id", f.CheckID)
	appendEqCond(&b, &args, "status", f.Status)
	appendEqCond(&b, &args, "source", f.Source)
	appendPartialEqCond(&b, &args, "aws_service", f.AWSService)
	appendEqCond(&b, &args, "category", f.Category)

	b.WriteString(" ORDER BY account_id, status, source, check_id, dedup_key, provider, scope_id")
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

type providerDedupKey struct {
	provider string
	dedupKey string
}

func execPruneTAChecks(ctx context.Context, tx db.Transaction, scopeID string, keep []TrustedAdvisorCheckRow, fence pruneFence) (sql.Result, error) {
	n := len(keep)
	providers := make([]string, n)
	dedups := make([]string, n)
	for i, r := range keep {
		providers[i] = r.Provider
		dedups[i] = r.DedupKey
	}
	if fence.hasToken {
		return tx.ExecContext(ctx, pruneAbsentTAChecksSQL,
			scopeID, array.StringArray(providers), array.StringArray(dedups),
			fence.generationID, fence.token, fence.watermark,
		)
	}
	return tx.ExecContext(ctx, pruneAbsentTAChecksByWatermarkSQL,
		scopeID, array.StringArray(providers), array.StringArray(dedups),
		fence.watermark,
	)
}

func normalizeTACheckRows(scopeID, generationID string, in []TrustedAdvisorCheckRow) ([]TrustedAdvisorCheckRow, error) {
	byKey := make(map[providerDedupKey]TrustedAdvisorCheckRow, len(in))
	for i, r := range in {
		r.ScopeID = scopeID
		r.GenerationID = rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID).GenerationID
		r.Provider = strings.TrimSpace(r.Provider)
		r.DedupKey = strings.TrimSpace(r.DedupKey)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.CheckID = strings.TrimSpace(r.CheckID)
		r.Name = strings.TrimSpace(r.Name)
		r.Status = strings.TrimSpace(r.Status)
		r.Source = strings.TrimSpace(r.Source)
		if r.Provider == "" || r.DedupKey == "" || r.AccountID == "" || r.CheckID == "" || r.Name == "" || r.Status == "" || r.Source == "" {
			return nil, fmt.Errorf("trusted advisor check row %d missing required identity, status, or source", i)
		}
		if r.ObservedAt.IsZero() {
			return nil, fmt.Errorf("trusted advisor check row %d missing observed_at", i)
		}
		r.ObservedAt = r.ObservedAt.UTC()
		key := providerDedupKey{r.Provider, r.DedupKey}
		if prev, ok := byKey[key]; ok && !fenceWinsOrEqual(
			rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID),
			rowFence(prev.GenerationID, prev.FencingToken, prev.ObservedAt, generationID)) {
			continue
		}
		byKey[key] = r
	}
	out := make([]TrustedAdvisorCheckRow, 0, len(byKey))
	for _, r := range byKey {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].DedupKey < out[j].DedupKey
	})
	return out, nil
}

func execUpsertTAChecksBatch(ctx context.Context, tx db.Transaction, batch []TrustedAdvisorCheckRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	providers := make([]string, n)
	dedupKeys := make([]string, n)
	accountIDs := make([]string, n)
	regions := make([]string, n)
	checkIDs := make([]string, n)
	recARNs := make([]string, n)
	names := make([]string, n)
	statuses := make([]string, n)
	sources := make([]string, n)
	awsServices := make([]string, n)
	categories := make([]string, n)
	pillarsJSON := make([]string, n)
	descriptions := make([]string, n)
	recActions := make([]string, n)
	errCounts := make([]string, n)
	warnCounts := make([]string, n)
	okCounts := make([]string, n)
	suppCounts := make([]string, n)
	consoleURLs := make([]string, n)
	lastUpdatedAt := make([]string, n)
	generationIDs := make([]string, n)
	fencingTokens := make([]string, n)
	observedAt := make([]string, n)

	for i, r := range batch {
		scopeIDs[i] = r.ScopeID
		providers[i] = r.Provider
		dedupKeys[i] = r.DedupKey
		accountIDs[i] = r.AccountID
		regions[i] = r.Region
		checkIDs[i] = r.CheckID
		recARNs[i] = r.RecommendationARN
		names[i] = r.Name
		statuses[i] = r.Status
		sources[i] = r.Source
		awsServices[i] = r.AWSService
		categories[i] = r.Category
		pillarsJSON[i] = marshalStringSliceJSON(r.Pillars)
		descriptions[i] = r.Description
		recActions[i] = r.RecommendedAction
		errCounts[i] = strconv.FormatInt(r.ErrorCount, 10)
		warnCounts[i] = strconv.FormatInt(r.WarningCount, 10)
		okCounts[i] = strconv.FormatInt(r.OKCount, 10)
		suppCounts[i] = strconv.FormatInt(r.SuppressedCount, 10)
		consoleURLs[i] = r.ConsoleURL
		lastUpdatedAt[i] = nullableTimeString(r.LastUpdatedAt)
		generationIDs[i] = r.GenerationID
		fencingTokens[i] = strconv.FormatInt(r.FencingToken, 10)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, upsertTAChecksSQL,
		array.StringArray(scopeIDs), array.StringArray(providers), array.StringArray(dedupKeys),
		array.StringArray(accountIDs), array.StringArray(regions), array.StringArray(checkIDs),
		array.StringArray(recARNs), array.StringArray(names), array.StringArray(statuses),
		array.StringArray(sources), array.StringArray(awsServices), array.StringArray(categories),
		array.StringArray(pillarsJSON), array.StringArray(descriptions), array.StringArray(recActions),
		array.StringArray(errCounts), array.StringArray(warnCounts), array.StringArray(okCounts),
		array.StringArray(suppCounts), array.StringArray(consoleURLs), array.StringArray(lastUpdatedAt),
		array.StringArray(generationIDs), array.StringArray(fencingTokens), array.StringArray(observedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud_trusted_advisor_checks_current batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_trusted_advisor_checks_current upsert row count: %w", err)
	}
	return affected, nil
}
