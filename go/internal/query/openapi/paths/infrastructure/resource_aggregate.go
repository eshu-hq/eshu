// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

// ResourceAggregate is the OpenAPI path fragment documenting the
// `/api/v0/infra/resources/count`, `/api/v0/infra/resources/inventory` routes.
// openapi.Spec concatenates it into the published document; keep it in
// lockstep with the handlers and docs/public/reference/http-api.md.
const ResourceAggregate = `
    "/api/v0/infra/resources/count": {
      "get": {
        "summary": "Count graph-backed infrastructure resources without paging the search endpoint",
        "description": "Counts the canonical graph population of the infrastructure labels. Once the infra read model backfill has completed and no repository waits for a repair after a write from an older binary, unscoped reads count content-derived nodes from the Postgres infra_resource_entities table, and CloudResource, TerraformStateResource, and the Terraform state projector's TerraformModule and TerraformOutput nodes from the graph, and report truth basis hybrid. A category that needs no graph read (category=argocd, crossplane, helm, or k8s) is served from the table alone and reports truth basis content_index; category=cloud needs only the graph and reports truth basis authoritative_graph. Scoped tokens, and every other read (before the backfill completes, or while a repository waits for that repair), read only the graph and report truth basis authoritative_graph. A 503 with Retry-After means a transient condition that is safe to retry: the graph backend is unavailable, or the read model readiness check hit a stale or timed-out PostgreSQL reader (a read model leg that fails during the read falls back to the graph, so there a stale reader surfaces only when the graph leg failed too); a 503 without Retry-After means a configuration state, such as an aggregate store that is not configured on this API instance. A graph read that exceeds its deadline answers 504. No 5xx body carries backend error text. A graph or reader verdict 503 names capability platform_impact.infra_resource_aggregate in its error envelope.",
        "operationId": "countInfraResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "category", "in": "query", "schema": {"type": "string", "enum": ["k8s", "terraform", "argocd", "crossplane", "helm", "cloud"]}},
          {"name": "kind", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_type", "in": "query", "schema": {"type": "string"}},
          {"name": "provider", "in": "query", "schema": {"type": "string"}},
          {"name": "environment", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_service", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_category", "in": "query", "schema": {"type": "string"}}
        ],
        "responses": {
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Graph-backed infrastructure resource totals envelope",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "total_resources": {"type": "integer", "description": "Canonical graph population total emitted by the query infra aggregates handler from the aggregate count."},
                    "by_provider": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Count per provider emitted by the query infra aggregates handler. Keys are provider names."},
                    "by_environment": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Count per environment emitted by the query infra aggregates handler. Keys are environment names."},
                    "by_label": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Count per graph label emitted by the query infra aggregates handler. Keys are node label names."},
                    "scope": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Bounded filter scope applied to the aggregate, emitted by query.infraResourceAggregateScope. Keys are the caller-supplied filter names (category, kind, resource_type, provider, environment, resource_service, resource_category); values are the caller-supplied filter strings. Empty filters are omitted."}
                  }
                }
              }
            }
          }
        }
      }
    },
    "/api/v0/infra/resources/inventory": {
      "get": {
        "summary": "Group graph-backed infrastructure resources by one dimension without paging the search endpoint",
        "description": "Groups the canonical graph population of the infrastructure labels by one dimension. Uses the same serving rules as countInfraResources: unscoped reads after the infra read model backfill are truth basis hybrid, except a category that needs no graph read (category=argocd, crossplane, helm, or k8s), which is content_index, and category=cloud, which reads only the graph and is authoritative_graph. Scoped reads, and reads before the backfill or while a repository waits for a repair, are authoritative_graph. A 503 with Retry-After means a transient condition that is safe to retry: the graph backend is unavailable, or the read model readiness check hit a stale or timed-out PostgreSQL reader (a read model leg that fails during the read falls back to the graph, so there a stale reader surfaces only when the graph leg failed too); a 503 without Retry-After means a configuration state, such as an aggregate store that is not configured on this API instance. A graph read that exceeds its deadline answers 504. No 5xx body carries backend error text. A graph or reader verdict 503 names capability platform_impact.infra_resource_aggregate in its error envelope.",
        "operationId": "getInfraResourceInventory",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "group_by", "in": "query", "schema": {"type": "string", "enum": ["provider", "environment", "resource_category", "resource_service", "label"], "default": "provider"}},
          {"name": "category", "in": "query", "schema": {"type": "string", "enum": ["k8s", "terraform", "argocd", "crossplane", "helm", "cloud"]}},
          {"name": "kind", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_type", "in": "query", "schema": {"type": "string"}},
          {"name": "provider", "in": "query", "schema": {"type": "string"}},
          {"name": "environment", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_service", "in": "query", "schema": {"type": "string"}},
          {"name": "resource_category", "in": "query", "schema": {"type": "string"}},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 500, "default": 100}},
          {"name": "offset", "in": "query", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}}
        ],
        "responses": {
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Grouped count buckets ordered by count desc",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "buckets": {
                      "type": "array",
                      "description": "Grouped count buckets ordered by count desc, emitted by the query infra aggregates handler as []query.InfraResourceInventoryRow.",
                      "items": {
                        "type": "object",
                        "description": "One grouped count bucket. Owner: query infra aggregates handler (query.InfraResourceInventoryRow).",
                        "properties": {
                          "dimension": {"type": "string", "description": "Group-by dimension emitted by query.InfraResourceInventoryRow.Dimension."},
                          "value": {"type": "string", "description": "Bucket value emitted by query.InfraResourceInventoryRow.Value."},
                          "count": {"type": "integer", "description": "Bucket count emitted by query.InfraResourceInventoryRow.Count."}
                        },
                        "required": ["dimension", "value", "count"]
                      }
                    },
                    "count": {"type": "integer", "description": "Buckets returned in this page, emitted by the query infra aggregates handler as len(rows)."},
                    "limit": {"type": "integer", "description": "Echo of the caller's page size, emitted by the query infra aggregates handler from the normalized limit."},
                    "offset": {"type": "integer", "description": "Echo of the caller's result offset, emitted by the query infra aggregates handler from the normalized offset."},
                    "group_by": {"type": "string", "description": "Echo of the caller's group-by dimension, emitted by the query infra aggregates handler from the normalized dimension."},
                    "truncated": {"type": "boolean", "description": "True when more buckets exist past this page, emitted by the query infra aggregates handler from the lookahead row."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next offset to request when truncated is true (null when the page is complete or when the next offset would exceed the documented maximum (10000)), emitted by query.nextInfraResourceAggregateOffset."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the query infra aggregates handler."},
                    "scope": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Bounded filter scope applied to the inventory, emitted by query.infraResourceAggregateScope. Keys are the caller-supplied filter names (category, kind, resource_type, provider, environment, resource_service, resource_category); values are the caller-supplied filter strings. Empty filters are omitted."}
                  }
                }
              }
            }
          }
        }
      }
    },
`
