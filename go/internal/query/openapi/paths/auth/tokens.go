// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

// #nosec G101 -- OpenAPI spec JSON whose const name contains "Tokens"; the value is a static API schema definition, not a credential literal
const Tokens = `
    "/api/v0/auth/local/api-tokens": {
      "post": {
        "tags": ["auth"],
        "summary": "Create a generated API token",
        "description": "Creates a generated personal or service-principal API token. Any authenticated caller may create a personal token bound to their OWN identity (self-service, issue #5164): a non-admin caller's token_class must be personal, user_id resolves to the caller's own session subject, and naming another user_id or a service_principal_id is rejected with 403. An all-scope admin additionally may create a token for another user by naming user_id and may create service-principal tokens. Shared-operator callers whose auth context has no tenant/workspace must provide tenant_id and workspace_id in the request body. The raw bearer value is returned once in api_token; storage persists only token_hash metadata, active subject ownership, status, an optional plaintext display_label, expiry, and last-used timestamps. Personal tokens inherit the target user's active grants at request time, and service-principal tokens inherit the active service-principal role grants. Unknown body fields are rejected.",
        "operationId": "createLocalIdentityAPIToken",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {"application/json": {"schema": {"$ref": "#/components/schemas/LocalIdentityAPITokenCreateRequest"}}}
        },
        "responses": {
          "201": {"description": "Generated API token created. The api_token value is returned once only.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/LocalIdentityAPITokenResponse"}}}},
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"description": "Resolving the token owner's identity failed, per the token create handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      },
      "get": {
        "tags": ["auth"],
        "summary": "List the caller's generated API tokens",
        "description": "Returns metadata for the authenticated caller's own personal and service-principal generated API tokens: token id, class, display_label, and issued/expires/revoked timestamps. Never returns the token hash, display label hash, or raw bearer value, and never returns other subjects' tokens.",
        "operationId": "listLocalIdentityAPITokens",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "minimum": 1, "maximum": 500, "default": 100}, "description": "Maximum tokens to return (1-500, default 100)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "minimum": 0, "default": 0}, "description": "Zero-based token offset for paging."}
        ],
        "responses": {
          "200": {
            "description": "The caller's generated API tokens.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Caller token metadata page emitted by local.IdentityHandler.handleListAPITokens.",
                  "properties": {
                    "tokens": {
                      "type": "array",
                      "description": "Token rows for the caller's own tokens projected by local.IdentityHandler.handleListAPITokens.",
                      "items": {
                        "type": "object",
                        "description": "One token row: id, class, label, and lifecycle timestamps.",
                        "properties": {
                          "token_id": {"type": "string", "description": "Token id projected by local.IdentityHandler.handleListAPITokens."},
                          "token_class": {"type": "string", "description": "Token class projected by local.IdentityHandler.handleListAPITokens."},
                          "display_label": {"type": "string", "description": "Present only when the token was created with a label."},
                          "issued_at": {"type": "string", "format": "date-time", "description": "When the token was issued, per local.IdentityHandler.handleListAPITokens."},
                          "expires_at": {"type": "string", "format": "date-time", "description": "When the token expires, per handleListAPITokens; absent when the row carries none."},
                          "revoked_at": {"type": "string", "format": "date-time", "description": "When the token was revoked, per handleListAPITokens; absent when the row carries none."}
                        },
                        "required": ["token_id", "issued_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Tokens returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page limit (1-500, default 100)."},
                    "offset": {"type": "integer", "description": "Applied zero-based offset."},
                    "truncated": {"type": "boolean", "description": "True when more tokens exist past offset+count."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based offset when truncated; null otherwise."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by local.IdentityHandler.handleListAPITokens."}
                  },
                  "required": ["tokens", "count", "limit", "offset", "truncated", "pagination"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/local/api-tokens/{token_id}/revoke": {
      "post": {
        "tags": ["auth"],
        "summary": "Revoke a generated API token",
        "description": "Immediately marks one active generated API token revoked within the caller's tenant/workspace. Any authenticated caller may revoke a token they OWN (self-service, issue #5164): ownership is enforced atomically in storage, so a token the caller does not own is not revoked and returns 404 without disclosing whether it exists. An all-scope admin may revoke any token in the tenant/workspace. Shared-operator callers whose auth context has no tenant/workspace must provide tenant_id and workspace_id in the request body. The request never accepts or returns bearer token values and emits token_lifecycle audit events. Unknown body fields are rejected.",
        "operationId": "revokeLocalIdentityAPIToken",
        "x-scoped-token-support": true,
        "parameters": [{"name": "token_id", "in": "path", "required": true, "schema": {"type": "string"}}],
        "requestBody": {
          "required": false,
          "content": {"application/json": {"schema": {"type": "object", "additionalProperties": false, "properties": {"tenant_id": {"type": "string"}, "workspace_id": {"type": "string"}, "reason_code": {"type": "string", "default": "api_token_revoked"}}}}}
        },
        "responses": {
          "204": {"description": "Generated API token revoked."},
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/local/api-tokens/{token_id}/rotate": {
      "post": {
        "tags": ["auth"],
        "summary": "Rotate a generated API token",
        "description": "Atomically inserts a replacement token hash and revokes the old generated API token in the same tenant/workspace. Any authenticated caller may rotate a token they OWN (self-service, issue #5164): ownership is enforced atomically on the replacement insert, so a token the caller does not own is not rotated and returns 404 without disclosing whether it exists. An all-scope admin may rotate any token in the tenant/workspace. Shared-operator callers whose auth context has no tenant/workspace must provide tenant_id and workspace_id in the request body. The replacement api_token is returned once and never persisted raw. Unknown body fields are rejected.",
        "operationId": "rotateLocalIdentityAPIToken",
        "x-scoped-token-support": true,
        "parameters": [{"name": "token_id", "in": "path", "required": true, "schema": {"type": "string"}}],
        "requestBody": {
          "required": true,
          "content": {"application/json": {"schema": {"type": "object", "additionalProperties": false, "properties": {"tenant_id": {"type": "string"}, "workspace_id": {"type": "string"}, "expires_at": {"type": "string", "format": "date-time"}}}}}
        },
        "responses": {
          "201": {"description": "Replacement generated API token created. The api_token value is returned once only.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/LocalIdentityAPITokenResponse"}}}},
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "404": {"$ref": "#/components/responses/NotFound"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
