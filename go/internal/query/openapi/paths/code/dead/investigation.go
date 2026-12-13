// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dead

// Investigation is the OpenAPI path fragment documenting the
// `/api/v0/code/dead-code/investigate` route. openapi.Spec concatenates it
// into the published document; keep it in lockstep with the handlers and
// docs/public/reference/http-api.md.
const Investigation = `
    "/api/v0/code/dead-code/investigate": {
      "post": {
        "tags": ["code"],
        "summary": "Investigate dead-code candidates",
        "description": "Returns a bounded dead-code investigation packet with repository coverage, language maturity, exactness blockers, cleanup-ready and ambiguous candidate buckets, suppressed modeled roots, source handles, and recommended drill-down calls. JavaScript and TypeScript candidates remain ambiguous until corpus precision evidence proves cleanup safety. Scoped tokens receive only granted repositories; an ungranted repository selector is rejected with HTTP 400. A candidate whose only incoming edges come from repositories outside a scoped token's grant is kept and marked ambiguous with the permission_hidden_consumer reason, never reported as unused and never silently dropped.",
        "operationId": "investigateDeadCode",
        "x-scoped-token-support": true,
        "requestBody": {
          "required": true,
          "content": {
            "application/json": {
              "schema": {
                "type": "object",
                "additionalProperties": false,
                "properties": {
                  "repo_id": {"type": "string", "description": "Optional repository selector (canonical ID, name, slug, or path)"},
                  "language": {"type": "string", "description": "Optional parser language filter such as go, python, typescript, tsx, javascript, java, rust, c, cpp, csharp, or sql"},
                  "limit": {"type": "integer", "description": "Maximum active candidates to return after policy filtering (default 100, max 500).", "default": 100, "minimum": 1, "maximum": 500},
                  "offset": {"type": "integer", "description": "Zero-based offset across active candidates for paging.", "default": 0},
                  "exclude_decorated_with": {
                    "type": "array",
                    "description": "Optional list of decorator names to suppress from active candidates.",
                    "items": {"type": "string"}
                  }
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
            "description": "Dead-code investigation packet",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "repo_id": {"type": "string", "description": "Repository selector echoed by the dead-code investigation handler."},
                    "language": {"type": "string", "description": "Parser language filter echoed by the dead-code investigation handler."},
                    "limit": {"type": "integer", "description": "Active-candidate bound echoed by the dead-code investigation handler."},
                    "offset": {"type": "integer", "description": "Zero-based active-candidate offset echoed by the dead-code investigation handler."},
                    "truncated": {"type": "boolean", "description": "True when more active candidates exist past this page, per the dead-code investigation handler."},
                    "display_truncated": {"type": "boolean", "description": "True when active candidates exceeded limit and the displayed buckets were clipped."},
                    "candidate_scan_truncated": {"type": "boolean", "description": "True when the shared candidate scan limit was reached before all selected labels were exhausted."},
                    "suppressed_truncated": {"type": "boolean", "description": "True when suppressed modeled-root examples exceeded the bounded suppressed bucket, whose size is suppressed_limit."},
                    "suppressed_limit": {"type": "integer", "description": "Maximum rows the suppressed bucket may carry: the smaller of the request limit and 50."},
                    "next_offset": {"type": "integer", "nullable": true, "description": "Next active-candidate offset to request when truncated is true; null when the page is complete."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata emitted by deadcode.Analyzer.HandleDeadCodeInvestigation."},
                    "candidate_scan_limit": {"type": "integer", "description": "Maximum raw candidate rows the investigation may inspect across all selected candidate labels before policy exclusions."},
                    "candidate_scan_limit_per_label": {"type": "integer", "description": "Maximum share one candidate label may consume from the investigation's shared raw-row limit."},
                    "candidate_scan_pages": {"type": "integer", "description": "Number of raw candidate pages read before returning the investigation packet."},
                    "docstring_clip_bytes": {"type": "integer", "description": "Read-time docstring ceiling in bytes (512) applied to every row of this response; always present."},
                    "docstring_clipped_rows": {"type": "integer", "description": "Number of returned rows whose docstring was clipped, suppressed rows included; 0 when none."},
                    "candidate_scan_rows": {"type": "integer", "description": "Number of raw candidate rows inspected before policy exclusions."},
                    "coverage": {"type": "object", "description": "Bounds and completeness for the investigation emitted by the dead-code investigation handler; keys are coverage field names.", "additionalProperties": true},
                    "candidate_buckets": {"type": "object", "additionalProperties": true, "description": "Candidate rows in the cleanup_ready, ambiguous, and suppressed buckets. Every row in every bucket has its docstring clipped at read time to docstring_clip_bytes; a clipped row carries docstring_clipped, docstring_clip_bytes, and docstring_total_bytes."},
                    "bucket_counts": {"type": "object", "description": "Candidate counts by bucket (deadcode policy stats) emitted by the dead-code investigation handler; keys are bucket names.", "additionalProperties": {"type": "integer"}},
                    "root_policy": {"type": "object", "description": "Reachability root policy applied to the investigation, per the dead-code investigation handler; keys are policy field names.", "additionalProperties": true},
                    "language_maturity": {"type": "object", "description": "Dead-code language maturity by language, per the dead-code investigation handler; keys are language names.", "additionalProperties": {"type": "string"}},
                    "exactness_blockers": {"type": "object", "description": "Named blockers that prevent exact cleanup-safe dead-code truth for a language, per the dead-code investigation handler; keys are language names.", "additionalProperties": {"type": "array", "items": {"type": "string"}}},
                    "observed_exactness_blockers": {"type": "object", "description": "Named exactness blockers observed on returned candidates grouped by language, per the dead-code investigation handler; keys are language names.", "additionalProperties": {"type": "array", "items": {"type": "string"}}},
                    "recommended_next_calls": {"type": "array", "description": "Follow-up tool calls suggested by deadcode.InvestigationNextCalls: read the exact source first, then check incoming evidence per admitted relationship type.", "items": {"type": "object", "description": "One follow-up call (deadcode.InvestigationNextCalls): tool, open arguments, and reason.",
                      "properties": {
                        "tool": {"type": "string", "description": "Tool to call, per deadcode.InvestigationNextCalls (get_entity_content, get_code_relationship_story, or execute_cypher_query)."},
                        "arguments": {"type": "object", "additionalProperties": true, "description": "Tool arguments; keys are the callee's argument names (entity_id, direction, relationship_type, cypher_query, limit, offset), per deadcode.InvestigationNextCalls."},
                        "reason": {"type": "string", "description": "Why the call is recommended, per deadcode.InvestigationNextCalls."}
                      },
                      "required": ["tool", "arguments", "reason"]
                    }},
                    "analysis": {"type": "object", "description": "Policy analysis for the investigation emitted by the dead-code investigation handler; keys are analysis field names.", "additionalProperties": true}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"}
        }
      }
    },
`
