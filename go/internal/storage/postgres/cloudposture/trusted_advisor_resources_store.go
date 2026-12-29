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

// ReplaceResourcesScopeGeneration applies one scope generation atomically into
// cloud_trusted_advisor_resources_current with generation-aware fencing and optional
// complete-generation pruning.
func (s *TrustedAdvisorStore) ReplaceResourcesScopeGeneration(ctx context.Context, write TrustedAdvisorResourceGenerationWrite) (WriteResult, error) {
	if s == nil {
		return WriteResult{}, fmt.Errorf("trusted advisor store is nil")
	}
	write.ScopeID = strings.TrimSpace(write.ScopeID)
	write.GenerationID = strings.TrimSpace(write.GenerationID)
	rows, err := normalizeTAResourceRows(write.ScopeID, write.GenerationID, write.Rows)
	if err != nil {
		return WriteResult{}, err
	}

	sg, err := beginScopeGenerationTx(
		ctx, s.DB,
		"cloud_trusted_advisor_resources.replace_scope_generation",
		"cloud_trusted_advisor_resources_current",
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
		affected, err := execUpsertTAResourcesBatch(sg.ctx, sg.tx, rows[start:end])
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
			res, err := execPruneTAResources(sg.ctx, sg.tx, write.ScopeID, rows, fence)
			if err != nil {
				return WriteResult{}, fmt.Errorf("prune absent cloud_trusted_advisor_resources_current rows: %w", err)
			}
			pruned, err := res.RowsAffected()
			if err != nil {
				return WriteResult{}, fmt.Errorf("read cloud_trusted_advisor_resources_current prune row count: %w", err)
			}
			result.Pruned = pruned
			result.PruneStatus = PruneStatusApplied
			result.PruneFenceSource = fence.source
		}
	}

	if err := sg.tx.Commit(); err != nil {
		return WriteResult{}, fmt.Errorf("commit cloud_trusted_advisor_resources_current transaction: %w", err)
	}
	committed = true
	return result, nil
}

