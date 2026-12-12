// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

// WorkingContext documents GET /api/v0/repositories/{repo_id}/working-context (#12645).
const WorkingContext = `
    "/api/v0/repositories/{repo_id}/working-context": {
      "get": {
        "tags": ["repositories"],
        "summary": "Bounded working context for one repository",
        "description": "Returns a compact, deterministic working context for one repository, always smaller than 10240 bytes in either response form, even for hub repositories with hundreds of related repositories. Related repositories come from the eight repository dependency edges (DEPENDS_ON, USES_MODULE, DEPLOYS_FROM, DISCOVERS_CONFIG_IN, PROVISIONS_DEPENDENCY_FOR, READS_CONFIG_FROM, RUNS_ON, CORRELATES_DEPLOYABLE_UNIT) and Crossplane Claim-to-XRD SATISFIED_BY links. Edges are filed by evidence before type: CORRELATES_DEPLOYABLE_UNIT is always GitOps; an edge with a CI evidence kind (GitHub Actions or Jenkins), a CI source_tool, or a github_actions_/jenkins_ evidence type is CI/CD; otherwise DEPLOYS_FROM, DISCOVERS_CONFIG_IN, and PROVISIONS_DEPENDENCY_FOR are GitOps and DEPENDS_ON, USES_MODULE, and READS_CONFIG_FROM are package and Terraform dependencies; anything else counts in other_relationships_count. Each section reports an exact total before its cap; total_exact is false only when the 2000-repository relationship scan limit fired. risk_tier rules, first match wins: critical when reverse_dependents >= 100, or reverse_dependents >= 25 with gitops_targets >= 25 or platform_consumers >= 10; high when reverse_dependents >= 25, gitops_targets >= 25, platform_consumers >= 10, or reverse_dependents >= 10 across environments >= 5; medium when reverse_dependents >= 5, gitops_targets >= 5, platform_consumers >= 1, or environments >= 3; low otherwise. Scoped tokens see only granted related repositories, in items and in every count; an empty or non-matching grant answers 404. A 503 with Retry-After means the graph backend is temporarily unavailable; 504 means a graph read exceeded its deadline.",
        "operationId": "getRepositoryWorkingContext",
        "x-scoped-token-support": true,
        "parameters": [
          {"$ref": "#/components/parameters/RepoId"},
          {"name": "environment", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional environment filter, resolved through the canonical environment alias contract (production is prod). It narrows only the environments section; the relationship sections, reverse_dependents_count, and risk_signals stay repository-wide."}
        ],
        "responses": {
          "200": {
            "description": "Bounded repository working context",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "repo": {
                      "type": "object",
                      "description": "Compact identity of the anchor repository.",
                      "properties": {
                        "id": {"type": "string", "description": "Canonical repository id."},
                        "name": {"type": "string", "description": "Repository display name."},
                        "repo_slug": {"type": "string", "description": "Repository slug when known."},
                        "remote_url": {"type": "string", "description": "Remote URL when known."}
                      },
                      "required": ["id", "name"]
                    },
                    "filters": {
                      "type": "object",
                      "description": "Validated request filters.",
                      "properties": {
                        "environment": {"type": "string", "description": "Canonical environment the environments section was narrowed to; omitted when no filter was passed."}
                      }
                    },
                    "gitops_controllers": {"type": "object", "description": "GitOps and deployment relationships. Controllers that deploy the repository (incoming edges) rank before the repositories it deploys.", ` + workingContextSectionBody + `},
                    "platform_providers": {"type": "object", "description": "Crossplane links: providers whose XRDs satisfy this repository's claims, then consumers whose claims this repository's XRDs satisfy. total counts repository-role links.", ` + workingContextSectionBody + `},
                    "ci_cd_dependencies": {"type": "object", "description": "CI and workflow dependencies such as reusable workflows, checked-out repositories, and Jenkins shared libraries.", ` + workingContextSectionBody + `},
                    "package_and_tf_deps": {"type": "object", "description": "Package, library, config, and Terraform module dependencies.", ` + workingContextSectionBody + `},
                    "other_relationships_count": {"type": "integer", "description": "Edges no section claims, counted so nothing disappears silently."},
                    "environments": {
                      "type": "object",
                      "description": "Canonical environments the repository's workloads run in or its deployment evidence targets, in name order. Counts from alias spellings of one environment are summed.",
                      "properties": {
                        "total": {"type": "integer", "description": "Environments matched after the optional filter, before the cap."},
                        "cap": {"type": "integer", "description": "Most environments listed."},
                        "truncated": {"type": "boolean", "description": "True when environments exist beyond the listed items."},
                        "items": {
                          "type": "array",
                          "description": "Environments in name order, at most cap.",
                          "items": {
                            "type": "object",
                            "description": "One canonical environment.",
                            "properties": {
                              "name": {"type": "string", "description": "Canonical environment name."},
                              "workload_count": {"type": "integer", "description": "Workloads the repository defines with instances in this environment."},
                              "instance_count": {"type": "integer", "description": "Workload instances in this environment."},
                              "evidence_count": {"type": "integer", "description": "Deployment evidence artifacts targeting this environment, from the repository's own files or from repositories that deploy it."}
                            },
                            "required": ["name", "workload_count", "instance_count", "evidence_count"]
                          }
                        }
                      },
                      "required": ["total", "cap", "truncated", "items"]
                    },
                    "reverse_dependents_count": {"type": "integer", "description": "Exact count of distinct repositories with an incoming dependency edge, the set the context route reports as consumers. Exact even when the relationship scan limit fires."},
                    "reverse_dependents_sample": {
                      "type": "array",
                      "description": "Up to five reverse dependents in name order.",
                      "items": {
                        "type": "object",
                        "description": "One repository handle.",
                        "properties": {
                          "id": {"type": "string", "description": "Canonical repository id."},
                          "name": {"type": "string", "description": "Repository display name."}
                        },
                        "required": ["id", "name"]
                      }
                    },
                    "risk_tier": {"type": "string", "enum": ["low", "medium", "high", "critical"], "description": "Change-impact tier from risk_signals, by the rules in the operation description."},
                    "risk_signals": {
                      "type": "object",
                      "description": "Inputs to risk_tier.",
                      "properties": {
                        "reverse_dependents": {"type": "integer", "description": "reverse_dependents_count."},
                        "gitops_targets": {"type": "integer", "description": "gitops_controllers repositories with an outgoing edge: what this repository deploys or discovers config in."},
                        "platform_consumers": {"type": "integer", "description": "Repositories whose claims this repository's XRDs satisfy."},
                        "environments": {"type": "integer", "description": "Canonical environment count, ignoring the environment filter."}
                      },
                      "required": ["reverse_dependents", "gitops_targets", "platform_consumers", "environments"]
                    },
                    "budget": {
                      "type": "object",
                      "description": "Bounds the response was built under.",
                      "properties": {
                        "max_bytes": {"type": "integer", "description": "Ceiling on the serialized response; every response is strictly smaller."},
                        "relationship_scan_limit": {"type": "integer", "description": "Most distinct related repositories read per direction and per Crossplane role."},
                        "relationship_scan_truncated": {"type": "boolean", "description": "True when a relationship scan hit its limit, making section totals lower bounds."},
                        "byte_budget_trimmed": {"type": "boolean", "description": "True when items were dropped below their section caps to fit max_bytes."},
                        "strings_truncated": {"type": "boolean", "description": "True when a name, id, or label was cut to its byte bound."}
                      },
                      "required": ["max_bytes", "relationship_scan_limit", "relationship_scan_truncated", "byte_budget_trimmed", "strings_truncated"]
                    }
                  },
                  "required": ["repo", "filters", "gitops_controllers", "platform_providers", "ci_cd_dependencies", "package_and_tf_deps", "other_relationships_count", "environments", "reverse_dependents_count", "reverse_dependents_sample", "risk_tier", "risk_signals", "budget"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },
`

