// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityFindingsSummaryRoutes = `
    "/api/v0/security/findings/summary": {
      "get": {
        "tags": ["security"],
        "summary": "Summarize cloud security findings grouped by dimension",
        "description": "Aggregates CloudSecurityFinding counts in Neo4j by account_id (default), source_service, severity, finding_type, resource_type, or category with full filter parity against GET /api/v0/security/findings and scoped-token tenant isolation. Emits explicit truth.omissions when exploit_available or fix_available properties are unpopulated on stored vulnerability-category findings rather than fabricating counts (threat/posture findings never carry that metadata and emit no such omission), and surfaces warning-backed active-generation collector coverage gaps derived from aws_warning facts scoped by source_service and caller grants (coverage.unread with stale freshness and missing_collector_completion cause, coverage.capped lower-bound counts, coverage.not_subscribed unsubscribed scopes, coverage.scopes_truncated, coverage.warnings_truncated, and coverage on read error; accounts with DISABLED Inspector v2 or GuardDuty regions with zero detectors that emit no warning do not trigger coverage.not_subscribed, and count-aggregation metadata warnings such as ListFindingAggregations are excluded) even when total_findings is zero.",
        "operationId": "summarizeCloudSecurityFindings",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "group_by", "in": "query", "required": false, "schema": {"type": "string", "enum": ["account_id", "source_service", "severity", "finding_type", "resource_type", "category"], "default": "account_id"}, "description": "Grouping dimension for aggregated counts."},
          {"name": "sort", "in": "query", "required": false, "schema": {"type": "string", "enum": ["count_desc", "critical_desc", "key_asc"], "default": "count_desc"}, "description": "Group ordering: count_desc (default), critical_desc (critical count, then count), or key_asc. Invalid values return 400."},
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter matching f.account_id."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter matching f.region."},
          {"name": "source_service", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional security feed filter matching source_service or coalesced source_services."},
          {"name": "category", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional finding category filter matching f.category."},
          {"name": "finding_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 256}, "description": "Optional exact finding_type filter matching f.finding_type."},
          {"name": "since", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 lower bound matching findings with last_seen_at >= since."},
          {"name": "until", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive upper bound matching findings with last_seen_at <= until."},
          {"name": "first_seen_since", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive lower bound matching findings with first_seen_at >= first_seen_since."},
          {"name": "first_seen_until", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive upper bound matching findings with first_seen_at <= first_seen_until."},
          {"name": "remote_ip", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor remote IP filter matching f.actor_remote_ip."},
          {"name": "principal_arn", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 512}, "description": "Optional exact actor principal ARN filter matching f.actor_principal_arn."},
          {"name": "access_key_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor public access key ID filter matching f.actor_access_key_id."},
          {"name": "role_session_name", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor role session name filter matching f.actor_role_session_name."},
          {"name": "include_samples", "in": "query", "required": false, "schema": {"type": "boolean", "default": false}, "description": "Include provider-generated synthetic sample findings (f.is_sample = true). Defaults to false, keeping unpopulated NULL and explicit false findings."},
          {"name": "severity", "in": "query", "required": false, "schema": {"type": "string", "enum": ["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"]}, "description": "Optional severity label filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ACTIVE", "ARCHIVED", "ALL"], "default": "ACTIVE"}, "description": "Optional lifecycle record state filter (default ACTIVE)."},
          {"name": "exploit_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter matching explicit f.exploit_available boolean equality (unpopulated NULL nodes are excluded)."},
          {"name": "fix_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter matching explicit f.fix_available boolean equality (unpopulated NULL nodes are excluded)."},
          {"name": "deduped_only", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter restricting to findings coalesced across multiple security tools (size(source_services) > 1 when true)."},
          {"name": "dedup_delegated_admin", "in": "query", "required": false, "schema": {"type": "boolean", "default": true}, "description": "Collapse duplicate delegated-admin/member-account rows sharing identical dedup_key (default true)."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum grouped buckets returned per page (1-200, default 50)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based group pagination offset (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Grouped cloud security findings summary",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["group_by", "total_findings", "groups", "totals", "filters"],
                  "properties": {
                    "group_by": {"type": "string", "enum": ["account_id", "source_service", "severity", "finding_type", "resource_type", "category"], "description": "Applied grouping dimension."},
                    "total_findings": {"type": "integer", "description": "Distinct total findings matching query filters across all groups regardless of truncation."},
                    "groups": {
                      "type": "array",
                      "description": "Grouped count buckets ordered by count DESC, key ASC.",
                      "items": {
                        "type": "object",
                        "description": "One grouped count bucket with severity breakdown and exploit/fix/dedup counts.",
                        "required": ["key", "count", "by_severity", "exploit_available_count", "fix_available_count", "cross_tool_deduped_count"],
                        "properties": {
                          "key": {"type": "string", "description": "Group key value."},
                          "account_name": {"type": "string", "description": "Hydrated AWS Organizations account display name when group_by=account_id."},
                          "count": {"type": "integer", "description": "Total findings in this group."},
                          "by_severity": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Finding counts by severity label."},
                          "exploit_available_count": {"type": "integer", "description": "Findings with explicit exploit_available=true."},
                          "fix_available_count": {"type": "integer", "description": "Findings with explicit fix_available=true."},
                          "cross_tool_deduped_count": {"type": "integer", "description": "Findings coalesced across more than one source_service."}
                        }
                      }
                    },
                    "totals": {
                      "type": "object",
                      "description": "Top-level exploit, fix, and cross-tool dedup totals.",
                      "required": ["exploit_available", "fix_available", "cross_tool_deduped"],
                      "properties": {
                        "exploit_available": {"type": "integer", "description": "Total findings with exploit_available=true."},
                        "fix_available": {"type": "integer", "description": "Total findings with fix_available=true."},
                        "cross_tool_deduped": {"type": "integer", "description": "Total findings coalesced across multiple tools."}
                      }
                    },
                    "count": {"type": "integer", "description": "Number of grouped buckets returned on this page."},
                    "limit": {"type": "integer", "description": "Applied group page limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based group page offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based group offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when distinct groups exceeded the bounded group limit or response byte budget."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata across distinct summary groups."},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller grants."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },
`
