// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

const securityCloudTrailActivityRoutes = `
    "/api/v0/security/cloudtrail/activity": {
      "get": {
        "tags": ["security"],
        "summary": "List bounded, finding-anchored AWS CloudTrail activity summaries",
        "description": "Reads active-generation aws_cloudtrail_activity_summary facts from PostgreSQL with full scoped-token isolation (Arbiter Ruling 4, eshu-hq/eshu#12858). Never executes live AWS API calls. Returns status=NOT_OBSERVED with reason=permission_denied when an active aws_warning records warning_kind=permission_denied for operation=LookupEvents, or reason=uncollected when absent. Personal data fields (source_ip_address, user_agent, assumed-role session names) are retained for the active generation only with no history.",
        "operationId": "listSecurityCloudTrailActivity",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "finding_uid", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 256}, "description": "Optional GuardDuty anchor finding UID filter."},
          {"name": "account_id", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional AWS account ID filter."},
          {"name": "region", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 64}, "description": "Optional AWS region filter."},
          {"name": "anchor_kind", "in": "query", "required": false, "schema": {"type": "string", "enum": ["access_key_id", "principal_arn"]}, "description": "Optional actor anchor kind filter."},
          {"name": "anchor_value", "in": "query", "required": false, "schema": {"type": "string", "maxLength": 512}, "description": "Optional actor anchor value filter (access key ID or principal ARN)."},
          {"name": "limit", "in": "query", "required": false, "schema": {"type": "integer", "default": 25, "minimum": 1, "maximum": 100}, "description": "Maximum activity summaries returned per page (1-100, default 25)."},
          {"name": "offset", "in": "query", "required": false, "schema": {"type": "integer", "default": 0, "minimum": 0, "maximum": 10000}, "description": "Zero-based pagination offset."}
        ],
        "responses": {
          "200": {
            "description": "Bounded active-generation CloudTrail activity summaries or NOT_OBSERVED status",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "required": ["status", "summaries", "count", "limit", "offset", "has_more", "next_offset", "truncated", "pagination", "filters", "scoped"],
                  "properties": {
                    "status": {"type": "string", "enum": ["observed", "NOT_OBSERVED"], "description": "Observation status for active-generation CloudTrail activity summaries."},
                    "reason": {"type": "string", "enum": ["permission_denied", "uncollected"], "description": "Present when status=NOT_OBSERVED: permission_denied when an active aws_warning recorded permission_denied for LookupEvents, or uncollected when absent."},
                    "summaries": {
                      "type": "array",
                      "description": "Active-generation redacted CloudTrail activity summaries matching filters.",
                      "items": {
                        "type": "object",
                        "description": "One bounded finding-anchored CloudTrail activity summary.",
                        "required": ["scope_id", "generation_id", "fact_id", "observed_at", "account_id", "region", "anchor_finding_uid", "anchor_finding_updated_at", "anchor_kind", "anchor_value", "window_start", "window_end", "events", "event_count", "truncated"],
                        "properties": {
                          "scope_id": {"type": "string", "description": "Owning AWS ingestion scope ID."},
                          "generation_id": {"type": "string", "description": "Active generation ID carrying this summary."},
                          "fact_id": {"type": "string", "description": "Fact record ID."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "Fact observation timestamp."},
                          "account_id": {"type": "string", "description": "AWS account ID."},
                          "region": {"type": "string", "description": "AWS region."},
                          "anchor_finding_uid": {"type": "string", "description": "GuardDuty finding UID that anchored this lookup."},
                          "anchor_finding_updated_at": {"type": "string", "description": "Anchor finding updated-at version marker."},
                          "anchor_kind": {"type": "string", "enum": ["access_key_id", "principal_arn"], "description": "Actor anchor kind queried."},
                          "anchor_value": {"type": "string", "description": "Actor access key ID or principal ARN queried."},
                          "window_start": {"type": "string", "format": "date-time", "description": "Inclusive lookup window start timestamp."},
                          "window_end": {"type": "string", "format": "date-time", "description": "Inclusive lookup window end timestamp (at most 24h after window_start)."},
                          "events": {
                            "type": "array",
                            "description": "At most 50 strictly redacted CloudTrail event tuples (no requestParameters, responseElements, additionalEventData, errorMessage, or raw CloudTrailEvent).",
                            "items": {
                              "type": "object",
                              "description": "One redacted CloudTrail event tuple.",
                              "required": ["event_id", "event_time", "event_source", "event_name", "aws_region"],
                              "properties": {
                                "event_id": {"type": "string", "description": "CloudTrail event ID."},
                                "event_time": {"type": "string", "format": "date-time", "description": "Event timestamp."},
                                "event_source": {"type": "string", "description": "AWS service DNS name."},
                                "event_name": {"type": "string", "description": "AWS API operation name."},
                                "aws_region": {"type": "string", "description": "AWS region of the event."},
                                "source_ip_address": {"type": "string", "description": "Caller IP address or AWS service hostname."},
                                "user_agent": {"type": "string", "description": "Caller user agent truncated to at most 256 Unicode runes."},
                                "error_code": {"type": "string", "description": "Machine-readable AWS error code when the call failed."},
                                "read_only": {"type": "boolean", "description": "Whether CloudTrail classified the operation as read-only."},
                                "user_identity_type": {"type": "string", "description": "CloudTrail userIdentity.type."},
                                "user_identity_arn": {"type": "string", "description": "CloudTrail userIdentity.arn."},
                                "principal_id": {"type": "string", "description": "CloudTrail userIdentity.principalId."},
                                "access_key_id": {"type": "string", "description": "Public AWS access key ID."},
                                "resource_arns": {"type": "array", "items": {"type": "string"}, "description": "At most 10 ARN-prefixed target resource identifiers."}
                              }
                            }
                          },
                          "event_count": {"type": "integer", "description": "Number of redacted events in this summary."},
                          "truncated": {"type": "boolean", "description": "True when LookupEvents hit the 50-event cap."},
                          "source_service": {"type": "string", "description": "Originating finding service (guardduty)."}
                        }
                      }
                    },
                    "count": {"type": "integer", "description": "Number of summaries returned on this page."},
                    "limit": {"type": "integer", "description": "Requested page size."},
                    "offset": {"type": "integer", "description": "Requested offset."},
                    "has_more": {"type": "boolean", "description": "True when additional matched summaries exist beyond this page."},
                    "next_offset": {"type": ["integer", "null"], "description": "Next zero-based offset when has_more is true; null when complete or past max offset."},
                    "truncated": {"type": "boolean", "description": "True when additional summaries exist beyond this page, the 256 KiB response budget was reached, or inspection caps were reached."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata."},
                    "filters": {
                      "type": "object",
                      "description": "Echoed query filters.",
                      "properties": {
                        "finding_uid": {"type": "string", "description": "Echoed GuardDuty anchor finding UID filter when supplied."},
                        "account_id": {"type": "string", "description": "Echoed AWS account ID filter when supplied."},
                        "region": {"type": "string", "description": "Echoed AWS region filter when supplied."},
                        "anchor_kind": {"type": "string", "description": "Echoed actor anchor kind filter when supplied."},
                        "anchor_value": {"type": "string", "description": "Echoed actor anchor value filter when supplied."}
                      }
                    },
                    "scoped": {"type": "boolean", "description": "True when the caller is bound to scoped token grants."}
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
    },`
