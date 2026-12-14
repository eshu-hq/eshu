// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infrastructure

// Relationships is the OpenAPI path fragment documenting the
// `/api/v0/relationships/catalog` and `/api/v0/relationships/edges` routes.
// openapi.Spec concatenates it into the published document right after
// Routes; keep it in lockstep with the handlers and
// docs/public/reference/http-api.md.
const Relationships = `
    "/api/v0/relationships/catalog": {
      "post": {
        "tags": ["infrastructure"],
        "summary": "List the typed-edge relationship verb catalog",
        "description": "Returns the fixed catalog of typed-edge relationship verbs across the code-to-cloud graph, each with its layer, a bounded whole-graph edge count, and an evidence/source label. Each verb is counted with its own bounded relationship-type aggregate that the graph backend answers from the relationship-type index; no source-label population scan and no unlabeled-node all-node scan is run. The count is the whole-graph edge population for the verb across all source labels; it may exceed the edge-slice count when a relationship type is written by more than one source label (the edge slice is anchored on the catalog entry's primary source label). A 503 with Retry-After means a transient condition that is safe to retry: the graph backend is unavailable; a 503 without Retry-After means a configuration state, such as no graph backend configured on this API instance. A graph read that exceeds its deadline answers 504. No 5xx body carries backend error text. A graph or reader verdict 503 names capability platform_impact.relationships_catalog in its error envelope.",
        "operationId": "getRelationshipsCatalog",
        "requestBody": {
          "required": false,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "description": "Send an empty object {} for the default bounded page, or set optional limit/offset.",
                "additionalProperties": false,
                "properties": {
                  "limit": {"type": "integer", "default": 100, "minimum": 1, "maximum": 200, "description": "Maximum verb tiles returned in verbs (1-200, default 100)."},
                  "offset": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000, "description": "Zero-based verb tile offset (0-10000, default 0)."}
                }
              }
            }
          }
        },
        "responses": {
          "400": {"$ref": "#/components/responses/BadRequest"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Relationship verb catalog",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "verbs": {
                      "type": "array",
                      "description": "Typed-edge verb catalog entries, emitted by the query relationships-catalog handler as []query.relationshipVerbTile.",
                      "items": {
                        "type": "object",
                        "description": "One typed-edge verb catalog entry. Owner: query relationships-catalog handler (query.relationshipVerbTile).",
                        "properties": {
                          "verb": {"type": "string", "description": "Relationship verb emitted by query.relationshipVerbTile.Verb."},
                          "layer": {"type": "string", "description": "Graph layer of the verb emitted by query.relationshipVerbTile.Layer."},
                          "count": {"type": "integer", "description": "Whole-graph edge population for the verb emitted by query.relationshipVerbTile.Count."},
                          "evidence": {"type": "string", "description": "Evidence/source label for the verb emitted by query.relationshipVerbTile.Evidence."},
                          "detail": {"type": "string", "description": "Verb detail emitted by query.relationshipVerbTile.Detail."},
                          "source_tools": {"type": "object", "additionalProperties": {"type": "integer"}, "description": "Per-source-tool edge breakdown emitted by query.relationshipVerbTile.SourceTools (present only for Tier-2 verbs that stamp source_tool). Keys are the canonical source-tool tokens; values are the per-token edge counts."}
                        },
                        "required": ["verb", "layer", "count", "evidence", "detail"]
                      }
                    },
                    "count": {"type": "integer", "description": "Catalog verbs returned on this page, emitted by the query relationships-catalog handler as len(paged)."},
                    "verb_count": {"type": "integer", "description": "Total catalog verbs across all pages, emitted by the query relationships-catalog handler as len(tiles)."},
                    "total_edges": {"type": "integer", "description": "Whole-graph edge population summed across verbs, emitted by the query relationships-catalog handler."},
                    "layer_count": {"type": "integer", "description": "Distinct layers in the catalog, emitted by the query relationships-catalog handler as len(layers)."},
                    "limit": {"type": "integer", "description": "Applied verb page size limit, emitted by the query relationships-catalog handler."},
                    "offset": {"type": "integer", "description": "Applied zero-based verb tile offset, emitted by the query relationships-catalog handler."},
                    "truncated": {"type": "boolean", "description": "True when more catalog verbs exist past offset + count, emitted by the query relationships-catalog handler."},
                    "next_offset": {"type": "integer", "description": "Zero-based verb offset for the next page when truncated, emitted by the query relationships-catalog handler."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the query relationships-catalog handler."}
                  }
                }
              }
            }
          },
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/relationships/edges": {
      "post": {
        "tags": ["infrastructure"],
        "summary": "List concrete edges for one relationship verb",
        "description": "Returns a bounded slice of concrete typed edges for one catalog verb, each with its source and target endpoints plus evidence. The verb must be one of the catalog verbs (including SATISFIED_BY, READS_REMOTE_STATE, and multi-anchor DEPENDS_ON spanning both Repository and Workload sources); the query is anchored on each verb's indexed source-node label(s), ordered deterministically by source anchor and target key, and always carries a LIMIT, so the index-ordered scan short-circuits at the page boundary and the slice is bounded. Pass the opaque next_cursor from a truncated page as cursor to continue keyset pagination without drops or duplicates; malformed, empty, unknown-field, or filter-mismatched cursors return 400 Bad Request. Scoped tokens receive edges whose source endpoint is attributable to a granted repository/ingestion scope, and whose target endpoint is additionally grant-checked for verbs whose target carries its own tenant attribution (repository-to-repository, workload-family, SATISFIED_BY, and READS_REMOTE_STATE verbs); a scoped caller with no grants receives an empty page without a graph read. A 503 with Retry-After means a transient condition that is safe to retry: the graph backend is unavailable; a 503 without Retry-After means a configuration state, such as no graph backend configured on this API instance. A graph read that exceeds its deadline answers 504. No 5xx body carries backend error text. A graph or reader verdict 503 names capability platform_impact.relationships_catalog in its error envelope.",
        "operationId": "getRelationshipEdges",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["verb"],
                "properties": {
                  "verb": {"type": "string", "description": "A relationship verb from the catalog, e.g. CALLS, IMPORTS, DEPENDS_ON, SATISFIED_BY, READS_REMOTE_STATE, RUNS_ON."},
                  "source_tool": {"type": "string", "description": "Filter edges to one source tool (canonical vocabulary). Only Tier-2 shared verbs (DEPLOYS_FROM, USES_MODULE, and similar) stamp source_tool, so only those relationships are filterable this way. Tier-1 self-labeling tools — e.g. atlantis — attribute by edge TYPE and never carry this stamp, so they never match this filter; query those relationships by verb instead, and use the catalog endpoint's source_tools breakdown to see which tokens actually occur for a verb. See the edge-source-tool-provenance reference for the full per-token tier table.", "enum": ["terraform", "terragrunt", "helm", "kustomize", "argocd", "flux", "crossplane", "ansible", "puppet", "chef", "salt", "jenkins", "github_actions", "docker", "docker_compose", "gcp", "atlantis", "gitlab", "gomod", "npm", "pip", "maven", "composer", "cargo", "aws", "azure", "kubernetes", "oci", "unknown"]},
                  "limit": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200},
                  "cursor": {"type": "string", "description": "Opaque base64url JSON keyset token returned as next_cursor by a preceding truncated page for the same verb and source_tool filter. Empty, malformed, unknown-field, or filter-mismatched tokens return 400 Bad Request."}
                }
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Bounded typed-edge slice for the verb",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "verb": {"type": "string", "description": "Echo of the caller's catalog verb, emitted by the query relationship-edges handler from the resolved catalog entry."},
                    "layer": {"type": "string", "description": "Graph layer of the verb, emitted by the query relationship-edges handler from the resolved catalog entry."},
                    "evidence": {"type": "string", "description": "Evidence/source label of the verb, emitted by the query relationship-edges handler from the resolved catalog entry."},
                    "detail": {"type": "string", "description": "Verb detail, emitted by the query relationship-edges handler from the resolved catalog entry."},
                    "edges": {
                      "type": "array",
                      "description": "Bounded concrete typed edges for the verb, emitted by the query relationship-edges handler as []query.relationshipEdge.",
                      "items": {
                        "type": "object",
                        "description": "One concrete typed edge. Owner: query relationship-edges handler (query.relationshipEdge).",
                        "properties": {
                          "source_id": {"type": "string", "description": "Source endpoint identity emitted by query.relationshipEdge.SourceID."},
                          "source_name": {"type": "string", "description": "Source endpoint name emitted by query.relationshipEdge.SourceName."},
                          "target_id": {"type": "string", "description": "Canonical target endpoint identity emitted by query.relationshipEdge.TargetID. Usually the target's id or uid; for verbs whose target has neither, it is the target's own identity key. IMPORTS targets a Module identified by (name, language) and so reads name@language, e.g. time@go, with an empty suffix (time@) when the language could not be determined."},
                          "target_name": {"type": "string", "description": "Target endpoint name emitted by query.relationshipEdge.TargetName."},
                          "evidence": {"type": "string", "description": "Edge evidence label emitted by query.relationshipEdge.Evidence."},
                          "source_tool": {"type": "string", "description": "Source-tool token stamped by the Tier-2 resolver, emitted by query.relationshipEdge.SourceTool (present only when the edge carries one)."},
                          "source_label": {"type": "string", "description": "First graph label of the source node, emitted by query.relationshipEdge.SourceLabel; falls back to the multi-anchor branch label. Omitted when unknown."},
                          "source_repo_id": {"type": "string", "description": "repo_id of the source node, emitted by query.relationshipEdge.SourceRepoID. Omitted when the node carries none."},
                          "source_file_path": {"type": "string", "description": "relative_path (else path) of the source node, emitted by query.relationshipEdge.SourceFilePath. Omitted when absent or equal to source_name."},
                          "target_label": {"type": "string", "description": "First graph label of the target node, emitted by query.relationshipEdge.TargetLabel. Omitted when unknown."},
                          "target_repo_id": {"type": "string", "description": "repo_id of the target node, emitted by query.relationshipEdge.TargetRepoID. Omitted when the node carries none."},
                          "target_file_path": {"type": "string", "description": "relative_path (else path) of the target node, emitted by query.relationshipEdge.TargetFilePath. Omitted when absent or equal to target_name."}
                        },
                        "required": ["source_id", "source_name", "target_id", "target_name"]
                      }
                    },
                    "count": {"type": "integer", "description": "Number of edges returned on this page, emitted by the query relationship-edges handler as len(edges)."},
                    "truncated": {"type": "boolean", "description": "True when more edges exist past this page, emitted by the query relationship-edges handler from the lookahead row."},
                    "has_more": {"type": "boolean", "description": "True when another page of edges follows this page, matching truncated, emitted by the query relationship-edges handler from the lookahead row."},
                    "next_cursor": {"type": "string", "description": "Opaque base64url JSON keyset cursor for the next page, emitted by the query relationship-edges handler when has_more is true and omitted on terminal or empty pages."},
                    "limit": {"type": "integer", "description": "Echo of the caller's page size, emitted by the query relationship-edges handler from the clamped edges limit."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the query relationship-edges handler."},
                    "source_tool": {"type": "string", "description": "Echo of the caller's source_tool filter, emitted by the query relationship-edges handler (present only when the caller filtered to one source tool)."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
