// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// InventoryTools returns the canonical multi-cloud resource inventory
// readback tool. It mirrors the GET /api/v0/cloud/inventory route: a bounded,
// paginated, truth-labeled list of reducer-owned reducer_cloud_resource_identity
// rows filterable by provider, canonical scope, and management_origin. The tool
// is read-only and never returns raw provider locators, raw actors, raw
// identities, tags, assignment scopes, or credentials.
func InventoryTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		{
			Name:        "list_cloud_resource_inventory",
			Description: "List canonical multi-cloud resource identities (reducer_cloud_resource_identity) by bounded provider, scope, and management_origin filters. Returns provider, normalized identity, management_origin, per-layer evidence flags, provider-neutral source state, optional keyed tag fingerprints, optional bounded identity-policy evidence, and optional sanitized freshness evidence. Unsupported on lightweight local runtime. account_id/project_id/subscription_id are provider-SPECIFIC aliases (account_id->aws or cloudflare, project_id->gcp, subscription_id->azure): all three resolve against one shared canonical key with no per-provider disambiguation, so a numeric value could otherwise match the wrong provider's resource. Each alias REQUIRES its matching provider; omitting provider, or supplying a mismatched provider (e.g. provider=gcp with account_id), is rejected as invalid_argument. When an account_id/project_id/subscription_id-filtered call returns zero resources, check the response's warning_flags array before concluding the account does not exist.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"provider": map[string]any{
						"type":        "string",
						"description": "Cloud provider filter: aws, gcp, azure, or cloudflare. REQUIRED alongside account_id/project_id/subscription_id, and must match the alias used (account_id->aws or cloudflare, project_id->gcp, subscription_id->azure).",
						"enum":        []string{"aws", "gcp", "azure", "cloudflare"},
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Exact canonical ingestion scope id filter (one collector partition, e.g. one AWS account+region+service claim -- not the whole account). Takes precedence over account_id/project_id/subscription_id.",
					},
					"account_id": map[string]any{
						"type":        "string",
						"description": "Raw AWS or Cloudflare account identifier. Requires provider=aws or provider=cloudflare (rejected with any other provider value). Matches every canonical resource whose admitting source fact carried this account_id.",
					},
					"project_id": map[string]any{
						"type":        "string",
						"description": "Raw GCP project id. Requires provider=gcp exactly (rejected with any other provider value). Matches every canonical resource whose admitting source fact carried this project_id.",
					},
					"subscription_id": map[string]any{
						"type":        "string",
						"description": "Raw Azure subscription id. Requires provider=azure exactly (rejected with any other provider value). Matches every canonical resource whose admitting source fact carried this subscription_id.",
					},
					"management_origin": map[string]any{
						"type":        "string",
						"description": "Strongest contributing evidence layer: declared, applied, or observed",
						"enum":        []string{"declared", "applied", "observed"},
					},
					"resource_type": map[string]any{
						"type":        "string",
						"description": "Optional canonical cloud resource type filter (for example gcp_cloud_run_service, aws_s3_bucket).",
					},
					"region": map[string]any{
						"type":        "string",
						"description": "Optional cloud region or GCP location filter (for example us-central1, us-east-1).",
					},
					"q": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive substring search over cloud_resource_uid, resource_type, provider, account_id, region/location, and name.",
					},
					"limit": map[string]any{
						"type":    "integer",
						"default": 50,
						"minimum": 1,
						"maximum": 200,
					},
					"cursor": map[string]any{
						"type":        "string",
						"description": "Continuation cursor: non-negative integer offset from the previous page's next_cursor",
					},
				},
				"required": []string{},
			},
		},
	}
}
