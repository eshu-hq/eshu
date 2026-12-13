// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package auth

// Setup documents the first-run setup wizard routes
// (epic #4962, issue #4965). Kept in its own file for
// the per-fragment review boundary, separate from
// Routes (already at the 500-line file cap's documented exception).
const Setup = `
    "/api/v0/auth/setup-state": {
      "get": {
        "tags": ["auth"],
        "summary": "Report whether the first-run setup wizard is still reachable",
        "description": "Public pre-auth endpoint. needs_setup is true while the fixed bootstrap slot exists and setup_completed_at IS NULL; once setup completes, setup_completed_at seals the wizard permanently (even across password resets or ESHU_SETUP_TOKEN). bootstrap_mode echoes ESHU_AUTH_BOOTSTRAP_MODE for console messaging, and claim_mode indicates whether an open wizard expects a setup_token or generated_credential (or sealed when closed).",
        "operationId": "getAuthSetupState",
        "security": [],
        "responses": {
          "200": {
            "description": "Current setup state.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["needs_setup", "bootstrap_mode", "claim_mode"],
                  "description": "Setup reachability state (SetupHandler.SetupStateResponse).",
                  "properties": {
                    "needs_setup": {"type": "boolean", "description": "True while the bootstrap slot exists and setup_completed_at is null, per the setup handler."},
                    "bootstrap_mode": {"type": "string", "enum": ["generated", "sso-only", "disabled"], "description": "ESHU_AUTH_BOOTSTRAP_MODE echo for console messaging, per the setup handler."},
                    "claim_mode": {"type": "string", "enum": ["generated_credential", "setup_token", "sealed"], "description": "Non-secret claim mode indicator for the setup wizard (generated_credential, setup_token, or sealed once setup completes), per the setup handler."}
                  }
                }
              }
            }
          },
          "500": {"description": "Reading the setup state from the store failed, per the setup handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/setup/claim": {
      "post": {
        "tags": ["auth"],
        "summary": "Claim the instance with the generated one-time bootstrap credential or ESHU_SETUP_TOKEN (wizard step 1)",
        "description": "Public pre-auth endpoint scoped by possession of either the generated one-time admin credential (username/password) or the configured ESHU_SETUP_TOKEN[_FILE] (setup_token, verified in constant time). Verifies proof without mutating state. Returns 401 for a wrong or expired credential/token. Returns 410 once setup_completed_at is sealed — ESHU_SETUP_TOKEN has zero effect after sealing.",
        "operationId": "claimSetup",
        "security": [],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "username": {"type": "string", "description": "Generated bootstrap admin username."},
                  "password": {"type": "string", "description": "Generated bootstrap admin password."},
                  "setup_token": {"type": "string", "description": "Optional pre-shared ESHU_SETUP_TOKEN[_FILE] value (minimum 32 characters) verified in constant time."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Credential verified.",
            "content": {"application/json": {"schema": {"type": "object", "description": "Claim verdict emitted by the setup claim handler.", "properties": {"status": {"type": "string", "enum": ["claimed"], "description": "Fixed claim verdict, per the setup claim handler."}}, "required": ["status"]}}}
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "409": {"description": "Setup credentials were already finalized by step 3; complete setup via POST /api/v0/auth/setup/complete."},
          "410": {"description": "Setup is no longer available; setup_completed_at is already sealed."},
          "500": {"description": "Checking the bootstrap credential or resolving the setup owner failed, per the setup claim handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/setup/admin": {
      "post": {
        "tags": ["auth"],
        "summary": "Configure the first administrator password and optional super-user username (wizard step 2)",
        "description": "Public pre-auth endpoint. Reproves the bootstrap credential or setup_token, rotates the bootstrap admin password to new_password, and optionally renames the super-user login username via new_username (atomically updating subject_id_hash and profile_handle_hash while preserving the owner role). Returns 409 if new_username collides with another user, and 410 once setup_completed_at is sealed.",
        "operationId": "createSetupAdmin",
        "security": [],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["new_password"],
                "properties": {
                  "username": {"type": "string", "description": "Generated bootstrap admin username."},
                  "password": {"type": "string", "description": "Generated bootstrap admin password."},
                  "setup_token": {"type": "string", "description": "Optional pre-shared ESHU_SETUP_TOKEN[_FILE] value (minimum 32 characters) verified in constant time."},
                  "new_username": {"type": "string", "description": "Optional replacement login username for the bootstrap super-user (2-128 chars, starts with ASCII alphanumeric). Defaults to keeping the existing username when omitted."},
                  "new_password": {"type": "string", "description": "Replacement administrator password (minimum 12 characters)."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Administrator credentials configured.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Admin creation outcome emitted by the setup admin handler.",
                  "properties": {
                    "status": {"type": "string", "enum": ["admin_created"], "description": "Fixed admin-created verdict, per the setup admin handler."},
                    "tenant_id": {"type": "string", "description": "System-assigned bootstrap tenant id resolved by the setup admin handler."},
                    "workspace_id": {"type": "string", "description": "System-assigned bootstrap workspace id resolved by the setup admin handler."},
                    "username": {"type": "string", "description": "Renamed super-user username echoed when new_username was supplied, per the setup admin handler."}
                  },
                  "required": ["status", "tenant_id", "workspace_id"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "409": {"description": "Requested new_username is already held by another identity user, or setup credentials were already finalized by step 3."},
          "410": {"description": "Setup is no longer available; setup_completed_at is already sealed."},
          "500": {"description": "Updating the bootstrap administrator or resolving the setup owner failed, per the setup admin handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/setup/mfa": {
      "post": {
        "tags": ["auth"],
        "summary": "Enroll MFA recovery codes, issue owner session, and optionally seal setup (wizard step 3)",
        "description": "Public pre-auth endpoint. Reproves the bootstrap credential or setup_token, generates and persists a fresh set of MFA recovery codes, issues an authenticated owner browser session, and consumes the bootstrap credential. When defer_seal is false (default), permanently records setup_completed_at (sealing every setup route with 410 forever after). When defer_seal is true, returns status mfa_enrolled and leaves setup_completed_at unset so step 4 can configure identity providers before sealing via POST /api/v0/auth/setup/complete.",
        "operationId": "completeSetupMFA",
        "security": [],
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "username": {"type": "string", "description": "Generated bootstrap admin username."},
                  "password": {"type": "string", "description": "Generated bootstrap admin password."},
                  "setup_token": {"type": "string", "description": "Optional pre-shared ESHU_SETUP_TOKEN[_FILE] value (minimum 32 characters) verified in constant time."},
                  "defer_seal": {"type": "boolean", "description": "When true, issues recovery codes and the authenticated owner session without setting setup_completed_at yet, deferring permanent seal to POST /api/v0/auth/setup/complete."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "MFA enrolled and browser session cookies set (setup sealed unless defer_seal was true).",
            "headers": {
              "Set-Cookie": {
                "description": "Sets __Host-eshu_session and __Host-eshu_csrf with the same browser-session security attributes as local login.",
                "schema": {"type": "string"}
              }
            },
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Setup MFA outcome (SetupHandler.SetupCompleteResponse) with the operator's browser session.",
                  "properties": {
                    "status": {"type": "string", "enum": ["completed", "mfa_enrolled"], "description": "Setup MFA verdict (completed when sealed immediately, mfa_enrolled when defer_seal is true), per the setup MFA handler."},
                    "recovery_codes": {"type": "array", "items": {"type": "string"}, "description": "One-time plaintext recovery codes, returned exactly once."},
                    "auth": {"$ref": "#/components/schemas/BrowserSessionAuth", "description": "Issued browser-session auth, per the setup MFA handler."},
                    "csrf_token": {"type": "string", "description": "CSRF secret for the issued session, per the setup MFA handler."},
                    "idle_expires_at": {"type": "string", "format": "date-time", "description": "Idle expiry of the issued session, per the setup MFA handler."},
                    "absolute_expires_at": {"type": "string", "format": "date-time", "description": "Absolute expiry of the issued session, per the setup MFA handler."}
                  },
                  "required": ["status", "recovery_codes", "auth", "csrf_token", "idle_expires_at", "absolute_expires_at"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "409": {"description": "Setup was already completed by a concurrent request; only the winner's recovery codes are valid."},
          "410": {"description": "Setup is no longer available; setup_completed_at is already sealed."},
          "500": {"description": "Generating recovery codes, issuing the browser session, or committing setup completion failed, per the setup MFA handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/auth/setup/complete": {
      "post": {
        "tags": ["auth"],
        "summary": "Permanently seal first-run setup after optional provider configuration (wizard step 4)",
        "description": "Authenticated owner/admin endpoint. Atomically records setup_completed_at and destroys any remaining bootstrap credential ciphertext under pg_advisory_xact_lock(3456). Once sealed, GET /api/v0/auth/setup-state returns needs_setup=false and every mutating /api/v0/auth/setup/* route returns 410 Gone permanently (including when ESHU_SETUP_TOKEN is configured or after eshu admin reset-initial-credential).",
        "operationId": "completeSetup",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": false,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {}
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "Setup permanently sealed.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "Setup completion seal outcome (SetupHandler.SetupSealResponse).",
                  "properties": {
                    "status": {"type": "string", "enum": ["completed"], "description": "Fixed setup-completed verdict, per the setup complete handler."},
                    "setup_completed_at": {"type": "string", "format": "date-time", "description": "UTC timestamp recorded as the permanent setup_completed_at seal, per the setup complete handler."}
                  },
                  "required": ["status", "setup_completed_at"]
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "401": {"$ref": "#/components/responses/Unauthorized"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "409": {"description": "Setup was already completed by a concurrent request."},
          "410": {"description": "Setup is no longer available; setup_completed_at is already sealed."},
          "500": {"description": "Committing the permanent setup seal failed, per the setup complete handler."},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },`
