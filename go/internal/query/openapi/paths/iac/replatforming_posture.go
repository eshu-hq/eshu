// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

// ReplatformingPosture documents GET /api/v0/replatforming/posture and
// GET /api/v0/replatforming/rogue-resources. openapi.Spec concatenates it into
// the published document; keep it in lockstep with the iac handlers and
// docs/public/reference/http-api.md.
const ReplatformingPosture = `
    "/api/v0/replatforming/posture": {
      "get": {
        "tags": ["iac"],
        "summary": "Summarize IaC coverage and migration readiness",
        "operationId": "getReplatformingPosture",
        "x-scoped-token-support": true,
        "description": "Aggregates CloudResource nodes by provider, account, and resource type and classifies each as IaC-managed when a Terraform state resource APPLIED_AS it, a Kubernetes node, PVC, ingress, gateway route, or external secret is BACKED_BY, EXPOSED_VIA, or READS_REMOTE_SECRET to it, or it carries managed_by crossplane. Adds IaC footprint label counts and static portability tiers for the target cloud. Ephemeral types are excluded from totals unless include_ephemeral=true, and their unmanaged count is always reported as rogue_ephemeral_count. The aggregate is capped at 5000 groups; truncation is named in limitations. Scoped tokens read only CloudResource nodes whose scope_id is granted and IaC nodes whose repo_id or scope_id is granted; a scoped caller with no grants receives an empty posture without a graph read. A graph outage answers 503 with Retry-After and a deadline answers 504; no 5xx body carries backend error text.",
        "parameters": [
          {"name": "target_cloud", "in": "query", "description": "Replatforming target used for portability classification. Any other value returns 400.", "schema": {"type": "string", "enum": ["gcp", "azure", "kubernetes"], "default": "gcp"}},
          {"name": "provider", "in": "query", "description": "Exact provider (CloudResource source_system; empty maps to unknown).", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Exact cloud account id.", "schema": {"type": "string"}},
          {"name": "include_ephemeral", "in": "query", "description": "Include ephemeral runtime resource types (network interfaces, ECS tasks, log groups, images, listener rules). Any value other than true or false returns 400.", "schema": {"type": "string", "enum": ["true", "false"], "default": "false"}}
        ],
        "responses": {
          "200": {
            "description": "Replatforming posture",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "analysis_status": {"type": "string", "enum": ["replatforming_posture"], "description": "Fixed analysis marker emitted by the iac posture handler."},
                    "target_cloud": {"type": "string", "enum": ["gcp", "azure", "kubernetes"], "description": "Normalized target cloud emitted by the iac posture handler."},
                    "include_ephemeral": {"type": "boolean", "description": "Echo of include_ephemeral emitted by the iac posture handler."},
                    "summary": {"type": "object", "description": "Whole-scope IaC coverage summary emitted by the iac posture handler.", "properties": {
                          "total_cloud_resources": {"type": "integer", "minimum": 0, "description": "Counted CloudResource nodes. Emitted by the iac posture handler."},
                          "managed_by_iac": {"type": "integer", "minimum": 0, "description": "Resources with any IaC management evidence. Emitted by the iac posture handler."},
                          "managed_by_terraform": {"type": "integer", "minimum": 0, "description": "Resources with a Terraform APPLIED_AS edge. Emitted by the iac posture handler."},
                          "managed_by_kubernetes": {"type": "integer", "minimum": 0, "description": "Resources with a Kubernetes management edge. Emitted by the iac posture handler."},
                          "managed_by_crossplane": {"type": "integer", "minimum": 0, "description": "Resources marked managed_by crossplane. Emitted by the iac posture handler."},
                          "rogue_actionable_count": {"type": "integer", "minimum": 0, "description": "Unmanaged non-ephemeral resources. Emitted by the iac posture handler."},
                          "rogue_ephemeral_count": {"type": "integer", "minimum": 0, "description": "Unmanaged ephemeral resources (always counted). Emitted by the iac posture handler."},
                          "iac_coverage_percent": {"type": "number", "minimum": 0, "maximum": 100, "description": "managed_by_iac / total_cloud_resources as a percentage with one decimal. Emitted by the iac posture handler."}
                        }},
                    "iac_footprint": {"type": "object", "description": "IaC graph label counts emitted by the iac posture handler.", "properties": {
                          "terraform_state_resources": {"type": "integer", "minimum": 0, "description": "TerraformStateResource nodes. Emitted by the iac posture handler."},
                          "terraform_declared_resources": {"type": "integer", "minimum": 0, "description": "TerraformResource nodes. Emitted by the iac posture handler."},
                          "terraform_modules": {"type": "integer", "minimum": 0, "description": "TerraformModule nodes. Emitted by the iac posture handler."},
                          "terragrunt_configs": {"type": "integer", "minimum": 0, "description": "TerragruntConfig nodes. Emitted by the iac posture handler."},
                          "atlantis_projects": {"type": "integer", "minimum": 0, "description": "AtlantisProject nodes. Emitted by the iac posture handler."},
                          "crossplane_xrds": {"type": "integer", "minimum": 0, "description": "CrossplaneXRD nodes. Emitted by the iac posture handler."},
                          "kubernetes_resources": {"type": "integer", "minimum": 0, "description": "K8sResource nodes. Emitted by the iac posture handler."},
                          "argocd_applications": {"type": "integer", "minimum": 0, "description": "ArgoCDApplication nodes. Emitted by the iac posture handler."},
                          "workloads": {"type": "integer", "minimum": 0, "description": "Workload nodes. Emitted by the iac posture handler."}
                        }},
                    "migration_readiness": {"type": "object", "description": "Per-tier readiness for the target cloud emitted by the iac posture handler.", "properties": {
                          "target_cloud": {"type": "string", "description": "Target cloud the tiers were computed for."},
                          "portable": {"type": "object", "description": "Resources with a near drop-in target equivalent. Emitted by the iac posture handler.", "properties": {
                            "iac_managed": {"type": "integer", "minimum": 0, "description": "IaC-managed resources in this tier."},
                            "rogue": {"type": "integer", "minimum": 0, "description": "Unmanaged resources in this tier."},
                            "total": {"type": "integer", "minimum": 0, "description": "All counted resources in this tier."}
                          }, "required": ["iac_managed", "rogue", "total"]},
                          "managed_equivalent": {"type": "object", "description": "Resources with a managed target service that needs translation. Emitted by the iac posture handler.", "properties": {
                            "iac_managed": {"type": "integer", "minimum": 0, "description": "IaC-managed resources in this tier."},
                            "rogue": {"type": "integer", "minimum": 0, "description": "Unmanaged resources in this tier."},
                            "total": {"type": "integer", "minimum": 0, "description": "All counted resources in this tier."}
                          }, "required": ["iac_managed", "rogue", "total"]},
                          "deep_coupling": {"type": "object", "description": "Resources that need redesign on the target. Emitted by the iac posture handler.", "properties": {
                            "iac_managed": {"type": "integer", "minimum": 0, "description": "IaC-managed resources in this tier."},
                            "rogue": {"type": "integer", "minimum": 0, "description": "Unmanaged resources in this tier."},
                            "total": {"type": "integer", "minimum": 0, "description": "All counted resources in this tier."}
                          }, "required": ["iac_managed", "rogue", "total"]},
                          "codify_first_blockers": {"type": "integer", "minimum": 0, "description": "Count of unmanaged non-ephemeral resources to codify into IaC before migrating."},
                          "codify_first_blocker_types": {"type": "array", "description": "Up to 20 non-ephemeral resource types with unmanaged resources, most unmanaged first, to codify before migrating.", "items": {"type": "object", "description": "One blocker resource type.", "properties": {
                            "provider": {"type": "string", "description": "Provider of the resource type."},
                            "resource_type": {"type": "string", "description": "Resource type."},
                            "rogue_count": {"type": "integer", "minimum": 0, "description": "Unmanaged resources of this type."},
                            "portability_tier": {"type": "string", "description": "Portability tier of the type."},
                            "migration_effort": {"type": "string", "description": "Migration effort of the type."}
                          }}}
                        }},
                    "by_account": {"type": "array", "description": "Per provider/account coverage emitted by the iac posture handler, ordered by provider then account_id.", "items": {"type": "object", "description": "One account row.", "properties": {
                          "provider": {"type": "string", "description": "Provider."},
                          "account_id": {"type": "string", "description": "Account id (empty when unknown)."},
                          "account_name": {"type": "string", "description": "Resolved account display name when observed in AWS Organizations or IAM alias."},
                          "total": {"type": "integer", "minimum": 0, "description": "Counted resources."},
                          "managed_by_iac": {"type": "integer", "minimum": 0, "description": "IaC-managed resources."},
                          "rogue_actionable": {"type": "integer", "minimum": 0, "description": "Unmanaged non-ephemeral resources."},
                          "rogue_ephemeral": {"type": "integer", "minimum": 0, "description": "Unmanaged ephemeral resources."},
                          "iac_coverage_percent": {"type": "number", "minimum": 0, "maximum": 100, "description": "Account coverage percentage."}
                        }}},
                    "by_resource_type": {"type": "array", "description": "Per provider/resource-type rows emitted by the iac posture handler, most unmanaged first.", "items": {"type": "object", "description": "One resource-type row.", "properties": {
                          "provider": {"type": "string", "description": "Provider."},
                          "resource_type": {"type": "string", "description": "Resource type."},
                          "total": {"type": "integer", "minimum": 0, "description": "Counted resources of this type."},
                          "managed_by_iac": {"type": "integer", "minimum": 0, "description": "IaC-managed resources of this type."},
                          "rogue_count": {"type": "integer", "minimum": 0, "description": "Unmanaged resources of this type."},
                          "ephemeral": {"type": "boolean", "description": "True for ephemeral runtime resource types."},
                          "portability_tier": {"type": "string", "enum": ["portable", "managed_equivalent", "deep_coupling"], "description": "Portability tier from portability.Classify for the target cloud."},
                          "target_equivalent": {"type": "string", "description": "Target-cloud equivalent service from portability.Classify."},
                          "migration_effort": {"type": "string", "enum": ["low", "medium", "high"], "description": "Coarse migration effort from portability.Classify."},
                          "migration_notes": {"type": "string", "description": "Migration notes from portability.Classify."}
                        }}},
                    "limitations": {"type": "array", "items": {"type": "string"}, "description": "Known limits of the classification and any truncation, emitted by the iac posture handler."}
                  },
                  "required": ["analysis_status", "target_cloud", "include_ephemeral", "summary", "iac_footprint", "migration_readiness", "by_account", "by_resource_type", "limitations"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/replatforming/rogue-resources": {
      "get": {
        "tags": ["iac"],
        "summary": "List CloudResource nodes without IaC management",
        "operationId": "listReplatformingRogueResources",
        "x-scoped-token-support": true,
        "description": "Returns a bounded page of CloudResource nodes with no Terraform APPLIED_AS edge, no Kubernetes BACKED_BY, EXPOSED_VIA, or READS_REMOTE_SECRET edge, and no managed_by crossplane marker, ordered by account_id, resource_type, name, and uid, with the matching total_count. Ephemeral types are excluded unless include_ephemeral=true. Each item carries the portability classification for target_cloud. Invalid limit, offset, target_cloud, or include_ephemeral values return 400. Scoped tokens read only CloudResource nodes whose scope_id is granted; a scoped caller with no grants receives an empty page without a graph read. A graph outage answers 503 with Retry-After and a deadline answers 504; no 5xx body carries backend error text.",
        "parameters": [
          {"name": "provider", "in": "query", "description": "Exact provider (CloudResource source_system; empty maps to unknown).", "schema": {"type": "string"}},
          {"name": "account_id", "in": "query", "description": "Exact cloud account id.", "schema": {"type": "string"}},
          {"name": "resource_type", "in": "query", "description": "Exact resource type.", "schema": {"type": "string"}},
          {"name": "q", "in": "query", "description": "Case-insensitive substring over name, resource_id, arn, and uid.", "schema": {"type": "string"}},
          {"name": "include_ephemeral", "in": "query", "description": "Include ephemeral runtime resource types (network interfaces, ECS tasks, log groups, images, listener rules). Any value other than true or false returns 400.", "schema": {"type": "string", "enum": ["true", "false"], "default": "false"}},
          {"name": "target_cloud", "in": "query", "description": "Replatforming target used for portability classification. Any other value returns 400.", "schema": {"type": "string", "enum": ["gcp", "azure", "kubernetes"], "default": "gcp"}},
          {"name": "limit", "in": "query", "description": "Page size (1-200, default 50). One lookahead row makes truncation explicit.", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}},
          {"name": "offset", "in": "query", "description": "Zero-based offset (0-10000, default 0).", "schema": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0}}
        ],
        "responses": {
          "200": {
            "description": "Bounded unmanaged CloudResource page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "target_cloud": {"type": "string", "enum": ["gcp", "azure", "kubernetes"], "description": "Normalized target cloud emitted by the iac rogue-resources handler."},
                    "include_ephemeral": {"type": "boolean", "description": "Echo of include_ephemeral emitted by the iac rogue-resources handler."},
                    "resources": {"type": "array", "description": "Unmanaged CloudResource nodes emitted by the iac rogue-resources handler.", "items": {"type": "object", "description": "One unmanaged resource.", "properties": {
                          "uid": {"type": "string", "description": "CloudResource uid."},
                          "name": {"type": "string", "description": "Resource name."},
                          "resource_id": {"type": "string", "description": "Provider resource id."},
                          "resource_type": {"type": "string", "description": "Resource type."},
                          "provider": {"type": "string", "description": "Provider (source_system; unknown when empty)."},
                          "account_id": {"type": "string", "description": "Cloud account id."},
                          "account_name": {"type": "string", "description": "Resolved account display name when observed in AWS Organizations or IAM alias."},
                          "region": {"type": "string", "description": "Region."},
                          "arn": {"type": "string", "description": "ARN when the provider has one."},
                          "ephemeral": {"type": "boolean", "description": "True for ephemeral runtime resource types."},
                          "portability_tier": {"type": "string", "enum": ["portable", "managed_equivalent", "deep_coupling"], "description": "Portability tier from portability.Classify for the target cloud."},
                          "target_equivalent": {"type": "string", "description": "Target-cloud equivalent service from portability.Classify."},
                          "migration_effort": {"type": "string", "enum": ["low", "medium", "high"], "description": "Coarse migration effort from portability.Classify."},
                          "migration_notes": {"type": "string", "description": "Migration notes from portability.Classify."}
                        }}},
                    "count": {"type": "integer", "minimum": 0, "description": "Resources on this page, emitted by the iac rogue-resources handler as len(resources)."},
                    "total_count": {"type": "integer", "minimum": 0, "description": "All unmanaged resources matching the filters, emitted by the iac rogue-resources handler."},
                    "limit": {"type": "integer", "description": "Echo of the page size, emitted by the iac rogue-resources handler."},
                    "offset": {"type": "integer", "minimum": 0, "description": "Echo of the offset, emitted by the iac rogue-resources handler."},
                    "truncated": {"type": "boolean", "description": "True when more resources follow this page, emitted by the iac rogue-resources handler from the lookahead row."},
                    "next_offset": {"type": "integer", "minimum": 0, "description": "Offset of the next page when truncated and within the 10000 offset cap, emitted by the iac rogue-resources handler."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the iac rogue-resources handler."}
                  },
                  "required": ["target_cloud", "include_ephemeral", "resources", "count", "total_count", "limit", "offset", "truncated", "pagination"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
