// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtools

import "github.com/eshu-hq/eshu/go/internal/mcp/contract/tool"

// ResourceTools returns the canonical fleet cloud resource listing, grouped
// summary, supported resource-type catalog, and 1-hop relationship traversal
// MCP tools backed by GET /api/v0/cloud/resources,
// GET /api/v0/cloud/resources/summary, GET /api/v0/cloud/resource-types, and
// GET /api/v0/cloud/resources/{id}/relationships.
func ResourceTools() []toolcontract.ToolDefinition {
	return []toolcontract.ToolDefinition{
		listCloudResourcesTool(),
		countCloudResourcesTool(),
		listCloudResourceTypesTool(),
		listCloudResourceRelationshipsTool(),
	}
}

func listCloudResourcesTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_cloud_resources",
		Description: "List cloud provider resources from the authoritative graph and active Postgres facts (bounded, filterable, keyset-paged via GET /api/v0/cloud/resources). Filter by provider, resource_type (e.g. aws_ec2_instance, aws_rds_db_instance, aws_s3_bucket, aws_ecs_service, aws_lambda_function), region, account_id, service_kind, state, management_origin (declared/applied/observed), owning_repo_id, attributes (exact non-secret allowlisted attribute containment, e.g. {\"runtime\": \"nodejs26.x\"}), attribute_prefix (case-insensitive prefix match on allowlisted attributes, e.g. {\"runtime\": \"nodejs26\"}), or free-text q (matches scalar fields and allowlisted attribute values). Returns IaC ownership metadata (management_origin, owning_repo_id, terraform_state_address) and non-secret allowlisted per-type attributes (EC2: instance_type/vpc_id/ami_id/subnet_id; RDS: engine/engine_version/vpc_id/multi_az; S3: versioning_status/block_public_access_all/encryption; ECS: cluster_arn/launch_type/task_definition_arn; Lambda: runtime/package_type/vpc_id/image_uri). Follow next_cursor.after_resource_type and next_cursor.after_id to page.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"provider": map[string]any{
					"type":        "string",
					"description": "Cloud collector provider filter (for example aws, gcp, azure).",
				},
				"resource_type": map[string]any{
					"type":        "string",
					"description": "Exact resource type filter (for example aws_ec2_instance, aws_rds_db_instance, aws_s3_bucket, aws_ecs_service, aws_lambda_function).",
				},
				"region": map[string]any{
					"type":        "string",
					"description": "Cloud region filter (for example us-east-1).",
				},
				"account_id": map[string]any{
					"type":        "string",
					"description": "Cloud account, project, or subscription identifier filter.",
				},
				"project_id": map[string]any{
					"type":        "string",
					"description": "GCP project ID filter (binds provider=gcp and account_id=project_id).",
				},
				"subscription_id": map[string]any{
					"type":        "string",
					"description": "Azure subscription ID filter (binds provider=azure and account_id=subscription_id).",
				},
				"service_kind": map[string]any{
					"type":        "string",
					"description": "Collector service kind filter (for example ec2, rds, s3, ecs, lambda).",
				},
				"state": map[string]any{
					"type":        "string",
					"description": "Provider resource state filter (for example running, available, ACTIVE).",
				},
				"management_origin": map[string]any{
					"type":        "string",
					"description": "IaC management origin filter: declared, applied, or observed.",
					"enum":        []string{"declared", "applied", "observed"},
				},
				"owning_repo_id": map[string]any{
					"type":        "string",
					"description": "Canonical owning repository id filter.",
				},
				"attributes": map[string]any{
					"type":        "object",
					"description": "Exact non-secret allowlisted attribute containment filter (for example {\"runtime\": \"nodejs26.x\"} or {\"multi_az\": true}).",
				},
				"attribute_prefix": map[string]any{
					"type":        "object",
					"description": "Case-insensitive prefix filter over allowlisted non-secret attribute keys (for example {\"runtime\": \"nodejs26\"}).",
				},
				"q": map[string]any{
					"type":        "string",
					"minLength":   3,
					"description": "Case-insensitive substring search (minimum 3 characters) across name, id, arn, resource_type, service_name, service_kind, region, account_id, state, and allowlisted attribute values.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum resources to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"after_resource_type": map[string]any{
					"type":        "string",
					"description": "Keyset continuation cursor: resource_type from the previous page's next_cursor. Must be paired with after_id.",
				},
				"after_id": map[string]any{
					"type":        "string",
					"description": "Keyset continuation cursor: id from the previous page's next_cursor. Must be paired with after_resource_type.",
				},
			},
			"required": []string{},
		},
	}
}

func countCloudResourcesTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "count_cloud_resources",
		Description: "Return grouped counts of cloud provider resources via GET /api/v0/cloud/resources/summary without paging individual rows. Supports group_by in {resource_type (default), provider, service_kind, account_id, region, management_origin} and optional filters provider, resource_type, region, account_id, service_kind, state, management_origin, owning_repo_id, attributes, attribute_prefix, and q. With include_catalog=true and group_by resource_type, service_kind, or provider, supported-type catalog zero-count entries merge over the full observed group set before paging.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"group_by": map[string]any{
					"type":        "string",
					"description": "Grouping dimension: resource_type (default), provider, service_kind, account_id, region, or management_origin.",
					"enum":        []string{"resource_type", "provider", "service_kind", "account_id", "region", "management_origin"},
					"default":     "resource_type",
				},
				"include_catalog": map[string]any{
					"type":        "boolean",
					"description": "Merge supported-type catalog zero-count entries (resource_type, service_kind, or provider groupings only).",
					"default":     false,
				},
				"provider": map[string]any{
					"type":        "string",
					"description": "Cloud collector provider filter (for example aws, gcp, azure).",
				},
				"resource_type": map[string]any{
					"type":        "string",
					"description": "Exact resource type filter.",
				},
				"region": map[string]any{
					"type":        "string",
					"description": "Cloud region filter.",
				},
				"account_id": map[string]any{
					"type":        "string",
					"description": "Cloud account, project, or subscription identifier filter.",
				},
				"project_id": map[string]any{
					"type":        "string",
					"description": "GCP project ID filter (binds provider=gcp and account_id=project_id).",
				},
				"subscription_id": map[string]any{
					"type":        "string",
					"description": "Azure subscription ID filter (binds provider=azure and account_id=subscription_id).",
				},
				"service_kind": map[string]any{
					"type":        "string",
					"description": "Collector service kind filter.",
				},
				"state": map[string]any{
					"type":        "string",
					"description": "Provider resource state filter.",
				},
				"management_origin": map[string]any{
					"type":        "string",
					"description": "IaC management origin filter: declared, applied, or observed.",
					"enum":        []string{"declared", "applied", "observed"},
				},
				"owning_repo_id": map[string]any{
					"type":        "string",
					"description": "Canonical owning repository id filter.",
				},
				"attributes": map[string]any{
					"type":        "object",
					"description": "Exact non-secret allowlisted attribute containment filter (for example {\"runtime\": \"nodejs26.x\"} or {\"multi_az\": true}).",
				},
				"attribute_prefix": map[string]any{
					"type":        "object",
					"description": "Case-insensitive prefix filter over allowlisted non-secret attribute keys (for example {\"runtime\": \"nodejs26\"}).",
				},
				"q": map[string]any{
					"type":        "string",
					"minLength":   3,
					"description": "Case-insensitive substring search (minimum 3 characters) across name, id, arn, resource_type, service_name, service_kind, region, account_id, state, and allowlisted attribute values.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum grouped buckets to return.",
					"default":     100,
					"minimum":     1,
					"maximum":     500,
				},
				"offset": map[string]any{
					"type":        "integer",
					"description": "Zero-based group offset for deterministic continuation (0..10000, default 0).",
					"default":     0,
					"minimum":     0,
					"maximum":     10000,
				},
			},
			"required": []string{},
		},
	}
}

