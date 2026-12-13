// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

const observabilityAssetSharedParams = `
          {"name": "q", "in": "query", "schema": {"type": "string", "minLength": 3, "maxLength": 512}, "description": "Case-insensitive substring of the asset title or name; at least 3 characters, at most 512 bytes."},
          {"name": "provider", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Observability provider such as grafana, prometheus, mimir, loki, or tempo."},
          {"name": "state", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Observed asset state such as firing, pending, inactive, up, or down."},
          {"name": "severity", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Rule or alert severity such as critical, warning, or info."},
          {"name": "namespace", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Kubernetes or service namespace associated with the asset."},
          {"name": "service_name", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Service name associated with the asset."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Ingestion scope ID owning the asset."},
          {"name": "workload_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Workload or KubernetesWorkload ID resolved through #12236 observability topology edges (capped at 500 bound keys; adds workload_binding or workload_binding.not_granted omission when truncated or ungranted)."},
          {"name": "repo_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Repository ID resolved through runbook DOCUMENTED_IN, OWNED_BY_REPO, and repository workload edges (capped at 500 bound keys; adds repo_binding or repo_binding.not_granted omission when truncated or ungranted)."},
          {"name": "pagerduty_service_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty service ID resolved through PAGES_SERVICE edges (capped at 500 bound keys; adds pagerduty_service_binding or pagerduty_service_binding.not_granted omission when truncated or ungranted)."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque next_cursor from a truncated page; only valid with the same filters."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Page size; defaults to 50. A value outside 1-200 returns 400."}
`

const observabilityAssetRowSchema = `{
                        "type": "object",
                        "description": "One observability_assets_current row emitted as assets.AssetRow.",
                        "properties": {
                          "asset_id": {"type": "string", "description": "Canonical observability asset identifier (asset_kind:source_instance_id:uid)."},
                          "asset_kind": {"type": "string", "description": "Asset kind (dashboard, alert_rule, recording_rule, active_alert, log_stream, traced_service, service_graph_edge, scrape_target)."},
                          "provider": {"type": "string", "description": "Observability provider."},
                          "source_class": {"type": "string", "description": "Collector source classification."},
                          "source_instance_id": {"type": "string", "description": "Configured observability source instance ID."},
                          "provider_object_uid": {"type": "string", "description": "Provider-native object UID."},
                          "title": {"type": "string", "description": "Display title of the asset."},
                          "name": {"type": "string", "description": "Canonical name of the asset."},
                          "folder_title": {"type": "string", "description": "Folder or group title when reported."},
                          "service_name": {"type": "string", "description": "Associated service name when reported."},
                          "namespace": {"type": "string", "description": "Associated namespace when reported."},
                          "environment": {"type": "string", "description": "Associated environment when reported."},
                          "cluster_name": {"type": "string", "description": "Associated cluster name when reported."},
                          "state": {"type": "string", "description": "Observed asset state when reported."},
                          "severity": {"type": "string", "description": "Rule or alert severity when reported."},
                          "sanitized_url": {"type": "string", "description": "Sanitized provider URL when reported."},
                          "tags": {"type": "array", "items": {"type": "string"}, "description": "Asset tags."},
                          "datasource_uids": {"type": "array", "items": {"type": "string"}, "description": "Referenced datasource UIDs."},
                          "referenced_metrics": {"type": "array", "items": {"type": "string"}, "description": "Referenced metric names."},
                          "labels": {"type": "object", "additionalProperties": {"type": "string"}, "description": "Asset labels."},
                          "metadata_summary": {"type": "object", "additionalProperties": true, "description": "Sanitized allowlisted metadata summary."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the collector last observed the asset."},
                          "scope_id": {"type": "string", "description": "Ingestion scope ID owning the asset."}
                        },
                        "required": ["asset_id", "asset_kind", "provider", "source_class", "source_instance_id", "provider_object_uid", "title", "name", "tags", "datasource_uids", "referenced_metrics", "labels", "metadata_summary", "observed_at"]
                      }`

const observabilityAssetErrorResponses = `
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
`

// ObservabilityAssets is the OpenAPI path fragment documenting the fleet
// observability asset routes (#12237): GET /api/v0/observability/dashboards,
// /rules, and /signals. openapi.Spec concatenates it into the published
// document; keep it in lockstep with internal/query/observability/assets.
const ObservabilityAssets = `
    "/api/v0/observability/dashboards": {
      "get": {
        "tags": ["observability"],
        "summary": "List fleet observability dashboards",
        "description": "Lists fleet observability dashboards from the observability_assets_current read model in fleet browse keyset order (asset_kind, provider, source_instance_id, title, asset_id, scope_id). Pages with an opaque filter-bound cursor; a cursor replayed with different filters returns 400. Scoped tokens read only rows whose scope is in the caller's granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listObservabilityDashboards",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "asset_kind", "in": "query", "schema": {"type": "string", "enum": ["dashboard"]}, "description": "Optional asset kind narrowing; only dashboard is valid on this route."},` + observabilityAssetSharedParams + `
        ],
        "responses": {
          "200": {
            "description": "Fleet observability dashboards",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "dashboards": {"type": "array", "description": "Page of observability dashboard rows.", "items": ` + observabilityAssetRowSchema + `},
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the observability assets handler."}
                  },
                  "required": ["dashboards", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + observabilityAssetErrorResponses + `
        }
      }
    },
    "/api/v0/observability/rules": {
      "get": {
        "tags": ["observability"],
        "summary": "List fleet observability alert rules, recording rules, and active alerts",
        "description": "Lists fleet observability alert rules, recording rules, and active alerts from the observability_assets_current read model in fleet browse keyset order. Pages with an opaque filter-bound cursor; a cursor replayed with different filters returns 400. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listObservabilityRules",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "asset_kind", "in": "query", "schema": {"type": "string", "enum": ["alert_rule", "recording_rule", "active_alert"]}, "description": "Optional rule kind narrowing."},` + observabilityAssetSharedParams + `
        ],
        "responses": {
          "200": {
            "description": "Fleet observability rules and active alerts",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "rules": {"type": "array", "description": "Page of observability rule and active-alert rows.", "items": ` + observabilityAssetRowSchema + `},
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the observability assets handler."}
                  },
                  "required": ["rules", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + observabilityAssetErrorResponses + `
        }
      }
    },
    "/api/v0/observability/signals": {
      "get": {
        "tags": ["observability"],
        "summary": "List fleet observability log streams, traced services, service graph edges, and scrape targets",
        "description": "Lists fleet observability log streams, traced services, service graph edges, and scrape targets from the observability_assets_current read model in fleet browse keyset order. Pages with an opaque filter-bound cursor; a cursor replayed with different filters returns 400. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listObservabilitySignals",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "asset_kind", "in": "query", "schema": {"type": "string", "enum": ["log_stream", "traced_service", "service_graph_edge", "scrape_target"]}, "description": "Optional signal kind narrowing."},` + observabilityAssetSharedParams + `
        ],
        "responses": {
          "200": {
            "description": "Fleet observability signals",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "signals": {"type": "array", "description": "Page of observability signal rows.", "items": ` + observabilityAssetRowSchema + `},
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the observability assets handler."}
                  },
                  "required": ["signals", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + observabilityAssetErrorResponses + `
        }
      }
    },
`
