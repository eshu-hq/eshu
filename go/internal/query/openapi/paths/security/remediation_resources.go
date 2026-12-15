// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const remediationResourcesRoutes = `
    "/api/v0/security/remediation/resources": {
      "get": {
        "tags": ["security"],
        "summary": "List per-resource cloud security remediation rollups",
        "description": "Aggregates active non-sample CloudSecurityFinding counts (synthetic is_sample=true findings excluded by default) per affected CloudResource across Inspector2, GuardDuty, and Security Hub feeds, enriched with owning repository (repo_id, repo_slug), CODEOWNERS effective_owner, Terraform state address, toxic_risk_score, account_name, and collector_cap_reached when any account feed hits the 500-finding collector cap. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero graph reads.",
        "operationId": "listSecurityRemediationResources",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter."},
          {"name": "resource_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional CloudResource resource_type filter."},
          {"name": "severity", "in": "query", "required": false, "schema": {"type": "string", "enum": ["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"]}, "description": "Optional finding severity label filter."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum resource rollups returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Per-resource security remediation rollups page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["resources", "count", "limit", "offset", "truncated", "collector_cap_reached", "filters"],
                  "properties": {
                    "resources": {
                      "type": "array",
                      "description": "Per-resource security finding rollups ordered by critical and high finding counts descending.",
                      "items": {
                        "type": "object",
                        "description": "Security rollup and ownership metadata for one CloudResource.",
                        "required": ["resource_uid", "total_findings", "inspector2_count", "guardduty_count", "securityhub_count", "by_severity", "exploit_available_count", "fix_available_count", "toxic_risk_score", "collector_cap_reached"],
                        "properties": {
                          "resource_uid": {"type": "string", "description": "Canonical CloudResource UID."},
                          "resource_arn": {"type": "string", "description": "Cloud resource ARN."},
                          "resource_id": {"type": "string", "description": "Provider native resource identifier."},
                          "resource_type": {"type": "string", "description": "Normalized cloud resource type."},
                          "resource_name": {"type": "string", "description": "Resource display name."},
                          "account_id": {"type": "string", "description": "Cloud account ID."},
                          "account_name": {"type": "string", "description": "Hydrated AWS Organizations account display name when observed."},
                          "region": {"type": "string", "description": "Cloud region."},
                          "total_findings": {"type": "integer", "description": "Distinct active findings affecting this resource."},
                          "inspector2_count": {"type": "integer", "description": "Active Inspector2 findings affecting this resource."},
                          "guardduty_count": {"type": "integer", "description": "Active GuardDuty findings affecting this resource."},
                          "securityhub_count": {"type": "integer", "description": "Active Security Hub findings affecting this resource."},
                          "other_findings_count": {"type": "integer", "description": "Active findings from other feeds."},
                          "by_severity": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Finding counts by severity label."},
                          "exploit_available_count": {"type": "integer", "description": "Active findings with explicit exploit_available=true."},
                          "fix_available_count": {"type": "integer", "description": "Active findings with explicit fix_available=true."},
                          "repo_id": {"type": "string", "description": "Owning repository ID when resolved within caller grants."},
                          "repo_slug": {"type": "string", "description": "Owning repository slug."},
                          "effective_owner": {"type": "string", "description": "Resolved CODEOWNERS effective owner team reference."},
                          "terraform_state_address": {"type": "string", "description": "Terraform state resource address managing this cloud resource."},
                          "toxic_risk_score": {"type": "integer", "description": "Peak active ToxicCombinationFinding risk score for this resource."},
                          "collector_cap_reached": {"type": "boolean", "description": "True when the resource's account reached the 500-finding collector cap."}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of resources returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page size limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based pagination offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when additional resources exist beyond this page."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for per-resource remediation rollups."},
                    "collector_cap_reached": {"type": "boolean", "description": "True when one or more matching accounts reached the 500-finding collector cap."},
                    "capped_accounts": {
                      "type": "array",
                      "description": "Account and source_service pairs that reached the 500-finding collector cap.",
                      "items": {
                        "type": "object",
                        "description": "One capped account security feed.",
                        "required": ["account_id", "source_service", "observed_count"],
                        "properties": {
                          "account_id": {"type": "string", "description": "Cloud account ID."},
                          "account_name": {"type": "string", "description": "Hydrated account display name when observed."},
                          "source_service": {"type": "string", "description": "Security feed that reached the cap."},
                          "observed_count": {"type": "integer", "description": "Observed active finding count in the graph."}
                        }
                      }
                    },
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
