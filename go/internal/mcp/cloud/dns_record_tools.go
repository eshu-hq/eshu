// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// DNSRecordTools returns the MCP tool registration for materialized multi-cloud
// DNS record readback. It mirrors GET /api/v0/cloud/dns-records.
func DNSRecordTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name: "list_dns_records",
			Description: "List materialized active-generation multi-cloud DNS records across AWS Route53 (raw), " +
				"GCP Cloud DNS (fingerprinted), Azure DNS (fingerprinted), and Cloudflare DNS (raw or redacted) " +
				"from dns_records_current. Filterable by provider (aws, gcp, azure, cloudflare), account_id, " +
				"hosted_zone_id, hosted_zone_name, record_name, record_type, target, or owning_repo_id. Results are " +
				"deterministically ordered by normalized_record_name, record_type, hosted_zone_id, record_uid with bounded keyset pagination " +
				"(default limit 50, max 200; pass next_cursor as cursor). Includes zone_cloud_resource_uid and " +
				"exact unique target_cloud_resource_uid when uniquely resolved (omitted when unresolved or ambiguous). " +
				"Use for DNS-to-cloud routing discovery rather than raw zone-wide dumps when filters are known.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"provider": map[string]any{
						"type":        "string",
						"enum":        []string{"aws", "gcp", "azure", "cloudflare"},
						"description": "Filter by cloud provider: aws, gcp, azure, or cloudflare.",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "Filter by AWS or Cloudflare account id, GCP project id, or Azure subscription id.",
					},
					"hosted_zone_id": map[string]any{
						"type":        "string",
						"description": "Filter by exact provider hosted or managed zone id.",
					},
					"hosted_zone_name": map[string]any{
						"type":        "string",
						"description": "Filter by normalized hosted zone DNS name.",
					},
					"record_name": map[string]any{
						"type":        "string",
						"description": "Filter by normalized record DNS name.",
					},
					"record_type": map[string]any{
						"type":        "string",
						"description": "Filter by DNS record type (e.g. A, AAAA, CNAME, TXT).",
					},
					"target": map[string]any{
						"type":        "string",
						"description": "Filter by target value, alias DNS name, or exact resolved target_cloud_resource_uid.",
					},
					"owning_repo_id": map[string]any{
						"type":        "string",
						"description": "Filter by resolved owning repository id.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of DNS records to return (1-200, default 50).",
						"default":     50,
						"minimum":     1,
						"maximum":     200,
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Opaque continuation cursor returned in next_cursor of the previous truncated page.",
					},
				},
			},
		},
	}
}
