// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package search

// Content is the OpenAPI path fragment documenting the `/api/v0/content/*`
// routes. openapi.Spec concatenates it into the published document; keep it in
// lockstep with the handlers and docs/public/reference/http-api.md.
const Content = `
    "/api/v0/content/files/read": {
      "post": {
        "tags": ["content"],
        "summary": "Read file content",
        "description": "Reads bounded file content from the content store. Large files are windowed at max_bytes (default 65,536 bytes, max 1,048,576 bytes) on UTF-8 rune boundaries; pass next_byte_offset as byte_offset while truncated is true.",
        "operationId": "readFile",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["repo_id", "relative_path"],
                "properties": {
                  "repo_id": {"type": "string"},
                  "relative_path": {"type": "string"},
                  "byte_offset": {"type": "integer", "minimum": 0, "default": 0, "description": "Zero-based byte offset for resuming a truncated file read."},
                  "max_bytes": {"type": "integer", "minimum": 1, "maximum": 1048576, "default": 65536, "description": "Maximum bytes to return per request (default 65536, max 1048576)."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "File content",
            "content": {
              "application/json": {
                "schema": {
                  "allOf": [
                    {"$ref": "#/components/schemas/FileContent"},
                    {
                      "type": "object",
                      "properties": {
                        "total_bytes": {"type": "integer", "description": "Total file content byte length when windowed or truncated."},
                        "byte_offset": {"type": "integer", "description": "Byte offset of this window when windowed or truncated."},
                        "max_bytes": {"type": "integer", "description": "Applied max_bytes window ceiling when windowed or truncated."},
                        "truncated": {"type": "boolean", "description": "True when more bytes remain past this window."},
                        "next_byte_offset": {"type": "integer", "description": "Next byte_offset to request when truncated is true."},
                        "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Byte-window pagination metadata present when windowed or truncated."}
                      }
                    }
                  ]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/files/lines": {
      "post": {
        "tags": ["content"],
        "summary": "Read file lines",
        "description": "Reads a bounded line range from a file (at most 500 lines per request). Requests spanning more than 500 lines or open-ended ranges are clamped with truncated=true and next_start_line when additional lines exist.",
        "operationId": "readFileLines",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["repo_id", "relative_path", "start_line", "end_line"],
                "properties": {
                  "repo_id": {"type": "string"},
                  "relative_path": {"type": "string"},
                  "start_line": {"type": "integer"},
                  "end_line": {"type": "integer"}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "File lines",
            "content": {
              "application/json": {
                "schema": {
                  "allOf": [
                    {"$ref": "#/components/schemas/FileContent"},
                    {
                      "type": "object",
                      "properties": {
                        "truncated": {"type": "boolean", "description": "True when the requested line span exceeded 500 lines and more lines remain."},
                        "next_start_line": {"type": "integer", "description": "1-based start_line to pass on the follow-up request when truncated is true."}
                      }
                    }
                  ]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/entities/read": {
      "post": {
        "tags": ["content"],
        "summary": "Read entity content",
        "description": "Reads entity source code from the content store. Oversized source_cache values are capped at 65,536 bytes on a UTF-8 boundary with source_truncated=true.",
        "operationId": "readEntity",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["entity_id"],
                "properties": {
                  "entity_id": {"type": "string"}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Entity content",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/EntityContent"}
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/files/search": {
      "post": {
        "tags": ["content"],
        "summary": "Search file content",
        "description": "Searches file content by pattern. Supports group_by=\"repo_id\" (prefiltering matching repositories ordered by match_count DESC, repo_id ASC and omitting results; requires a trigram when unscoped) and order=\"unordered\" (bounded trigram-first fast path with unspecified order and no cursor resume). A search with no repository filter runs inside a work budget (ESHU_CONTENT_SEARCH_BUDGET_MS, default 2000 ms): when the budget ends before the page is proven complete the answer is still HTTP 200, with truncated true, a partial object (reason, rows_scanned_in_order, rows_matched, cursor, budget_ms, elapsed_ms, overrun_ms, progressed, hint) and truth level partial. The returned rows are an ordered prefix of the exact answer; resume with the cursor request field and offset max(0, offset - rows_matched) while progressed is true, or add repo_id to scope the search. A partial with progressed false scanned nothing inside the budget: resuming repeats the same request, so scope with repo_id, raise budget_ms for the next unscoped request (100..10000), or stop, and bound any resume loop. Search rows carry match_snippet (a bounded excerpt around the first match) and match_line (the 1-based line, exact or absent) when derivation or enrichment succeeds; either field is absent when its derivation does not apply; use get_file_lines for wider context.",
        "operationId": "searchFiles",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "anyOf": [
                  {"required": ["query"]},
                  {"required": ["pattern"]}
                ],
                "properties": {
                  "repo_id": {"type": "string"},
                  "repo_ids": {
                    "type": "array",
                    "items": {"type": "string"},
                    "description": "Optional repository selector list. Explicit multi-repo search is executed as one bounded PostgreSQL query."
                  },
                  "query": {"type": "string", "description": "Case-insensitive substring to find in file content. Matched literally: %, _, and \\ are ordinary characters, not wildcards or regular expression syntax."},
                  "pattern": {
                    "type": "string",
                    "description": "Alias for query used by MCP content-search tools. Case-insensitive substring to find in file content. Matched literally: %, _, and \\ are ordinary characters, not wildcards or regular expression syntax."
                  },
                  "limit": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200},
                  "offset": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000},
                  "budget_ms": {"type": "integer", "minimum": 100, "maximum": 10000, "description": "Optional per-request work budget in milliseconds for searches with no repository filter. Omitted uses ESHU_CONTENT_SEARCH_BUDGET_MS. Refused (400) when the search is scoped."},
                  "cursor": {
                    "type": "object",
                    "additionalProperties": false,
                    "description": "Resumes a search with no repository filter strictly after this key. Use the cursor of a previous partial result. Refused (400) on any search that has a repository filter, and refused (400) when it carries start_line or entity_id: that is an entity search cursor, and the file search resumes from repo_id and relative_path only.",
                    "properties": {
                      "repo_id": {"type": "string"},
                      "relative_path": {"type": "string"}
                    }
                  },
                  "rank_cursor": {"type": "string", "description": "Not supported on file search: any value answers 400 rank_cursor_unsupported (reason file_search). The relevance walk (#7746) is on POST /api/v0/content/entities/search and POST /api/v0/code/search."},
                  "group_by": {
                    "type": "string",
                    "enum": ["repo_id"],
                    "description": "Optional aggregation mode. \"repo_id\" returns matching file counts aggregated per repository ordered by match_count DESC, repo_id ASC and omits results. Refused (400) with cursor, order=\"unordered\", or rank_cursor, and refused (400) on unscoped queries without a 3-character alphanumeric trigram."
                  },
                  "order": {
                    "type": "string",
                    "enum": ["ordered", "unordered"],
                    "default": "ordered",
                    "description": "Result ordering mode. \"ordered\" (default) returns deterministic key-ordered results with cursor resume. \"unordered\" uses a bounded trigram-first fast path with unspecified order and no cursor resume; refused (400) with cursor, offset > 0, or group_by=\"repo_id\"."
                  },
                  "include_lockfiles": {"type": "boolean", "default": false, "description": "Unscoped group_by and order=\"unordered\" searches (and grouped scoped searches) exclude lockfiles and files over 262144 bytes by default through a source-only partial index, disclosed in truth.omissions (#12975). True searches them through the full index. Explicit false is accepted on every shape as the default; on shapes that do not exclude lockfiles (scoped and unscoped ordered searches, and non-trigram order=\"unordered\" fallbacks) it is a no-op and no truth.omissions entry is emitted."},
                  "language": {"type": "string", "description": "Optional exact stored-language filter for unscoped and grouped file search. Refused (400) on other scoped shapes."},
                  "path_prefix": {"type": "string", "description": "Optional relative_path prefix filter for unscoped and grouped file search. Refused (400) on other scoped shapes."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Search results",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "next_offset": {"type": ["integer", "null"], "description": "Offset of the next page when more rows exist and that offset is inside the offset bound; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata"},
                    "results": {"type": "array", "items": {"$ref": "#/components/schemas/FileContent"}, "description": "File rows in the page, an ordered prefix of the exact answer on a partial page. Omitted when group_by=\"repo_id\". Owner: contentread.contentSearchResponse."},
                    "group_by": {"type": "string", "enum": ["repo_id"], "description": "Aggregation mode echoed when group_by was set on the request. Owner: contentread.groupedContentSearchResponse."},
                    "groups": {
                      "type": "array",
                      "description": "Matching repository buckets ordered by match_count descending then repo_id ascending when group_by=\"repo_id\". Owner: contentread.groupedContentSearchResponse.",
                      "items": {
                        "type": "object",
                        "description": "Repository match-count bucket returned when group_by=\"repo_id\". Owner: querycontract.RepoContentMatchGroup.",
                        "properties": {
                          "repo_id": {"type": "string", "description": "Canonical repository ID for this matching bucket. Owner: querycontract.RepoContentMatchGroup."},
                          "repo_name": {"type": "string", "description": "Human-readable repository name enriched best-effort from ingestion_scopes. Owner: querycontract.RepoContentMatchGroup."},
                          "match_count": {"type": "integer", "description": "Number of matching files inside the repository. Owner: querycontract.RepoContentMatchGroup."}
                        }
                      }
                    },
                    "order": {"type": "string", "enum": ["ordered", "unordered"], "description": "Ordering mode echoed when non-default (\"unordered\") on the unscoped unordered fast path, or \"ordered\" when unordered was requested on a scoped/ordered path. Owner: contentread.contentSearchResponse."},
                    "count": {"type": "integer", "description": "Matching rows found for the request before offset is applied. Owner: contentread.contentSearchResponse."},
                    "limit": {"type": "integer", "description": "Page size the search ran under. Owner: contentread.contentSearchResponse."},
                    "offset": {"type": "integer", "description": "Rows skipped, from the request offset. Owner: contentread.contentSearchResponse."},
                    "truncated": {"type": "boolean", "description": "True when another matching row follows the page, and always true when partial is present."},
                    "documents_not_searched": {"type": "integer", "description": "Documents no completed statement read on a search with no repository filter: the rows strictly after the resume cursor on a partial page, 0 on an exact page (including exact unscoped group_by=\"repo_id\" and exhausted order=\"unordered\"). -1 means the remaining document count is unknown, never zero (cancelled count statement, timeout on grouped/unordered, or early stop at limit+1 on order=\"unordered\" without counting remaining matches)."},
                    "documents_not_searched_state": {"type": "string", "enum": ["exact", "partial", "unknown"], "description": "In-band label for documents_not_searched on a counted answer: exact when it is 0, partial when it is positive, unknown when it is -1. The empty-access response carries neither field; absent on scoped searches and on the entity route, which carry no count."},
                    "partial": {
                      "type": "object",
                      "description": "Present only when a search with no repository filter ended at its work budget before the page was proven complete. results is then an ordered prefix of the exact answer.",
                      "properties": {
                        "reason": {"type": "string", "enum": ["candidate_budget_exceeded", "budget_exceeded_on_large_document", "pattern_has_no_trigram"], "description": "Machine-readable reason the budget walk stopped before proving the page. Owner: contentread.searchFilesUnscoped via the unscoped page."},
                        "rows_scanned_in_order": {"type": "integer", "description": "Rows this call visited in repo_id, relative_path order, up to and including cursor; a resumed call counts from its request cursor."},
                        "rows_matched": {"type": "integer", "description": "Matching rows found so far, before the request offset is applied."},
                        "cursor": {
                          "type": "object",
                          "description": "Resume key strictly after the last scanned row; pass as the request cursor with offset max(0, offset - rows_matched). Owner: contentread.searchFilesUnscoped via the unscoped page.",
                          "properties": {
                            "repo_id": {"type": "string", "description": "Resume repository id of the last scanned row. Owner: contentread.searchFilesUnscoped via the unscoped page."},
                            "relative_path": {"type": "string", "description": "Resume relative path of the last scanned row. Owner: contentread.searchFilesUnscoped via the unscoped page."}
                          }
                        },
                        "budget_ms": {"type": "integer", "description": "The requested work budget."},
                        "elapsed_ms": {"type": "integer", "description": "SQL wall time the server measured."},
                        "overrun_ms": {"type": "integer", "description": "How far a cancelled statement ran past its own timeout; above 100 the reason is budget_exceeded_on_large_document."},
                        "progressed": {"type": "boolean", "description": "True when this call advanced the cursor past the request cursor. False means it scanned nothing inside the budget and resuming repeats the identical request."},
                        "hint": {"type": "string", "description": "Human-readable guidance for completing the search (scope with repo_id, raise budget, or stop). Owner: contentread.searchFilesUnscoped via the unscoped page."}
                      }
                    }
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/entities/search": {
      "post": {
        "tags": ["content"],
        "summary": "Search entity content",
        "description": "Searches entity source code by pattern. Pages order by repository ID, relative path, start line, and entity ID; truncated reports whether another matching row follows. A search with no repository filter runs inside a work budget (ESHU_CONTENT_SEARCH_BUDGET_MS, default 2000 ms, shared with the file search): when the budget ends before the page is proven complete the answer is still HTTP 200, with truncated true, a partial object (reason, rows_scanned_in_order, rows_matched, cursor, budget_ms, elapsed_ms, overrun_ms, progressed, hint) and truth level partial. The returned rows are an ordered prefix of the exact answer; resume with the cursor request field (all four keys of partial.cursor) and offset max(0, offset - rows_matched) while progressed is true, or add repo_id to scope the search. A partial with progressed false scanned nothing inside the budget: resuming repeats the same request, so scope with repo_id, ask the operator to raise the server budget, or stop, and bound any resume loop. Through the MCP tool search_entity_content a reply over 262,144 bytes is cut to whole rows with budget_page and next_offset, and one reply can carry both partial and next_offset. Then page with next_offset first, keeping the same cursor; follow partial.cursor only from a reply without budget_page: partial.rows_matched also counts the rows the cap trimmed, so resuming from partial.cursor would skip them. A budget_page without next_offset has reached the 10,000 offset cap: repeat the call with a limit no larger than budget_page.rows_returned.",
        "operationId": "searchEntities",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "anyOf": [
                  {"required": ["query"]},
                  {"required": ["pattern"]}
                ],
                "properties": {
                  "repo_id": {"type": "string"},
                  "repo_ids": {
                    "type": "array",
                    "items": {"type": "string"},
                    "description": "Optional repository selector list. Explicit multi-repo search is executed as one bounded PostgreSQL query."
                  },
                  "query": {"type": "string", "description": "Case-insensitive substring to find in entity source snippets. Matched literally: %, _, and \\ are ordinary characters, not wildcards or regular expression syntax."},
                  "pattern": {
                    "type": "string",
                    "description": "Alias for query used by MCP content-search tools. Case-insensitive substring to find in entity source snippets. Matched literally: %, _, and \\ are ordinary characters, not wildcards or regular expression syntax."
                  },
                  "limit": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200},
                  "offset": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000},
                  "budget_ms": {"type": "integer", "minimum": 100, "maximum": 10000, "description": "Optional per-request work budget in milliseconds for searches with no repository filter. Omitted uses ESHU_CONTENT_SEARCH_BUDGET_MS. Refused (400) when the search is scoped."},
                  "order": {"type": "string", "enum": ["ordered", "unordered"], "default": "ordered", "description": "Result ordering mode. \"unordered\" uses a bounded trigram-first fast path with unspecified order and no cursor resume on unscoped search; refused (400) with cursor, offset > 0, or rank_cursor."},
                  "include_lockfiles": {"type": "boolean", "default": false, "description": "Unscoped entity search excludes lockfile entity rows by default through a partial index, disclosed in truth.omissions (#12975). True searches them through the full index. Explicit false is accepted on every shape as the default; on scoped and rank_cursor searches, which do not exclude lockfiles, it is a no-op and no truth.omissions entry is emitted."},
                  "cursor": {
                    "type": "object",
                    "additionalProperties": false,
                    "description": "Resumes a search with no repository filter strictly after this entity key. Use the cursor of a previous partial result. Refused (400) on any search that has a repository filter, and refused (400) when it has no entity_id: a file search cursor names no entity, and several entities share one file.",
                    "properties": {
                      "repo_id": {"type": "string"},
                      "relative_path": {"type": "string"},
                      "start_line": {"type": "integer"},
                      "entity_id": {"type": "string"}
                    }
                  },
                  "rank_cursor": {"type": "string", "description": "Opt-in relevance walk (#7746). \"start\" ranks the first 200 lexical rows of one repository (repo_id, or exactly one repo_ids entry) by hybrid BM25+vector relevance and returns the first page; pass rank_walk.next_cursor to read the next page. Needs the hybrid ranker, and refuses a positive offset and cursor (400 rank_cursor_unsupported). A changed window or ranked order answers 409 rank_cursor_basis_mismatch (schema RankCursorError); restart with \"start\". A malformed cursor answers 400 rank_cursor_invalid."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Search results",
            "content": {
              "application/json": {
                "schema": {"$ref": "#/components/schemas/EntityContentSearchResponse"}
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/RankCursorConflict"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/dockerfile-installs/search": {
      "post": {
        "tags": ["content"],
        "summary": "Search Dockerfile install declarations",
        "description": "Finds persisted DockerfileInstall content entities by exact, case-sensitive install name across authorized repositories. Results use stable keyset pagination; follow next_cursor while truncated is true.",
        "operationId": "searchDockerfileInstalls",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {"application/json": {"schema": {
            "type": "object",
            "additionalProperties": false,
            "required": ["package"],
            "properties": {
              "package": {"type": "string", "description": "Exact declared install name"},
              "repo_id": {"type": "string"},
              "repo_ids": {"type": "array", "items": {"type": "string"}},
              "limit": {"type": "integer", "minimum": 1, "maximum": 50, "default": 10},
              "cursor": {"type": "object", "additionalProperties": false, "required": ["basis", "repo_id", "relative_path", "start_line", "entity_id"], "properties": {
                "basis": {"type": "string"}, "repo_id": {"type": "string"}, "relative_path": {"type": "string"},
                "start_line": {"type": "integer"}, "entity_id": {"type": "string"}
              }}
            }
          }}}
        },
        "responses": {
          "200": {
            "description": "Ordered install entity page with matches, truncated and optional next_cursor",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "package": {"type": "string", "description": "Exact install name the page was read for, echoed from the request. Owner: contentread.writeDockerfileInstallSearch."},
                    "matches": {
                      "type": "array",
                      "description": "Persisted install entity rows in full sort-key order. Owner: contentread.searchDockerfileInstalls.",
                      "items": {
                        "type": "object",
                        "description": "One persisted install entity row. Owner: contentread.searchDockerfileInstalls.",
                        "properties": {
                          "entity_id": {"type": "string", "description": "Canonical content-entity id of the install row. Owner: contentread.searchDockerfileInstalls."},
                          "repo_id": {"type": "string", "description": "Repository id holding the install row. Owner: contentread.searchDockerfileInstalls."},
                          "relative_path": {"type": "string", "description": "Dockerfile path carrying the install declaration. Owner: contentread.searchDockerfileInstalls."},
                          "line_number": {"type": "integer", "description": "Line number of the install declaration. Owner: contentread.searchDockerfileInstalls."},
                          "name": {"type": "string", "description": "Declared install name. Owner: contentread.searchDockerfileInstalls."},
                          "manager": {"type": "string", "description": "Package manager that declared the install. Owner: contentread.searchDockerfileInstalls."},
                          "category": {"type": "string", "description": "Install category from entity metadata. Owner: contentread.searchDockerfileInstalls."},
                          "stage": {"type": "string", "description": "Build stage from entity metadata. Owner: contentread.searchDockerfileInstalls."},
                          "version": {"type": "string", "description": "Declared version, present when the entity metadata carries one. Owner: contentread.searchDockerfileInstalls."}
                        }
                      }
                    },
                    "limit": {"type": "integer", "description": "Page size the install read ran under. Owner: contentread.writeDockerfileInstallSearch."},
                    "truncated": {"type": "boolean", "description": "True when install rows remain past this page. Owner: contentread.writeDockerfileInstallSearch."},
                    "next_cursor": {
                      "type": "object",
                      "description": "Absent on the terminal page; pass as cursor for the next page. Owner: contentread.searchDockerfileInstalls.",
                      "nullable": true,
                      "properties": {
                        "basis": {"type": "string", "description": "Query hash binding the cursor to its package and repository scope. Owner: contentread.dockerfileInstallCursorBasis."},
                        "repo_id": {"type": "string", "description": "Repository id of the last served row. Owner: contentread.searchDockerfileInstalls."},
                        "relative_path": {"type": "string", "description": "Relative path of the last served row. Owner: contentread.searchDockerfileInstalls."},
                        "start_line": {"type": "integer", "description": "Start line of the last served row. Owner: contentread.searchDockerfileInstalls."},
                        "entity_id": {"type": "string", "description": "Entity id of the last served row. Owner: contentread.searchDockerfileInstalls."}
                      }
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by contentread.writeDockerfileInstallSearch."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
    "/api/v0/content/php-config/search": {
      "post": {
        "tags": ["content"],
        "summary": "Search declared PHP configuration",
        "description": "Finds repository files declaring a PHP directive or a mod_php/php-fpm server mode. Values are guarded parser evidence; source bodies are withheld. The response includes repository, path, line, count, and an opaque next_cursor whenever truncated is true. Repository grants are applied before paging. Dockerfile base-tag and a2enmod declarations are derived from the shared Dockerfile parser; source code is not returned.",
        "operationId": "searchPHPConfiguration",
        "x-scoped-token-support": true,
        "requestBody": {"required": true, "content": {"application/json": {"schema": {
          "type": "object", "additionalProperties": false, "oneOf": [{"required": ["directive"]}, {"required": ["mode"]}],
          "properties": {
            "directive": {"type": "string", "maxLength": 128},
            "mode": {"type": "string", "enum": ["mod_php", "php-fpm"]},
            "repo_id": {"type": "string"},
            "limit": {"type": "integer", "minimum": 1, "maximum": 200, "default": 50},
            "cursor": {"type": "string", "description": "Opaque next_cursor from a preceding page of the same filter"}
          }
        }}}},
        "responses": {
          "200": {"description": "Guarded configuration entity page", "content": {"application/json": {"schema": {
            "type": "object", "required": ["results", "count", "limit", "truncated"],
            "properties": {
              "results": {"type": "array", "items": {"$ref": "#/components/schemas/EntityContent"}, "description": "Guarded configuration entity rows in the page; source bodies are withheld. Owner: contentread.writePHPConfigSearch."},
              "count": {"type": "integer", "description": "Rows in this page. Owner: contentread.writePHPConfigSearch."},
              "limit": {"type": "integer", "description": "Page size the configuration read ran under. Owner: contentread.writePHPConfigSearch."},
              "truncated": {"type": "boolean", "description": "True when configuration rows remain past this page. Owner: contentread.writePHPConfigSearch."},
              "next_cursor": {"type": "string", "description": "Present when truncated is true; pass as cursor to continue"},
              "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by contentread.writePHPConfigSearch."}
            }
          }}}},
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
