// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

// DeployedInfrastructure documents GET /api/v0/repositories/{repo_id}/deployed-infrastructure (#12222).
const DeployedInfrastructure = `
    "/api/v0/repositories/{repo_id}/deployed-infrastructure": {
      "get": {
        "tags": ["repositories"],
        "summary": "Trace live deployed infrastructure owned by or running code from a repository",
        "description": "Traces live deployed CloudResource, TerraformStateResource, and DNSRecord nodes reachable from one repository across IaC ownership (MATCHES_STATE, TRACKS_STATE, APPLIED_AS, owning_repo_id), runtime container image build provenance (BUILT_FROM, RUNS_IMAGE, AWS_lambda_function_uses_image, USES), workload instance usage (DEFINES, INSTANCE_OF, USES), and DNS routing/zone hops (ROUTES_TO, IN_ZONE, DNSRecord.owning_repo_id). Supports filtering, bounded keyset pagination, scoped-token repository grant enforcement (ungranted or empty-grant callers receive 404, shared-image cross-tenant consumers outside grant are withheld), and response-envelope negotiation. A 503 with Retry-After means the graph backend is temporarily unavailable; 504 means a graph read exceeded its deadline.",
        "operationId": "getRepositoryDeployedInfrastructure",
        "x-scoped-token-support": true,
        "parameters": [
          {"$ref": "#/components/parameters/RepoId"},
          {"name": "provider", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud provider filter (for example aws, gcp, azure)."},
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account identifier filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud region filter."},
          {"name": "resource_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional resource or DNS record type filter (for example aws_lb, A)."},
          {"name": "environment", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional deployment environment filter."},
          {"name": "include_dns", "in": "query", "required": false, "schema": {"type": "boolean", "default": true}, "description": "Whether to include linked DNSRecord nodes via ROUTES_TO, IN_ZONE, or owning_repo_id. Defaults to true."},
          {"name": "include_security_findings", "in": "query", "required": false, "schema": {"type": "boolean", "default": false}, "description": "When true, runs post-pagination batch enrichment attaching active CloudSecurityFinding and ToxicCombinationFinding summaries to each CloudResource on the returned page. Defaults to false (zero extra queries)."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum number of items returned per page."},
          {"name": "cursor", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 4096}, "description": "Opaque keyset pagination cursor returned by next_cursor. Malformed, empty {}, or filter-mismatched cursors return 400."}
        ],
        "responses": {
          "200": {
            "description": "Deployed infrastructure traced from the repository",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "repository_id": {"type": "string", "description": "Canonical repository ID emitted by repository/deployed/infra.Handler."},
                    "repository_name": {"type": "string", "description": "Display name of the repository emitted by repository/deployed/infra.Handler."},
                    "items": {
                      "type": "array",
                      "description": "Bounded ordered slice of live CloudResource, TerraformStateResource, and DNSRecord items emitted by repository/deployed/infra.collectDeployedInfrastructure.",
                      "items": {
                        "type": "object",
                        "description": "One deployed infrastructure item (CloudResource, TerraformStateResource, or DNSRecord) emitted by repository/deployed/infra.collectDeployedInfrastructure.",
                        "additionalProperties": true,
                        "properties": {
                          "kind": {"type": "string", "enum": ["cloud_resource", "terraform_state_resource", "dns_record"], "description": "Item category (cloud_resource, terraform_state_resource, or dns_record)."},
                          "uid": {"type": "string", "description": "Canonical node UID."},
                          "id": {"type": "string", "description": "Canonical identifier aligned with uid."},
                          "name": {"type": "string", "description": "Display name or DNS record name."},
                          "resource_type": {"type": "string", "description": "Cloud resource type, Terraform resource type, or DNS record type."},
                          "provider": {"type": "string", "description": "Normalized cloud or DNS provider."},
                          "account_id": {"type": "string", "description": "Cloud account identifier."},
                          "region": {"type": "string", "description": "Cloud region."},
                          "environment": {"type": "string", "description": "Primary deployment environment."},
                          "environments": {"type": "array", "description": "All distinct deployment environments observed for this resource.", "items": {"type": "string"}},
                          "arn": {"type": "string", "description": "Provider ARN when present."},
                          "resource_id": {"type": "string", "description": "Provider-native resource identifier."},
                          "state": {"type": "string", "description": "Observed runtime state."},
                          "record_name": {"type": "string", "description": "DNS record FQDN when kind is dns_record."},
                          "normalized_record_name": {"type": "string", "description": "Normalized lowercase DNS record name."},
                          "record_type": {"type": "string", "description": "DNS record type (A, AAAA, CNAME, etc.)."},
                          "hosted_zone_id": {"type": "string", "description": "Provider hosted zone identifier."},
                          "hosted_zone_name": {"type": "string", "description": "DNS hosted zone name."},
                          "provenance_hops": {"type": "array", "description": "Ordered provenance edge classifications linking the repository to this resource.", "items": {"type": "string"}},
                          "paths": {"type": "array", "description": "Structured traversal paths supporting provenance_hops.", "items": {"type": "object", "description": "One provenance path hop record.", "additionalProperties": true}},
                          "dns_records": {"type": "array", "description": "Linked DNS record handles referencing this cloud resource via ROUTES_TO or IN_ZONE.", "items": {"type": "object", "description": "One DNS record handle referencing this cloud resource.", "additionalProperties": true}},
                          "security_findings": {
                            "type": "object",
                            "description": "Bounded active CloudSecurityFinding and ToxicCombinationFinding summary attached post-pagination when include_security_findings=true.",
                            "properties": {
                              "total_count": {"type": "integer", "description": "Total active CloudSecurityFinding nodes affecting this cloud resource."},
                              "by_severity": {"type": "object", "description": "Active CloudSecurityFinding counts keyed by severity label.", "additionalProperties": {"type": "integer"}},
                              "top_findings": {"type": "array", "description": "Up to 5 highest-severity active CloudSecurityFinding handles.", "items": {"type": "object", "description": "One bounded CloudSecurityFinding handle.", "additionalProperties": true}},
                              "toxic_combinations_count": {"type": "integer", "description": "Total active ToxicCombinationFinding nodes for this host."},
                              "toxic_combinations": {"type": "array", "description": "Up to 5 highest-risk active ToxicCombinationFinding handles.", "items": {"type": "object", "description": "One bounded ToxicCombinationFinding handle.", "additionalProperties": true}},
                              "truncated": {"type": "boolean", "description": "True when additional findings or toxic combinations exist beyond the per-resource display cap."}
                            }
                          }
                        },
                        "required": ["kind", "uid", "id", "provenance_hops"]
                      }
                    },
                    "summary": {
                      "type": "object",
                      "description": "Counts across all matched deployed infrastructure items before pagination.",
                      "properties": {
                        "total_items": {"type": "integer", "description": "Total matched items across all categories."},
                        "cloud_resource_count": {"type": "integer", "description": "Matched CloudResource count."},
                        "terraform_state_resource_count": {"type": "integer", "description": "Matched TerraformStateResource count."},
                        "dns_record_count": {"type": "integer", "description": "Matched DNSRecord count."},
                        "truncated": {"type": "boolean", "description": "True when more items remain beyond this page or a candidate cap fired."}
                      },
                      "required": ["total_items", "cloud_resource_count", "terraform_state_resource_count", "dns_record_count", "truncated"]
                    },
                    "filters": {"type": "object", "additionalProperties": true, "description": "Effective query filters echoed by repository/deployed/infra.Handler."},
                    "limit": {"type": "integer", "description": "Page size applied to items."},
                    "next_cursor": {"type": "string", "description": "Opaque keyset pagination cursor when truncated due to remaining pages."},
                    "truncated": {"type": "boolean", "description": "True when additional items remain or a per-leg candidate bound fired."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by repository/deployed/infra.Handler."},
                    "partial_reasons": {"type": "array", "description": "Reasons the result set may be incomplete. live_kubernetes_read_failed, observability_read_failed, or incidents_read_failed means only that enrichment section is missing; the graph trace is whole.", "items": {"type": "string"}},
                    "live_kubernetes": {
                      "type": "object",
                      "description": "Bounded live Kubernetes objects the repository deploys, served by the kubernetes_live_objects_current read model over the graph GitOps binding (KubernetesGitOpsApplication DEPLOYS_FROM this repository, plus its SYNCS_RESOURCE workloads) and filtered by the caller's scope grant. The full set is GET /api/v0/kubernetes/resources?repo_id=.",
                      "properties": {
                        "status": {"type": "string", "enum": ["attached", "no_binding", "not_granted", "unavailable", "read_failed"], "description": "attached: the binding resolved and the visible bound objects are listed; no_binding: no GitOps application deploys from the repository; not_granted: a scoped caller has no grants, or no grant on this repository; unavailable: the live read model or graph binder is not wired; read_failed: the binding or lookup failed."},
                        "source": {"type": "string", "description": "Read model the objects come from, kubernetes_live_objects_current."},
                        "objects": {"type": "array", "description": "Live objects in (cluster_id, namespace, kind, name, object_id) order, at most limit.", "items": {"type": "object", "description": "One live Kubernetes object, the same shape GET /api/v0/kubernetes/resources returns.", "additionalProperties": true}},
                        "count": {"type": "integer", "description": "Number of objects returned."},
                        "limit": {"type": "integer", "description": "Object bound for the section."},
                        "truncated": {"type": "boolean", "description": "True when more bound, granted live objects exist than limit."},
                        "binding_truncated": {"type": "boolean", "description": "True when the graph binding hit its object bound, so further bound objects were never looked up."}
                      },
                      "required": ["status", "source", "objects", "count", "limit", "truncated", "binding_truncated"]
                    },
                    "observability": {
                      "type": "object",
                      "description": "Optional bounded observability context bound to the repository (assets.ObservabilityEnricher over observability_assets_current and #12236 observability topology edges), filtered by the caller's scope grant. Page through the full set with GET /api/v0/observability/{dashboards,rules,signals}?repo_id=.",
                      "properties": {
                        "status": {"type": "string", "enum": ["attached", "no_binding", "not_granted", "unavailable", "read_failed"], "description": "Enrichment status emitted as assets.EnrichmentSectionStatus."},
                        "source": {"type": "string", "description": "Read model the assets come from, observability_assets_current."},
                        "dashboards": {"type": "array", "description": "Bound dashboards, at most limit.", "items": {"type": "object", "description": "One observability dashboard row (assets.AssetRow).", "additionalProperties": true}},
                        "alert_rules": {"type": "array", "description": "Bound alert rules and active alerts, at most limit.", "items": {"type": "object", "description": "One observability rule or active alert row (assets.AssetRow).", "additionalProperties": true}},
                        "firing_alert_count": {"type": "integer", "description": "Count of active firing alerts across the returned rules."},
                        "observed_calls": {"type": "array", "description": "Bounded OBSERVED_CALLS edges linked to the repository's workloads.", "items": {"type": "object", "description": "One runtime service call edge (assets.ObservedCall).", "additionalProperties": true}},
                        "count": {"type": "integer", "description": "Total attached items."},
                        "limit": {"type": "integer", "description": "Asset bound for the section."},
                        "truncated": {"type": "boolean", "description": "True when more bound, granted items exist than limit."},
                        "binding_truncated": {"type": "boolean", "description": "True when the graph binding hit its asset bound."}
                      },
                      "required": ["status", "source", "dashboards", "alert_rules", "firing_alert_count", "observed_calls", "count", "limit", "truncated", "binding_truncated"]
                    },
                    "incidents": {
                      "type": "object",
                      "description": "Optional bounded PagerDuty and incident context bound to the repository via PagerDutyService OWNED_BY_REPO Repository (incident.FleetEnricher over pagerduty_entities_current and incidents_current), filtered by the caller's scope grant. On-call responders expose display names and user IDs only.",
                      "properties": {
                        "status": {"type": "string", "enum": ["attached", "no_binding", "not_granted", "unavailable", "read_failed"], "description": "Enrichment status emitted as incident.FleetEnrichmentStatus."},
                        "source": {"type": "string", "description": "Read models the items come from, pagerduty_entities_current,incidents_current."},
                        "services": {"type": "array", "description": "Bound PagerDuty services.", "items": {"type": "object", "description": "One projected PagerDuty service row (incident.FleetPagerDutyServiceRow).", "additionalProperties": true}},
                        "escalation_policies": {"type": "array", "description": "Bound PagerDuty escalation policies.", "items": {"type": "object", "description": "One projected escalation policy row (incident.FleetEscalationPolicyRow).", "additionalProperties": true}},
                        "current_on_calls": {"type": "array", "description": "Bound sanitized on-call schedules (display names and user IDs only).", "items": {"type": "object", "description": "One sanitized on-call schedule row (incident.FleetOnCallScheduleRow).", "additionalProperties": true}},
                        "recent_incidents": {"type": "array", "description": "Recent incidents affecting the bound services or escalation policies.", "items": {"type": "object", "description": "One current-state incident row (incident.FleetIncidentRow).", "additionalProperties": true}},
                        "count": {"type": "integer", "description": "Total attached items."},
                        "limit": {"type": "integer", "description": "Per-list item bound for the section."},
                        "truncated": {"type": "boolean", "description": "True when any bound list exceeded limit."},
                        "binding_truncated": {"type": "boolean", "description": "True when the graph binding hit its entity bound."}
                      },
                      "required": ["status", "source", "services", "escalation_policies", "current_on_calls", "recent_incidents", "count", "limit", "truncated", "binding_truncated"]
                    }
                  },
                  "required": ["repository_id", "items", "summary", "filters", "limit", "truncated", "live_kubernetes"]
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