// workingContextSectionBody is the shared schema body of the four
// related-repository sections, spliced into WorkingContext.
const workingContextSectionBody = `
                      "properties": {
                        "total": {"type": "integer", "description": "Related repositories the section matched, before the cap."},
                        "total_exact": {"type": "boolean", "description": "False only when the relationship scan limit fired, making total a lower bound."},
                        "cap": {"type": "integer", "description": "Most items listed."},
                        "truncated": {"type": "boolean", "description": "True when related repositories exist beyond the listed items."},
                        "items": {
                          "type": "array",
                          "description": "Related repositories: items with edges both ways first, then the section's named direction, then name and id.",
                          "items": {
                            "type": "object",
                            "description": "One related repository.",
                            "properties": {
                              "id": {"type": "string", "description": "Canonical repository id."},
                              "name": {"type": "string", "description": "Repository display name."},
                              "direction": {"type": "string", "enum": ["outgoing", "incoming", "both"], "description": "Edge direction relative to the anchor repository."},
                              "role": {"type": "string", "enum": ["provider", "consumer"], "description": "Crossplane role, on platform_providers items only."},
                              "relationship_types": {"type": "array", "description": "Distinct relationship types between the two repositories in this section, sorted.", "items": {"type": "string"}},
                              "evidence_types": {"type": "array", "description": "Up to three distinct evidence types, sorted.", "items": {"type": "string"}},
                              "xrd_count": {"type": "integer", "description": "Distinct CrossplaneXRDs in the link, on platform_providers items only."},
                              "claim_count": {"type": "integer", "description": "Distinct claims in the link, on platform_providers items only."}
                            },
                            "required": ["id", "name", "direction", "relationship_types"]
                          }
                        }
                      },
                      "required": ["total", "total_exact", "cap", "truncated", "items"]`