// ListResources returns bounded Trusted Advisor flagged resource rows matching
// filter in deterministic order.
func (s *TrustedAdvisorStore) ListResources(ctx context.Context, filter TrustedAdvisorResourceFilter) ([]TrustedAdvisorResourceRow, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("trusted advisor store database is required")
	}
	query, args := buildTAResourceListSQL(filter)
	rows, err := s.DB.QueryContext(db.WithQuerySummary(ctx, "cloud_trusted_advisor_resources.list"), query, args...)
	if err != nil {
		return nil, fmt.Errorf("query cloud_trusted_advisor_resources_current: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []TrustedAdvisorResourceRow
	for rows.Next() {
		var r TrustedAdvisorResourceRow
		var anchorsRaw, metadataRaw []byte
		var lastUpdated sql.NullTime
		if err := rows.Scan(
			&r.ScopeID, &r.Provider, &r.DedupKey, &r.AccountID, &r.Region,
			&r.CheckID, &r.RecommendationARN, &r.ResourceID, &r.TargetResourceID, &r.ResourceType,
			&r.ResourceARN, &r.Status, &r.Source, &r.AWSService, &r.ExclusionStatus,
			&r.IsExcluded, &anchorsRaw, &metadataRaw, &lastUpdated,
			&r.GenerationID, &r.FencingToken, &r.ObservedAt, &r.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan cloud_trusted_advisor_resources_current row: %w", err)
		}
		anchors, err := parseJSONStringSlice(anchorsRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_trusted_advisor_resources_current correlation_anchors for %s: %w", r.DedupKey, err)
		}
		metadata, err := parseJSONStringMap(metadataRaw)
		if err != nil {
			return nil, fmt.Errorf("decode cloud_trusted_advisor_resources_current metadata for %s: %w", r.DedupKey, err)
		}
		r.CorrelationAnchors = anchors
		r.Metadata = metadata
		r.LastUpdatedAt = nullTimePtr(lastUpdated)
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate cloud_trusted_advisor_resources_current rows: %w", err)
	}
	return out, nil
}

func buildTAResourceListSQL(f TrustedAdvisorResourceFilter) (string, []any) {
	var b strings.Builder
	b.WriteString(`SELECT scope_id, provider, dedup_key, account_id, region,
    check_id, recommendation_arn, resource_id, target_resource_id, resource_type,
    resource_arn, status, source, aws_service, exclusion_status,
    is_excluded, to_json(correlation_anchors), metadata, last_updated_at,
    generation_id, fencing_token, observed_at, updated_at
FROM cloud_trusted_advisor_resources_current
WHERE TRUE`)
	var args []any
	if len(f.ScopeIDs) > 0 {
		args = append(args, array.StringArray(f.ScopeIDs))
		fmt.Fprintf(&b, " AND scope_id = ANY($%d::text[])", len(args))
	}
	appendEqCond(&b, &args, "account_id", f.AccountID)
	appendEqCond(&b, &args, "check_id", f.CheckID)
	appendEqCond(&b, &args, "status", f.Status)
	appendPartialEqCond(&b, &args, "target_resource_id", f.TargetResourceID)
	appendPartialEqCond(&b, &args, "resource_arn", f.ResourceARN)
	if !f.IncludeExcluded {
		b.WriteString(" AND is_excluded = FALSE")
	}

	b.WriteString(" ORDER BY account_id, check_id, status, dedup_key, provider, scope_id")
	args = append(args, clampLimit(f.Limit))
	fmt.Fprintf(&b, " LIMIT $%d", len(args))
	if off := clampOffset(f.Offset); off > 0 {
		args = append(args, off)
		fmt.Fprintf(&b, " OFFSET $%d", len(args))
	}
	return b.String(), args
}

func execPruneTAResources(ctx context.Context, tx db.Transaction, scopeID string, keep []TrustedAdvisorResourceRow, fence pruneFence) (sql.Result, error) {
	n := len(keep)
	providers := make([]string, n)
	dedups := make([]string, n)
	for i, r := range keep {
		providers[i] = r.Provider
		dedups[i] = r.DedupKey
	}
	if fence.hasToken {
		return tx.ExecContext(ctx, pruneAbsentTAResourcesSQL,
			scopeID, array.StringArray(providers), array.StringArray(dedups),
			fence.generationID, fence.token, fence.watermark,
		)
	}
	return tx.ExecContext(ctx, pruneAbsentTAResourcesByWatermarkSQL,
		scopeID, array.StringArray(providers), array.StringArray(dedups),
		fence.watermark,
	)
}

func normalizeTAResourceRows(scopeID, generationID string, in []TrustedAdvisorResourceRow) ([]TrustedAdvisorResourceRow, error) {
	byKey := make(map[providerDedupKey]TrustedAdvisorResourceRow, len(in))
	for i, r := range in {
		r.ScopeID = scopeID
		r.GenerationID = rowFence(r.GenerationID, r.FencingToken, r.ObservedAt, generationID).GenerationID
		r.Provider = strings.TrimSpace(r.Provider)
		r.DedupKey = strings.TrimSpace(r.DedupKey)
		r.AccountID = strings.TrimSpace(r.AccountID)
		r.CheckID = strings.TrimSpace(r.CheckID)
		r.ResourceID = strings.TrimSpace(r.ResourceID)
		r.Status = strings.TrimSpace(r.Status)
		if r.Provider == "" || r.DedupKey == "" || r.AccountID == "" || r.CheckID == "" || r.ResourceID == "" || r.Status == "" {
			return nil, fmt.Errorf("trusted advisor resource row %d missing required identity or status", i)
		}
		if r.ObservedAt.IsZero() {
			return nil, fmt.Errorf("trusted advisor resource row %d missing observed_at", i)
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
	out := make([]TrustedAdvisorResourceRow, 0, len(byKey))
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

func execUpsertTAResourcesBatch(ctx context.Context, tx db.Transaction, batch []TrustedAdvisorResourceRow) (int64, error) {
	n := len(batch)
	scopeIDs := make([]string, n)
	providers := make([]string, n)
	dedupKeys := make([]string, n)
	accountIDs := make([]string, n)
	regions := make([]string, n)
	checkIDs := make([]string, n)
	recARNs := make([]string, n)
	resourceIDs := make([]string, n)
	targetResIDs := make([]string, n)
	resourceTypes := make([]string, n)
	resourceARNs := make([]string, n)
	statuses := make([]string, n)
	sources := make([]string, n)
	awsServices := make([]string, n)
	exclusionStatuses := make([]string, n)
	isExcluded := make([]string, n)
	anchorsJSON := make([]string, n)
	metadataJSON := make([]string, n)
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
		resourceIDs[i] = r.ResourceID
		targetResIDs[i] = r.TargetResourceID
		resourceTypes[i] = r.ResourceType
		resourceARNs[i] = r.ResourceARN
		statuses[i] = r.Status
		sources[i] = r.Source
		awsServices[i] = r.AWSService
		exclusionStatuses[i] = r.ExclusionStatus
		isExcluded[i] = strconv.FormatBool(r.IsExcluded)
		anchorsJSON[i] = marshalStringSliceJSON(r.CorrelationAnchors)
		metadataJSON[i] = marshalStringMapJSON(r.Metadata)
		lastUpdatedAt[i] = nullableTimeString(r.LastUpdatedAt)
		generationIDs[i] = r.GenerationID
		fencingTokens[i] = strconv.FormatInt(r.FencingToken, 10)
		observedAt[i] = r.ObservedAt.UTC().Format(time.RFC3339Nano)
	}

	res, err := tx.ExecContext(ctx, upsertTAResourcesSQL,
		array.StringArray(scopeIDs), array.StringArray(providers), array.StringArray(dedupKeys),
		array.StringArray(accountIDs), array.StringArray(regions), array.StringArray(checkIDs),
		array.StringArray(recARNs), array.StringArray(resourceIDs), array.StringArray(targetResIDs),
		array.StringArray(resourceTypes), array.StringArray(resourceARNs), array.StringArray(statuses),
		array.StringArray(sources), array.StringArray(awsServices), array.StringArray(exclusionStatuses),
		array.StringArray(isExcluded), array.StringArray(anchorsJSON), array.StringArray(metadataJSON),
		array.StringArray(lastUpdatedAt), array.StringArray(generationIDs), array.StringArray(fencingTokens),
		array.StringArray(observedAt),
	)
	if err != nil {
		return 0, fmt.Errorf("upsert cloud_trusted_advisor_resources_current batch (%d rows): %w", n, err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("read cloud_trusted_advisor_resources_current upsert row count: %w", err)
	}
	return affected, nil
}
