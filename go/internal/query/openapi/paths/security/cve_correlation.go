// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityCVECorrelationRoutes = `
    "/api/v0/security/cve/{cve_id}/correlation": {
      "get": {
        "tags": ["security"],
        "summary": "Correlate a CVE end-to-end across advisory, code, alerts, containers/SBOMs, cloud findings, and toxic hosts",
        "description": "Performs a bounded parallel Postgres and Neo4j fan-out for a validated CVE identifier (normalized uppercase CVE-YYYY-NNNN+), combining NVD/OSV/KEV/EPSS advisory metadata, supply-chain code impact with hydrated repository names, provider security alerts, container image identities and SBOM attachments, active CloudSecurityFinding nodes (including Inspector2 PACKAGE_VULNERABILITY/<CVE> records), and overlapping ToxicCombinationFinding hosts. Missing cross-domain bridges are surfaced explicitly in missing_bridges and truth.omissions without fabricating unverified links.",
        "operationId": "correlateSecurityCVE",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "cve_id", "in": "path", "required": true, "schema": {"type": "string", "pattern": "^[Cc][Vv][Ee]-[0-9]{4}-[0-9]{4,}$"}, "description": "CVE identifier to correlate (case-insensitive, normalized uppercase)."}
        ],
        "responses": {
          "200": {
            "description": "End-to-end CVE correlation bundle",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["cve_id", "code_impact", "security_alerts", "containers_and_sboms", "cloud_runtime", "blast_radius", "missing_bridges", "summary"],
                  "properties": {
                    "cve_id": {"type": "string", "description": "Normalized uppercase CVE identifier."},
                    "vulnerability": {
                      "type": "object",
                      "description": "Aggregated advisory metadata (NVD/OSV/GHSA/KEV/EPSS) when present.",
                      "additionalProperties": true
                    },
                    "code_impact": {
                      "type": "array",
                      "description": "Supply-chain code impact findings matching the CVE with hydrated repository_name.",
                      "items": {"type": "object", "description": "One code impact finding item.", "additionalProperties": true}
                    },
                    "security_alerts": {
                      "type": "array",
                      "description": "Provider security alert reconciliations matching the CVE.",
                      "items": {"type": "object", "description": "One provider security alert item.", "additionalProperties": true}
                    },
                    "containers_and_sboms": {
                      "type": "object",
                      "description": "Linked container image identities and SBOM/attestation attachments.",
                      "required": ["container_images", "sbom_attachments"],
                      "properties": {
                        "container_images": {"type": "array", "description": "Linked OCI/ECR container images.", "items": {"type": "object", "description": "One container image identity.", "additionalProperties": true}},
                        "sbom_attachments": {"type": "array", "description": "Linked SBOM or attestation attachments.", "items": {"type": "object", "description": "One SBOM attachment.", "additionalProperties": true}}
                      }
                    },
                    "cloud_runtime": {
                      "type": "array",
                      "description": "Active CloudSecurityFinding nodes in Neo4j matching the CVE along with AFFECTS resources.",
                      "items": {"type": "object", "description": "One cloud security finding item.", "additionalProperties": true}
                    },
                    "blast_radius": {
                      "type": "array",
                      "description": "Overlapping ToxicCombinationFinding hosts matching affected cloud resource UIDs.",
                      "items": {"type": "object", "description": "One toxic combination host finding.", "additionalProperties": true}
                    },
                    "missing_bridges": {
                      "type": "array",
                      "description": "Explicitly documented missing correlation bridges.",
                      "items": {
                        "type": "object",
                        "description": "One missing correlation bridge.",
                        "required": ["stage", "code", "detail"],
                        "properties": {
                          "stage": {"type": "string", "description": "Correlation stage where evidence is absent."},
                          "code": {"type": "string", "description": "Machine-readable missing-bridge code."},
                          "detail": {"type": "string", "description": "Human-readable explanation of the absent bridge."}
                        }
                      }
                    },
                    "summary": {
                      "type": "object",
                      "description": "Compact cross-domain rollup counts and code/cloud overlap indicator.",
                      "required": ["code_repos_count", "alerts_count", "container_images_count", "sbom_attachments_count", "cloud_findings_count", "cloud_accounts", "toxic_hosts_count", "correlates_code_and_cloud"],
                      "properties": {
                        "code_repos_count": {"type": "integer", "description": "Distinct affected code repositories."},
                        "alerts_count": {"type": "integer", "description": "Matched provider security alerts."},
                        "container_images_count": {"type": "integer", "description": "Matched container image identities."},
                        "sbom_attachments_count": {"type": "integer", "description": "Matched SBOM/attestation attachments."},
                        "cloud_findings_count": {"type": "integer", "description": "Matched active cloud security findings."},
                        "cloud_accounts": {"type": "array", "description": "Distinct cloud accounts with matched findings.", "items": {"type": "string"}},
                        "toxic_hosts_count": {"type": "integer", "description": "Distinct overlapping toxic combination hosts."},
                        "correlates_code_and_cloud": {"type": "boolean", "description": "True when both code impact and cloud runtime findings matched the CVE."}
                      }
                    },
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
