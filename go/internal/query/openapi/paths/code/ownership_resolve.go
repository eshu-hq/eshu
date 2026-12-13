// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

// OwnershipResolve is the OpenAPI path fragment documenting
// POST /api/v0/ownership/resolve (issue #12463).
const OwnershipResolve = `
    "/api/v0/ownership/resolve": {
      "post": {
        "tags": ["codeowners"],
        "summary": "Batch resolve cloud resources and repository selectors to owning repositories and CODEOWNERS",
        "description": "Resolves 1 to 100 cloud resource selectors (ARNs, CloudResource or OciRegistryRepository UIDs, resource IDs, names) or repository selectors (canonical IDs, names, or org/repo slugs) to their owning Git repositories and CODEOWNERS defaults/overrides in one bounded batch call. The optional limit and offset window the resources array: the full array is validated first, then only resources[offset:offset+limit] is resolved and returned in input order, and pagination reports the window with next_args.offset to continue. Strictly prefers exact provenance (Terraform state match/backend, owning_repo_id, BUILT_FROM, exact service catalog, direct repository selector) over derived provenance (DERIVED_OWNED_BY and derived service catalog), fails closed as ambiguous with sorted bounded candidates on ties, and enforces scoped repository grants without cross-tenant existence oracles.",
        "operationId": "resolveResourceOwners",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "description": "Bounded batch of 1 to 100 resource or repository selectors to resolve in input order.",
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "description": "Batch ownership resolution request body.",
                "additionalProperties": false,
                "properties": {
                  "resources": {
                    "type": "array",
                    "description": "1 to 100 non-empty resource or repository selectors resolved in input order.",
                    "minItems": 1,
                    "maxItems": 100,
                    "items": {
                      "type": "string",
                      "description": "One non-empty cloud resource or repository selector."
                    }
                  },
                  "limit": {
                    "type": "integer",
                    "description": "Page size over the resources array: how many selectors to resolve and return starting at offset.",
                    "minimum": 1,
                    "maximum": 100,
                    "default": 100
                  },
                  "offset": {
                    "type": "integer",
                    "description": "Zero-based index into the resources array where the page starts. An offset at or past the array length returns an empty exact page.",
                    "minimum": 0,
                    "default": 0
                  }
                },
                "required": ["resources"]
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Deterministic per-selector ownership resolution results in input order",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Batch resource ownership resolution response emitted by Resolve.",
                  "properties": {
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "results": {
                      "type": "array",
                      "description": "Per-selector ownership resolution results for the requested page of the resources array, in input order.",
                      "items": {
                        "type": "object",
                        "description": "One selector's resolved, ambiguous, or unresolved ownership outcome.",
                        "properties": {
                          "selector": {"type": "string", "description": "Original resource selector echoed from the request."},
                          "status": {"type": "string", "enum": ["resolved", "ambiguous", "unresolved"], "description": "Resolution verdict for this selector."},
                          "match_basis": {"type": "string", "description": "Winning provenance tier or derived match basis when resolved or ambiguous."},
                          "confidence": {"type": "string", "enum": ["exact", "derived"], "description": "Confidence tier of the winning provenance claim."},
                          "reason": {"type": "string", "description": "Closed diagnostic reason code when status is ambiguous or unresolved."},
                          "evidence_kinds": {
                            "type": "array",
                            "description": "Sorted derived evidence kind markers preserved from DERIVED_OWNED_BY edges.",
                            "items": {"type": "string", "description": "One derived evidence kind marker."}
                          },
                          "resource": {
                            "type": "object",
                            "description": "Matched CloudResource or OciRegistryRepository metadata (omitted for ungranted resources).",
                            "properties": {
                              "uid": {"type": "string", "description": "Canonical graph node UID."},
                              "label": {"type": "string", "description": "Matched graph label (CloudResource or OciRegistryRepository)."},
                              "resource_type": {"type": "string", "description": "Cloud resource type when present."},
                              "name": {"type": "string", "description": "Cloud resource display name when present."},
                              "arn": {"type": "string", "description": "AWS ARN when present."},
                              "resource_id": {"type": "string", "description": "Cloud provider resource identifier when present."},
                              "account_id": {"type": "string", "description": "Cloud account identifier when present."},
                              "region": {"type": "string", "description": "Cloud region when present."}
                            },
                            "required": ["uid", "label"]
                          },
                          "repository_id": {"type": "string", "description": "Canonical owning Repository ID when status is resolved."},
                          "repo_slug": {"type": "string", "description": "Owning repository org/repo slug when available."},
                          "repository_name": {"type": "string", "description": "Owning repository display name when available."},
                          "default_codeowners": {
                            "type": "array",
                            "description": "Sorted co-owners from the winning catch-all CODEOWNERS rule (falling back only when no catch-all exists).",
                            "items": {"type": "string", "description": "One CODEOWNERS owner reference."}
                          },
                          "path_override_owners": {
                            "type": "array",
                            "description": "Non-catch-all CODEOWNERS path override rules and their sorted owners.",
                            "items": {
                              "type": "object",
                              "description": "One non-catch-all CODEOWNERS path override rule and its sorted owners.",
                              "properties": {
                                "pattern": {"type": "string", "description": "Path override pattern."},
                                "source_path": {"type": "string", "description": "CODEOWNERS source path."},
                                "order_index": {"type": "integer", "description": "Rule order index."},
                                "owners": {
                                  "type": "array",
                                  "description": "Sorted owner references declared on this rule.",
                                  "items": {"type": "string", "description": "One owner reference."}
                                }
                              },
                              "required": ["pattern", "order_index", "owners"]
                            }
                          },
                          "has_codeowners": {"type": "boolean", "description": "True when the resolved repository declares at least one CODEOWNERS rule."},
                          "codeowners_truncated": {"type": "boolean", "description": "True when CODEOWNERS edge hydration hit the batch overflow ceiling for this repository."},
                          "effective_owner": {
                            "type": "object",
                            "description": "Primary effective owner resolved by service-catalog-over-CODEOWNERS precedence.",
                            "properties": {
                              "owner_ref": {"type": "string", "description": "Deterministic first owner reference."},
                              "source": {"type": "string", "enum": ["service_catalog", "codeowners"], "description": "Winning declaration source."}
                            }
                          },
                          "candidates": {
                            "type": "array",
                            "description": "Bounded sorted candidates (at most 10) surfaced when status is ambiguous.",
                            "items": {
                              "type": "object",
                              "description": "One competing candidate at the winning precedence tier.",
                              "properties": {
                                "repository_id": {"type": "string", "description": "Competing canonical repository ID."},
                                "repo_slug": {"type": "string", "description": "Competing repository org/repo slug."},
                                "repository_name": {"type": "string", "description": "Competing repository display name."},
                                "match_basis": {"type": "string", "description": "Competing provenance match basis."},
                                "confidence": {"type": "string", "enum": ["exact", "derived"], "description": "Competing confidence tier."},
                                "evidence_kinds": {
                                  "type": "array",
                                  "description": "Sorted derived evidence kind markers on the competing edge.",
                                  "items": {"type": "string", "description": "One derived evidence kind marker."}
                                },
                                "resource": {
                                  "type": "object",
                                  "description": "Matched cloud resource metadata associated with this candidate.",
                                  "properties": {
                                    "uid": {"type": "string", "description": "Canonical graph node UID."},
                                    "label": {"type": "string", "description": "Matched graph label."},
                                    "resource_type": {"type": "string", "description": "Cloud resource type when present."},
                                    "name": {"type": "string", "description": "Cloud resource display name when present."},
                                    "arn": {"type": "string", "description": "AWS ARN when present."},
                                    "resource_id": {"type": "string", "description": "Cloud provider resource identifier when present."},
                                    "account_id": {"type": "string", "description": "Cloud account identifier when present."},
                                    "region": {"type": "string", "description": "Cloud region when present."}
                                  },
                                  "required": ["uid", "label"]
                                }
                              }
                            }
                          },
                          "candidates_truncated": {"type": "boolean", "description": "True when more than 10 competing candidates matched at the winning tier."}
                        },
                        "required": ["selector", "status", "default_codeowners", "path_override_owners", "has_codeowners"]
                      }
                    },
                    "count": {"type": "integer", "description": "Selectors resolved in this page (equals pagination.returned)."},
                    "resolved_count": {"type": "integer", "description": "Count of selectors with status resolved in this page."},
                    "ambiguous_count": {"type": "integer", "description": "Count of selectors with status ambiguous in this page."},
                    "unresolved_count": {"type": "integer", "description": "Count of selectors with status unresolved in this page."}
                  },
                  "required": ["results", "count", "resolved_count", "ambiguous_count", "unresolved_count"]
                }
              }
            }
          },
          "400": {"description": "Invalid JSON, unknown field, fewer than 1 or more than 100 selectors, empty/blank selector, limit outside 1..100, or negative offset"},
          "500": {"description": "Resource ownership resolution backend query failed"},
          "501": {"description": "Capability unsupported for the active query profile"},
          "503": {"description": "Authoritative graph backend unavailable"}
        }
      }
    },`
