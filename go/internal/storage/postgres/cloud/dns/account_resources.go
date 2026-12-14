// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// awsDNSJoinResourceTypes bounds the active aws_resource fact query to resource
// types capable of resolving a HostedZone IN_ZONE edge or an exact ROUTES_TO
// target endpoint.
var awsDNSJoinResourceTypes = []string{
	"aws_route53_hosted_zone",
	"aws_elbv2_load_balancer",
	"aws_elb_load_balancer",
	"aws_cloudfront_distribution",
	"aws_apigateway_domain_name",
	"aws_apigateway_rest_api",
	"aws_apigateway_stage",
	"aws_apigatewayv2_api",
	"aws_s3_bucket",
}

// gcpDNSJoinAssetTypes bounds the active gcp_cloud_resource fact query to
// managed zones and exact GCP DNS target asset types.
var gcpDNSJoinAssetTypes = []string{
	"dns.googleapis.com/ManagedZone",
	"storage.googleapis.com/Bucket",
	"appengine.googleapis.com/Application",
	"compute.googleapis.com/GlobalAddress",
	"compute.googleapis.com/Address",
	"compute.googleapis.com/ForwardingRule",
	"compute.googleapis.com/GlobalForwardingRule",
	"run.googleapis.com/Service",
}

// LoadActiveAccountResources loads active-generation cloud resource facts for
// provider and accountID (AWS account_id, GCP project_id, Azure
// subscription_id) filtered to DNS zone and exact DNS target resource types.
func (s *Store) LoadActiveAccountResources(
	ctx context.Context,
	provider string,
	accountID string,
) ([]AccountResourceFact, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("clouddns: store database is required")
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	accountID = strings.TrimSpace(accountID)
	if !IsValidProvider(provider) {
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrInvalidFilter, provider)
	}
	if accountID == "" {
		return nil, nil
	}

	queryCtx := db.WithQuerySummary(ctx, "clouddns.load_active_account_resources")
	query, args := buildLoadActiveAccountResourcesSQL(provider, accountID)
	rows, err := s.DB.QueryContext(queryCtx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("load active account cloud resources for %s/%s: %w", provider, accountID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []AccountResourceFact
	for rows.Next() {
		var item AccountResourceFact
		var payload []byte
		if err := rows.Scan(
			&item.FactID,
			&item.ScopeID,
			&item.GenerationID,
			&item.FactKind,
			&payload,
			&item.ObservedAt,
		); err != nil {
			return nil, fmt.Errorf("scan active account cloud resource: %w", err)
		}
		item.Payload = payload
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate active account cloud resources: %w", err)
	}
	return out, nil
}

// ListAccountSiblingScopes lists active or pending sibling resource scopes
// sharing provider and accountID (excluding excludeScopeID) along with whether
// each sibling scope's active generation has published canonical_nodes_committed
// in graph_projection_phase_state.
func (s *Store) ListAccountSiblingScopes(
	ctx context.Context,
	provider string,
	accountID string,
	excludeScopeID string,
) ([]AccountSiblingScope, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("clouddns: store database is required")
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	accountID = strings.TrimSpace(accountID)
	excludeScopeID = strings.TrimSpace(excludeScopeID)
	if !IsValidProvider(provider) {
		return nil, fmt.Errorf("%w: unsupported provider %q", ErrInvalidFilter, provider)
	}
	if accountID == "" {
		return nil, nil
	}
	if provider == "azure" {
		accountID = strings.ToLower(accountID)
	}

	queryCtx := db.WithQuerySummary(ctx, "clouddns.list_account_sibling_scopes")
	query, args := buildListAccountSiblingScopesSQL(provider, accountID, excludeScopeID)
	rows, err := s.DB.QueryContext(queryCtx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list account sibling scopes for %s/%s: %w", provider, accountID, err)
	}
	defer func() { _ = rows.Close() }()

	var out []AccountSiblingScope
	for rows.Next() {
		var scope AccountSiblingScope
		if err := rows.Scan(
			&scope.ScopeID,
			&scope.ActiveGenerationID,
			&scope.GenerationActive,
			&scope.NodesCommitted,
			&scope.GenerationPending,
		); err != nil {
			return nil, fmt.Errorf("scan account sibling scope: %w", err)
		}
		out = append(out, scope)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate account sibling scopes: %w", err)
	}
	return out, nil
}

func buildLoadActiveAccountResourcesSQL(provider, accountID string) (string, []any) {
	switch provider {
	case "aws":
		return loadActiveAWSAccountResourcesSQL, []any{accountID, array.StringArray(awsDNSJoinResourceTypes)}
	case "gcp":
		return loadActiveGCPAccountResourcesSQL, []any{accountID, array.StringArray(gcpDNSJoinAssetTypes)}
	case "azure":
		return loadActiveAzureAccountResourcesSQL, []any{accountID}
	case "cloudflare":
		return loadActiveCloudflareAccountResourcesSQL, []any{accountID}
	default:
		return "", nil
	}
}

func buildListAccountSiblingScopesSQL(provider, accountID, excludeScopeID string) (string, []any) {
	switch provider {
	case "aws":
		return listAccountSiblingAWSScopesSQL, []any{accountID, excludeScopeID, array.StringArray(awsDNSJoinResourceTypes)}
	case "gcp":
		return listAccountSiblingGCPScopesSQL, []any{accountID, excludeScopeID, array.StringArray(gcpDNSJoinAssetTypes)}
	case "azure":
		return listAccountSiblingAzureScopesSQL, []any{accountID, excludeScopeID}
	case "cloudflare":
		return listAccountSiblingCloudflareScopesSQL, []any{accountID, excludeScopeID}
	default:
		return "", nil
	}
}

const loadActiveAWSAccountResourcesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'aws_resource'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'aws'
  AND split_part(s.scope_id, ':', 2) = $1
  AND COALESCE(fr.payload->>'account_id', '') = $1
  AND COALESCE(fr.payload->>'resource_type', '') = ANY($2::text[])
  AND EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'aws_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )
ORDER BY fr.observed_at ASC, fr.fact_id ASC`

const loadActiveGCPAccountResourcesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'gcp_cloud_resource'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'gcp'
  AND COALESCE(fr.payload->>'asset_type', '') = ANY($2::text[])
  AND (
      COALESCE(fr.payload->>'project_id', '') = $1
      OR substring(COALESCE(fr.payload->>'full_resource_name', '') FROM '/projects/([^/]+)') = $1
      OR COALESCE(fr.payload->'attributes'->>'project_id', '') = $1
      OR COALESCE(fr.payload->'attributes'->>'project_number', '') = $1
      OR COALESCE(fr.payload->>'project_number', '') = $1
      OR (jsonb_typeof(fr.payload->'ancestors') = 'array' AND (fr.payload->'ancestors') ? ('projects/' || $1))
      OR (jsonb_typeof(fr.payload->'ancestry') = 'array' AND (fr.payload->'ancestry') ? ('projects/' || $1))
  )
  AND EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'gcp_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )
ORDER BY fr.observed_at ASC, fr.fact_id ASC`

const loadActiveAzureAccountResourcesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'azure_cloud_resource'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'azure'
  AND lower(COALESCE(fr.payload->>'resource_type', '')) IN ('microsoft.network/dnszones', 'microsoft.network/privatednszones')
  AND lower(COALESCE(fr.payload->>'subscription_id', '')) = lower($1)
  AND EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'azure_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )
ORDER BY fr.observed_at ASC, fr.fact_id ASC`

const listAccountSiblingAWSScopesSQL = `
SELECT scope.scope_id,
       COALESCE(scope.active_generation_id, '') AS active_generation_id,
       COALESCE(active.status = 'active', FALSE) AS generation_active,
       EXISTS (
           SELECT 1
           FROM graph_projection_phase_state AS phase
           WHERE phase.scope_id = scope.scope_id
             AND phase.acceptance_unit_id = 'aws_resource_materialization:' || scope.scope_id
             AND phase.source_run_id = scope.active_generation_id
             AND phase.generation_id = scope.active_generation_id
             AND phase.keyspace = 'cloud_resource_uid'
             AND phase.phase = 'canonical_nodes_committed'
       ) AS nodes_committed,
       EXISTS (
           SELECT 1
           FROM scope_generations AS pending
           WHERE pending.scope_id = scope.scope_id
             AND pending.status = 'pending'
       ) AS generation_pending
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.source_system = 'aws'
  AND split_part(scope.scope_id, ':', 2) = $1
  AND scope.scope_id <> $2
  AND scope.status <> 'retired'
  AND EXISTS (
      SELECT 1
      FROM scope_generations AS sg
      INNER JOIN fact_records AS fr
          ON fr.scope_id = sg.scope_id
         AND fr.generation_id = sg.generation_id
         AND fr.fact_kind = 'aws_resource'
         AND fr.is_tombstone = FALSE
      WHERE sg.scope_id = scope.scope_id
        AND sg.status IN ('active', 'pending')
        AND COALESCE(fr.payload->>'account_id', '') = $1
        AND COALESCE(fr.payload->>'resource_type', '') = ANY($3::text[])
  )
ORDER BY scope.scope_id ASC`

const listAccountSiblingGCPScopesSQL = `
SELECT scope.scope_id,
       COALESCE(scope.active_generation_id, '') AS active_generation_id,
       COALESCE(active.status = 'active', FALSE) AS generation_active,
       EXISTS (
           SELECT 1
           FROM graph_projection_phase_state AS phase
           WHERE phase.scope_id = scope.scope_id
             AND phase.acceptance_unit_id = 'gcp_resource_materialization:' || scope.scope_id
             AND phase.source_run_id = scope.active_generation_id
             AND phase.generation_id = scope.active_generation_id
             AND phase.keyspace = 'cloud_resource_uid'
             AND phase.phase = 'canonical_nodes_committed'
       ) AS nodes_committed,
       EXISTS (
           SELECT 1
           FROM scope_generations AS pending
           WHERE pending.scope_id = scope.scope_id
             AND pending.status = 'pending'
       ) AS generation_pending
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.source_system = 'gcp'
  AND scope.scope_id <> $2
  AND scope.status <> 'retired'
  AND EXISTS (
      SELECT 1
      FROM scope_generations AS sg
      INNER JOIN fact_records AS fr
          ON fr.scope_id = sg.scope_id
         AND fr.generation_id = sg.generation_id
         AND fr.fact_kind = 'gcp_cloud_resource'
         AND fr.is_tombstone = FALSE
      WHERE sg.scope_id = scope.scope_id
        AND sg.status IN ('active', 'pending')
        AND COALESCE(fr.payload->>'asset_type', '') = ANY($3::text[])
        AND (
            COALESCE(fr.payload->>'project_id', '') = $1
            OR substring(COALESCE(fr.payload->>'full_resource_name', '') FROM '/projects/([^/]+)') = $1
            OR COALESCE(fr.payload->'attributes'->>'project_id', '') = $1
            OR COALESCE(fr.payload->'attributes'->>'project_number', '') = $1
            OR COALESCE(fr.payload->>'project_number', '') = $1
            OR (jsonb_typeof(fr.payload->'ancestors') = 'array' AND (fr.payload->'ancestors') ? ('projects/' || $1))
            OR (jsonb_typeof(fr.payload->'ancestry') = 'array' AND (fr.payload->'ancestry') ? ('projects/' || $1))
        )
  )
ORDER BY scope.scope_id ASC`

const listAccountSiblingAzureScopesSQL = `
SELECT scope.scope_id,
       COALESCE(scope.active_generation_id, '') AS active_generation_id,
       COALESCE(active.status = 'active', FALSE) AS generation_active,
       EXISTS (
           SELECT 1
           FROM graph_projection_phase_state AS phase
           WHERE phase.scope_id = scope.scope_id
             AND phase.acceptance_unit_id = 'azure_resource_materialization:' || scope.scope_id
             AND phase.source_run_id = scope.active_generation_id
             AND phase.generation_id = scope.active_generation_id
             AND phase.keyspace = 'cloud_resource_uid'
             AND phase.phase = 'canonical_nodes_committed'
       ) AS nodes_committed,
       EXISTS (
           SELECT 1
           FROM scope_generations AS pending
           WHERE pending.scope_id = scope.scope_id
             AND pending.status = 'pending'
       ) AS generation_pending
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.source_system = 'azure'
  AND scope.scope_id <> $2
  AND scope.status <> 'retired'
  AND EXISTS (
      SELECT 1
      FROM scope_generations AS sg
      INNER JOIN fact_records AS fr
          ON fr.scope_id = sg.scope_id
         AND fr.generation_id = sg.generation_id
         AND fr.fact_kind = 'azure_cloud_resource'
         AND fr.is_tombstone = FALSE
      WHERE sg.scope_id = scope.scope_id
        AND sg.status IN ('active', 'pending')
        AND lower(COALESCE(fr.payload->>'resource_type', '')) IN ('microsoft.network/dnszones', 'microsoft.network/privatednszones')
        AND lower(COALESCE(fr.payload->>'subscription_id', '')) = lower($1)
  )
ORDER BY scope.scope_id ASC`

const loadActiveCloudflareAccountResourcesSQL = `
SELECT fr.fact_id, fr.scope_id, fr.generation_id, fr.fact_kind, fr.payload, fr.observed_at
FROM ingestion_scopes s
INNER JOIN scope_generations g
    ON g.scope_id = s.scope_id
   AND g.generation_id = s.active_generation_id
   AND g.status = 'active'
INNER JOIN fact_records fr
    ON fr.scope_id = s.scope_id
   AND fr.generation_id = s.active_generation_id
   AND fr.fact_kind = 'cloudflare_zone'
   AND fr.is_tombstone = FALSE
WHERE s.status = 'active'
  AND s.source_system = 'cloudflare'
  AND COALESCE(fr.payload->>'account_id', '') = $1
  AND EXISTS (
      SELECT 1
      FROM graph_projection_phase_state AS phase
      WHERE phase.scope_id = s.scope_id
        AND phase.acceptance_unit_id = 'cloudflare_resource_materialization:' || s.scope_id
        AND phase.source_run_id = s.active_generation_id
        AND phase.generation_id = s.active_generation_id
        AND phase.keyspace = 'cloud_resource_uid'
        AND phase.phase = 'canonical_nodes_committed'
  )
ORDER BY fr.observed_at ASC, fr.fact_id ASC`

const listAccountSiblingCloudflareScopesSQL = `
SELECT scope.scope_id,
       COALESCE(scope.active_generation_id, '') AS active_generation_id,
       COALESCE(active.status = 'active', FALSE) AS generation_active,
       EXISTS (
           SELECT 1
           FROM graph_projection_phase_state AS phase
           WHERE phase.scope_id = scope.scope_id
             AND phase.acceptance_unit_id = 'cloudflare_resource_materialization:' || scope.scope_id
             AND phase.source_run_id = scope.active_generation_id
             AND phase.generation_id = scope.active_generation_id
             AND phase.keyspace = 'cloud_resource_uid'
             AND phase.phase = 'canonical_nodes_committed'
       ) AS nodes_committed,
       EXISTS (
           SELECT 1
           FROM scope_generations AS pending
           WHERE pending.scope_id = scope.scope_id
             AND pending.status = 'pending'
       ) AS generation_pending
FROM ingestion_scopes AS scope
LEFT JOIN scope_generations AS active
  ON active.scope_id = scope.scope_id
 AND active.generation_id = scope.active_generation_id
WHERE scope.source_system = 'cloudflare'
  AND scope.scope_id <> $2
  AND scope.status <> 'retired'
  AND EXISTS (
      SELECT 1
      FROM scope_generations AS sg
      INNER JOIN fact_records AS fr
          ON fr.scope_id = sg.scope_id
         AND fr.generation_id = sg.generation_id
         AND fr.fact_kind = 'cloudflare_zone'
         AND fr.is_tombstone = FALSE
      WHERE sg.scope_id = scope.scope_id
        AND sg.status IN ('active', 'pending')
        AND COALESCE(fr.payload->>'account_id', '') = $1
  )
ORDER BY scope.scope_id ASC`
