// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package iac

// TerraformCatalog is the OpenAPI path fragment documenting the
// `/api/v0/terraform/providers` and `/api/v0/terraform/modules` routes
// (#12225). openapi.Spec concatenates it into the published document; keep it
// in lockstep with go/internal/query/terraform/catalog and
// docs/public/reference/http-api/terraform-catalog.md.
const TerraformCatalog = `
    "/api/v0/terraform/providers": {
      "get": {
        "tags": ["terraform"],
        "summary": "List Terraform provider declarations",
        "description": "Lists active-generation Terraform provider declarations projected by terraform_catalog_projection across lockfiles, required_providers blocks, provider blocks, and applied Terraform state bindings. Supports deterministic keyset pagination, version-skew comparison (version_below or major_below) with excluded_from_comparison counts for ranges and unresolved constraints, grouped rollups (provider_source, version, repo), and strict scoped-token repository/scope grant filtering.",
        "operationId": "listTerraformProviders",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "provider_source", "in": "query", "schema": {"type": "string"}, "description": "Optional provider source filter (canonicalized, e.g. hashicorp/aws or registry.terraform.io/hashicorp/aws)."},
          {"name": "repo_id", "in": "query", "schema": {"type": "string"}, "description": "Optional repository ID filter."},
          {"name": "source_kind", "in": "query", "schema": {"type": "string", "enum": ["lockfile", "required_providers", "provider_block", "applied_state"]}, "description": "Optional declaration source kind filter."},
          {"name": "version_below", "in": "query", "schema": {"type": "string"}, "description": "Optional dotted semver upper bound (e.g. 5, 5.10, or 5.42.0). Mutually exclusive with major_below."},
          {"name": "major_below", "in": "query", "schema": {"type": "integer"}, "description": "Optional major version upper bound. Mutually exclusive with version_below."},
          {"name": "group_by", "in": "query", "schema": {"type": "string", "enum": ["none", "provider_source", "version", "repo"], "default": "none"}, "description": "Optional rollup grouping mode."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}, "description": "Maximum items to return (default 50, max 200)."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque keyset pagination cursor from next_cursor."}
        ],
        "responses": {
          "200": {
            "description": "Terraform provider declarations",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Bounded Terraform provider declarations page. Owner: query/terraform/catalog.Handler.listProviders.",
                  "properties": {
                    "providers": {
                      "type": "array",
                      "description": "Ungrouped provider declaration rows (empty when group_by != none).",
                      "items": {
                        "type": "object",
                        "description": "One Terraform provider declaration row. Owner: storage/postgres/terraform/catalog.ProviderDeclarationRow.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope ID owning this declaration."},
                          "generation_id": {"type": "string", "description": "Active scope generation ID that produced this row."},
                          "repo_id": {"type": "string", "description": "Owning repository ID (empty for unowned applied_state scopes)."},
                          "relative_path": {"type": "string", "description": "Repository-relative file path declaring the provider."},
                          "line_number": {"type": "integer", "description": "1-based source line number (0 for applied_state bindings)."},
                          "provider_name": {"type": "string", "description": "Local Terraform provider name (e.g. aws)."},
                          "provider_source": {"type": "string", "description": "Canonical provider source address (e.g. registry.terraform.io/hashicorp/aws)."},
                          "source_kind": {"type": "string", "enum": ["lockfile", "required_providers", "provider_block", "applied_state"], "description": "Origin kind of the provider declaration."},
                          "raw_version": {"type": "string", "description": "Verbatim declared version or constraint string."},
                          "constraints": {"type": "string", "description": "Constraint text from lockfile or required_providers."},
                          "spec_kind": {"type": "string", "enum": ["exact", "partial", "range", "unresolved"], "description": "Normalized semver classification."},
                          "version_major": {"type": ["integer", "null"], "description": "Parsed major version when spec_kind is exact or partial; null otherwise."},
                          "version_minor": {"type": ["integer", "null"], "description": "Parsed minor version when present on exact or partial specs; null otherwise."},
                          "version_patch": {"type": ["integer", "null"], "description": "Parsed patch version when present on exact specs; null otherwise."},
                          "hash_count": {"type": "integer", "description": "Number of lockfile provider hashes recorded (0 for non-lockfile rows)."},
                          "provider_alias": {"type": "string", "description": "Optional provider block or state alias."},
                          "updated_at": {"type": "string", "format": "date-time", "description": "Timestamp when the provider declaration row was last updated."}
                        },
                        "required": ["scope_id", "generation_id", "repo_id", "relative_path", "line_number", "provider_name", "provider_source", "source_kind", "raw_version", "constraints", "spec_kind", "hash_count"]
                      }
                    },
                    "groups": {
                      "type": "array",
                      "description": "Grouped provider rollup rows (empty when group_by == none).",
                      "items": {
                        "type": "object",
                        "description": "One grouped Terraform provider rollup. Owner: storage/postgres/terraform/catalog.ProviderGroupRow.",
                        "properties": {
                          "provider_source": {"type": "string", "description": "Canonical provider source address for this group."},
                          "repo_id": {"type": "string", "description": "Repository ID when grouped by repo."},
                          "raw_version": {"type": "string", "description": "Raw version text when grouped by version."},
                          "spec_kind": {"type": "string", "description": "Semver spec classification when grouped by version."},
                          "version_major": {"type": ["integer", "null"], "description": "Parsed major version when grouped by version."},
                          "version_minor": {"type": ["integer", "null"], "description": "Parsed minor version when grouped by version."},
                          "version_patch": {"type": ["integer", "null"], "description": "Parsed patch version when grouped by version."},
                          "declaration_count": {"type": "integer", "description": "Total active provider declarations in this group."},
                          "repo_count": {"type": "integer", "description": "Distinct active repositories in this group."},
                          "exact_count": {"type": "integer", "description": "Count of exact semver pins in this group."},
                          "source_kinds": {"type": "array", "items": {"type": "string"}, "description": "Distinct declaration source kinds present in this group."},
                          "min_version": {"type": "string", "description": "Lowest parsed semver raw_version in this group."},
                          "max_version": {"type": "string", "description": "Highest parsed semver raw_version in this group."}
                        },
                        "required": ["declaration_count"]
                      }
                    },
                    "group_by": {"type": "string", "enum": ["none", "provider_source", "version", "repo"], "description": "Active grouping mode echoed from the request."},
                    "count": {"type": "integer", "description": "Number of items returned in providers or groups for this page."},
                    "limit": {"type": "integer", "description": "Applied page size limit."},
                    "truncated": {"type": "boolean", "description": "True when additional rows exist beyond this page."},
                    "next_cursor": {"type": "string", "description": "Opaque keyset cursor to request the next page when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query/terraform/catalog.Handler.listProviders."},
                    "filters": {"type": "object", "additionalProperties": true, "description": "Echo of applied query filters after canonicalization."},
                    "excluded_from_comparison": {
                      "type": "object",
                      "description": "Summary of declarations excluded from version_below/major_below comparison.",
                      "properties": {
                        "total": {"type": "integer", "description": "Total excluded declarations across matching active rows."},
                        "by_spec_kind": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Excluded declaration counts keyed by spec_kind."}
                      },
                      "required": ["total", "by_spec_kind"]
                    },
                    "partial_reasons": {"type": "array", "items": {"type": "string"}, "description": "Closed reason strings naming any comparison exclusions."}
                  },
                  "required": ["providers", "groups", "group_by", "count", "limit", "truncated", "pagination", "filters", "excluded_from_comparison", "partial_reasons"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"description": "Terraform provider catalog requires reducer-projected declarations"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/terraform/modules": {
      "get": {
        "tags": ["terraform"],
        "summary": "List Terraform module declarations",
        "description": "Lists active-generation Terraform and Terragrunt module declarations projected by terraform_catalog_projection with normalized source classification (registry, git, local), semver comparison (version_below), consumer counts, grant-filtered internal resolved_repo_id from active USES_MODULE resolved_relationships, grouped rollups (source, source_version, repo), and deterministic keyset pagination.",
        "operationId": "listTerraformModules",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "source", "in": "query", "schema": {"type": "string"}, "description": "Optional module source filter (normalized or raw)."},
          {"name": "source_kind", "in": "query", "schema": {"type": "string", "enum": ["registry", "git", "local"]}, "description": "Optional module source kind filter."},
          {"name": "version_below", "in": "query", "schema": {"type": "string"}, "description": "Optional dotted semver upper bound (e.g. 5, 5.10, or 5.5.0)."},
          {"name": "repo_id", "in": "query", "schema": {"type": "string"}, "description": "Optional consumer repository ID filter."},
          {"name": "group_by", "in": "query", "schema": {"type": "string", "enum": ["none", "source", "source_version", "repo"], "default": "none"}, "description": "Optional rollup grouping mode."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}, "description": "Maximum items to return (default 50, max 200)."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque keyset pagination cursor from next_cursor."}
        ],
        "responses": {
          "200": {
            "description": "Terraform module declarations",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Bounded Terraform module declarations page. Owner: query/terraform/catalog.Handler.listModules.",
                  "properties": {
                    "modules": {
                      "type": "array",
                      "description": "Ungrouped module declaration rows (empty when group_by != none).",
                      "items": {
                        "type": "object",
                        "description": "One Terraform module declaration row. Owner: storage/postgres/terraform/catalog.ModuleDeclarationRow.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope ID owning this declaration."},
                          "generation_id": {"type": "string", "description": "Active scope generation ID that produced this row."},
                          "repo_id": {"type": "string", "description": "Consumer repository ID declaring the module call."},
                          "relative_path": {"type": "string", "description": "Repository-relative file path declaring the module call."},
                          "line_number": {"type": "integer", "description": "1-based source line number of the module declaration."},
                          "module_name": {"type": "string", "description": "Module block name or Terragrunt label."},
                          "source": {"type": "string", "description": "Raw module source string as authored in HCL."},
                          "normalized_source": {"type": "string", "description": "Canonical normalized module source identifier."},
                          "source_kind": {"type": "string", "enum": ["registry", "git", "local"], "description": "Classification of the module source."},
                          "raw_version": {"type": "string", "description": "Declared version constraint or extracted git ?ref= pin."},
                          "spec_kind": {"type": "string", "enum": ["exact", "partial", "range", "unresolved"], "description": "Normalized semver classification."},
                          "version_major": {"type": ["integer", "null"], "description": "Parsed major version when spec_kind is exact or partial; null otherwise."},
                          "version_minor": {"type": ["integer", "null"], "description": "Parsed minor version when present on exact or partial specs; null otherwise."},
                          "version_patch": {"type": ["integer", "null"], "description": "Parsed patch version when present on exact specs; null otherwise."},
                          "resolved_repo_id": {"type": "string", "description": "Grant-filtered internal repository ID resolved from active USES_MODULE relationships."},
                          "consumer_count": {"type": "integer", "description": "Distinct active granted repositories consuming normalized_source."},
                          "updated_at": {"type": "string", "format": "date-time", "description": "Timestamp when the module declaration row was last updated."}
                        },
                        "required": ["scope_id", "generation_id", "repo_id", "relative_path", "line_number", "module_name", "source", "normalized_source", "source_kind", "raw_version", "spec_kind", "consumer_count"]
                      }
                    },
                    "groups": {
                      "type": "array",
                      "description": "Grouped module rollup rows (empty when group_by == none).",
                      "items": {
                        "type": "object",
                        "description": "One grouped Terraform module rollup. Owner: storage/postgres/terraform/catalog.ModuleGroupRow.",
                        "properties": {
                          "normalized_source": {"type": "string", "description": "Canonical normalized module source identifier."},
                          "source_kind": {"type": "string", "description": "Classification of the module source."},
                          "repo_id": {"type": "string", "description": "Consumer repository ID when grouped by repo."},
                          "raw_version": {"type": "string", "description": "Raw version text when grouped by source_version."},
                          "spec_kind": {"type": "string", "description": "Semver spec classification when grouped by source_version."},
                          "version_major": {"type": ["integer", "null"], "description": "Parsed major version when grouped by source_version."},
                          "version_minor": {"type": ["integer", "null"], "description": "Parsed minor version when grouped by source_version."},
                          "version_patch": {"type": ["integer", "null"], "description": "Parsed patch version when grouped by source_version."},
                          "declaration_count": {"type": "integer", "description": "Total active module declarations in this group."},
                          "consumer_count": {"type": "integer", "description": "Distinct active consumer repositories in this group."},
                          "resolved_repo_id": {"type": "string", "description": "Grant-filtered internal repository ID when resolved unambiguously."}
                        },
                        "required": ["declaration_count", "consumer_count"]
                      }
                    },
                    "group_by": {"type": "string", "enum": ["none", "source", "source_version", "repo"], "description": "Active grouping mode echoed from the request."},
                    "count": {"type": "integer", "description": "Number of items returned in modules or groups for this page."},
                    "limit": {"type": "integer", "description": "Applied page size limit."},
                    "truncated": {"type": "boolean", "description": "True when additional rows exist beyond this page."},
                    "next_cursor": {"type": "string", "description": "Opaque keyset cursor to request the next page when truncated is true."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by query/terraform/catalog.Handler.listModules."},
                    "filters": {"type": "object", "additionalProperties": true, "description": "Echo of applied query filters after canonicalization."},
                    "excluded_from_comparison": {
                      "type": "object",
                      "description": "Summary of declarations excluded from version_below comparison.",
                      "properties": {
                        "total": {"type": "integer", "description": "Total excluded declarations across matching active rows."},
                        "by_spec_kind": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Excluded declaration counts keyed by spec_kind."}
                      },
                      "required": ["total", "by_spec_kind"]
                    },
                    "partial_reasons": {"type": "array", "items": {"type": "string"}, "description": "Closed reason strings naming any comparison exclusions or degraded enrichments."}
                  },
                  "required": ["modules", "groups", "group_by", "count", "limit", "truncated", "pagination", "filters", "excluded_from_comparison", "partial_reasons"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "501": {"description": "Terraform module catalog requires reducer-projected declarations"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
