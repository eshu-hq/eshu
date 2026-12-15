// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityPostureRoutes = `
    "/api/v0/security/posture": {
      "get": {
        "tags": ["security"],
        "summary": "Summarize composite DevSecOps security posture across code, cloud, secrets, and collectors",
        "description": "Bounded parallel fan-out returning a single executive posture summary across code supply-chain impact aggregates, Neo4j CloudSecurityFinding and ToxicCombinationFinding summaries, bounded hardcoded secret candidates, collector fleet readiness counts (without exposing instance IDs), and honest correlation coverage percentages (null with explicit truth.omissions when denominators or backing stores are absent). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero backend reads; unavailable supply-chain supports fail closed with 503 and Retry-After: 30.",
        "operationId": "getSecurityPosture",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter narrowing cloud_findings and toxic_hosts."},
          {"name": "environment", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional deployment environment filter."}
        ],
        "responses": {
          "200": {
            "description": "Composite DevSecOps security posture summary",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["code_supply_chain", "cloud_findings", "toxic_hosts", "hardcoded_secrets", "collector_readiness", "correlation_coverage", "filters"],
                  "properties": {
                    "code_supply_chain": {
                      "type": "object",
                      "description": "Active code supply-chain vulnerability impact rollup across repositories and packages.",
                      "required": ["total_findings", "affected_findings", "affected_repos", "affected_packages", "by_severity", "available"],
                      "properties": {
                        "total_findings": {"type": "integer", "description": "Total active supply-chain impact findings."},
                        "affected_findings": {"type": "integer", "description": "Findings with affected impact status."},
                        "affected_repos": {"type": "integer", "description": "Distinct repositories with active findings."},
                        "affected_packages": {"type": "integer", "description": "Distinct packages with active findings."},
                        "by_severity": {"type": "object", "description": "Finding counts keyed by severity bucket.", "additionalProperties": {"type": "integer"}},
                        "by_priority_bucket": {"type": "object", "description": "Finding counts keyed by priority bucket.", "additionalProperties": {"type": "integer"}},
                        "available": {"type": "boolean", "description": "True when the supply-chain impact aggregate store answered."}
                      }
                    },
                    "cloud_findings": {
                      "type": "object",
                      "description": "Active non-sample Neo4j CloudSecurityFinding counts grouped by source_service and severity (synthetic sample findings with is_sample=true are excluded by default).",
                      "required": ["total_findings", "by_source_service", "by_severity", "exploit_available", "fix_available", "cross_tool_deduped", "available"],
                      "properties": {
                        "total_findings": {"type": "integer", "description": "Total active cloud security findings."},
                        "by_source_service": {"type": "object", "description": "Active finding counts keyed by source_service.", "additionalProperties": {"type": "integer"}},
                        "by_severity": {"type": "object", "description": "Active finding counts keyed by severity label.", "additionalProperties": {"type": "integer"}},
                        "exploit_available": {"type": "integer", "description": "Active findings with explicit exploit_available=true."},
                        "fix_available": {"type": "integer", "description": "Active findings with explicit fix_available=true."},
                        "cross_tool_deduped": {"type": "integer", "description": "Active findings coalesced across multiple security feeds."},
                        "available": {"type": "boolean", "description": "True when Neo4j answered the cloud findings query."}
                      }
                    },
                    "toxic_hosts": {
                      "type": "object",
                      "description": "Active materialized ToxicCombinationFinding summary.",
                      "required": ["total_findings", "unique_hosts", "by_severity", "available"],
                      "properties": {
                        "total_findings": {"type": "integer", "description": "Total active toxic combination findings."},
                        "unique_hosts": {"type": "integer", "description": "Distinct host_uid values with active toxic findings."},
                        "by_severity": {"type": "object", "description": "Toxic combination counts keyed by severity.", "additionalProperties": {"type": "integer"}},
                        "available": {"type": "boolean", "description": "True when Neo4j answered the toxic host query."}
                      }
                    },
                    "hardcoded_secrets": {
                      "type": "object",
                      "description": "Bounded hardcoded secret candidate count from the content secret side table.",
                      "required": ["candidate_count", "available"],
                      "properties": {
                        "candidate_count": {"type": "integer", "description": "Bounded count of observed hardcoded secret candidates."},
                        "truncated": {"type": "boolean", "description": "True when additional candidates exist beyond the bounded sample cap."},
                        "by_kind": {"type": "object", "description": "Candidate counts keyed by finding_kind.", "additionalProperties": {"type": "integer"}},
                        "by_severity": {"type": "object", "description": "Candidate counts keyed by severity.", "additionalProperties": {"type": "integer"}},
                        "available": {"type": "boolean", "description": "True when the hardcoded secret investigator answered."}
                      }
                    },
                    "collector_readiness": {
                      "type": "object",
                      "description": "Aggregate collector fleet readiness counts without exposing per-instance IDs.",
                      "required": ["total", "live", "zero_observations", "degraded", "disabled", "available"],
                      "properties": {
                        "total": {"type": "integer", "description": "Total registered collector instances."},
                        "live": {"type": "integer", "description": "Enabled collector instances with observations and no unresolved terminal failure."},
                        "zero_observations": {"type": "integer", "description": "Enabled collector instances with no recorded observations yet."},
                        "degraded": {"type": "integer", "description": "Enabled collector instances with an unresolved terminal fetch failure."},
                        "disabled": {"type": "integer", "description": "Disabled or deactivated collector instances."},
                        "available": {"type": "boolean", "description": "True when the status reader answered."}
                      }
                    },
                    "correlation_coverage": {
                      "type": "object",
                      "description": "Observed cross-domain correlation coverage scorecard; metrics are null when denominators or backing stores are absent.",
                      "properties": {
                        "oci_labeled_pct": {"type": "number", "nullable": true, "description": "Percentage of container image identities resolved by exact digest."},
                        "sbom_coverage_pct": {"type": "number", "nullable": true, "description": "Percentage of container images with attached SBOMs."},
                        "k8s_workload_linked_pct": {"type": "number", "nullable": true, "description": "Percentage of KubernetesWorkload nodes linked to images via RUNS_IMAGE."},
                        "iac_owned_pct": {"type": "number", "nullable": true, "description": "Percentage of CloudResource nodes attributed to IaC state or owning repositories."},
                        "dependabot_matched_pct": {"type": "number", "nullable": true, "description": "Percentage of provider security alert reconciliations matched to Eshu impact evidence."},
                        "observed_counts": {"type": "object", "description": "Underlying observed numerators and denominators used to derive coverage percentages.", "additionalProperties": {"type": "integer"}}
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
