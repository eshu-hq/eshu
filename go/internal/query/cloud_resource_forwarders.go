// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/impact/deployment"
)

// Cloud-resource evidence loaders moved to deployment for #6060 (they back
// deployment-trace cloud evidence). The names below forward so root callers
// and staying tests keep working; the single home is deployment.

const (
	uncorrelatedCloudResourceCandidateLimit = deployment.UncorrelatedCloudResourceCandidateLimit
	serviceCloudResourceDependencyLimit     = deployment.ServiceCloudResourceDependencyLimit
	infraResourceFreeTextPredicate          = deployment.InfraResourceFreeTextPredicate
)

func loadUncorrelatedCloudResourceCandidates(
	ctx context.Context,
	graph GraphQuery,
	serviceName string,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadUncorrelatedCloudResourceCandidates(ctx, graph, serviceName, limit)
}

func loadUncorrelatedCloudResourceCandidatesBounded(
	ctx context.Context,
	graph GraphQuery,
	serviceName string,
	limit int,
) ([]map[string]any, bool, error) {
	return deployment.LoadUncorrelatedCloudResourceCandidatesBounded(ctx, graph, serviceName, limit)
}

func loadMaterializedServiceCloudResourceDependencies(
	ctx context.Context,
	graph GraphQuery,
	repoID string,
	workloadID string,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadMaterializedServiceCloudResourceDependencies(ctx, graph, repoID, workloadID, limit)
}

func loadConfigDerivedCloudResourceDependencies(
	ctx context.Context,
	graph GraphQuery,
	deploymentEvidence map[string]any,
	limit int,
) ([]map[string]any, error) {
	return deployment.LoadConfigDerivedCloudResourceDependencies(ctx, graph, deploymentEvidence, limit)
}

func loadConfigDerivedCloudResourceDependenciesBounded(
	ctx context.Context,
	graph GraphQuery,
	deploymentEvidence map[string]any,
	limit int,
) ([]map[string]any, bool, error) {
	return deployment.LoadConfigDerivedCloudResourceDependenciesBounded(ctx, graph, deploymentEvidence, limit)
}

func configReadCloudResourceAnchors(deploymentEvidence map[string]any) ([]string, bool) {
	return deployment.ConfigReadCloudResourceAnchors(deploymentEvidence)
}

const (
	cloudOriginOverrideBatchSize = 500
	cloudOriginMaxBatches        = 50
)

type cloudOriginBatchRow struct {
	uid    string
	origin string
}

