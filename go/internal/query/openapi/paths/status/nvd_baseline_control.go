// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

// NVDBaselineControl is the OpenAPI path fragment documenting the operator
// pause, resume, and status routes for the NVD historical baseline loader
// (eshu-hq/eshu#10829). openapi.Spec concatenates it right after
// NVDBaselineTrip; keep it in lockstep with admin.Handler.
const NVDBaselineControl = `
    "/api/v0/admin/nvd-baseline/pause": {
      "post": {
        "tags": ["admin"],
        "summary": "Pause an NVD baseline loader run at its current checkpoint",
        "description": "Writes the single-writer controls row in vulnerability_nvd_baseline_controls setting paused=true for baseline_run_id so the coordinator holds strictly at the stored checkpoint position and emits the closed hold reason baseline_paused without losing or advancing state. Repeating pause on an already-paused run is idempotent (status=already_paused, changed=false) and preserves original pause metadata. Emits eshu_dp_nvd_baseline_paused=1, increments eshu_dp_nvd_baseline_control_transitions_total{action=\"paused\"} on applied transitions, records governance audit, and emits admin.nvd_baseline.pause structured logs. Unknown body fields are rejected.",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["baseline_run_id", "reason", "actor"],
                "properties": {
                  "baseline_run_id": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Baseline run id to pause at its current checkpoint."},
                  "reason": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Operator justification for pausing the baseline loader."},
                  "actor": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Operator identifier recorded in the controls row, audit trail, and structured log."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "The baseline run is paused (status=paused, changed=true) or was already paused (status=already_paused, changed=false).",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "NVD baseline pause outcome. Owner: admin.pauseNVDBaseline.",
                  "required": ["status", "changed", "baseline_run_id", "paused", "hold_reason", "paused_at", "resumed_at", "reason", "actor", "revision", "updated_at", "detail"],
                  "properties": {
                    "status": {"type": "string", "enum": ["paused", "already_paused"], "description": "Disposition of the pause request."},
                    "changed": {"type": "boolean", "description": "True when this request transitioned the controls row to paused."},
                    "baseline_run_id": {"type": "string", "description": "Normalized baseline run id."},
                    "paused": {"type": "boolean", "description": "Current pause flag after the request."},
                    "hold_reason": {"type": "string", "enum": ["baseline_paused"], "description": "Closed hold reason emitted by the planner while paused."},
                    "paused_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp when the current pause began."},
                    "resumed_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp of the most recent resume, if any."},
                    "reason": {"type": "string", "description": "Recorded operator reason on the controls row."},
                    "actor": {"type": "string", "description": "Recorded operator actor on the controls row."},
                    "revision": {"type": "integer", "format": "int64", "description": "Monotonic controls row revision."},
                    "updated_at": {"type": ["string", "null"], "format": "date-time", "description": "Last update timestamp of the controls row."},
                    "detail": {"type": "string", "description": "Operator-facing summary of the pause disposition."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"description": "Managing NVD baseline pause controls requires an admin (all-scopes) token.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/admin/nvd-baseline/resume": {
      "post": {
        "tags": ["admin"],
        "summary": "Resume a paused NVD baseline loader run from its checkpoint",
        "description": "Clears the paused flag on vulnerability_nvd_baseline_controls for baseline_run_id so the coordinator resumes planning from its exact stored checkpoint position. Resuming an already-running or absent run is a safe no-op (status=not_paused, changed=false) and writes nothing. Emits eshu_dp_nvd_baseline_paused=0, increments eshu_dp_nvd_baseline_control_transitions_total{action=\"resumed\"} on applied transitions, records governance audit, and emits admin.nvd_baseline.resume structured logs. Unknown body fields are rejected.",
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "required": ["baseline_run_id", "reason", "actor"],
                "properties": {
                  "baseline_run_id": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Baseline run id to resume from its stored checkpoint."},
                  "reason": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Operator justification for resuming the baseline loader."},
                  "actor": {"type": "string", "minLength": 1, "maxLength": 512, "description": "Operator identifier recorded in the controls row, audit trail, and structured log."}
                }
              }
            }
          }
        },
        "responses": {
          "200": {
            "description": "The paused baseline run was resumed (status=resumed, changed=true) or was not paused (status=not_paused, changed=false).",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "NVD baseline resume outcome. Owner: admin.resumeNVDBaseline.",
                  "required": ["status", "changed", "baseline_run_id", "paused", "hold_reason", "paused_at", "resumed_at", "reason", "actor", "revision", "updated_at", "detail"],
                  "properties": {
                    "status": {"type": "string", "enum": ["resumed", "not_paused"], "description": "Disposition of the resume request."},
                    "changed": {"type": "boolean", "description": "True when this request cleared an active pause."},
                    "baseline_run_id": {"type": "string", "description": "Normalized baseline run id."},
                    "paused": {"type": "boolean", "description": "Current pause flag after the request."},
                    "hold_reason": {"type": "string", "enum": [""], "description": "Empty once the operator pause is cleared."},
                    "paused_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp of the most recent pause, if any."},
                    "resumed_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp when the run was resumed, if any."},
                    "reason": {"type": "string", "description": "Recorded operator reason on the controls row."},
                    "actor": {"type": "string", "description": "Recorded operator actor on the controls row."},
                    "revision": {"type": "integer", "format": "int64", "description": "Monotonic controls row revision (0 when no row exists)."},
                    "updated_at": {"type": ["string", "null"], "format": "date-time", "description": "Last update timestamp of the controls row, or null when no row exists."},
                    "detail": {"type": "string", "description": "Operator-facing summary of the resume disposition."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"description": "Managing NVD baseline pause controls requires an admin (all-scopes) token.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
    "/api/v0/admin/nvd-baseline/status": {
      "get": {
        "tags": ["admin"],
        "summary": "Inspect NVD baseline operator pause control status",
        "description": "Reads the single-writer controls row in vulnerability_nvd_baseline_controls for baseline_run_id. When no row exists, reports state=running, paused=false, and revision=0.",
        "parameters": [
          {
            "name": "baseline_run_id",
            "in": "query",
            "required": true,
            "schema": {"type": "string", "minLength": 1, "maxLength": 512},
            "description": "Baseline run id whose pause control state to inspect."
          }
        ],
        "responses": {
          "200": {
            "description": "Current operator pause/resume control state for the baseline run.",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "description": "NVD baseline control status. Owner: admin.nvdBaselineStatus.",
                  "required": ["baseline_run_id", "paused", "state", "hold_reason", "paused_at", "resumed_at", "reason", "actor", "revision", "updated_at"],
                  "properties": {
                    "baseline_run_id": {"type": "string", "description": "Normalized baseline run id."},
                    "paused": {"type": "boolean", "description": "True while the operator pause control is active."},
                    "state": {"type": "string", "enum": ["paused", "running"], "description": "Human-readable pause control state."},
                    "hold_reason": {"type": "string", "enum": ["", "baseline_paused"], "description": "Closed hold reason emitted while paused, or empty when running."},
                    "paused_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp of the most recent pause, or null."},
                    "resumed_at": {"type": ["string", "null"], "format": "date-time", "description": "Timestamp of the most recent resume, or null."},
                    "reason": {"type": "string", "description": "Recorded operator reason on the controls row."},
                    "actor": {"type": "string", "description": "Recorded operator actor on the controls row."},
                    "revision": {"type": "integer", "format": "int64", "description": "Monotonic controls row revision (0 when no row exists)."},
                    "updated_at": {"type": ["string", "null"], "format": "date-time", "description": "Last update timestamp of the controls row, or null when absent."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"description": "Reading NVD baseline pause status requires an admin (all-scopes) token.", "content": {"application/json": {"schema": {"$ref": "#/components/schemas/ErrorResponse"}}}},
          "500": {"$ref": "#/components/responses/InternalError"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
