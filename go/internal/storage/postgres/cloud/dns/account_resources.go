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

func buildLoadActiveAccountResourcesSQL(provider, accountID string) (string, []any) {
	switch provider {
	case "aws":
		return loadActiveAWSAccountResourcesSQL, []any{accountID, array.StringArray(awsDNSJoinResourceTypes)}
	case "gcp":
		return loadActiveGCPAccountResourcesSQL, []any{accountID}
	case "azure":
		return loadActiveAzureAccountResourcesSQL, []any{accountID}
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
  AND COALESCE(fr.payload->>'asset_type', '') = 'dns.googleapis.com/ManagedZone'
  AND (
      COALESCE(fr.payload->>'project_id', '') = $1
      OR substring(COALESCE(fr.payload->>'full_resource_name', '') FROM '/projects/([^/]+)') = $1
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
  AND COALESCE(fr.payload->>'subscription_id', '') = $1
ORDER BY fr.observed_at ASC, fr.fact_id ASC`