func (s *PostgresCloudResourceListStore) queryLatestOriginOverrideBatch(
	ctx context.Context,
	afterUID, provider, resourceType, accountID string,
	allScopes bool,
	allowedRepoIDs, allowedScopeIDs []string,
) ([]cloudOriginBatchRow, string, error) {
	args := make([]any, 0, 8)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	auth := cloudResourceActiveFactAuth(allScopes, allowedRepoIDs, allowedScopeIDs, bind)
	var preds []string
	if afterUID != "" {
		preds = append(preds, "AND fact.payload->>'cloud_resource_uid' > "+bind(afterUID))
	}
	if provider != "" {
		pArg := bind(provider)
		preds = append(preds, "AND (NULLIF(BTRIM(fact.payload->>'provider'), '') IS NULL OR fact.payload->>'provider' = "+pArg+" OR fact.collector_kind = "+pArg+")")
	}
	if resourceType != "" {
		rtArg := bind(resourceType)
		preds = append(preds, "AND (NULLIF(BTRIM(fact.payload->>'resource_type'), '') IS NULL OR fact.payload->>'resource_type' = "+rtArg+")")
	}
	if accountID != "" {
		acctArg := bind(accountID)
		preds = append(preds, "AND (NULLIF(BTRIM(fact.payload->>'account_id'), '') IS NULL OR fact.payload->>'account_id' = "+acctArg+")")
	}
	limitArg := bind(cloudOriginOverrideBatchSize)

	q := `WITH batch_uids AS (
  SELECT DISTINCT fact.payload->>'cloud_resource_uid' AS uid
  ` + cloudResourceActiveFactJoinAs("fact") + `
  WHERE fact.fact_kind = 'reducer_cloud_resource_identity'
    AND fact.is_tombstone = FALSE
    AND NULLIF(BTRIM(fact.payload->>'cloud_resource_uid'), '') IS NOT NULL
    AND NULLIF(BTRIM(fact.payload->>'management_origin'), '') IS NOT NULL
    ` + cloudResourceActiveFactWhereAs("fact") + auth + ` ` + strings.Join(preds, " ") + `
  ORDER BY fact.payload->>'cloud_resource_uid' ASC
  LIMIT ` + limitArg + `
)
SELECT DISTINCT ON (fact.payload->>'cloud_resource_uid')
       fact.payload->>'cloud_resource_uid',
       BTRIM(fact.payload->>'management_origin')
` + cloudResourceActiveFactJoinAs("fact") + `
JOIN batch_uids AS b ON b.uid = fact.payload->>'cloud_resource_uid'
WHERE fact.fact_kind = 'reducer_cloud_resource_identity'
  AND fact.is_tombstone = FALSE
  AND NULLIF(BTRIM(fact.payload->>'management_origin'), '') IS NOT NULL
  ` + cloudResourceActiveFactWhereAs("fact") + auth + `
ORDER BY fact.payload->>'cloud_resource_uid', fact.observed_at DESC, fact.fact_id DESC`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, "", fmt.Errorf("query cloud origin override batch: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var out []cloudOriginBatchRow
	var lastUID string
	for rows.Next() {
		var item cloudOriginBatchRow
		if err := rows.Scan(&item.uid, &item.origin); err != nil {
			return nil, "", fmt.Errorf("scan cloud origin override batch: %w", err)
		}
		out = append(out, item)
		lastUID = item.uid
	}
	return out, lastUID, rows.Err()
}

func (s *PostgresCloudResourceListStore) verifyOwnerCandidatesByBatch(
	ctx context.Context,
	uids []string,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
	extraCondition string,
	extraArg string,
) ([]CloudResourceListIdentity, error) {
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
	noOriginFilter := filter
	noOriginFilter.ManagementOrigin = ""
	conditions = appendExtendedCloudResourceFilterConditions(conditions, noOriginFilter, matches, bind)
	if extraCondition != "" {
		conditions = append(conditions, fmt.Sprintf(extraCondition, bind(extraArg)))
	}
	if filter.AfterID != "" {
		conditions = append(conditions, "(owner.winning_row->>'resource_type', owner.uid) > ("+bind(filter.AfterResourceType)+", "+bind(filter.AfterID)+")")
	}

	q := `SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type
FROM graph_node_owner AS owner
WHERE ` + strings.Join(conditions, "\n  AND ") + `
ORDER BY owner.winning_row->>'resource_type', owner.uid`

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("verify cloud resource origin candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []CloudResourceListIdentity
	for rows.Next() {
		var id CloudResourceListIdentity
		if err := rows.Scan(&id.UID, &id.ResourceType); err != nil {
			return nil, fmt.Errorf("scan verified origin candidate: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ListCloudResourceIdentityPage returns the bounded identity page alongside
// whether an internal management_origin scan cap stopped before exhausting
// eligible rows.
func (s *PostgresCloudResourceListStore) ListCloudResourceIdentityPage(
	ctx context.Context,
	filter CloudResourceListPageFilter,
) (CloudResourceListPageResult, error) {
	if s == nil || s.db == nil {
		return CloudResourceListPageResult{}, fmt.Errorf("cloud resource list database is required")
	}
	if filter.ManagementOrigin != "" {
		var matches cloudResourceFactMatches
		if filter.OwningRepoID != "" {
			var err error
			matches, err = s.loadCloudResourceRepoMatches(
				ctx, filter.OwningRepoID, filter.Provider, filter.ResourceType, filter.AccountID,
				filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs, filter.ExtraOwningRepoUIDs...,
			)
			if err != nil {
				return CloudResourceListPageResult{}, err
			}
		}
		identities, scanTruncated, err := s.listCloudResourceIdentitiesByOriginPage(ctx, filter, matches)
		if err != nil {
			return CloudResourceListPageResult{}, err
		}
		return CloudResourceListPageResult{Identities: identities, ScanTruncated: scanTruncated}, nil
	}
	identities, err := s.ListCloudResourceIdentities(ctx, filter)
	if err != nil {
		return CloudResourceListPageResult{}, err
	}
	return CloudResourceListPageResult{Identities: identities}, nil
}

func (s *PostgresCloudResourceListStore) listCloudResourceIdentitiesByOrigin(
	ctx context.Context,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) ([]CloudResourceListIdentity, error) {
	identities, _, err := s.listCloudResourceIdentitiesByOriginPage(ctx, filter, matches)
	return identities, err
}

func (s *PostgresCloudResourceListStore) listCloudResourceIdentitiesByOriginPage(
	ctx context.Context,
	filter CloudResourceListPageFilter,
	matches cloudResourceFactMatches,
) ([]CloudResourceListIdentity, bool, error) {
	// Arm 2: collect latest active reducer_cloud_resource_identity overrides matching
	// filter.ManagementOrigin whose owner.winning_row has a different or empty origin.
	var overrideRows []CloudResourceListIdentity
	lastUID := ""
	overrideExhausted := false
	for b := 0; b < cloudOriginMaxBatches; b++ {
		batch, nextLast, err := s.queryLatestOriginOverrideBatch(
			ctx, lastUID, filter.Provider, filter.ResourceType, filter.AccountID,
			filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
		)
		if err != nil {
			return nil, false, err
		}
		if len(batch) == 0 {
			overrideExhausted = true
			break
		}
		var matching []string
		for _, item := range batch {
			if item.origin == filter.ManagementOrigin {
				matching = append(matching, item.uid)
			}
		}
		if len(matching) > 0 {
			verified, err := s.verifyOwnerCandidatesByBatch(
				ctx, matching, filter, matches,
				"COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), '') <> %s",
				filter.ManagementOrigin,
			)
			if err != nil {
				return nil, false, err
			}
			overrideRows = append(overrideRows, verified...)
		}
		if len(batch) < cloudOriginOverrideBatchSize {
			overrideExhausted = true
			break
		}
		lastUID = nextLast
	}

	// Arm 1: page graph_node_owner rows whose winning_row matches ManagementOrigin,
	// excluding any row whose active reducer_cloud_resource_identity overrides it away.
	batchLimit := filter.Limit
	if batchLimit < 50 {
		batchLimit = 50
	}
	armFilter := filter
	armFilter.Limit = batchLimit
	kept := make([]CloudResourceListIdentity, 0, filter.Limit)
	armExhausted := false
	reachedTarget := false

	for b := 0; b < cloudOriginMaxBatches; b++ {
		q, args := buildCloudResourceIdentityListQueryWithMatches(armFilter, matches)
		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, false, fmt.Errorf("select cloud resource identity origin page: %w", err)
		}
		var raw []CloudResourceListIdentity
		var rawUIDs []string
		for rows.Next() {
			var id CloudResourceListIdentity
			if err := rows.Scan(&id.UID, &id.ResourceType); err != nil {
				_ = rows.Close()
				return nil, false, fmt.Errorf("scan cloud resource identity origin page: %w", err)
			}
			raw = append(raw, id)
			rawUIDs = append(rawUIDs, id.UID)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, false, fmt.Errorf("iterate cloud resource identity origin page: %w", err)
		}
		_ = rows.Close()

		if len(raw) == 0 {
			armExhausted = true
			break
		}
		overrides, err := s.queryEffectiveManagementOriginsForUIDs(
			ctx, rawUIDs, filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
		)
		if err != nil {
			return nil, false, err
		}
		for _, id := range raw {
			if ov, has := overrides[id.UID]; !has || ov == filter.ManagementOrigin {
				kept = append(kept, id)
			}
		}
		last := raw[len(raw)-1]
		if len(raw) < batchLimit {
			armExhausted = true
			break
		}
		armFilter.AfterResourceType = last.ResourceType
		armFilter.AfterID = last.UID

		finalizedCount := len(kept)
		for _, ov := range overrideRows {
			if ov.ResourceType < last.ResourceType || (ov.ResourceType == last.ResourceType && ov.UID <= last.UID) {
				finalizedCount++
			}
		}
		if finalizedCount >= filter.Limit {
			reachedTarget = true
			break
		}
	}

	scanTruncated := !overrideExhausted || (!armExhausted && !reachedTarget)
	seen := make(map[string]struct{}, len(kept)+len(overrideRows))
	merged := make([]CloudResourceListIdentity, 0, len(kept)+len(overrideRows))
	for _, id := range append(kept, overrideRows...) {
		if _, dup := seen[id.UID]; dup {
			continue
		}
		seen[id.UID] = struct{}{}
		merged = append(merged, id)
	}
	sort.Slice(merged, func(i, j int) bool {
		if merged[i].ResourceType != merged[j].ResourceType {
			return merged[i].ResourceType < merged[j].ResourceType
		}
		return merged[i].UID < merged[j].UID
	})
	if len(merged) > filter.Limit {
		merged = merged[:filter.Limit]
	}
	return merged, scanTruncated, nil
}
