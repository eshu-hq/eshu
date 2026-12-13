// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

// Complexity is the OpenAPI path fragment documenting `/api/v0/code/complexity`.
// openapi.Spec concatenates it right after Compare. The fragment opens with a
// newline so scripts/verify-openapi.sh sees its path line at the start of a
// line; keep it in lockstep with the handler.
const Complexity = `
    "/api/v0/code/complexity": {
      "post": {
        "tags": ["code"],
        "summary": "Get complexity metrics",
        "description": "Returns relationship-based complexity metrics for an entity or a bounded list of the most complex functions. A repo_id sent with entity_id anchors that lookup to the named repository, so an entity id held by another repository returns 404; omit repo_id to look the entity up wherever it lives. A function_name sent alongside entity_id is not a fallback for that 404: the name answers a stale entity id only when the id lookup was bound to no repository, meaning no repo_id and an unscoped token. A repo_id sent without entity_id or function_name restricts the ranked list to that repository; omit it for a corpus-wide ranking, which also includes functions the graph attributes to no repository. Scoped tokens receive only granted repositories; an ungranted repository selector is rejected with HTTP 400. In list mode each returned row's docstring is clipped at read time; a single-entity lookup (entity_id or function_name) returns one row whose docstring is not clipped.",
        "operationId": "getComplexity",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "offset": {"type": "integer", "minimum": 0, "maximum": 10000, "default": 0, "description": "Zero-based result offset; pass next_offset from the previous page. A value below 0 or above 10000 answers 400."},
                  "entity_id": {"type": "string"},
                  "function_name": {"type": "string"},
                  "repo_id": {"type": "string"},
                  "limit": {"type": "integer", "default": 10, "minimum": 1, "maximum": 100}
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
            "description": "Complexity metrics",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "offset": {"type": "integer", "description": "Zero-based offset this page started at."},
                    "next_offset": {"type": ["integer", "null"], "description": "Offset of the next page when more rows exist and that offset is inside the offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "entity_id": {"type": "string", "description": "Anchor entity id echoed by handleComplexity."},
                    "name": {"type": "string", "description": "Anchor entity name echoed by handleComplexity."},
                    "labels": {"type": "array", "description": "Anchor entity graph labels reported by handleComplexity.", "items": {"type": "string"}},
                    "file_path": {"type": "string", "description": "Anchor entity repo-relative file path reported by handleComplexity."},
                    "repo_id": {"type": "string", "description": "Anchor or list-scope repository id echoed by handleComplexity."},
                    "repo_name": {"type": "string", "description": "Anchor entity repository name reported by handleComplexity."},
                    "language": {"type": "string", "description": "Anchor entity language reported by handleComplexity."},
                    "start_line": {"type": "integer", "description": "Anchor entity start line reported by handleComplexity."},
                    "end_line": {"type": "integer", "description": "Anchor entity end line reported by handleComplexity."},
                    "metadata": {"type": "object", "description": "Anchor entity metadata keyed by metadata field names, per handleComplexity.", "additionalProperties": true},
                    "outgoing_count": {"type": "integer", "description": "Anchor outgoing relationship count reported by handleComplexity."},
                    "incoming_count": {"type": "integer", "description": "Anchor incoming relationship count reported by handleComplexity."},
                    "total_relationships": {"type": "integer", "description": "Anchor total relationship count reported by handleComplexity."},
                    "complexity": {"type": "integer", "description": "Single-entity cyclomatic complexity reported by handleComplexity; present only on single-entity answers."},
                    "result_key": {"type": "string", "description": "Row identity key (\"entity_id\") carried by list and empty answers, per handleComplexity."},
                    "results": {"type": "array", "description": "Most-complex-function rows (list mode). Each row's docstring is clipped at read time to docstring_clip_bytes; a clipped row carries docstring_clipped, docstring_clip_bytes, and docstring_total_bytes.", "items": {"type": "object", "description": "One most-complex-function row (open map). Owner: complexity list handler.", "additionalProperties": true}},
                    "limit": {"type": "integer", "description": "Page bound echoed by handleComplexity."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past the limit, per handleComplexity."},
                    "docstring_clip_bytes": {"type": "integer", "description": "List mode only, always present there: the read-time docstring ceiling in bytes (512) applied to every row of results."},
                    "docstring_clipped_rows": {"type": "integer", "description": "List mode only: number of returned rows whose docstring was clipped; 0 when none."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "409": {"description": "Ambiguous function name; retry with entity_id from error.details.candidates"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
