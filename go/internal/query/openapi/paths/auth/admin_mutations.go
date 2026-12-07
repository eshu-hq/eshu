// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

// AdminMutations documents the tenant-scoped admin identity
// mutation endpoints introduced in #3703 PR-2 that occupy their own path keys.
// The grant role-assignment (POST) and create group-mapping (POST) operations
// share a path key with their read-list GET, so they are merged into the read
// fragment (admin_reads.go) rather than declared here: an
// OpenAPI paths object cannot carry the same path key twice. This fragment holds
// only the routes whose path key is unique to the mutation surface.
//
// Every route requires all-scope admin authentication, writes strictly within
// the caller's own tenant/workspace (derived from the session, never a request
// body), is idempotent under retry, and emits a governance audit event. No route
// accepts or returns a secret, invite code, credential handle, or raw external
// group name.
const AdminMutations = `
    "/api/v0/auth/local/invitations/{invite_id}/revoke": {
      "post": {
        "tags": ["auth"],
        "summary": "Revoke an invitation",
        "description": "All-scopes admin route that soft-revokes one invitation within the caller's own tenant/workspace. Idempotent: an already revoked, accepted, or expired invitation is a safe no-op returning its current status. Never echoes the invite code. Emits a governance audit event.",
        "operationId": "revokeAdminInvitation",
        "x-scoped-token-support": true,
        "parameters": [{"name": "invite_id", "in": "path", "required": true, "schema": {"type": "string"}}],
        "responses": {
          "200": {
            "description": "The invitation's terminal state after the idempotent revoke.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Terminal invitation state after the idempotent revoke, per handleRevokeInvitation.",
                  "properties": {
                    "invite_id": {"type": "string", "description": "Revoked invitation id echoed by handleRevokeInvitation."},
                    "status": {"type": "string", "description": "Terminal invitation status reported by handleRevokeInvitation."},
                    "revoked": {"type": "boolean", "description": "False when the invitation was already revoked, accepted, or expired (safe no-op), per handleRevokeInvitation."}
                  },
                  "required": ["invite_id", "status", "revoked"]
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
    "/api/v0/auth/admin/role-assignments/revoke": {
      "post": {
        "tags": ["auth"],
        "summary": "Revoke a membership-role assignment",
        "description": "All-scopes admin route that tombstones a membership-role assignment for a user within the caller's own tenant/workspace. Idempotent: an already revoked assignment is a safe no-op. Optional workspace_id must match the caller's workspace. Emits a governance audit event. Unknown body fields are rejected.",
        "operationId": "revokeAdminRoleAssignment",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["user_id", "role_id"],
                "properties": {
                  "user_id": {"type": "string"},
                  "role_id": {"type": "string"},
                  "workspace_id": {"type": "string"}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "The revoked assignment's state.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Revoked assignment state emitted by handleRevokeRoleAssignment.",
                  "properties": {
                    "user_id": {"type": "string", "description": "Revoked user id echoed by handleRevokeRoleAssignment."},
                    "role_id": {"type": "string", "description": "Revoked role id echoed by handleRevokeRoleAssignment."},
                    "status": {"type": "string", "description": "Effective assignment status reported by handleRevokeRoleAssignment."},
                    "changed": {"type": "boolean", "description": "False when the assignment was already revoked (safe no-op), per handleRevokeRoleAssignment."}
                  },
                  "required": ["user_id", "role_id", "status", "changed"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/admin/idp-group-mappings/{mapping_ref}": {
      "delete": {
        "tags": ["auth"],
        "summary": "Delete an IdP group to role mapping",
        "description": "All-scopes admin route that tombstones one external group to role mapping resolved by its opaque mapping_ref within the caller's own tenant/workspace. Idempotent: an already-deleted or absent mapping is a safe no-op. A stale 32-hex MD5 ref returns 409; list mappings again and retry with its current SHA-256 ref. The raw external group name is never needed or returned. Emits a governance audit event.",
        "operationId": "deleteAdminIdPGroupMapping",
        "x-scoped-token-support": true,
        "parameters": [{"name": "mapping_ref", "in": "path", "required": true, "schema": {"type": "string"}}],
        "responses": {
          "200": {
            "description": "The idempotent delete outcome.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Idempotent delete outcome emitted by handleDeleteIdPGroupMapping.",
                  "properties": {
                    "mapping_ref": {"type": "string", "description": "Deleted mapping ref echoed by handleDeleteIdPGroupMapping."},
                    "deleted": {"type": "boolean", "description": "Whether the mapping was tombstoned by this call, per handleDeleteIdPGroupMapping."}
                  },
                  "required": ["mapping_ref", "deleted"]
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
`
