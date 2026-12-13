// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code //nolint:filelength // ~540 lines of OpenAPI path fragments for core code routes. Each file holds exactly one exported string constant; splitting the Routes literal across files breaks the per-fragment review boundary.

// Routes is the OpenAPI path fragment documenting the `/api/v0/code/*`
// routes. openapi.Spec concatenates it into the published document; keep it in
// lockstep with the handlers and docs/public/reference/http-api.md.
const Routes = `
    "/api/v0/code/search": {
      "post": {
        "tags": ["code"], "summary": "Search code entities",
        "description": "Searches code entities by case-sensitive name. Repository-selected requests use the indexed graph path; when that search returns no rows, fuzzy content fallback ignores case. Global requests use the case-sensitive content entity name index; global substring requests require at least 3 Unicode characters.",
        "operationId": "searchCode",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["query"],
                "properties": {
                  "query": {"type": "string", "description": "Entity name or substring. Exact matching, graph substring matching, and global content substring matching are case-sensitive; repository content fallback fuzzy matching ignores case. Global substring searches require at least 3 Unicode characters."},
                  "repo_id": {"type": "string", "description": "Optional repository selector (canonical ID, name, slug, or path)"},
                  "language": {"type": "string", "description": "Optional language filter"},
                  "limit": {"type": "integer", "description": "Maximum returned page size (default 50, maximum 200)", "default": 50, "minimum": 1, "maximum": 200},
                  "offset": {"type": "integer", "description": "Zero-based start of the page inside the first 200 ranked matches; the effective limit shrinks so offset plus limit stays within 200.", "default": 0, "minimum": 0, "maximum": 199},
                  "exact": {"type": "boolean", "description": "When true, require a complete case-sensitive entity-name match. Exact global searches may be shorter than 3 characters.", "default": false},
                  "search_type": {"type": "string", "description": "Optional search lane selector. \"variable\" serves the variable_lookup capability; any other value serves the default fuzzy_symbol capability, per handleSearch."},
                  "rank_cursor": {"type": "string", "description": "Opt-in walk (#7746, schema RankWalk). \"start\" reads the first 200 rows of the lane a plain request would read (graph first; content when the graph has no rows) and returns the first page; pass rank_walk.next_cursor for the next page. The graph lane keeps its own order; the content lane is ranked by hybrid BM25+vector relevance unless exact=true or no ranker is configured. Needs repo_id and refuses a positive offset (400 rank_cursor_unsupported). A changed lane, window, or ranked order answers 409 rank_cursor_basis_mismatch (schema RankCursorError); restart with \"start\". A malformed cursor answers 400 rank_cursor_invalid."}
                }
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Search results",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/CodeSearchResponse"}
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "409": {"$ref": "#/components/responses/RankCursorConflict"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/code/language-query": {
      "post": {
        "tags": ["code"],
        "summary": "Query entities by language and type",
        "description": "Queries graph-backed or content-backed entities for one language/entity-type pair. Scoped tokens receive only granted repositories; an ungranted repository selector is rejected with 400.",
        "operationId": "queryLanguageEntities",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["language", "entity_type"],
                "properties": {
                  "offset": {"type": "integer", "minimum": 0, "maximum": 199, "default": 0, "description": "Zero-based result offset; pass next_offset from the previous page. A value below 0 or above 199 answers 400. Offset plus limit stays inside the first 200 matches."},
                  "language": {"type": "string", "description": "Language family to query"},
                  "entity_type": {
                    "type": "string",
                    "description": "Entity type to query",
                    "enum": [
                      "repository",
                      "directory",
                      "file",
                      "module",
                      "function",
                      "class",
                      "struct",
                      "enum",
                      "union",
                      "macro",
                      "variable",
                      "annotation",
                      "protocol",
                      "impl_block",
                      "type_alias",
                      "type_annotation",
                      "typedef",
                      "component",
                      "guard",
                      "protocol_implementation",
                      "module_attribute",
                      "terraform_module",
                      "terraform_backend",
                      "terraform_check",
                      "terraform_import",
                      "terraform_lock_provider",
                      "terraform_moved_block",
                      "terraform_removed_block",
                      "terragrunt_config",
                      "terragrunt_dependency",
                      "terragrunt_local",
                      "terragrunt_input",
                      "sql_table",
                      "sql_view",
                      "sql_function",
                      "sql_trigger",
                      "sql_index",
                      "sql_migration",
                      "sql_column"
                    ]
                  },
                  "query": {"type": "string", "description": "Optional name filter"},
                  "repo_id": {"type": "string", "description": "Optional repository selector (canonical ID, name, slug, or path)"},
                  "limit": {"type": "integer", "description": "Max results (default 50, maximum 200)", "default": 50, "minimum": 1, "maximum": 200}
                }
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "200": {
            "description": "Language query results",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/LanguageQueryResponse"}
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },
    "/api/v0/code/relationships": {
      "post": {
        "tags": ["code"],
        "summary": "Get code relationships",
        "description": "Returns incoming and outgoing relationships for an entity. This is where the analyze_code_relationships MCP tool sends its who_modifies, module_deps, variable_scope, find_complexity, find_functions_by_argument, and find_functions_by_decorator query types; it sends the caller's repo_id, target as name, and an optional exact entity_id, and applies no limit; its relationship-story and call-chain query types go to their own routes. A scoped token reads only its granted repositories. An anchor entity outside the grant answers the same 404 as an entity that does not exist, whether it is named by entity_id or by name; a name without repo_id resolves among the granted repositories only. Neighbours whose repository is outside the grant are omitted from outgoing and incoming, as are neighbours the graph cannot attribute to any repository (no repo_id), and the grant is applied before the per-direction row ceiling, so a clipped set holds granted rows only. A transitive CALLS walk never passes through a node outside the grant, so a granted node reachable only through an ungranted one is not returned. A scoped caller with no grant receives the unknown-entity 404 without either backend being read. An ungranted repo_id selector is rejected with 400 before any read.",
        "x-scoped-token-support": true,
        "operationId": "getCodeRelationships",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "anyOf": [
                  {"required": ["entity_id"]},
                  {"required": ["name"]}
                ],
                "properties": {
                  "entity_id": {"type": "string"},
                  "name": {
                    "type": "string",
                    "description": "Optional entity name fragment when entity_id is not available."
                  },
                  "repo_id": {
                    "type": "string",
                    "description": "Optional repository selector that scopes name resolution and the read. A scoped token naming a repository outside its grant is rejected with 400."
                  },
                  "direction": {
                    "type": "string",
                    "enum": ["incoming", "outgoing"],
                    "description": "Optional relationship direction filter."
                  },
                  "relationship_type": {
                    "type": "string",
                    "description": "Optional relationship type filter such as CALLS, IMPORTS, or REFERENCES."
                  },
                  "transitive": {
                    "type": "boolean",
                    "description": "When true, traverse transitive CALLS relationships instead of only one hop."
                  },
                  "max_depth": {
                    "type": "integer",
                    "description": "Maximum traversal depth for transitive CALLS lookups (default 5, max 10).",
                    "default": 5
                  },
                  "limit": {
                    "type": "integer",
                    "description": "Maximum relationships per direction to return (default 50, max 200).",
                    "default": 50,
                    "minimum": 1,
                    "maximum": 200
                  },
                  "offset": {
                    "type": "integer",
                    "description": "Zero-based relationship offset for paging (default 0, max 10000).",
                    "default": 0,
                    "minimum": 0,
                    "maximum": 10000
                  }
                }
              }
            }
          }
        },
        "responses": {
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Entity relationships, or the ambiguous-target variant (status/target_resolution/summary with empty legs) when the name resolves to several candidates",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "status": {"type": "string", "description": "Present only on the ambiguous-target answer (\"ambiguous\"); absent on resolved answers, per AmbiguousRelationshipsResponse."},
                    "target_resolution": {"type": "object", "description": "Present only on the ambiguous-target answer: ambiguity candidates and truncation, per AmbiguousRelationshipsResponse.", "additionalProperties": true},
                    "summary": {"type": "object", "description": "Present only on the ambiguous-target answer: candidate_count and truncated, per AmbiguousRelationshipsResponse.", "additionalProperties": true},
                    "entity_id": {"type": "string", "description": "Anchor entity id resolved by handleRelationships; absent on the ambiguous-target answer."},
                    "name": {"type": "string", "description": "Anchor entity name resolved by handleRelationships."},
                    "labels": {"type": "array", "description": "Anchor entity graph labels reported by handleRelationships.", "items": {"type": "string"}},
                    "file_path": {"type": "string", "description": "Anchor entity repo-relative file path reported by handleRelationships."},
                    "repo_id": {"type": "string", "description": "Anchor entity repository id reported by handleRelationships."},
                    "repo_name": {"type": "string", "description": "Anchor entity repository name reported by handleRelationships."},
                    "language": {"type": "string", "description": "Anchor entity language reported by handleRelationships."},
                    "start_line": {"type": "integer", "description": "Anchor entity start line reported by handleRelationships."},
                    "end_line": {"type": "integer", "description": "Anchor entity end line reported by handleRelationships."},
                    "metadata": {"type": "object", "description": "Anchor entity metadata keyed by metadata field names, per handleRelationships.", "additionalProperties": true},
                    "outgoing": {"type": "array", "description": "Outgoing relationship rows (components.schemas.Relationship) from the anchor, per handleRelationships.", "items": {"$ref": "#/components/schemas/Relationship"}},
                    "incoming": {"type": "array", "description": "Incoming relationship rows (components.schemas.Relationship) to the anchor, per handleRelationships.", "items": {"$ref": "#/components/schemas/Relationship"}},
                    "limit": {"type": "integer", "description": "Effective per-direction page size (default 50, max 200)."},
                    "offset": {"type": "integer", "description": "Zero-based relationship offset echoed by handleRelationships."},
                    "truncated": {"type": "boolean", "description": "True when either outgoing_truncated or incoming_truncated is true."},
                    "outgoing_truncated": {"type": "boolean", "description": "Always present. True when more outgoing neighbours exist past this page or a backend/content ceiling clipped the outgoing leg; false when excluded by direction/type or on the ambiguous-target answer."},
                    "incoming_truncated": {"type": "boolean", "description": "Always present. True when more incoming neighbours exist past this page or a backend/content ceiling clipped the incoming leg; false when excluded by direction/type or on the ambiguous-target answer."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based offset when truncated and within the 10000 offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by relationships.PaginateResponse via pagination.OffsetLowerBound."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"}
        }
      }
    },
    "/api/v0/code/relationships/story": {
      "post": {
        "tags": ["code"],
        "summary": "Get a bounded code relationship story",
        "description": "Resolves one target symbol or entity id, returns ambiguity candidates instead of guessing, and reads direct or bounded transitive relationships with deterministic pagination. Scoped tokens receive only granted repositories, in the relationships, the class-hierarchy enrichment and the ambiguity candidate list alike; an ungranted repository selector is rejected with 400.",
        "operationId": "getCodeRelationshipStory",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "anyOf": [{"required": ["target"]}, {"required": ["entity_id"]}, {"required": ["query_type", "repo_id"], "properties": {"query_type": {"enum": ["overrides"]}}}],
                "properties": {
                  "query_type": {"type": "string", "enum": ["class_hierarchy", "overrides"], "description": "Optional story enrichment mode for class hierarchy or override prompts."},
                  "target": {"type": "string", "description": "Symbol name to resolve when entity_id is omitted."},
                  "name": {"type": "string", "description": "Alias for target."},
                  "entity_id": {"type": "string", "description": "Canonical entity id to anchor the relationship query."},
                  "repo_id": {"type": "string", "description": "Optional repository selector (canonical ID, name, slug, or path) for name resolution."},
                  "cross_repo": {"type": "boolean", "description": "Explicit opt-in for bounded cross-repository traversal. Cross-repo relationship-story requests require repo_id as the anchor repository selector, including exact entity_id requests.", "default": false},
                  "language": {"type": "string", "description": "Optional language filter for name resolution."},
                  "direction": {"type": "string", "enum": ["incoming", "outgoing", "both"], "default": "both"},
                  "relationship_type": {"type": "string", "enum": ["CALLS", "IMPORTS", "REFERENCES", "INHERITS", "OVERRIDES", "TAINT_FLOWS_TO"], "default": "CALLS"},
                  "relationship_types": {"type": "array", "items": {"type": "string", "enum": ["CALLS", "IMPORTS", "REFERENCES", "INHERITS", "OVERRIDES", "TAINT_FLOWS_TO"]}, "description": "Optional additive multi-type filter; supersedes relationship_type and merges each type's bounded results. Not supported with include_transitive, class_hierarchy, or overrides."},
                  "include_transitive": {"type": "boolean", "description": "When true, follows CALLS edges with bounded breadth-first traversal.", "default": false},
                  "max_depth": {"type": "integer", "description": "Maximum transitive CALLS or class hierarchy depth (default 5, max 10).", "default": 5, "maximum": 10},
                  "limit": {"type": "integer", "description": "Maximum relationship rows or ambiguity candidates (default 25, max 200).", "default": 25, "maximum": 200},
                  "offset": {"type": "integer", "description": "Zero-based direct relationship offset.", "default": 0, "maximum": 10000},
                  "min_confidence": {"type": "number", "description": "Optional confidence floor from 0 through 1. Omitted preserves low-confidence and missing-confidence rows; positive values keep only returned rows with numeric confidence at or above the floor.", "minimum": 0, "maximum": 1},
                  "token_budget": {"type": "integer", "description": "Optional cap on the estimated response token cost. Applied after limit; trims rows to fit and reports what was cut with guidance to narrow.", "minimum": 0}
                }
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Relationship story",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "count": {"type": "integer", "description": "Rows returned on this page."},
                    "limit": {"type": "integer", "description": "Page size applied to this request."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "offset": {"type": "integer", "description": "Zero-based offset this page started at."},
                    "next_offset": {"type": ["integer", "null"], "description": "Offset of the next page when more rows exist and that offset is inside the offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "target_resolution": {"type": "object", "description": "How the target symbol resolved (or ambiguity candidates), per getCodeRelationshipStory; keys are resolution field names.", "additionalProperties": true},
                    "scope": {"type": "object", "description": "Resolved story scope keyed by scope field names, per handleRelationshipStory.", "additionalProperties": true},
                    "relationships": {"type": "array", "description": "Direct or transitive relationship rows (components.schemas.Relationship), per handleRelationshipStory.", "items": {"$ref": "#/components/schemas/Relationship"}},
                    "class_hierarchy": {"type": "object", "description": "Class-hierarchy enrichment for class_hierarchy mode, per getCodeRelationshipStory; keys are hierarchy field names.", "additionalProperties": true},
                    "override_story": {"type": "object", "description": "Override story for overrides mode, per getCodeRelationshipStory; keys are override field names.", "additionalProperties": true},
                    "summary": {"type": "object", "description": "Story summary keyed by summary field names, per handleRelationshipStory.", "additionalProperties": true},
                    "coverage": {"type": "object", "additionalProperties": true, "description": "Bounds and missing-edge explanation for the story, per handleRelationshipStory.", "properties": {
                      "missing_edge_reason": {"type": "string", "enum": ["complete", "target_unresolved", "no_relationships_found", "all_below_confidence_floor", "truncated_by_limit", "truncated_by_token_budget"], "description": "Why the result is empty or short, so an agent need not guess. Descriptive only; never changes the answer's truth label."},
                      "truncation_state": {"type": "string", "enum": ["none", "count", "token_budget", "count_and_token_budget"], "description": "Whether and how the result was capped."},
                      "evidence_explanation": {"type": "string", "description": "Bounded human-readable explanation of the missing-edge reason."}
                    }},
                    "source_backend": {"type": "string", "description": "Backend that served the story (content store, graph, or both), per handleRelationshipStory."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"}
        }
      }
    },
    "/api/v0/code/call-chain": {
      "post": {
        "tags": ["code"],
        "summary": "Find transitive call chains",
        "description": "Finds shortest call chains between two functions by following canonical CALLS edges. Scoped tokens receive only chains whose every hop is in a granted repository; an ungranted repository selector is rejected with 400.",
        "operationId": "getCodeCallChain",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "start": {"type": "string", "description": "Exact caller function name when start_entity_id is omitted"},
                  "end": {"type": "string", "description": "Exact callee function name when end_entity_id is omitted"},
                  "start_entity_id": {"type": "string", "description": "Canonical caller entity id. Takes precedence over start when provided."},
                  "end_entity_id": {"type": "string", "description": "Canonical callee entity id. Takes precedence over end when provided."},
                  "repo_id": {"type": "string", "description": "Optional repository selector (canonical ID, name, slug, or path) to scope both endpoints to one repository."},
                  "cross_repo": {"type": "boolean", "description": "Explicit opt-in for bounded cross-repository call-chain traversal.", "default": false},
                  "start_repo_id": {"type": "string", "description": "Optional starting repository selector for cross-repo name resolution or endpoint verification."},
                  "end_repo_id": {"type": "string", "description": "Optional ending repository selector for cross-repo name resolution or endpoint verification."},
                  "max_depth": {"type": "integer", "description": "Maximum traversal depth (default 5, max 10)", "default": 5},
                  "limit": {"type": "integer", "description": "Maximum call chains to return (default 5, max 50)", "default": 5, "minimum": 1, "maximum": 50},
                  "offset": {"type": "integer", "description": "Zero-based result offset for paging (default 0, max 1000)", "default": 0, "minimum": 0, "maximum": 1000}
                }
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Call chain results",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "start": {"type": "string", "description": "Caller function name echoed by handleCallChain."},
                    "end": {"type": "string", "description": "Callee function name echoed by handleCallChain."},
                    "start_entity_id": {"type": "string", "description": "Canonical caller entity id echoed by handleCallChain."},
                    "end_entity_id": {"type": "string", "description": "Canonical callee entity id echoed by handleCallChain."},
                    "repo_id": {"type": "string", "description": "Repository selector echoed by handleCallChain."},
                    "cross_repo": {"type": "boolean", "description": "Whether cross-repository traversal was enabled, per handleCallChain."},
                    "start_repo_id": {"type": "string", "description": "Starting repository selector echoed by handleCallChain."},
                    "end_repo_id": {"type": "string", "description": "Ending repository selector echoed by handleCallChain."},
                    "chains": {
                      "type": "array",
                      "description": "Shortest call chains between the endpoints, per handleCallChain.",
                      "items": {
                        "type": "object",
                        "description": "One call chain: depth plus the entity hop sequence.",
                        "properties": {
                          "depth": {"type": "integer", "description": "Chain depth reported by handleCallChain."},
                          "chain": {
                            "type": "array",
                            "description": "Entity hops of the chain, per handleCallChain. Not an EntityRef: hops carry docstring and method_kind and never carry file_path, start_line, end_line, repo_id, or repo_name.",
                            "items": {
                              "type": "object",
                              "description": "One chain hop: the {id, name, labels, language, docstring, method_kind} projection of chain/cypher.go, plus metadata/semantic_summary only when the hop carries graph metadata, per attachCallChainNodeSemantics.",
                              "properties": {
                                "id": {"type": "string", "description": "Hop entity id projected by chain/cypher.go."},
                                "name": {"type": "string", "description": "Hop entity name projected by chain/cypher.go."},
                                "labels": {"type": "array", "description": "Hop graph labels projected by chain/cypher.go.", "items": {"type": "string"}},
                                "language": {"type": "string", "description": "Hop entity language projected by chain/cypher.go."},
                                "docstring": {"type": "string", "description": "Hop docstring projected by chain/cypher.go."},
                                "method_kind": {"type": "string", "description": "Hop method kind projected by chain/cypher.go."},
                                "metadata": {"type": "object", "description": "Hop parser metadata, present only when GraphResultMetadata is non-empty, per attachCallChainNodeSemantics.", "additionalProperties": true},
                                "semantic_summary": {"type": "string", "description": "Hop semantic summary, present only alongside metadata, per attachCallChainNodeSemantics."}
                              }
                            }
                          }
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of call chains returned in this page."},
                    "limit": {"type": "integer", "description": "Effective page size (default 5, max 50)."},
                    "offset": {"type": "integer", "description": "Zero-based result offset echoed by handleCallChain."},
                    "truncated": {"type": "boolean", "description": "True when more call chains exist past this page."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based offset when truncated and within the 1000 offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by writeCallChainResponse via pagination.OffsetLowerBound."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"}
        }
      }
    },
`
