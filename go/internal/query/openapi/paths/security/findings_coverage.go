// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityFindingsCoverageRoutes = `
    "/api/v0/security/findings/coverage": {
      "get": {
        "tags": ["security"],
        "summary": "Read per-account, per-region AWS scan coverage matrix",
        "description": "Exposes a bounded, grant-scoped per-(account_id, region, source_service) AWS scan coverage matrix derived from active-generation aws_service_attempt and aws_warning facts in PostgreSQL across guardduty, securityhub, inspector2, and config. Distinguishes scanned-and-empty regions (coverage_state=covered, attempt_outcome=succeeded) from capped, not_subscribed, unread, and failed scopes with deterministic precedence and pre-pagination rollup summary counts.",
        "operationId": "getCloudSecurityFindingsCoverage",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional AWS region filter."},
          {"name": "source_service", "in": "query", "required": false, "schema": {"type": "string", "enum": ["guardduty", "securityhub", "inspector2", "config"]}, "description": "Optional AWS security source service filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["covered", "unread", "capped", "not_subscribed", "failed"]}, "description": "Optional classified coverage_state filter."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum coverage rows returned per page (1-200, default 50)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based pagination offset (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Per-account, per-region AWS scan coverage matrix",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["rows", "summary", "count", "total_count", "limit", "offset", "next_offset", "has_more", "truncated", "pagination", "filters"],
                  "properties": {
                    "rows": {
                      "type": "array",
                      "description": "Deterministic per-(account_id, region, source_service) coverage rows sorted by account_id ASC, region ASC, source_service ASC.",
                      "items": {
                        "type": "object",
                        "description": "One AWS scan coverage matrix cell.",
                        "required": ["account_id", "region", "source_service", "coverage_state", "attempt_outcome"],
                        "properties": {
                          "account_id": {"type": "string", "description": "AWS account ID."},
                          "account_name": {"type": "string", "description": "AWS account display name when observed or hydrated from Neo4j."},
                          "region": {"type": "string", "description": "AWS region."},
                          "source_service": {"type": "string", "enum": ["guardduty", "securityhub", "inspector2", "config"], "description": "Canonical AWS security source service."},
                          "coverage_state": {"type": "string", "enum": ["covered", "capped", "not_subscribed", "unread", "failed"], "description": "Deterministic coverage classification."},
                          "attempt_outcome": {"type": "string", "enum": ["succeeded", "degraded", "failed", "not_attempted"], "description": "Collapsed aws_service_attempt outcome for the active generation."},
                          "last_attempted_at": {"type": "string", "format": "date-time", "description": "Latest RFC 3339 UTC timestamp of active aws_service_attempt observations when attempted."},
                          "warning_summary": {"type": "string", "description": "Bounded deterministic summary of active gap warnings when present."}
                        }
                      }
                    },
                    "summary": {
                      "type": "object",
                      "description": "Rollup summary computed across all matched rows prior to pagination slicing.",
                      "required": ["accounts_observed", "regions_observed", "counts_by_state", "counts_by_service"],
                      "properties": {
                        "accounts_observed": {"type": "integer", "description": "Distinct AWS accounts observed across all matched rows."},
                        "regions_observed": {"type": "integer", "description": "Distinct AWS regions observed across all matched rows."},
                        "counts_by_state": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Matched row counts keyed by coverage_state (covered, capped, not_subscribed, unread, failed)."},
                        "counts_by_service": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Matched row counts keyed by source_service."}
                      }
                    },
                    "count": {"type": "integer", "description": "Number of coverage rows returned on this page."},
                    "total_count": {"type": "integer", "description": "Total matched coverage rows across all pages."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based pagination offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based offset when has_more is true; null when complete or past max offset."},
                    "has_more": {"type": "boolean", "description": "True when additional matched rows exist beyond this page."},
                    "truncated": {"type": "boolean", "description": "True when additional pages exist or underlying scope/attempt/warning inspection hit a read cap."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata."},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller scope grants."}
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
