// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

// ScopeRetirement is the OpenAPI path fragment documenting
// POST /api/v0/admin/scope-retirements and
// GET /api/v0/admin/scope-retirements/{id} (#12770).
const ScopeRetirement = `
    "/api/v0/admin/scope-retirements": {
      "post": {
        "tags": ["admin"],
        "summary": "Retire orphaned non-repository standalone collector scopes",
        "description": "Operator-driven standalone collector scope retirement (#12770). Defaults to dry_run=true, which validates exact scope_ids and orphan preconditions and returns per-scope Postgres row counts plus optional read-only Neo4j node/relationship counts without mutating state or opening tombstones. When dry_run=false, requires reason, idempotency_key, and confirm_scope_ids matching scope_ids as a set; atomically marks and fences each scope under ingestion_scopes FOR NO KEY UPDATE, returning 202 Accepted for asynchronous Neo4j retraction and Postgres purge by the reducer lease runner. A 400 refuses unknown scopes, repository scopes, unsupported collector kinds, child-bearing scopes, or invalid requests. A 409 refuses scopes with live fact_work_items, live workflow_work_items, pending scope_generations, or a conflicting open tombstone under a different idempotency key. Same-key re-POST resumes with duplicate=true. A 503 means scope retirement is not configured on this API instance. Unknown body fields are rejected.",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["scope_ids"],
                "properties": {
                  "scope_ids": {"type": "array", "minItems": 1, "maxItems": 25, "items": {"type": "string", "minLength": 1}, "description": "Exact standalone non-repository ingestion_scopes.scope_id values to preview or retire (1 to 25)."},
                  "reason": {"type": "string", "description": "Operator justification; required when dry_run is false and stored only as a hash."},
                  "idempotency_key": {"type": "string", "description": "Idempotency key; required when dry_run is false. Re-POST with the same key resumes open tombstones."},
                  "dry_run": {"type": "boolean", "default": true, "description": "Defaults to true. When true, validates preconditions and previews counts without writing state."},
                  "confirm_scope_ids": {"type": "array", "items": {"type": "string", "minLength": 1}, "description": "Required when dry_run is false; must match scope_ids exactly as a set."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Dry-run validation and per-scope Postgres and optional Neo4j preview counts.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Standalone scope retirement dry-run preview envelope.",
                  "required": ["status", "dry_run", "graph_preview_available", "scopes"],
                  "properties": {
                    "status": {"type": "string", "enum": ["dry_run"], "description": "Response disposition for a read-only preview."},
                    "dry_run": {"type": "boolean", "description": "Always true on a 200 dry-run preview response."},
                    "graph_preview_available": {"type": "boolean", "description": "Whether read-only Neo4j node and relationship counts were included."},
                    "scopes": {
                      "type": "array",
                      "description": "Per-scope Postgres and optional Neo4j preview counts in request order.",
                      "items": {
                        "type": "object",
                        "description": "Preview counts for one validated standalone collector scope.",
                        "required": ["scope_id", "collector_kind", "postgres_rows"],
                        "properties": {
                          "scope_id": {"type": "string", "description": "Validated standalone ingestion_scopes.scope_id."},
                          "collector_kind": {"type": "string", "description": "Collector family recorded on the ingestion scope."},
                          "postgres_rows": {
                            "type": "object",
                            "description": "Per-table Postgres row counts owned by this scope.",
                            "additionalProperties": {"type": "integer"}
                          },
                          "graph_nodes": {"type": "integer", "description": "Read-only count of Neo4j nodes stamped with this scope_id when graph preview is available."},
                          "graph_relationships": {"type": "integer", "description": "Read-only count of Neo4j relationships stamped with this scope_id when graph preview is available."}
                        }
                      }
                    }
                  }
                }
              }
            }
          },
          "202": {
            "description": "Scopes marked and fenced; asynchronous Neo4j retraction and Postgres purge queued for the reducer runner.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Standalone scope retirement acceptance envelope.",
                  "required": ["status", "retirements", "idempotency_key", "duplicate"],
                  "properties": {
                    "status": {"type": "string", "enum": ["accepted"], "description": "Request disposition."},
                    "retirements": {
                      "type": "array",
                      "description": "Fenced tombstones created or resumed in request order.",
                      "items": {
                        "type": "object",
                        "description": "One fenced standalone scope retirement tombstone.",
                        "required": ["retirement_id", "scope_id", "collector_kind", "state", "phase", "requested_at"],
                        "properties": {
                          "retirement_id": {"type": "string", "description": "Server-side tombstone key (sr_...)."},
                          "scope_id": {"type": "string", "description": "Retired standalone scope identifier."},
                          "collector_kind": {"type": "string", "description": "Collector family of the retired scope."},
                          "state": {"type": "string", "enum": ["pending", "complete"], "description": "Tombstone lifecycle state."},
                          "phase": {"type": "string", "enum": ["fenced", "graph_retract", "complete"], "description": "Tombstone execution phase."},
                          "requested_at": {"type": "string", "format": "date-time", "description": "Timestamp when the tombstone was opened."}
                        }
                      }
                    },
                    "idempotency_key": {"type": "string", "description": "Echo of the operator idempotency key."},
                    "duplicate": {"type": "boolean", "description": "True when a same-key re-POST resumed an open tombstone."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "409": {"$ref": "#/components/responses/Conflict"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/admin/scope-retirements/{id}": {
      "get": {
        "tags": ["admin"],
        "summary": "Read status and progress of a standalone collector scope retirement",
        "description": "Read-only progress readback for one scope_retirements tombstone (#12770). Returns 404 when the retirement_id does not exist.",
        "parameters": [
          {
            "name": "id",
            "in": "path",
            "required": true,
            "schema": {"type": "string", "minLength": 1},
            "description": "Scope retirement tombstone identifier (sr_...)."
          }
        ],
        "responses": {
          "200": {
            "description": "Standalone scope retirement tombstone state and deleted counts.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Standalone scope retirement progress readback.",
                  "required": ["retirement_id", "scope_id", "collector_kind", "state", "phase", "rows_deleted", "graph_nodes_deleted", "graph_relationships_deleted", "attempt_count", "last_error_class", "requested_at", "updated_at"],
                  "properties": {
                    "retirement_id": {"type": "string", "description": "Tombstone identifier (sr_...)."},
                    "scope_id": {"type": "string", "description": "Retired standalone scope identifier."},
                    "collector_kind": {"type": "string", "description": "Collector family recorded on the retired scope."},
                    "state": {"type": "string", "enum": ["pending", "complete"], "description": "Tombstone lifecycle state."},
                    "phase": {"type": "string", "enum": ["fenced", "graph_retract", "complete"], "description": "Current execution phase."},
                    "rows_deleted": {"type": "object", "description": "Per-table Postgres deleted row counts recorded at purge completion.", "additionalProperties": {"type": "integer"}},
                    "graph_nodes_deleted": {"type": "integer", "description": "Cumulative count of zero-degree Neo4j nodes deleted across graph retraction attempts."},
                    "graph_relationships_deleted": {"type": "integer", "description": "Cumulative count of scope-stamped Neo4j relationships deleted across graph retraction attempts."},
                    "attempt_count": {"type": "integer", "description": "Number of reducer runner claim attempts made for this tombstone."},
                    "last_error_class": {"type": "string", "description": "Bounded failure class of the most recent failed attempt, or empty string when none/complete."},
                    "requested_at": {"type": "string", "format": "date-time", "description": "Timestamp when the retirement tombstone was created."},
                    "retired_at": {"type": "string", "format": "date-time", "nullable": true, "description": "Timestamp when Postgres purge completed, or null while pending."},
                    "updated_at": {"type": "string", "format": "date-time", "description": "Timestamp of the most recent tombstone state update."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
