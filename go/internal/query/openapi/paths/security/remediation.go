// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityRemediationRoutes = `
    "/api/v0/security/remediation/top-actions": {
      "get": {
        "tags": ["security"],
        "summary": "Rank top concrete DevSecOps remediation actions across code and cloud",
        "description": "Deterministically ranks concrete remediation actions by combined code-plus-cloud risk and blast-radius reduction across supply-chain dependency upgrades (joining repo lockfiles, cloud Inspector2 findings, and overlapping toxic hosts by CVE), toxic host posture controls, active non-sample cloud posture findings (synthetic is_sample=true findings excluded by default), and hardcoded secret remediation. Sorted deterministically by score DESC, action_id ASC with transparent additive score_breakdown and bounded evidence_handles. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero backend reads; unavailable supply-chain supports fail closed with 503 and Retry-After: 30.",
        "operationId": "getTopSecurityRemediationActions",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 10, "minimum": 1, "maximum": 50}, "description": "Maximum ranked actions returned (1-50, default 10)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 1000}, "description": "Zero-based pagination offset across ranked candidate actions (0-1000, default 0)."},
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "environment", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional deployment environment filter."}
        ],
        "responses": {
          "200": {
            "description": "Deterministically ranked top remediation actions",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["actions", "count", "total_candidates", "limit", "filters"],
                  "properties": {
                    "actions": {
                      "type": "array",
                      "description": "Ranked concrete remediation actions ordered by score DESC, action_id ASC.",
                      "items": {
                        "type": "object",
                        "description": "One ranked remediation action with transparent score breakdown and bounded evidence handles.",
                        "required": ["rank", "action_id", "category", "title", "score", "score_breakdown", "affected_code_repos", "affected_cloud_findings", "affected_toxic_hosts", "evidence_handles"],
                        "properties": {
                          "rank": {"type": "integer", "description": "One-based deterministic rank position."},
                          "action_id": {"type": "string", "description": "Canonical deterministic action identifier used for tie-breaking."},
                          "category": {"type": "string", "enum": ["dependency_upgrade", "host_posture", "cloud_posture", "secret_remediation"], "description": "Remediation category."},
                          "title": {"type": "string", "description": "Concise human-readable remediation summary."},
                          "recommended_fix": {"type": "string", "description": "Concrete remediation instruction when determinable from evidence."},
                          "score": {"type": "integer", "description": "Deterministic composite risk-reduction score."},
                          "score_breakdown": {
                            "type": "object",
                            "description": "Additive components forming score.",
                            "required": ["code_impact_score", "cloud_finding_score", "toxic_host_score", "exploit_bonus", "fix_ready_bonus", "cross_domain_bonus"],
                            "properties": {
                              "code_impact_score": {"type": "integer", "description": "Score contribution from affected code repositories and severity."},
                              "cloud_finding_score": {"type": "integer", "description": "Score contribution from active cloud security findings."},
                              "toxic_host_score": {"type": "integer", "description": "Score contribution from overlapping or direct toxic combination hosts."},
                              "exploit_bonus": {"type": "integer", "description": "Bonus applied when KEV or exploit_available is observed."},
                              "fix_ready_bonus": {"type": "integer", "description": "Bonus applied when a concrete fixed version or fix_available is observed."},
                              "cross_domain_bonus": {"type": "integer", "description": "Bonus applied when one action remediates both code repositories and live cloud/toxic-host findings."}
                            }
                          },
                          "affected_code_repos": {"type": "integer", "description": "Distinct code repositories remediated by this action."},
                          "affected_cloud_findings": {"type": "integer", "description": "Active cloud security findings remediated by this action."},
                          "affected_toxic_hosts": {"type": "integer", "description": "Distinct toxic combination hosts remediated by this action."},
                          "evidence_handles": {"type": "array", "description": "Bounded sorted explicit evidence identifiers (CVE, package, finding, host, or repo IDs).", "items": {"type": "string"}}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of ranked actions returned."},
                    "total_candidates": {"type": "integer", "description": "Total distinct remediation candidates evaluated before limit truncation."},
                    "limit": {"type": "integer", "description": "Applied action limit."},
                    "offset": {"type": "integer", "description": "Applied zero-based action offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based action offset when truncated is true; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when total_candidates exceeded offset + limit."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata over total_candidates."},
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
