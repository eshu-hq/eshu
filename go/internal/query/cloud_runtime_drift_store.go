// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"

	"go.opentelemetry.io/otel"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// PostgresMultiCloudRuntimeDriftStore adapts active reducer-materialized
// runtime drift facts to the query package's stable readback contract. It is
// the Postgres-backed implementation of MultiCloudRuntimeDriftStore,
// aggregating BOTH reducer_multi_cloud_runtime_drift_finding (gcp, azure) and
// reducer_aws_cloud_runtime_drift_finding (aws) rows via
// postgres.MultiCloudRuntimeDriftFindingStore.ListActiveFindingsAcrossProviders
// / CountActiveFindingsAcrossProviders (#5759 follow-up) -- one bounded,
// globally ordered SQL query per call, not a per-provider fan-out.
type PostgresMultiCloudRuntimeDriftStore struct {
	store postgres.MultiCloudRuntimeDriftFindingStore
}

// NewPostgresMultiCloudRuntimeDriftStore creates a query adapter over
// runtime drift reducer facts in Postgres, instrumenting the underlying
// database so the readback inherits the shared store telemetry.
func NewPostgresMultiCloudRuntimeDriftStore(db *sql.DB) *PostgresMultiCloudRuntimeDriftStore {
	storeDB := &postgres.InstrumentedDB{
		Inner:     postgres.SQLDB{DB: db},
		Tracer:    otel.Tracer(telemetry.DefaultSignalName),
		StoreName: "multi_cloud_runtime_drift",
	}
	return &PostgresMultiCloudRuntimeDriftStore{
		store: postgres.NewMultiCloudRuntimeDriftFindingStore(storeDB),
	}
}

// NewPostgresMultiCloudRuntimeDriftStoreWithReadStore creates the runtime
// drift adapter over a guarded query-only connection. It keeps the same
// Postgres query telemetry as the legacy constructor.
func NewPostgresMultiCloudRuntimeDriftStoreWithReadStore(reader db.Queryer) *PostgresMultiCloudRuntimeDriftStore {
	instrumented := &postgres.InstrumentedQueryer{
		Inner:     reader,
		Tracer:    otel.Tracer(telemetry.DefaultSignalName),
		StoreName: "multi_cloud_runtime_drift",
	}
	return &PostgresMultiCloudRuntimeDriftStore{
		store: postgres.NewMultiCloudRuntimeDriftFindingReader(instrumented),
	}
}

// ListActiveMultiCloudRuntimeDriftFindings returns one bounded, globally
// ordered page of active runtime drift findings for the caller's scope,
// aggregated across the provider-neutral (gcp, azure) and AWS-specific fact
// kinds (#5759 follow-up) via postgres.ListActiveFindingsAcrossProviders.
func (s *PostgresMultiCloudRuntimeDriftStore) ListActiveMultiCloudRuntimeDriftFindings(
	ctx context.Context,
	filter MultiCloudRuntimeDriftFilter,
) ([]MultiCloudRuntimeDriftFindingRow, error) {
	if s == nil {
		return nil, nil
	}
	rows, err := s.store.ListActiveFindingsAcrossProviders(ctx, cloudRuntimeDriftAggregateFilterToStore(filter))
	if err != nil {
		return nil, err
	}
	out := make([]MultiCloudRuntimeDriftFindingRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, cloudRuntimeDriftAggregateRowFromStore(row))
	}
	return out, nil
}

// CountActiveMultiCloudRuntimeDriftFindings returns the total active finding
// count for the same bounded, provider-aggregated filters used by the list
// path.
func (s *PostgresMultiCloudRuntimeDriftStore) CountActiveMultiCloudRuntimeDriftFindings(
	ctx context.Context,
	filter MultiCloudRuntimeDriftFilter,
) (int, error) {
	if s == nil {
		return 0, nil
	}
	return s.store.CountActiveFindingsAcrossProviders(ctx, cloudRuntimeDriftAggregateFilterToStore(filter))
}

func multiCloudRuntimeDriftRowFromStore(
	row postgres.MultiCloudRuntimeDriftFindingRow,
) MultiCloudRuntimeDriftFindingRow {
	return MultiCloudRuntimeDriftFindingRow{
		FactID:                       row.FactID,
		ScopeID:                      row.ScopeID,
		GenerationID:                 row.GenerationID,
		SourceSystem:                 row.SourceSystem,
		Provider:                     row.Provider,
		CloudResourceUID:             row.CloudResourceUID,
		RawIdentity:                  row.RawIdentity,
		FindingKind:                  row.FindingKind,
		ManagementStatus:             row.ManagementStatus,
		Confidence:                   row.Confidence,
		MatchedTerraformStateAddress: row.MatchedTerraformStateAddress,
		MissingEvidence:              row.MissingEvidence,
		WarningFlags:                 row.WarningFlags,
		RecommendedAction:            row.RecommendedAction,
		DriftedAttributes:            driftedAttributesFromEvidence(row.Evidence),
	}
}

