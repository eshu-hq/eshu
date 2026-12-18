// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
)

type cloudResourceOwningRepoCandidate struct {
	uid          string
	resourceType string
	ownerOrigin  string
	groupKey     string
}

// summarizeCloudResourcesForOwningRepo computes grouped counts using the same
// canonical owner and management-origin precedence as listCloudResources
// (EnrichCloudResources + WorkloadInstance USES fallback via ExtraOwningRepoUIDs),
// so /summary and /resources agree whenever multiple ownership sources exist.
func (s *PostgresCloudResourceListStore) summarizeCloudResourcesForOwningRepo(
	ctx context.Context,
	filter CloudResourceSummaryFilter,
	fetchLimit int,
) (CloudResourceSummary, error) {
	if !filter.AllScopes && !slices.Contains(filter.AllowedRepositoryIDs, filter.OwningRepoID) {
		return CloudResourceSummary{HasTotalGroups: true}, nil
	}
	matches, err := s.loadCloudResourceRepoMatches(
		ctx, filter.OwningRepoID, filter.Provider, filter.ResourceType, filter.AccountID,
		filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
	)
	if err != nil {
		return CloudResourceSummary{}, err
	}
	// One stamp-gate probe per summary request picks the candidate batch
	// liveness leg for every batch below (#12438).
	stamped, err := s.cloudResourceSummaryStamped(ctx)
	if err != nil {
		return CloudResourceSummary{}, err
	}
	extraUIDSet := make(map[string]struct{}, len(filter.ExtraOwningRepoUIDs))
	for _, uid := range filter.ExtraOwningRepoUIDs {
		if trimmed := strings.TrimSpace(uid); trimmed != "" {
			extraUIDSet[trimmed] = struct{}{}
		}
	}

	counts := make(map[string]int64)
	var total int64
	afterResourceType, afterID := "", ""
	exhausted := false

	for b := 0; b < cloudOriginMaxBatches; b++ {
		batch, err := s.queryCloudResourceOwningRepoSummaryBatch(
			ctx, stamped, filter, matches, afterResourceType, afterID, cloudOriginOverrideBatchSize,
		)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		if len(batch) == 0 {
			exhausted = true
			break
		}
		identities := make([]CloudResourceListIdentity, 0, len(batch))
		for _, item := range batch {
			identities = append(identities, CloudResourceListIdentity{
				UID:          item.uid,
				ResourceType: item.resourceType,
			})
		}
		enrichment, err := s.EnrichCloudResources(
			ctx, identities, filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
		)
		if err != nil {
			return CloudResourceSummary{}, err
		}
		for _, item := range batch {
			enr := enrichment[item.uid]
			effectiveOwner := strings.TrimSpace(enr.OwningRepoID)
			if effectiveOwner == "" {
				if _, ok := extraUIDSet[item.uid]; ok {
					effectiveOwner = filter.OwningRepoID
				}
			}
			if effectiveOwner != filter.OwningRepoID {
				continue
			}
			effectiveOrigin := strings.TrimSpace(enr.ManagementOrigin)
			if effectiveOrigin == "" {
				effectiveOrigin = item.ownerOrigin
			}
			if filter.ManagementOrigin != "" && effectiveOrigin != filter.ManagementOrigin {
				continue
			}
			bucketKey := item.groupKey
			if filter.GroupBy == "management_origin" {
				bucketKey = effectiveOrigin
				if bucketKey == "" {
					bucketKey = "unknown"
				}
			}
			counts[bucketKey]++
			total++
		}
		if len(batch) < cloudOriginOverrideBatchSize {
			exhausted = true
			break
		}
		last := batch[len(batch)-1]
		afterResourceType = last.resourceType
		afterID = last.uid
	}

	groups := make([]CloudResourceSummaryGroup, 0, len(counts))
	for key, count := range counts {
		if count <= 0 {
			continue
		}
		groups = append(groups, CloudResourceSummaryGroup{Key: key, Count: count})
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Count != groups[j].Count {
			return groups[i].Count > groups[j].Count
		}
		return groups[i].Key < groups[j].Key
	})
	totalGroups := len(groups)
	if filter.Offset >= totalGroups {
		groups = nil
	} else if filter.Offset > 0 {
		groups = groups[filter.Offset:]
	}
	truncated := len(groups) > fetchLimit || !exhausted
	if len(groups) > fetchLimit {
		groups = groups[:fetchLimit]
	}
	return CloudResourceSummary{
		Total:          total,
		Groups:         groups,
		TotalGroups:    totalGroups,
		HasTotalGroups: exhausted,
		Truncated:      truncated,
	}, nil
}

