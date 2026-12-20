// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

// Routes documents GET /api/v0/security/toxic-combinations.
const Routes = `
    "/api/v0/security/toxic-combinations": {
      "get": {
        "tags": ["security"],
        "summary": "List materialized toxic exposure combination findings",
        "description": "Lists pre-materialized ToxicCombinationFinding nodes for AWS EC2 hosts via strictly indexed anchors (scope_id for scoped callers, account_id when filtered by account, or the closed severity enum). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero graph reads; missing optional collectors (ssm, code_or_iac, wafv2_or_cloudflare) surface in truth.omissions. A 503 with Retry-After indicates transient graph unavailability; 504 indicates a graph-read timeout.",
        "operationId": "listToxicCombinations",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional AWS account ID filter matching f.account_id."},
          {"name": "environment", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional environment filter matching f.environment."},
          {"name": "min_factors", "in": "query", "required": false, "schema": {"type": "integer", "minimum": 1, "maximum": 20}, "description": "Minimum active factor_count threshold (1-20)."},
          {"name": "severity", "in": "query", "required": false, "schema": {"type": "string", "enum": ["critical", "high", "medium", "low"]}, "description": "Optional severity filter (critical, high, medium, low)."},
          {"name": "group_by_host", "in": "query", "required": false, "schema": {"type": "boolean", "default": false}, "description": "When true, merges duplicate toxic combination hits for the same host into one combined row with merged risk rules and weighted score."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum findings returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Toxic combination findings page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["findings", "count", "limit", "offset", "truncated", "pagination", "filters"],
                  "properties": {
                    "findings": {
                      "type": "array",
                      "description": "Materialized ToxicCombinationFinding items sorted deterministically by risk_score DESC, factor_count DESC, uid ASC.",
                      "items": {
                        "type": "object",
                        "description": "One toxic combination finding with severity, risk score, active factors, omitted collectors, and host summary.",
                        "required": ["uid", "rule_id", "title", "severity", "risk_score", "factor_count", "factors", "evidence_ids", "omitted_collectors", "host"],
                        "properties": {
                          "uid": {"type": "string", "description": "Canonical finding UID."},
                          "rule_id": {"type": "string", "description": "Compound rule identifier."},
                          "rule_ids": {"type": "array", "description": "All merged rule identifiers when group_by_host=true.", "items": {"type": "string"}},
                          "matched_rule_count": {"type": "integer", "description": "Count of distinct toxic rules merged for this host when group_by_host=true."},
                          "title": {"type": "string", "description": "Human-readable finding title."},
                          "severity": {"type": "string", "enum": ["critical", "high", "medium", "low"], "description": "Severity level."},
                          "risk_score": {"type": "integer", "description": "Summed active factor risk score."},
                          "factor_count": {"type": "integer", "description": "Count of active factors."},
                          "factors": {
                            "type": "array",
                            "description": "Decoded active risk factors for this finding.",
                            "items": {
                              "type": "object",
                              "description": "One active risk factor contributing to the toxic combination finding.",
                              "required": ["factor_id", "weight", "summary", "evidence_ids"],
                              "properties": {
                                "factor_id": {"type": "string", "description": "Canonical factor identifier."},
                                "category": {"type": "string", "description": "Factor category or label."},
                                "weight": {"type": "integer", "description": "Risk weight contributed by this factor."},
                                "summary": {"type": "string", "description": "Short explanation of the observed factor."},
                                "evidence_ids": {"type": "array", "description": "Supporting fact or node IDs.", "items": {"type": "string"}},
                                "provenance": {"type": "string", "description": "Source reducer or collector provenance."}
                              }
                            }
                          },
                          "evidence_ids": {"type": "array", "description": "Deduped evidence IDs supporting the finding.", "items": {"type": "string"}},
                          "omitted_collectors": {"type": "array", "description": "Optional collectors whose signals were absent when the finding was evaluated.", "items": {"type": "string"}},
                          "host": {
                            "type": "object",
                            "description": "EC2 host summary associated with the finding.",
                            "required": ["uid"],
                            "properties": {
                              "uid": {"type": "string", "description": "Canonical host CloudResource UID."},
                              "arn": {"type": "string", "description": "AWS host ARN."},
                              "resource_id": {"type": "string", "description": "AWS instance ID."},
                              "name": {"type": "string", "description": "Host display name."},
                              "account_id": {"type": "string", "description": "AWS account ID."},
                              "account_name": {"type": "string", "description": "Hydrated AWS Organizations account display name when observed."},
                              "region": {"type": "string", "description": "AWS region."},
                              "environment": {"type": "string", "description": "Deployment environment."},
                              "instance_profile": {"type": "string", "description": "Hydrated IAM instance profile ARN attached to the EC2 host."}
                            }
                          }
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of findings returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "truncated": {"type": "boolean", "description": "True when additional findings exist beyond this page or response budget trimmed trailing items."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by pagination.Metadata."},
                    "filters": {
                      "type": "object",
                      "description": "Echoed query filters applied by the handler.",
                      "additionalProperties": true
                    },
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by scope grant."}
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
` + securityFindingsRoutes + securityFindingsSummaryRoutes + securityFindingsCoverageRoutes + securityCVECorrelationRoutes + securityPostureRoutes + securityRemediationRoutes + remediationResourcesRoutes + networkGroupsRoutes + sgRulesRoutes + edgeCloudflareRoutes + securityCloudTrailActivityRoutes + securityComputePostureRoutes + securityRemediationProgressRoutes + securityTrustedAdvisorRoutes
