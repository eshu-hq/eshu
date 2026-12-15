// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityFindingsRoutes = `
    "/api/v0/security/findings": {
      "get": {
        "tags": ["security"],
        "summary": "List materialized cloud security findings",
        "description": "Lists normalized CloudSecurityFinding nodes coalesced across cloud security feeds (GuardDuty, Security Hub, Inspector2, Config) along with AFFECTS-linked CloudResource references via strictly indexed entry anchors (scope_id for scoped tokens, then account_id, source_service, severity_label, category, or record_state). Empty scoped grants short-circuit with TruthBasisNoBackendRead and zero graph reads; absent or truncated findings and warning-backed active-generation collector coverage gaps derived from aws_warning facts (coverage.unread with stale freshness and missing_collector_completion cause, coverage.capped lower-bound truncation, coverage.not_subscribed unsubscribed scopes, coverage.scopes_truncated, coverage.warnings_truncated, and coverage on read error, scoped by source_service and caller grants; accounts with DISABLED Inspector v2 or GuardDuty regions with zero detectors that emit no warning do not trigger coverage.not_subscribed, and count-aggregation metadata warnings such as ListFindingAggregations are excluded) surface in truth.omissions.",
        "operationId": "listCloudSecurityFindings",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional cloud account ID filter matching f.account_id."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional cloud region filter matching f.region."},
          {"name": "source_service", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional security feed filter matching source_service or coalesced source_services."},
          {"name": "category", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional finding category filter matching f.category."},
          {"name": "finding_type", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 256}, "description": "Optional exact finding_type filter matching f.finding_type."},
          {"name": "since", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 lower bound matching findings with last_seen_at >= since."},
          {"name": "until", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive upper bound matching findings with last_seen_at <= until."},
          {"name": "first_seen_since", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive lower bound matching findings with first_seen_at >= first_seen_since."},
          {"name": "first_seen_until", "in": "query", "required": false, "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC 3339 inclusive upper bound matching findings with first_seen_at <= first_seen_until."},
          {"name": "remote_ip", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor remote IP filter matching f.actor_remote_ip."},
          {"name": "principal_arn", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 512}, "description": "Optional exact actor principal ARN filter matching f.actor_principal_arn."},
          {"name": "access_key_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor public access key ID filter matching f.actor_access_key_id."},
          {"name": "role_session_name", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional exact actor role session name filter matching f.actor_role_session_name."},
          {"name": "include_samples", "in": "query", "required": false, "schema": {"type": "boolean", "default": false}, "description": "Include provider-generated synthetic sample findings (f.is_sample = true). Defaults to false, keeping unpopulated NULL and explicit false findings."},
          {"name": "q", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 128}, "description": "Optional case-insensitive substring filter across title, finding_type, cve_id, and finding_id."},
          {"name": "sort", "in": "query", "required": false, "schema": {"type": "string", "enum": ["severity", "last_seen_desc", "event_count_desc"], "default": "severity"}, "description": "Deterministic sort order (severity, last_seen_desc, event_count_desc)."},
          {"name": "severity", "in": "query", "required": false, "schema": {"type": "string", "enum": ["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"]}, "description": "Optional severity label filter."},
          {"name": "status", "in": "query", "required": false, "schema": {"type": "string", "enum": ["ACTIVE", "ARCHIVED", "ALL"], "default": "ACTIVE"}, "description": "Optional lifecycle record state filter (default ACTIVE)."},
          {"name": "exploit_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter matching explicit f.exploit_available boolean equality (unpopulated NULL nodes are excluded)."},
          {"name": "fix_available", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter matching explicit f.fix_available boolean equality (unpopulated NULL nodes are excluded)."},
          {"name": "deduped_only", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional filter restricting to findings coalesced across multiple security tools (size(source_services) > 1 when true)."},
          {"name": "dedup_delegated_admin", "in": "query", "required": false, "schema": {"type": "boolean", "default": true}, "description": "Collapse duplicate delegated-admin/member-account rows sharing identical dedup_key, preferring the copy with non-empty affected_resources (default true)."},
          {"name": "view", "in": "query", "required": false, "schema": {"type": "string", "enum": ["compact", "full"], "default": "full"}, "description": "compact clears bulky per-finding fields (affected_resources, console_url, finding_arn, dedup_key) keeping triage fields; full (default) returns every field. Invalid values return 400."},
          {"name": "resource", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 512}, "description": "Optional affected resource ARN, resource_id, or UID filter."},
          {"name": "paged", "in": "query", "required": false, "schema": {"type": "boolean"}, "description": "Optional PagerDuty linkage filter over (:Incident)-[:TRIGGERED_BY_FINDING]->(finding): true keeps findings that paged, false keeps findings that never paged (for example HIGH GuardDuty findings with paged=false). Invalid values return 400."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Maximum findings returned per page (1-200, default 50)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Cloud security findings page",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["findings", "count", "limit", "offset", "truncated", "pagination", "filters"],
                  "properties": {
                    "findings": {
                      "type": "array",
                      "description": "Coalesced CloudSecurityFinding items sorted deterministically by severity_rank DESC, last_seen_at DESC, uid ASC.",
                      "items": {
                        "type": "object",
                        "description": "One normalized CloudSecurityFinding node with coalesced feed metadata and linked resources.",
                        "required": ["uid", "provider", "source_service", "account_id", "region", "finding_id", "dedup_key", "finding_type", "severity_label", "severity_rank", "record_state", "affected_resources", "paged", "incident_count"],
                        "properties": {
                          "uid": {"type": "string", "description": "Canonical CloudSecurityFinding node UID."},
                          "provider": {"type": "string", "description": "Cloud provider identifier."},
                          "source_service": {"type": "string", "description": "Primary security feed owning the highest-fidelity representation."},
                          "source_services": {"type": "array", "description": "All coalesced source_service feeds contributing to this finding.", "items": {"type": "string"}},
                          "account_id": {"type": "string", "description": "Cloud account identifier."},
                          "account_name": {"type": "string", "description": "Hydrated AWS Organizations account display name when observed."},
                          "region": {"type": "string", "description": "Cloud region where the finding occurred."},
                          "finding_id": {"type": "string", "description": "Provider-native finding identifier."},
                          "dedup_key": {"type": "string", "description": "Deterministic cross-source deduplication key."},
                          "finding_type": {"type": "string", "description": "Provider taxonomy or finding type identifier."},
                          "severity_label": {"type": "string", "enum": ["CRITICAL", "HIGH", "MEDIUM", "LOW", "INFORMATIONAL"], "description": "Normalized closed-vocabulary severity label."},
                          "severity_rank": {"type": "integer", "description": "Numeric severity rank used for deterministic sorting (5=CRITICAL down to 1=INFORMATIONAL)."},
                          "record_state": {"type": "string", "enum": ["ACTIVE", "ARCHIVED"], "description": "Current lifecycle record state."},
                          "product_name": {"type": "string", "description": "Cloud security product display name."},
                          "finding_arn": {"type": "string", "description": "Provider ARN for the finding record."},
                          "detector_id": {"type": "string", "description": "Detector or subscription identifier that emitted the finding."},
                          "category": {"type": "string", "description": "Normalized finding category."},
                          "title": {"type": "string", "description": "Bounded finding summary title."},
                          "severity_score": {"type": "number", "description": "Provider-supplied numeric severity score."},
                          "workflow_status": {"type": "string", "description": "Provider workflow status (e.g. NEW, NOTIFIED, RESOLVED)."},
                          "first_seen_at": {"type": "string", "description": "RFC 3339 timestamp when the finding was first observed."},
                          "last_seen_at": {"type": "string", "description": "RFC 3339 timestamp when the finding was most recently observed."},
                          "event_count": {"type": "integer", "description": "Observed occurrence count for repeated findings."},
                          "action_type": {"type": "string", "description": "Normalized threat or activity action type."},
                          "action_summary": {"type": "object", "description": "Sanitized action context summary (service, operation, network flow).", "additionalProperties": true},
                          "actor_summary": {"type": "object", "description": "Sanitized actor context summary (principal ARN, principal ID, role session name, user name, access key ID, IP, ASN).", "additionalProperties": true},
                          "affected_resources": {
                            "type": "array",
                            "description": "Resolved CloudResource references linked by AFFECTS edges.",
                            "items": {
                              "type": "object",
                              "description": "Reference to one affected CloudResource.",
                              "properties": {
                                "resource_uid": {"type": "string", "description": "Canonical CloudResource UID."},
                                "resource_type": {"type": "string", "description": "Normalized cloud resource type."},
                                "resource_arn": {"type": "string", "description": "Cloud resource ARN."},
                                "resource_id": {"type": "string", "description": "Provider native resource identifier."}
                              }
                            }
                          },
                          "console_url": {"type": "string", "description": "Provider console deep link when sanitized cleanly."},
                          "cve_id": {"type": "string", "description": "Explicit CVE identifier when populated on the finding node."},
                          "exploit_available": {"type": "boolean", "description": "Whether a known exploit is available when populated on the finding node."},
                          "fix_available": {"type": "boolean", "description": "Whether a fix or patch is available when populated on the finding node."},
                          "is_sample": {"type": "boolean", "description": "Whether the provider generated this finding as a synthetic sample when populated on the finding node; absent when the source did not say. Samples stay excluded unless include_samples=true, and included samples still show the incidents they paged."},
                          "paged": {"type": "boolean", "description": "Whether any PagerDuty Incident was triggered by this finding through TRIGGERED_BY_FINDING."},
                          "incident_count": {"type": "integer", "description": "Full count of linked PagerDuty incidents, even when linked_incidents is capped."},
                          "linked_incidents": {"type": "array", "description": "Up to five compact linked PagerDuty incidents.", "items": {"type": "object", "description": "One compact linked PagerDuty incident.", "properties": {"incident_uid": {"type": "string", "description": "Canonical Incident node UID."}, "incident_key": {"type": "string", "description": "Provider incident id."}, "title": {"type": "string", "description": "Bounded incident title."}, "status": {"type": "string", "description": "Incident status."}, "service_name": {"type": "string", "description": "PagerDuty service display name when resolved."}, "resolution_method": {"type": "string", "enum": ["finding_id_exact", "finding_arn_exact", "account_type_time_window"], "description": "How the edge was proved."}, "source_confidence": {"type": "string", "enum": ["exact", "derived"], "description": "Exact key proof or bounded derivation."}}}}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of findings returned on this page."},
                    "limit": {"type": "integer", "description": "Applied page size limit."},
                    "offset": {"type": "integer", "description": "Applied pagination offset."},
                    "truncated": {"type": "boolean", "description": "True when additional results exist or the 256 KiB budget trimmed trailing findings."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by pagination.Metadata. pagination.suggested_rollup_tool emits count_security_findings pointing callers to the grouped summary rollup at GET /api/v0/security/findings/summary (#12417)."},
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
          "503": {"$ref": "#/components/responses/ServiceUnavailable"},
          "504": {"$ref": "#/components/responses/GatewayTimeout"}
        }
      }
    },
`
