// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package code

// Compare is the OpenAPI path fragment documenting
// `/api/v0/code/call-chain/compare`. openapi.Spec concatenates it right after
// Routes. The fragment opens with a newline so scripts/verify-openapi.sh sees
// its path line at the start of a line; keep it in lockstep with the handler.
const Compare = `
    "/api/v0/code/call-chain/compare": {
      "post": {
        "tags": ["code"],
        "summary": "Compare distinct call paths",
        "description": "Compares up to K distinct simple call paths between two functions in one repository, shortest first with weakest-edge confidence per path. Bounded breadth-first traversal over anchored one-hop graph reads (depth at most 6, default 4; paths at most 20, default 5). Single-repo v1: repo_id is required and cross_repo is refused. Scoped tokens receive only paths whose every hop is in a granted repository; an ungranted repository selector is rejected with 400.",
        "operationId": "compareCodeCallPaths",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "offset": {"type": "integer", "minimum": 0, "maximum": 1000, "default": 0, "description": "Zero-based result offset; pass next_offset from the previous page. A value below 0 or above 1000 answers 400."},
                  "start": {"type": "string", "description": "Exact caller function name when start_entity_id is omitted"},
                  "end": {"type": "string", "description": "Exact callee function name when end_entity_id is omitted"},
                  "start_entity_id": {"type": "string", "description": "Canonical caller entity id. Takes precedence over start when provided."},
                  "end_entity_id": {"type": "string", "description": "Canonical callee entity id. Takes precedence over end when provided."},
                  "repo_id": {"type": "string", "description": "Required repository selector scoping both entities to one repository."},
                  "cross_repo": {"type": "boolean", "description": "Single-repo v1 refuses cross_repo with 400; scope both entities to repo_id, per handleCompareCodePaths.", "default": false},
                  "max_depth": {"type": "integer", "description": "Maximum path depth (default 4, max 6)", "default": 4},
                  "max_paths": {"type": "integer", "description": "Maximum distinct simple paths (default 5, max 20)", "default": 5},
                  "limit": {"type": "integer", "description": "Maximum distinct simple paths per page (1..20, default 5); standard alias for max_paths.", "default": 5, "minimum": 1, "maximum": 20}
                },
                "required": ["repo_id"]
              }
            }
          }
        },
        "responses": {
          "403": {"$ref": "#/components/responses/Forbidden"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Compared call paths",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "offset": {"type": "integer", "description": "Zero-based offset this page started at."},
                    "next_offset": {"type": ["integer", "null"], "description": "Offset of the next page when more rows exist and that offset is inside the offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "start": {"type": "string", "description": "Caller function name echoed by handleCompareCodePaths."},
                    "end": {"type": "string", "description": "Callee function name echoed by handleCompareCodePaths."},
                    "start_entity_id": {"type": "string", "description": "Canonical caller entity id echoed by handleCompareCodePaths."},
                    "end_entity_id": {"type": "string", "description": "Canonical callee entity id echoed by handleCompareCodePaths."},
                    "repo_id": {"type": "string", "description": "Repository selector echoed by handleCompareCodePaths."},
                    "paths": {
                      "type": "array",
                      "description": "Distinct simple call paths, shortest first with weakest-edge confidence, per handleCompareCodePaths.",
                      "items": {
                        "type": "object",
                        "description": "One compared path: entity nodes, depth, and weakest-edge confidence.",
                        "properties": {
                          "nodes": {
                            "type": "array",
                            "description": "Entity nodes of the path ({id, name} only, not an EntityRef), per handleCompareCodePaths.",
                            "items": {
                              "type": "object",
                              "description": "One compared-path node: entity id and name, per handleCompareCodePaths.",
                              "properties": {
                                "id": {"type": "string", "description": "Path node entity id, per handleCompareCodePaths."},
                                "name": {"type": "string", "description": "Path node entity name, per handleCompareCodePaths."}
                              },
                              "required": ["id", "name"]
                            }
                          },
                          "depth": {"type": "integer", "description": "Path depth reported by handleCompareCodePaths."},
                          "confidence": {"type": "number", "description": "Weakest-edge confidence of the path, per handleCompareCodePaths."}
                        }
                      }
                    },
                    "truncated": {"type": "boolean", "description": "True when the path enumeration stopped early, per handleCompareCodePaths."},
                    "max_depth": {"type": "integer", "description": "Depth bound applied by handleCompareCodePaths."},
                    "max_paths": {"type": "integer", "description": "Path bound applied by handleCompareCodePaths."},
                    "limit": {"type": "integer", "description": "Page size bound applied by handleCompareCodePaths (echoes max_paths)."},
                    "visited": {"type": "integer", "description": "Graph rows visited during the bounded traversal, per handleCompareCodePaths."},
                    "source_backend": {"type": "string", "description": "Backend that served the comparison, per handleCompareCodePaths."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"}
        }
      }
    },
`
