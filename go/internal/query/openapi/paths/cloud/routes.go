// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloud

// Routes is the OpenAPI path fragment documenting the
// `/api/v0/cloud/resources` and `/api/v0/cloud/resources/summary` routes.
// openapi.Spec concatenates it into the published document; keep it in
// lockstep with the handlers and docs/public/reference/http-api.md.
const Routes = `
    "/api/v0/cloud/resources": {
      "get": {
        "summary": "List cloud provider resources from the authoritative graph (bounded, filterable, keyset-paged)",
        "description": "Selects an authorized, current page from the graph owner ledger before hydrating only those resource IDs from the authoritative graph and enriching with allowlisted non-secret per-type attributes and IaC ownership metadata from active Postgres facts. Scoped tokens are filtered by repository and ingestion-scope grants before the page limit. A 503 with Retry-After means a transient condition that is safe to retry: the owner-ledger page selection hit a stale or timed-out PostgreSQL reader, or the graph backend is unavailable for the hydration read; a 503 without Retry-After means a configuration state, such as a graph backend or owner-ledger store that is not configured on this API instance. A graph hydration read that exceeds its deadline answers 504. No 5xx body carries backend error text. A graph or reader verdict 503 names capability platform_impact.cloud_resource_list in its error envelope.",
        "operationId": "listCloudResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "provider", "in": "query", "description": "Filter by collector provider (for example aws).", "schema": {"type": "string"}},
          {"name": "resource_type", "in": "query", "description": "Filter by resource type (for example aws_ec2_instance, aws_rds_db_instance, aws_s3_bucket).", "schema": {"type": "string"}},
          {"name": "region", "in": "query", "description": "Filter by region (for example us-east-1).", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Filter by cloud account id.", "schema": {"type": "string"}},
          {"name": "project_id", "in": "query", "description": "Filter by GCP project id (provider-specific alias for account_id; rejected if provider is set to a non-gcp provider).", "schema": {"type": "string"}},
          {"name": "subscription_id", "in": "query", "description": "Filter by Azure subscription id (provider-specific alias for account_id; rejected if provider is set to a non-azure provider).", "schema": {"type": "string"}},
          {"name": "service_kind", "in": "query", "description": "Filter by collector service kind (for example ec2, rds, s3, ecs, lambda).", "schema": {"type": "string"}},
          {"name": "state", "in": "query", "description": "Filter by provider resource state (for example running, available, ACTIVE).", "schema": {"type": "string"}},
          {"name": "management_origin", "in": "query", "description": "Filter by IaC management origin (declared, applied, or observed).", "schema": {"type": "string", "enum": ["declared", "applied", "observed"]}},
          {"name": "owning_repo_id", "in": "query", "description": "Filter by canonical owning repository id.", "schema": {"type": "string"}},
          {"name": "attributes", "in": "query", "description": "JSON object of exact non-secret allowlisted attribute key-value filters (for example {\"runtime\":\"nodejs26.x\"} or {\"multi_az\":true}). Unlisted keys are rejected with 400.", "schema": {"type": "string"}},
          {"name": "attribute_prefix", "in": "query", "description": "JSON object of case-insensitive prefix filters over non-secret allowlisted attribute keys (for example {\"runtime\":\"nodejs26\"}). Unlisted keys are rejected with 400.", "schema": {"type": "string"}},
          {"name": "q", "in": "query", "description": "Case-insensitive substring search (minimum 3 characters) across name, id, arn, resource_type, service_name, service_kind, region, account_id, state, and allowlisted attribute values.", "schema": {"type": "string", "minLength": 3}},
          {"name": "limit", "in": "query", "description": "Page size.", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
          {"name": "after_resource_type", "in": "query", "description": "Keyset cursor: resource_type of the last row from the previous page. Use the values returned in next_cursor.", "schema": {"type": "string"}},
          {"name": "after_id", "in": "query", "description": "Keyset cursor: id of the last row from the previous page. Use the values returned in next_cursor.", "schema": {"type": "string"}}
        ],
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Bounded cloud resource list envelope ordered by resource_type then id",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "resources": {
                      "type": "array",
                      "description": "Authorized page of cloud resource rows hydrated from the authoritative graph and enriched from active Postgres facts, emitted by query.writeCloudResourceListResponse.",
                      "items": {
                        "type": "object",
                        "description": "One authorized cloud resource row. Owner: query.writeCloudResourceListResponse.",
                        "properties": {
                          "id": {"type": "string", "description": "Graph resource identity emitted by query.CloudResourceRow.ID."},
                          "resource_type": {"type": "string", "description": "Graph resource type emitted by query.CloudResourceRow.ResourceType."},
                          "name": {"type": "string", "description": "Resource display name emitted by query.CloudResourceRow.Name."},
                          "provider": {"type": "string", "description": "Collector provider emitted by query.CloudResourceRow.Provider."},
                          "region": {"type": "string", "description": "Cloud region emitted by query.CloudResourceRow.Region."},
                          "account_id": {"type": "string", "description": "Cloud account id emitted by query.CloudResourceRow.AccountID."},
                          "arn": {"type": "string", "description": "Provider ARN emitted by query.CloudResourceRow.ARN."},
                          "service_name": {"type": "string", "description": "Owning service name emitted by query.CloudResourceRow.ServiceName."},
                          "service_kind": {"type": "string", "description": "Collector service kind emitted by query.CloudResourceRow.ServiceKind."},
                          "state": {"type": "string", "description": "Resource state emitted by query.CloudResourceRow.State."},
                          "management_origin": {"type": "string", "description": "IaC management origin (declared, applied, or observed) emitted by query.CloudResourceRow.ManagementOrigin."},
                          "owning_repo_id": {"type": "string", "description": "Owning repository id when correlated, emitted by query.CloudResourceRow.OwningRepoID."},
                          "terraform_state_address": {"type": "string", "description": "Matched Terraform state address when correlated, emitted by query.CloudResourceRow.TerraformStateAddress."},
                          "attributes": {"type": "object", "additionalProperties": true, "description": "Closed non-secret per-type metadata allowlist emitted by query.CloudResourceRow.Attributes (EC2: instance_type/vpc_id/ami_id/subnet_id; RDS: engine/engine_version/vpc_id/multi_az; S3: versioning_status/block_public_access_all/encryption; ECS: cluster_arn/launch_type/task_definition_arn; Lambda: runtime/package_type/vpc_id/image_uri)."}
                        },
                        "required": ["id"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of resources in this page, emitted by query.writeCloudResourceListResponse as len(results)."},
                    "limit": {"type": "integer", "description": "Echo of the caller's page size, emitted by query.writeCloudResourceListResponse from cloudResourceListFilter via limit."},
                    "truncated": {"type": "boolean", "description": "True when more resources exist past this page, emitted by query.writeCloudResourceListResponse."},
                    "next_cursor": {
                      "type": "object",
                      "description": "Present only when truncated is true. Pass these values back as after_resource_type and after_id to fetch the next page.",
                      "properties": {
                        "after_resource_type": {"type": "string", "description": "Keyset cursor resource_type of the last row, emitted by query.writeCloudResourceListResponse from the last page row."},
                        "after_id": {"type": "string", "description": "Keyset cursor id of the last row, emitted by query.writeCloudResourceListResponse from the last page row."}
                      },
                      "required": ["after_resource_type", "after_id"]
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query.writeCloudResourceListResponse via pagination.CursorLowerBoundScan."},
                    "scope": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Bounded filter scope applied to the list, emitted by query.cloudResourceListScope. Keys vary per request (filter echo of the caller-supplied provider, resource_type, region, account_id, service_kind, state, management_origin, owning_repo_id, and q filters); values are the caller-supplied filter strings."}
                  }
                }
              }
            }
          },
          "400": {"description": "Invalid limit, management_origin, q, or incomplete cursor"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"description": "Capability unsupported by the active query profile"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/cloud/resources/summary": {
      "get": {
        "summary": "Summarize cloud provider resources grouped by resource_type, provider, service_kind, account_id, region, or management_origin",
        "description": "Returns tenant-grant-enforced grouped counts of current cloud resources from the same graph owner ledger and active source facts backing GET /api/v0/cloud/resources. Scoped tokens are filtered by repository and ingestion-scope grants before grouping. A 503 with Retry-After means a transient condition that is safe to retry: the PostgreSQL reader was stale or timed out; a 503 without Retry-After means a configuration state, such as an unconfigured owner-ledger store on this API instance. No 5xx body carries backend error text. A reader verdict 503 names capability platform_impact.cloud_resource_list in its error envelope.",
        "operationId": "summarizeCloudResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "group_by", "in": "query", "description": "Grouping dimension: resource_type (default), provider, service_kind, account_id, region, or management_origin.", "schema": {"type": "string", "enum": ["resource_type", "provider", "service_kind", "account_id", "region", "management_origin"], "default": "resource_type"}},
          {"name": "provider", "in": "query", "description": "Filter by collector provider (for example aws).", "schema": {"type": "string"}},
          {"name": "resource_type", "in": "query", "description": "Filter by resource type.", "schema": {"type": "string"}},
          {"name": "region", "in": "query", "description": "Filter by cloud region.", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Filter by cloud account id.", "schema": {"type": "string"}},
          {"name": "project_id", "in": "query", "description": "Filter by GCP project id (provider-specific alias for account_id; rejected if provider is set to a non-gcp provider).", "schema": {"type": "string"}},
          {"name": "subscription_id", "in": "query", "description": "Filter by Azure subscription id (provider-specific alias for account_id; rejected if provider is set to a non-azure provider).", "schema": {"type": "string"}},
          {"name": "service_kind", "in": "query", "description": "Filter by collector service kind.", "schema": {"type": "string"}},
          {"name": "state", "in": "query", "description": "Filter by provider resource state.", "schema": {"type": "string"}},
          {"name": "management_origin", "in": "query", "description": "Filter by IaC management origin (declared, applied, or observed).", "schema": {"type": "string", "enum": ["declared", "applied", "observed"]}},
          {"name": "owning_repo_id", "in": "query", "description": "Filter by canonical owning repository id.", "schema": {"type": "string"}},
          {"name": "attributes", "in": "query", "description": "JSON object of exact non-secret allowlisted attribute key-value filters (for example {\"runtime\":\"nodejs26.x\"} or {\"multi_az\":true}). Unlisted keys are rejected with 400.", "schema": {"type": "string"}},
          {"name": "attribute_prefix", "in": "query", "description": "JSON object of case-insensitive prefix filters over non-secret allowlisted attribute keys (for example {\"runtime\":\"nodejs26\"}). Unlisted keys are rejected with 400.", "schema": {"type": "string"}},
          {"name": "q", "in": "query", "description": "Case-insensitive substring search (minimum 3 characters) across name, id, arn, resource_type, service_name, service_kind, region, account_id, state, and allowlisted attribute values.", "schema": {"type": "string", "minLength": 3}},
          {"name": "limit", "in": "query", "description": "Maximum grouped buckets to return.", "schema": {"type": "integer", "minimum": 1, "maximum": 500, "default": 100}},
          {"name": "offset", "in": "query", "description": "Zero-based bucket offset for pagination (0-10000, default 0).", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}},
          {"name": "include_catalog", "in": "query", "description": "When true with group_by resource_type, service_kind, or provider, merge supported-type catalog zero-count entries (scoped by provider/service_kind) over the full observed group set before paging; default false.", "schema": {"type": "boolean", "default": false}}
        ],
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "200": {
            "description": "Grouped cloud resource counts ordered by count descending then key ascending",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "group_by": {"type": "string", "description": "Applied grouping dimension emitted by query.writeCloudResourceSummaryResponse."},
                    "total": {"type": "integer", "description": "Total matching authorized cloud resources across all buckets, emitted by query.writeCloudResourceSummaryResponse."},
                    "groups": {
                      "type": "array",
                      "description": "Bounded grouped count buckets ordered by count descending then key ascending, emitted by query.writeCloudResourceSummaryResponse.",
                      "items": {
                        "type": "object",
                        "description": "One cloud resource summary bucket. Owner: query.CloudResourceSummaryGroup.",
                        "properties": {
                          "key": {"type": "string", "description": "Dimension value emitted by query.CloudResourceSummaryGroup.Key."},
                          "count": {"type": "integer", "description": "Number of resources in this bucket emitted by query.CloudResourceSummaryGroup.Count."}
                        },
                        "required": ["key", "count"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of buckets returned in groups, emitted by query.writeCloudResourceSummaryResponse."},
                    "limit": {"type": "integer", "description": "Echo of the caller's bucket limit, emitted by query.writeCloudResourceSummaryResponse."},
                    "offset": {"type": "integer", "description": "Echo of the caller's bucket offset, emitted by query.writeCloudResourceSummaryResponse."},
                    "truncated": {"type": "boolean", "description": "True when more buckets exist past limit, emitted by query.writeCloudResourceSummaryResponse."},
                    "next_offset": {"type": "integer", "description": "Present only when more buckets exist past this page; zero-based bucket offset for the next page, emitted by query.writeCloudResourceSummaryResponse. Absent on a scan-truncated final page even when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query.writeCloudResourceSummaryResponse."},
                    "scope": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Bounded filter scope applied to the summary, emitted by query.cloudResourceListScope."}
                  },
                  "required": ["group_by", "total", "groups", "count", "limit", "offset", "truncated", "pagination", "scope"]
                }
              }
            }
          },
          "400": {"description": "Invalid group_by, management_origin, q, limit, or offset"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"description": "Capability unsupported by the active query profile"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/cloud/resource-types": {
      "get": {
        "summary": "List supported cloud resource types merged with observed active counts (bounded, filterable, keyset-paged)",
        "description": "Returns the canonical supported cloud resource-type catalog (every AWS collector service_kind/resource_type pair plus the six Cloudflare CloudResource-projected kinds) merged with tenant-grant-enforced observed active counts from the same graph owner ledger backing GET /api/v0/cloud/resources. Unscoped callers without management_origin filters aggregate directly from projected CloudResource graph nodes; scoped callers and management_origin filters stay on the Postgres owner ledger. Scoped tokens are filtered by repository and ingestion-scope grants before the catalog merge and page; catalog zero-count rows carry no tenant data. A 503 with Retry-After means a transient condition that is safe to retry; a 503 without Retry-After means a configuration state. No 5xx body carries backend error text.",
        "operationId": "listCloudResourceTypes",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "provider", "in": "query", "description": "Filter by collector provider (for example aws, cloudflare).", "schema": {"type": "string"}},
          {"name": "service_kind", "in": "query", "description": "Filter by collector service kind (for example ec2, dns, waf).", "schema": {"type": "string"}},
          {"name": "region", "in": "query", "description": "Filter observed counts by cloud region.", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Filter observed counts by cloud account id.", "schema": {"type": "string"}},
          {"name": "project_id", "in": "query", "description": "Filter by GCP project id (provider-specific alias for account_id; rejected if provider is set to a non-gcp provider).", "schema": {"type": "string"}},
          {"name": "subscription_id", "in": "query", "description": "Filter by Azure subscription id (provider-specific alias for account_id; rejected if provider is set to a non-azure provider).", "schema": {"type": "string"}},
          {"name": "management_origin", "in": "query", "description": "Filter observed counts by IaC management origin (declared, applied, or observed).", "schema": {"type": "string", "enum": ["declared", "applied", "observed"]}},
          {"name": "include_catalog", "in": "query", "description": "When true (default), merge supported-type catalog zero-count entries over the full observed group set before paging; when false, return only observed non-zero types.", "schema": {"type": "boolean", "default": true}},
          {"name": "limit", "in": "query", "description": "Page size.", "schema": {"type": "integer", "minimum": 1, "maximum": 500, "default": 100}},
          {"name": "after_provider", "in": "query", "description": "Keyset cursor: provider of the last row from the previous page. Must be provided together with after_service_kind and after_resource_type.", "schema": {"type": "string"}},
          {"name": "after_service_kind", "in": "query", "description": "Keyset cursor: service_kind of the last row from the previous page.", "schema": {"type": "string"}},
          {"name": "after_resource_type", "in": "query", "description": "Keyset cursor: resource_type of the last row from the previous page.", "schema": {"type": "string"}}
        ],
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "200": {
            "description": "Supported cloud resource types with observed counts ordered by provider, service_kind, resource_type",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "resource_types": {
                      "type": "array",
                      "description": "Merged page of supported types with observed counts, emitted by query.writeCloudResourceTypeResponse.",
                      "items": {
                        "type": "object",
                        "description": "One supported cloud resource type. Owner: query.cloudResourceTypeRow.",
                        "properties": {
                          "provider": {"type": "string", "description": "Collector provider emitted by query.cloudResourceTypeRow.Provider."},
                          "service_kind": {"type": "string", "description": "Collector service kind emitted by query.cloudResourceTypeRow.ServiceKind."},
                          "resource_type": {"type": "string", "description": "Fact-schema resource-type token emitted by query.cloudResourceTypeRow.ResourceType."},
                          "count": {"type": "integer", "description": "Observed active resources of this type in the caller's grant emitted by query.cloudResourceTypeRow.Count."},
                          "supported": {"type": "boolean", "description": "True when the type is catalog-listed, emitted by query.cloudResourceTypeRow.Supported."}
                        },
                        "required": ["provider", "service_kind", "resource_type", "count", "supported"]
                      }
                    },
                    "grouped_by_provider": {
                      "type": "array",
                      "description": "Full merged-set counts rolled up by provider, emitted by query.writeCloudResourceTypeResponse.",
                      "items": {
                        "type": "object",
                        "description": "One provider rollup bucket over the full merged set. Owner: query.writeCloudResourceTypeResponse.",
                        "properties": {
                          "provider": {"type": "string", "description": "Collector provider for this rollup bucket, emitted by query.writeCloudResourceTypeResponse."},
                          "count": {"type": "integer", "description": "Observed active resources for this provider across the full merged set, emitted by query.writeCloudResourceTypeResponse."}
                        },
                        "required": ["provider", "count"]
                      }
                    },
                    "grouped_by_service_kind": {
                      "type": "array",
                      "description": "Full merged-set counts rolled up by provider and service_kind, emitted by query.writeCloudResourceTypeResponse.",
                      "items": {
                        "type": "object",
                        "description": "One provider and service_kind rollup bucket over the full merged set. Owner: query.writeCloudResourceTypeResponse.",
                        "properties": {
                          "provider": {"type": "string", "description": "Collector provider for this rollup bucket, emitted by query.writeCloudResourceTypeResponse."},
                          "service_kind": {"type": "string", "description": "Collector service kind for this rollup bucket, emitted by query.writeCloudResourceTypeResponse."},
                          "count": {"type": "integer", "description": "Observed active resources for this provider and service_kind across the full merged set, emitted by query.writeCloudResourceTypeResponse."}
                        },
                        "required": ["provider", "service_kind", "count"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of types in this page, emitted by query.writeCloudResourceTypeResponse."},
                    "limit": {"type": "integer", "description": "Echo of the caller's page size, emitted by query.writeCloudResourceTypeResponse."},
                    "total": {"type": "integer", "description": "Total observed active resources across the merged set, emitted by query.writeCloudResourceTypeResponse."},
                    "total_types": {"type": "integer", "description": "Number of types in the merged set, emitted by query.writeCloudResourceTypeResponse."},
                    "truncated": {"type": "boolean", "description": "True when more types exist past this page, emitted by query.writeCloudResourceTypeResponse."},
                    "next_cursor": {
                      "type": "object",
                      "description": "Present only when more types exist past this page. Pass these values back as after_provider, after_service_kind, and after_resource_type. Absent on a scan-truncated final page even when truncated is true.",
                      "properties": {
                        "after_provider": {"type": "string", "description": "Keyset cursor: provider of the last row, emitted by query.writeCloudResourceTypeResponse."},
                        "after_service_kind": {"type": "string", "description": "Keyset cursor: service_kind of the last row, emitted by query.writeCloudResourceTypeResponse."},
                        "after_resource_type": {"type": "string", "description": "Keyset cursor: resource_type of the last row, emitted by query.writeCloudResourceTypeResponse."}
                      },
                      "required": ["after_provider", "after_service_kind", "after_resource_type"]
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query.writeCloudResourceTypeResponse via pagination.CursorLowerBoundScan."},
                    "scope": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Bounded filter scope applied, emitted by query.cloudResourceTypeScope."},
                    "include_catalog": {"type": "boolean", "description": "Echo of the caller's include_catalog flag, emitted by query.writeCloudResourceTypeResponse."}
                  },
                  "required": ["resource_types", "grouped_by_provider", "grouped_by_service_kind", "count", "limit", "total", "total_types", "truncated", "pagination", "scope", "include_catalog"]
                }
              }
            }
          },
          "400": {"description": "Invalid limit, management_origin, include_catalog, or incomplete cursor"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"description": "Capability unsupported by the active query profile"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
