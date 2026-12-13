// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

// Branches documents the repository branches/refs route.
// It is a separate const from Routes to keep that file under
// the source size cap.
const Branches = `
    "/api/v0/repositories/{repo_id}/branches": {
      "get": {
        "tags": ["repositories"],
        "summary": "Get repository refs",
        "description": "Returns source-backed Git branches and tags captured during repository ingestion for the console branch selector, bounded by a single limit+cursor over the combined branches+tags stream ordered by (kind: all branches precede all tags, then name). With no params the response defaults to limit=100 -- the endpoint always bounds its response, never returning the full unbounded ref list. default_branch (and each branch entry's is_default) identify the default branch, not its position in the paged stream -- the default branch can appear anywhere among branches[] depending on its name. All branch entries precede all tag entries across the paged stream; a page containing a tag implies no further branches remain. Repositories without source ref metadata keep the legacy single indexed commit fallback with an empty branch name and default_branch, always truncated:false, so no branch names are invented.",
        "operationId": "getRepositoryBranches",
        "parameters": [
          {"$ref": "#/components/parameters/RepoId"},
          {
            "name": "limit",
            "in": "query",
            "required": false,
            "schema": {"type": "integer", "minimum": 1, "maximum": 500, "default": 100},
            "description": "Maximum combined branches+tags entries to return in this page. Defaults to 100 when omitted; must be in [1, 500]."
          },
          {
            "name": "cursor",
            "in": "query",
            "required": false,
            "schema": {"type": "string"},
            "description": "Opaque forward-only keyset cursor from a previous response's next_cursor. Encodes the last-emitted ref's sort key (kind, name) -- deliberately excluding is_default, which can change between page fetches -- tolerating ref churn (additions, deletions, or a default-branch change) between pages without skipping or duplicating entries. An unparseable, wrong-version, wrong-kind, or cross-repository cursor returns 400."
          }
        ],
        "responses": {
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"},
          "200": {
            "description": "Repository refs",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "default_branch": {"type": "string", "description": "True default branch name emitted by readmodel.RefsDefaultBranch (empty when ingestion never captured ref metadata)."},
                    "branches": {
                      "type": "array",
                      "description": "Paged branch entries ordered by (kind, name), emitted by readmodel.RefWindowEntries as branch rows.",
                      "items": {
                        "type": "object",
                        "description": "One branch entry. Owner: readmodel.RefWindowEntries.",
                        "properties": {
                          "name": {"type": "string", "description": "Branch name emitted by readmodel.RefWindowEntries. On the legacy single-commit fallback the entry carries only name (empty) and head_sha, so it does not satisfy the item required fields; clients must not assume kind and is_default are present on that fallback."},
                          "kind": {"type": "string", "description": "Ref kind emitted by readmodel.RefWindowEntries (branch; absent on the legacy single-commit fallback)."},
                          "head_sha": {"type": "string", "description": "Head commit SHA emitted by readmodel.RefWindowEntries (the indexed commit on the legacy fallback)."},
                          "is_default": {"type": "boolean", "description": "Whether this branch is the default, emitted by readmodel.RefWindowEntries (absent on the legacy single-commit fallback)."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "Ingestion observation time emitted by readmodel.RefWindowEntries."},
                          "last_indexed_at": {"type": "string", "format": "date-time", "description": "Last content index time emitted by readmodel.RefWindowEntries."}
                        },
                        "required": ["name", "kind", "head_sha", "is_default"]
                      }
                    },
                    "tags": {
                      "type": "array",
                      "description": "Paged tag entries ordered by (kind, name), emitted by readmodel.RefWindowEntries as tag rows.",
                      "items": {
                        "type": "object",
                        "description": "One tag entry. Owner: readmodel.RefWindowEntries.",
                        "properties": {
                          "name": {"type": "string", "description": "Tag name emitted by readmodel.RefWindowEntries."},
                          "kind": {"type": "string", "description": "Ref kind emitted by readmodel.RefWindowEntries (tag)."},
                          "head_sha": {"type": "string", "description": "Tagged commit SHA emitted by readmodel.RefWindowEntries."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "Ingestion observation time emitted by readmodel.RefWindowEntries."},
                          "last_indexed_at": {"type": "string", "format": "date-time", "description": "Last content index time emitted by readmodel.RefWindowEntries."}
                        },
                        "required": ["name", "kind", "head_sha"]
                      }
                    },
                    "truncated": {
                      "type": "boolean",
                      "description": "Always present. True when more refs exist beyond this page; next_cursor is then present too."
                    },
                    "next_cursor": {
                      "type": "string",
                      "description": "Opaque forward-only cursor for the next page. Present only when truncated is true."
                    },
                    "tags_truncated": {
                      "type": "boolean",
                      "description": "Deprecated in favor of truncated/next_cursor. True when more tags exist beyond what tags[] carries in this page; omitted when false."
                    },
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical cursor pagination metadata emitted by getRepositoryBranches."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"}
        }
      }
    },
`
