// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

// Owners is the OpenAPI path fragment documenting the
// `/api/v0/codeowners/ownership` route. openapi.Spec concatenates it into the
// published document; keep it in lockstep with the handlers and
// docs/public/reference/http-api.md.
const Owners = `
    "/api/v0/codeowners/ownership": {
      "get": {
        "tags": ["codeowners"],
        "summary": "List CODEOWNERS ownership declarations or bulk repository CODEOWNERS summaries",
        "description": "Bounded read of Phase 3 DECLARES_CODEOWNER graph edges. When repository_id (canonical ID, repository name, or org/repo slug) is supplied, returns that repository's keyset-paged rules plus effective_owner and default_owners resolved by manifest-vs-codeowners precedence: an exact/derived service-catalog manifest wins; otherwise the highest-order_index catch-all ('*' or '/*') CODEOWNERS rule wins over narrower path overrides with all co-owners returned, falling back to the highest-order_index path rule only when no catch-all exists. When repository_id is omitted, returns a bounded cursor-paginated bulk list of repository CODEOWNERS summaries (optionally filtered by repository_ids and/or owner_ref). Scoped tokens fail closed across both modes.",
        "operationId": "listCodeownersOwnership",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "repository_id", "in": "query", "required": false, "schema": {"type": "string"}, "description": "Optional repository selector (canonical ID, repository name, or org/repo slug) for a single-repository rule listing. Omit for bounded bulk reads."},
          {"name": "repository_ids", "in": "query", "required": false, "schema": {"type": "string"}, "description": "Optional comma-separated (or repeated) repository selectors for bounded bulk reads (max 100). Cannot be combined with repository_id."},
          {"name": "owner_ref", "in": "query", "required": false, "schema": {"type": "string"}, "description": "Optional CodeownerTeam ref filter anchored on the CodeownerTeam.ref index for bulk reads. Cannot be combined with repository_id."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50}, "description": "Maximum ownership rows (single-repository mode) or repository summaries (bulk mode) to return. Defaults to 50, capped at 200."},
          {"name": "after_order_index", "in": "query", "schema": {"type": "integer"}, "description": "Single-repository keyset cursor order_index component from a prior next_cursor. Must be sent with after_pattern and after_ref."},
          {"name": "after_pattern", "in": "query", "schema": {"type": "string"}, "description": "Single-repository keyset cursor pattern component from a prior next_cursor. Must be sent with after_order_index and after_ref."},
          {"name": "after_ref", "in": "query", "schema": {"type": "string"}, "description": "Single-repository keyset cursor owner_ref component from a prior next_cursor. Must be sent with after_order_index and after_pattern."},
          {"name": "after_repository_id", "in": "query", "schema": {"type": "string"}, "description": "Bulk-mode keyset cursor repository_id component from a prior next_cursor. Used only when repository_id is omitted."}
        ],
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Bounded codeowners ownership page (single-repository rules or bulk repository summaries)",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Bounded CODEOWNERS ownership page emitted by ListOwnership.",
                  "properties": {
                    "ownership": {
                      "type": "array",
                      "description": "DECLARES_CODEOWNER edges for the repository in single-repository mode, per ListOwnership.",
                      "items": {
                        "type": "object",
                        "description": "One ownership declaration row: pattern, source path, order, and owner.",
                        "properties": {
                          "pattern": {"type": "string", "description": "CODEOWNERS pattern reported by ListOwnership."},
                          "source_path": {"type": "string", "description": "Source path of the CODEOWNERS rule reported by ListOwnership."},
                          "order_index": {"type": "integer", "description": "Rule order index reported by ListOwnership."},
                          "owner_ref": {"type": "string", "description": "Owner reference reported by ListOwnership."}
                        },
                        "required": ["pattern", "source_path", "order_index", "owner_ref"]
                      }
                    },
                    "repository_id": {"type": "string", "description": "Canonical repository ID anchored on in single-repository mode, per ListOwnership."},
                    "repositories": {
                      "type": "array",
                      "description": "Summarized per-repository CODEOWNERS entries in bulk mode, per ListOwnership.",
                      "items": {
                        "type": "object",
                        "description": "One repository's summarized CODEOWNERS defaults and path overrides.",
                        "properties": {
                          "repository_id": {"type": "string", "description": "Canonical repository ID."},
                          "repository_name": {"type": "string", "description": "Repository display name when present."},
                          "default_owners": {"type": "array", "items": {"type": "string"}, "description": "Sorted co-owners from the winning catch-all rule (or fallback path rule when no catch-all exists)."},
                          "path_override_owners": {
                            "type": "array",
                            "description": "Non-catch-all path override rules and their sorted owners.",
                            "items": {
                              "type": "object",
                              "description": "One non-catch-all CODEOWNERS path override rule and its sorted owners.",
                              "properties": {
                                "pattern": {"type": "string", "description": "Path override pattern."},
                                "source_path": {"type": "string", "description": "CODEOWNERS source path."},
                                "order_index": {"type": "integer", "description": "Rule order index."},
                                "owners": {"type": "array", "items": {"type": "string"}, "description": "Sorted owner references declared for this rule."}
                              },
                              "required": ["pattern", "order_index", "owners"]
                            }
                          },
                          "has_codeowners": {"type": "boolean", "description": "True when the repository declares at least one CODEOWNERS rule."},
                          "rule_count": {"type": "integer", "description": "Count of DECLARES_CODEOWNER rows summarized for this repository."}
                        },
                        "required": ["repository_id", "default_owners", "path_override_owners", "has_codeowners", "rule_count"]
                      }
                    },
                    "filters": {
                      "type": "object",
                      "description": "Normalized bulk filters echoed in bulk mode, per ListOwnership.",
                      "properties": {
                        "repository_ids": {"type": "array", "items": {"type": "string"}, "description": "Resolved granted canonical repository IDs."},
                        "owner_ref": {"type": "string", "description": "CodeownerTeam owner ref filter."}
                      }
                    },
                    "count": {"type": "integer", "description": "Rows or repositories on this page counted by listCodeownersOwnership."},
                    "limit": {"type": "integer", "description": "Page bound echoed by listCodeownersOwnership."},
                    "truncated": {"type": "boolean", "description": "True when more declarations or repositories exist past this page, per ListOwnership."},
                    "next_cursor": {
                      "type": "object",
                      "description": "Keyset cursor for the next page, per listCodeownersOwnership; present only when truncated is true.",
                      "properties": {
                        "after_order_index": {"type": "integer", "description": "Single-repository cursor order_index component, per ListOwnership."},
                        "after_pattern": {"type": "string", "description": "Single-repository cursor pattern component, per ListOwnership."},
                        "after_ref": {"type": "string", "description": "Single-repository cursor owner_ref component, per ListOwnership."},
                        "after_repository_id": {"type": "string", "description": "Bulk-mode cursor repository_id component, per ListOwnership."}
                      }
                    },
                    "effective_owner": {
                      "type": "object",
                      "description": "Primary owner resolved by manifest-vs-codeowners precedence in single-repository mode, per ListOwnership. Empty ({}) when nothing resolves, per the omitempty fields of EffectiveRepositoryOwner.",
                      "properties": {
                        "owner_ref": {"type": "string", "description": "Resolved deterministic first owner reference, per ListOwnership."},
                        "source": {"type": "string", "enum": ["service_catalog", "codeowners"], "description": "Which declaration won precedence, per ListOwnership."}
                      }
                    },
                    "default_owners": {
                      "type": "array",
                      "items": {"type": "string"},
                      "description": "All sorted, deduplicated co-owners from the winning manifest or CODEOWNERS default rule in single-repository mode, per ListOwnership."
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by ListOwnership."}
                  },
                  "required": ["count", "limit", "truncated"]
                }
              }
            }
          },
          "400": {"description": "Invalid limit, partial or mismatched keyset cursor, >100 repository_ids, or conflicting single-repository and bulk parameters"},
          "404": {"description": "Non-canonical repository_id selector did not match any indexed repository (unscoped callers)"},
          "409": {"description": "Repository selector matched multiple indexed repositories"},
          "500": {"description": "Codeowners ownership graph read failed, selector lookup failed, or resolving the effective repository owner failed"},
          "501": {"description": "Capability unsupported for the active query profile"},
          "503": {"description": "Authoritative graph backend unavailable"}
        }
      }
    },`
