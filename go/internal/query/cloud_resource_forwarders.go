// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"fmt"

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

// ListCloudResourceIdentityPage returns the bounded identity page. When
// ManagementOrigin is set, it executes a single indexed set-based SQL query
// bridging graph_node_owner to active reducer_cloud_resource_identity (via
// cloud_resource_uid and raw_identity/arn) and active terraform_state_resource
// facts.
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
				filter.AllScopes, filter.AllowedRepositoryIDs, filter.AllowedScopeIDs,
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
	stamped, originStamped, err := s.cloudResourceStampedPaths(ctx)
	if err != nil {
		return nil, false, err
	}
	// Origin list reads stay on the legacy builder until the #12444
	// origin-inputs marker exists: the (stamped, !originStamped) half-stamped
	// list mode is never served, so it needs no separate parity proof.
	q, args := buildCloudResourceOriginListQuery(filter, matches, stamped && originStamped, originStamped)
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, false, fmt.Errorf("select cloud resource identity origin page: %w", err)
	}
	defer func() { _ = rows.Close() }()

	identities := make([]CloudResourceListIdentity, 0, min(filter.Limit, 64))
	for rows.Next() {
		var id CloudResourceListIdentity
		if err := rows.Scan(&id.UID, &id.ResourceType); err != nil {
			return nil, false, fmt.Errorf("scan cloud resource identity origin page: %w", err)
		}
		identities = append(identities, id)
	}
	if err := rows.Err(); err != nil {
		return nil, false, fmt.Errorf("iterate cloud resource identity origin page: %w", err)
	}
	return identities, false, nil
}

func cloudResourceSummaryGroupExpr(groupBy, effectiveOriginExpr string) string {
	switch groupBy {
	case "provider":
		return cloudResourceProviderGroupExpr
	case "account_id":
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'account_id'), ''), 'unknown')"
	case "service_kind":
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'service_kind'), ''), 'unknown')"
	case "region":
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'region'), ''), 'unknown')"
	case "management_origin":
		if effectiveOriginExpr != "" {
			return effectiveOriginExpr
		}
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'management_origin'), ''), 'unknown')"
	default:
		return "COALESCE(NULLIF(BTRIM(owner.winning_row->>'resource_type'), ''), 'unknown')"
	}
}

func cloudResourceActiveGenerationsCTE(allScopes bool, repoArg, scopeArg string) string {
	auth := ""
	if !allScopes {
		auth = "\n    AND ((scope.scope_kind = 'repository' AND scope.source_key = ANY(" + repoArg + "::text[]))" +
			" OR scope.scope_id = ANY(" + scopeArg + "::text[]))"
	}
	return `active_generations AS NOT MATERIALIZED (
  SELECT scope.scope_id, scope.active_generation_id AS generation_id
  FROM ingestion_scopes AS scope
  JOIN scope_generations AS generation
    ON generation.scope_id = scope.scope_id
   AND generation.generation_id = scope.active_generation_id
  WHERE generation.status = 'active'` + auth + `
)`
}

func cloudResourceEffectiveOriginSQL(idUIDCol, idRawCol, stateMatchCond, emptyFallback string) string {
	idOrigin := "COALESCE(" + idUIDCol + ", " + idRawCol + ")"
	ownerOrigin := "NULLIF(BTRIM(owner.winning_row->>'management_origin'), '')"
	return "CASE" +
		" WHEN " + idOrigin + " = 'declared' THEN 'declared'" +
		" WHEN " + idOrigin + " = 'applied' THEN 'applied'" +
		" WHEN " + idOrigin + " IS NULL AND " + ownerOrigin + " = 'declared' THEN 'declared'" +
		" WHEN " + stateMatchCond + " THEN 'applied'" +
		" WHEN " + idOrigin + " IS NOT NULL THEN " + idOrigin +
		" ELSE COALESCE(" + ownerOrigin + ", " + emptyFallback + ") END"
}
