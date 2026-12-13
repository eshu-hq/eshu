// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityRemediationProgressRoutes = `
    "/api/v0/security/remediation/progress": {
      "get": {
        "tags": ["security"],
        "summary": "Evaluate longitudinal vulnerability remediation progress and Jira ticket verification verdicts",
        "description": "Compares immutable daily vulnerability baseline snapshots against current live or snapshot posture to classify every finding delta into four mutually exclusive, scan-lapse-safe buckets (patched_on_active_resource, closed_resource_replaced_or_retired, closed_scan_stopped_unverified, newly_introduced) while surfacing scan_lapse_warnings, Jira ticket verification verdicts, unticketed high/critical exposures, and explicit truth.omissions. Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero database reads.",
        "operationId": "getSecurityRemediationProgress",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter."},
          {"name": "resource_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional compute resource type filter."},
          {"name": "cve_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional CVE identifier filter."},
          {"name": "project_key", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional Jira project key filter."},
          {"name": "baseline_date", "in": "query", "required": false, "schema": {"type": "string", "format": "date"}, "description": "Optional explicit baseline snapshot date (YYYY-MM-DD)."},
          {"name": "baseline_window_days", "in": "query", "required": false, "schema": {"type": "integer", "minimum": 1, "maximum": 365}, "description": "Lookback window in days when baseline_date is omitted (1-365, default 30)."},
          {"name": "current_date", "in": "query", "required": false, "schema": {"type": "string", "format": "date"}, "description": "Optional comparison snapshot date (YYYY-MM-DD); defaults to live current state."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 100, "minimum": 1, "maximum": 500}, "description": "Default page size applied to bounded remediation progress slices (1-500, default 100); max_deltas and max_tickets override their respective slices when supplied."},
          {"name": "max_deltas", "in": "query", "required": false, "schema": {"type": "integer", "default": 100, "minimum": 1, "maximum": 500}, "description": "Maximum finding delta items returned (1-500, default 100)."},
          {"name": "max_tickets", "in": "query", "required": false, "schema": {"type": "integer", "default": 100, "minimum": 1, "maximum": 500}, "description": "Maximum ticket verdicts and unticketed exposures returned (1-500, default 100)."},
          {"name": "section", "in": "query", "required": false, "schema": {"type": "string", "enum": ["all", "deltas", "ticket_verdicts", "unticketed_exposures", "scan_lapse_warnings", "by_account"], "default": "all"}, "description": "Optional target remediation progress slice to paginate independently without repeating sibling slices (default all)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based pagination offset applied to the active section or bounded slices (0-10000, default 0)."}
        ],
        "responses": {
          "200": {
            "description": "Longitudinal vulnerability remediation progress and ticket verification report",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["totals", "delta_buckets", "by_account", "by_resource_type", "by_severity", "deltas", "scan_lapse_warnings", "correlation_summary", "verdict_summary", "ticket_verdicts", "unticketed_exposures", "truncated", "report_truth", "filters"],
                  "properties": {
                    "baseline_date": {"type": "string", "format": "date-time", "description": "Resolved baseline snapshot date."},
                    "current_date": {"type": "string", "format": "date-time", "description": "Resolved comparison snapshot date when evaluating snapshot mode."},
                    "totals": {"type": "object", "description": "Aggregate baseline, current, remediated, and scan-lapse-safe diff counts.", "additionalProperties": true},
                    "delta_buckets": {
                      "type": "object",
                      "description": "Named counts for the four mutually exclusive longitudinal delta classifications.",
                      "required": ["patched_on_active_resource", "closed_resource_replaced_or_retired", "closed_scan_stopped_unverified", "newly_introduced"],
                      "properties": {
                        "patched_on_active_resource": {"type": "integer", "description": "Findings verified patched on actively scanned resources."},
                        "closed_resource_replaced_or_retired": {"type": "integer", "description": "Findings closed because the resource left active inventory while sibling coverage stayed active."},
                        "closed_scan_stopped_unverified": {"type": "integer", "description": "Findings absent due to lapsed/inactive/truncated scan coverage (never counted as remediated)."},
                        "newly_introduced": {"type": "integer", "description": "Findings absent at baseline and active now."}
                      }
                    },
                    "by_account": {"type": "array", "description": "Per-account longitudinal diff rollups.", "items": {"type": "object", "description": "Account-level remediation diff rollup.", "additionalProperties": true}},
                    "by_resource_type": {"type": "array", "description": "Per-resource-type longitudinal diff rollups.", "items": {"type": "object", "description": "Resource-type remediation diff rollup.", "additionalProperties": true}},
                    "by_severity": {"type": "array", "description": "Per-severity longitudinal diff rollups.", "items": {"type": "object", "description": "Severity-level remediation diff rollup.", "additionalProperties": true}},
                    "deltas": {"type": "array", "description": "Bounded finding-level delta entries.", "items": {"type": "object", "description": "One classified finding delta entry.", "additionalProperties": true}},
                    "scan_lapse_warnings": {"type": "array", "description": "Account or resource scan-coverage lapse warnings.", "items": {"type": "object", "description": "One scan-coverage lapse warning.", "additionalProperties": true}},
                    "correlation_summary": {"type": "object", "description": "Jira work-item cloud correlation counts.", "additionalProperties": true},
                    "verdict_summary": {"type": "object", "description": "Automated Jira ticket verification verdict counts.", "additionalProperties": true},
                    "ticket_verdicts": {"type": "array", "description": "Bounded automated Jira ticket verification verdicts.", "items": {"type": "object", "description": "One correlated Jira ticket verification verdict.", "additionalProperties": true}},
                    "unticketed_exposures": {"type": "array", "description": "Bounded high/critical cloud resources lacking an assigned Jira work item.", "items": {"type": "object", "description": "One unticketed high/critical cloud resource exposure.", "additionalProperties": true}},
                    "offset": {"type": "integer", "description": "Applied zero-based pagination offset."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based pagination offset when bounded slices were truncated; null when complete or past the maximum offset."},
                    "truncated": {"type": "boolean", "description": "True when any store read, result cap, or response byte budget truncated output."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for the active/leading remediation progress slice."},
                    "section_pagination": {
                      "type": "object",
                      "description": "Independent per-section offset pagination metadata for deltas, ticket_verdicts, unticketed_exposures, scan_lapse_warnings, and by_account.",
                      "additionalProperties": {
                        "type": "object",
                        "description": "Pagination state for one remediation progress section.",
                        "required": ["count", "limit", "offset", "truncated", "pagination"],
                        "properties": {
                          "count": {"type": "integer", "description": "Items returned in this section."},
                          "limit": {"type": "integer", "description": "Applied section page limit."},
                          "offset": {"type": "integer", "description": "Applied section offset."},
                          "next_offset": {"type": ["integer", "null"], "description": "Next section offset when truncated is true; null when complete or past the maximum offset."},
                          "truncated": {"type": "boolean", "description": "True when additional items exist in this section."},
                          "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical offset pagination metadata for this section."}
                        }
                      }
                    },
                    "report_truth": {"type": "object", "description": "Source evaluation and completeness metadata from ProgressService.", "additionalProperties": true},
                    "filters": {"type": "object", "description": "Echoed query filters applied by the handler.", "additionalProperties": true},
                    "scoped": {"type": "boolean", "description": "True for scoped-token responses filtered by caller grants."}
                  }
                }
              }
            }
          },
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
        }
      }
    },
`