// buildCloudResourceOwningRepoSummaryBatchQuery builds the legacy
// owning-repo candidate batch (fact-records liveness lateral); it stays as
// the pre-marker fallback. The stamped sibling swaps only the liveness leg.
func buildCloudResourceOwningRepoSummaryBatchQuery(
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) (string, []any) {
	return buildCloudResourceOwningRepoSummaryBatch(filter, matches, afterResourceType, afterID, batchLimit, false)
}

// buildCloudResourceOwningRepoSummaryStampedBatchQuery builds the #12438
// stamped owning-repo candidate batch: the liveness lateral probes
// ingestion_scopes/scope_generations by the row's stamped scope and
// generation (primary-key probes that preserve the owner index order and
// LIMIT early stop) and the caller grant is re-checked inside the lateral.
func buildCloudResourceOwningRepoSummaryStampedBatchQuery(
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) (string, []any) {
	return buildCloudResourceOwningRepoSummaryBatch(filter, matches, afterResourceType, afterID, batchLimit, true)
}

func buildCloudResourceOwningRepoSummaryBatch(
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
	stamped bool,
) (string, []any) {
	args := make([]any, 0, 14)
	bind := func(v any) string { args = append(args, v); return fmt.Sprintf("$%d", len(args)) }
	var repoArg, scopeArg string
	if !filter.AllScopes {
		repoArg = bind(filter.AllowedRepositoryIDs)
		scopeArg = bind(filter.AllowedScopeIDs)
	}
	conditions := []string{
		migrations.CloudResourceOwnerSearchPartialWhereSQL("owner."),
		"owner.winning_row->>'resource_type' <> 'aws_appsync_api_key' AND owner.winning_row->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'",
	}
	if filter.Provider != "" {
		conditions = append(conditions, cloudResourceOwnerProviderCondition(filter.Provider, bind))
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
	// Omit ManagementOrigin from the candidate scan SQL: active
	// reducer_cloud_resource_identity and terraform_state_resource facts can
	// override the ledger origin and are enforced after EnrichCloudResources.
	conditions = appendExtendedCloudResourceFilterConditions(conditions, CloudResourceListPageFilter{
		ServiceKind: filter.ServiceKind, State: filter.State, OwningRepoID: filter.OwningRepoID,
		ExtraOwningRepoUIDs: filter.ExtraOwningRepoUIDs, Query: filter.Query,
		Attributes: filter.Attributes, AttributePrefix: filter.AttributePrefix,
		AllScopes: filter.AllScopes, AllowedRepositoryIDs: filter.AllowedRepositoryIDs, AllowedScopeIDs: filter.AllowedScopeIDs,
	}, matches, bind)
	if afterID != "" {
		conditions = append(conditions,
			"(owner.winning_row->>'resource_type', owner.uid) > ("+bind(afterResourceType)+", "+bind(afterID)+")")
	}

	groupExpr := cloudResourceSummaryGroupExpr(filter.GroupBy, "")
	limitArg := bind(batchLimit)
	livenessLateral := cloudResourceOwningRepoLivenessLateral(filter.AllScopes, repoArg, scopeArg, stamped)
	q := "SELECT owner.uid, owner.winning_row->>'resource_type' AS resource_type," +
		" COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), '') AS owner_origin," +
		" " + groupExpr + " AS group_key" +
		"\nFROM graph_node_owner AS owner" +
		livenessLateral +
		"\nWHERE " + strings.Join(conditions, "\n  AND ") +
		"\nORDER BY owner.winning_row->>'resource_type', owner.uid\nLIMIT " + limitArg
	return q, args
}

// cloudResourceOwningRepoLivenessLateral emits the LIMIT 1 src_ok lateral for
// one owning-repo candidate batch. The legacy form re-reads the winning fact
// from fact_records; the stamped form probes ingestion_scopes and
// scope_generations by the row's stamped scope and generation, keeping the
// owner index order and the caller grant check inside the probe. The
// stamped tombstone/AppSync verdicts also live inside the probe (like
// the legacy fact checks below): as outer WHERE equalities on jsonb
// expressions they crush the planner's owner-row estimate to ~1 and it
// abandons the page-index ordered scan for a seq scan plus sort.
func cloudResourceOwningRepoLivenessLateral(allScopes bool, repoArg, scopeArg string, stamped bool) string {
	if stamped {
		srcAuth := ""
		if !allScopes {
			srcAuth = "\n    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
				" OR scope.scope_id = ANY(" + scopeArg + "::text[]))"
		}
		return "\nJOIN LATERAL (" +
			"\n  SELECT 1 AS matched" +
			"\n  FROM ingestion_scopes AS scope" +
			"\n  JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = scope.active_generation_id AND generation.status = 'active'" +
			"\n  WHERE scope.scope_id = owner.winning_row->>'scope_id'" +
			"\n    AND scope.active_generation_id = owner.winning_row->>'generation_id'" +
			"\n    AND owner.winning_row->>'source_is_tombstone' = 'false'" +
			"\n    AND owner.winning_row->>'source_payload_appsync_key' = 'false'" + srcAuth +
			"\n  LIMIT 1" +
			"\n) AS src_ok ON TRUE"
	}
	srcAuth := ""
	if !allScopes {
		srcAuth = "\n    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
			" OR fact.scope_id = ANY(" + scopeArg + "::text[]))"
	}
	return "\nJOIN LATERAL (" +
		"\n  SELECT 1 AS matched" +
		"\n  FROM fact_records AS fact" +
		"\n  JOIN ingestion_scopes AS scope ON scope.scope_id = fact.scope_id AND scope.active_generation_id = fact.generation_id" +
		"\n  JOIN scope_generations AS generation ON generation.scope_id = scope.scope_id AND generation.generation_id = fact.generation_id AND generation.status = 'active'" +
		"\n  WHERE fact.fact_id = owner.winning_row->>'source_fact_id'" +
		"\n    AND fact.domain_family = 'cloud_infra'" +
		"\n    AND fact.is_tombstone = FALSE" + srcAuth +
		"\n    AND fact.payload->>'resource_type' IS DISTINCT FROM 'aws_appsync_api_key' AND fact.payload->>'data_type' IS DISTINCT FROM 'aws_appsync_api_key'" +
		"\n  LIMIT 1" +
		"\n) AS src_ok ON TRUE"
}

func (s *PostgresCloudResourceListStore) queryCloudResourceOwningRepoSummaryBatch(
	ctx context.Context,
	stamped bool,
	filter CloudResourceSummaryFilter,
	matches cloudResourceFactMatches,
	afterResourceType, afterID string,
	batchLimit int,
) ([]cloudResourceOwningRepoCandidate, error) {
	q, args := buildOwningRepoSummaryBatchForPath(
		stamped, filter, matches, afterResourceType, afterID, batchLimit,
	)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("scan cloud resource owning repo summary batch: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]cloudResourceOwningRepoCandidate, 0, min(batchLimit, 64))
	for rows.Next() {
		var item cloudResourceOwningRepoCandidate
		if err := rows.Scan(&item.uid, &item.resourceType, &item.ownerOrigin, &item.groupKey); err != nil {
			return nil, fmt.Errorf("scan cloud resource owning repo summary row: %w", err)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
