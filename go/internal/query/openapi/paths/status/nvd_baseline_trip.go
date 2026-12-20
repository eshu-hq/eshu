// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

// NVDBaselineTrip is the OpenAPI path fragment documenting
// POST /api/v0/admin/nvd-baseline-trip/close (eshu-hq/eshu#11135).
// openapi.Spec concatenates it into the published document right after
// WorkflowRetireUnclaimed; keep it in lockstep with the handler.
const NVDBaselineTrip = `
    "/api/v0/admin/nvd-baseline-trip/close": {
      "post": {
        "tags": ["admin"],
        "summary": "Close an eligible NVD baseline trip latch",
        "description": "Applies the operator re-enable to an open NVD baseline trip latch through CloseNVDBaselineTrip. Enforces the six-quiet-hour re-enable gate (oldest dirty age under 48h for six consecutive hourly samples since the trip opened), records a governance audit event and structured log attributing who closed the trip, and counts closed or close_refused on eshu_dp_nvd_baseline_trip_transitions_total. Closing a shut or absent latch returns 200 with status nothing_to_close and records no transition. A concurrent revision change returns 409 Conflict for retry. Unknown body fields are rejected.",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["baseline_run_id", "reason", "actor"],
                "properties": {
                  "baseline_run_id": {"type": "string", "minLength": 1, "description": "Baseline run id whose durable trip latch should be closed."},
                  "reason": {"type": "string", "minLength": 1, "description": "Operator justification explaining why re-enabling the baseline run is safe."},
                  "actor": {"type": "string", "minLength": 1, "description": "Operator identifier recorded in the close audit trail and structured log."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "The open eligible trip latch was closed (status=closed, outcome=cleared), or the latch was not open (status=nothing_to_close, outcome=nothing).",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "NVD baseline trip close outcome. Owner: admin.closeNVDBaselineTrip.",
                  "required": ["status", "outcome", "baseline_run_id", "actor", "detail"],
                  "properties": {
                    "status": {"type": "string", "enum": ["closed", "nothing_to_close"], "description": "Disposition of the close request."},
                    "outcome": {"type": "string", "enum": ["cleared", "nothing"], "description": "Canonical NVDBaselineTripCloseResult string."},
                    "baseline_run_id": {"type": "string", "description": "Normalized baseline run id targeted by the close."},
                    "actor": {"type": "string", "description": "Normalized operator identifier recorded for the close."},
                    "detail": {"type": "string", "description": "Operator-facing summary of the close disposition."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"description": "Closing an NVD baseline trip requires an admin (all-scopes) token.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
          "409": {"description": "Compare-and-swap conflict: another writer moved the trip latch revision since it was read. Retry the close request.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
          "422": {
            "description": "Refused: the trip latch is open but has not yet accrued six consecutive quiet hourly samples under 48h oldest-dirty age.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "NVD baseline trip close refusal. Owner: admin.closeNVDBaselineTrip.",
                  "required": ["status", "outcome", "baseline_run_id", "actor", "detail"],
                  "properties": {
                    "status": {"type": "string", "enum": ["refused"], "description": "Refusal disposition."},
                    "outcome": {"type": "string", "enum": ["refused"], "description": "Canonical NVDBaselineTripCloseResult string."},
                    "baseline_run_id": {"type": "string", "description": "Normalized baseline run id targeted by the close."},
                    "actor": {"type": "string", "description": "Normalized operator identifier recorded for the refusal."},
                    "detail": {"type": "string", "description": "Operator-facing explanation of the quiet-hours refusal."}
                  }
                }
              }
            }
          },
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
