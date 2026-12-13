// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

// HostBlastRadius documents POST /api/v0/impact/host-blast-radius.
const HostBlastRadius = `
    "/api/v0/impact/host-blast-radius": {
      "post": {
        "tags": ["impact"],
        "summary": "Investigate bounded blast radius dossier for an EC2 host",
        "description": "Resolves a target CloudResource host by indexed selector priority (uid -> arn -> instance_id -> hostname) and returns a bounded triage dossier (< 256 KiB) spanning separate indexed Cypher queries: ingress_edge, host_posture_and_cves (IMDS, SSM, EOL via go/internal/eol, Advisories, ToxicCombinationFindings), iam_blast_radius, vpc_lateral_reachability, code_and_iac_ownership (authoritative workloads/Terraform state separated from heuristic_tag_candidates), forensic_log_locations (LOGS_TO), and active_security_findings (active CloudSecurityFinding nodes linked via AFFECTS to the host or its attached IAM profile/roles). Any NOT_OBSERVED section is disclosed in truth.omissions. Scoped tokens isolate host admission, filter lateral/ownership peers, and set scoped/withheld_sections. Unknown request body fields answer 400.",
        "operationId": "investigateHostBlastRadius",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "uid": {"type": "string", "description": "Canonical CloudResource host UID (highest selector priority)."},
                  "arn": {"type": "string", "description": "AWS EC2 host ARN."},
                  "instance_id": {"type": "string", "description": "EC2 instance ID (CloudResource.resource_id)."},
                  "hostname": {"type": "string", "description": "Host display name (CloudResource.name)."},
                  "limit": {"type": "integer", "default": 25, "minimum": 1, "maximum": 50, "description": "Per-section bounded item limit (1-50, default 25)."},
                  "offset": {"type": "integer", "default": 0, "minimum": 0, "maximum": 200, "description": "Rows to skip in every dossier section list at once (0-200, default 0); pass pagination.next_args.offset from the previous page."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Host blast radius triage dossier",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["found", "query", "ingress_edge", "host_posture_and_cves", "iam_blast_radius", "vpc_lateral_reachability", "code_and_iac_ownership", "forensic_log_locations", "active_security_findings"],
                  "properties": {
                    "found": {"type": "boolean", "description": "True when the target host resolved within the caller authorization grant."},
                    "query": {"type": "object", "additionalProperties": true, "description": "Validated query selectors, effective limit, and applied offset."},
                    "next_offset": {"type": "integer", "nullable": true, "description": "Offset of the next page (offset plus the rows this page consumed) when pagination.has_more is true; null when the page is complete or the next offset would exceed the documented maximum (200)."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset-mode pagination metadata emitted by pagination.OffsetLowerBound: total_count is a lower bound and next_args.offset continues the page; returned is the longest section page."},
                    "host": {"type": "object", "additionalProperties": true, "description": "Resolved target CloudResource host identity when found."},
                    "scoped": {"type": "boolean", "description": "Present and true for scoped-token callers."},
                    "withheld_sections": {"type": "array", "items": {"type": "string"}, "description": "Static withheld section categories for scoped responses."},
                    "ingress_edge": {"type": "object", "additionalProperties": true, "required": ["status", "public_ip_associated", "indirectly_exposed", "entry_points"], "description": "Section 1: public/indirect exposure and EXPOSED_VIA entry points."},
                    "host_posture_and_cves": {"type": "object", "additionalProperties": true, "required": ["status", "applications", "eol_findings", "advisories", "toxic_combinations"], "description": "Section 2: IMDS config, SSM platform/packages, EOL evaluations, advisories, and linked toxic findings."},
                    "iam_blast_radius": {"type": "object", "additionalProperties": true, "required": ["status", "roles", "assumable_roles", "escalation_targets", "broad_wildcard_grants", "effective_permissions"], "description": "Section 3: instance profile, roles, assumptions, escalation targets, wildcard grants, and CAN_PERFORM edges."},
                    "vpc_lateral_reachability": {"type": "object", "additionalProperties": true, "required": ["status", "lateral_peers", "unrestricted_egress_rules"], "description": "Section 4: CAN_REACH_LATERALLY peers and internet egress security group rules."},
                    "code_and_iac_ownership": {
                      "type": "object",
                      "additionalProperties": true,
                      "required": ["status", "authoritative", "heuristic_tag_candidates", "terraform_hcl_handles", "deployment_pipelines"],
                      "description": "Section 5: authoritative workloads/Terraform state separated from heuristic_tag_candidates, enriched with owning_repo, effective_owner, terraform_hcl_handles, and deployment_pipelines.",
                      "properties": {
                        "status": {"type": "string", "description": "Observation status for Section 5 (observed or NOT_OBSERVED)."},
                        "authoritative": {"type": "object", "additionalProperties": true, "description": "Authoritative workload, repository, and Terraform state ownership links."},
                        "heuristic_tag_candidates": {"type": "array", "description": "Best-effort tag-derived candidate repository matches kept separate from authoritative links.", "items": {"type": "object", "additionalProperties": true, "description": "Candidate repository matched from host tags."}},
                        "owning_repo": {"type": "object", "additionalProperties": true, "description": "Primary owning Repository identity when resolved within caller scope."},
                        "effective_owner": {"type": "string", "description": "Last-match-wins CODEOWNERS team reference for owning_repo."},
                        "terraform_hcl_handles": {"type": "array", "description": "Bounded Terraform HCL file:line handles declaring this host.", "items": {"type": "object", "additionalProperties": true, "description": "Terraform HCL declaration handle with repository, file path, and line numbers."}},
                        "deployment_pipelines": {"type": "array", "description": "Bounded CI/CD deployment pipelines linked to owning_repo.", "items": {"type": "object", "additionalProperties": true, "description": "CI/CD deployment pipeline summary linked to the owning repository."}}
                      }
                    },
                    "forensic_log_locations": {"type": "object", "additionalProperties": true, "required": ["status", "sinks"], "description": "Section 6: resolved LOGS_TO forensic sinks for host, ENI/SG/VPC, and entry points."},
                    "active_security_findings": {"type": "object", "additionalProperties": true, "required": ["status", "findings"], "description": "Section 7: active CloudSecurityFinding nodes linked via AFFECTS to the host or its attached IAM roles/instance profile."}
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