// listCloudResourceTypesTool returns the supported cloud resource-type
// catalog MCP tool backed by GET /api/v0/cloud/resource-types.
func listCloudResourceTypesTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_cloud_resource_types",
		Description: "List supported cloud resource types merged with observed active counts via GET /api/v0/cloud/resource-types (bounded, filterable, keyset-paged). Returns every catalog-listed (provider, service_kind, resource_type) triple with its grant-enforced observed count and supported flag, plus grouped rollups by provider and service_kind. With include_catalog=false, only observed non-zero types are returned. Follow next_cursor.after_provider, next_cursor.after_service_kind, and next_cursor.after_resource_type to page.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"provider": map[string]any{
					"type":        "string",
					"description": "Cloud collector provider filter (for example aws, cloudflare).",
				},
				"service_kind": map[string]any{
					"type":        "string",
					"description": "Collector service kind filter (for example ec2, dns, waf).",
				},
				"region": map[string]any{
					"type":        "string",
					"description": "Cloud region filter for observed counts (for example us-east-1).",
				},
				"account_id": map[string]any{
					"type":        "string",
					"description": "Cloud account, project, or subscription identifier filter for observed counts.",
				},
				"project_id": map[string]any{
					"type":        "string",
					"description": "GCP project ID filter (binds provider=gcp and account_id=project_id).",
				},
				"subscription_id": map[string]any{
					"type":        "string",
					"description": "Azure subscription ID filter (binds provider=azure and account_id=subscription_id).",
				},
				"management_origin": map[string]any{
					"type":        "string",
					"description": "IaC management origin filter for observed counts: declared, applied, or observed.",
					"enum":        []string{"declared", "applied", "observed"},
				},
				"include_catalog": map[string]any{
					"type":        "boolean",
					"description": "Merge supported-type catalog zero-count entries over the observed set.",
					"default":     true,
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum types to return per page.",
					"default":     100,
					"minimum":     1,
					"maximum":     500,
				},
				"after_provider": map[string]any{
					"type":        "string",
					"description": "Keyset continuation cursor: provider from the previous page's next_cursor. Must be paired with after_service_kind and after_resource_type.",
				},
				"after_service_kind": map[string]any{
					"type":        "string",
					"description": "Keyset continuation cursor: service_kind from the previous page's next_cursor.",
				},
				"after_resource_type": map[string]any{
					"type":        "string",
					"description": "Keyset continuation cursor: resource_type from the previous page's next_cursor.",
				},
			},
			"required": []string{},
		},
	}
}

func listCloudResourceRelationshipsTool() toolcontract.ToolDefinition {
	return toolcontract.ToolDefinition{
		Name:        "list_cloud_resource_relationships",
		Description: "List bounded, keyset-paginated 1-hop inbound and outbound graph relationships for a cloud resource anchored by canonical uid, arn, or resource_id via GET /api/v0/cloud/resources/{id}/relationships. Filter by direction (inbound, outbound, both), relationship_type (case-insensitive, e.g. ALLOWS_INGRESS, ALLOWS_EGRESS, CAN_PERFORM, AWS_ec2_network_interface_uses_security_group), target_type (e.g. aws_ec2_security_group, SecurityGroupRule, aws_iam_role, IAMWildcardScope), and optional account_id. Emits only allowlisted non-secret edge and neighbor attributes; private CIDRs and redacted CidrBlock UIDs are omitted in favor of exposure_class.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id": map[string]any{
					"type":        "string",
					"description": "Cloud resource identifier (canonical uid, arn, or provider resource_id).",
				},
				"direction": map[string]any{
					"type":        "string",
					"description": "Traversal direction relative to the target resource: inbound, outbound, or both (default).",
					"enum":        []string{"inbound", "outbound", "both"},
					"default":     "both",
				},
				"relationship_type": map[string]any{
					"type":        "string",
					"description": "Optional relationship verb filter (case-insensitive, e.g. ALLOWS_INGRESS, CAN_PERFORM, AWS_ec2_network_interface_uses_security_group).",
				},
				"target_type": map[string]any{
					"type":        "string",
					"description": "Optional neighbor resource_type or graph label filter (case-insensitive, e.g. aws_ec2_security_group, SecurityGroupRule, aws_iam_role).",
				},
				"account_id": map[string]any{
					"type":        "string",
					"description": "Optional cloud account ID to disambiguate bare resource_id lookups.",
				},
				"limit": map[string]any{
					"type":        "integer",
					"description": "Maximum relationships to return per page.",
					"default":     50,
					"minimum":     1,
					"maximum":     200,
				},
				"cursor": map[string]any{
					"type":        "string",
					"description": "Opaque keyset continuation cursor from the previous page's next_cursor.",
				},
			},
			"required": []string{"id"},
		},
	}
}