func (s *PostgresCloudResourceListStore) summarizeOwnerOriginBatch(
	ctx context.Context,
	uids []string,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
) ([]struct{ uid, ownerOrigin, groupKey string }, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, 12)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	auth := cloudResourceActiveFactAuth(filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs, bind)
	conditions := []string{
		"owner.uid = ANY(" + bind(uids) + "::text[])",
		"owner.winning_row->>'resource_type' IS NOT NULL",
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
		"COALESCE((SELECT TRUE " + cloudResourceActiveFactJoinAs("fact") +
			" WHERE fact.fact_id = owner.winning_row->>'source_fact_id' " + cloudResourceActiveFactWhereAs("fact") + auth +
			" AND fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key' LIMIT 1 ), FALSE)",
	}
	if filter.Provider != "" {
		conditions = append(conditions, "owner.winning_row->>'collector_kind' = "+bind(filter.Provider))
	}
	if filter.ResourceType != "" {
		conditions = append(conditions, "owner.winning_row->>'resource_type' = "+bind(filter.ResourceType))
	}
	if filter.Region != "" {
		conditions = append(conditions, "owner.winning_row->>'region' = "+bind(filter.Region))
	}
	if filter.AccountID != "" {
		conditions = append(conditions, "owner.winning_row->>'account_id' = "+bind(filter.AccountID))
	}
	conditions = appendExtendedCloudResourceFilterConditions(conditions, CloudResourceListPageFilter{
		ServiceKind: filter.ServiceKind, State: filter.State, OwningRepoID: filter.OwningRepoID,
		ExtraOwningRepoUIDs: filter.ExtraOwningRepoUIDs, Query: filter.Query,
		AllScopes: filter.AllScopes, AllowedRepositoryIDs: filter.AllowedRepositoryIDs, AllowedScopeIDs: filter.AllowedScopeIDs,
	}, matches, bind)

	var groupExpr string
	switch filter.GroupBy {
	case "account_id":
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'account_id'), ''), 'unknown')"
	case "region":
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'region'), ''), 'unknown')"
	case "management_origin":
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown')"
	default:
		groupExpr = "COALESCE(NULLIF(BTRIM(owner.winning_row->>'resource_type'), ''), 'unknown')"
	}
	q := "SELECT owner.uid, COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown'), " + groupExpr +
		" FROM graph_node_owner AS owner WHERE " + strings.Join(conditions, "\n  AND ")

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("summarize owner origin batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []struct{ uid, ownerOrigin, groupKey string }
	for rows.Next() {
		var item struct{ uid, ownerOrigin, groupKey string }
		if err := rows.Scan(&item.uid, &item.ownerOrigin, &item.groupKey); err != nil {
			return nil, fmt.Errorf("scan owner origin batch: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *PostgresCloudResourceListStore) applyCloudResourceSummaryOriginOverrides(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	base CloudResourceSummary,
	fetchLimit int,
) (CloudResourceSummary, error) {
	counts := make(map[string]int64, len(base.Groups)+4)
	for _, g := range base.Groups {
		counts[g.Key] = g.Count
	}
	lastUID := ""
	overrideExhausted := false
	for b := 0; b < cloudOriginMaxBatches; b++ {
		batch, nextLast, err := s.queryLatestOriginOverrideBatch(
			ctx, lastUID, filter.Provider, filter.ResourceType, filter.AccountID,
			filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
		)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		if len(batch) == 0 {
			overrideExhausted = true
			break
		}
		uids := make([]string, 0, len(batch))
		effByUID := make(map[string]string, len(batch))
		for _, item := range batch {
			uids = append(uids, item.uid)
			effByUID[item.uid] = item.origin
		}
		ownerRows, err := s.summarizeOwnerOriginBatch(ctx, uids, filter, matches)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		for _, r := range ownerRows {
			effOrigin := effByUID[r.uid]
			if effOrigin == "" || effOrigin == r.ownerOrigin {
				continue
			}
			if filter.ManagementOrigin == "" {
				counts[r.ownerOrigin]--
				counts[effOrigin]++
				continue
			}
			bucket := r.groupKey
			if filter.GroupBy == "management_origin" {
				bucket = filter.ManagementOrigin
			}
			if r.ownerOrigin == filter.ManagementOrigin && effOrigin != filter.ManagementOrigin {
				counts[bucket]--
			} else if r.ownerOrigin != filter.ManagementOrigin && effOrigin == filter.ManagementOrigin {
				counts[bucket]++
			}
		}
		if len(batch) < cloudOriginOverrideBatchSize {
			overrideExhausted = true
			break
		}
		lastUID = nextLast
	}

	var total int64
	groups := make([]CloudResourceSummaryGroup, 0, len(counts))
	for key, count := range counts {
		if count <= 0 {
			continue
		}
		total += count
		groups = append(groups, CloudResourceSummaryGroup{Key: key, Count: count})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Key < groups[j].Key
	})
	truncated := len(groups) > fetchLimit || !overrideExhausted
	if len(groups) > fetchLimit {
		groups = groups[:fetchLimit]
	}
	return CloudResourceSummary{Total: total, Groups: groups, Truncated: truncated}, nil
}
