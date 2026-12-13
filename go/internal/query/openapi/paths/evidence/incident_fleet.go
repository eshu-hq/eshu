// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

const incidentFleetErrorResponses = `
          "400": {"$ref": "#/components/responses/BadRequest"},
          "403": {"$ref": "#/components/responses/Forbidden"},
          "500": {"$ref": "#/components/responses/InternalError"},
          "501": {"$ref": "#/components/responses/NotImplemented"},
          "503": {"$ref": "#/components/responses/ServiceUnavailable"}
`

// IncidentFleet is the OpenAPI path fragment documenting the fleet incident
// and PagerDuty read-model routes (#12237): GET /api/v0/incidents,
// /incidents/services, /incidents/escalation-policies, and /incidents/oncall.
// openapi.Spec concatenates it into the published document; keep it in lockstep
// with internal/query/incident/fleet_handler.go.
const IncidentFleet = `
    "/api/v0/incidents": {
      "get": {
        "tags": ["incidents"],
        "summary": "List fleet incidents",
        "description": "Lists incidents from the indexed incidents_current read model in deterministic keyset order (created_at DESC NULLS LAST, incident_id ASC, provider ASC, scope_id ASC). Pages with an opaque filter-bound cursor; a cursor replayed with different filters returns 400. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listIncidents",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "q", "in": "query", "schema": {"type": "string", "minLength": 3, "maxLength": 512}, "description": "Case-insensitive substring of the incident title; at least 3 characters, at most 512 bytes."},
          {"name": "provider", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Incident provider (lowercased; for example pagerduty)."},
          {"name": "status", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Incident status (for example triggered, acknowledged, resolved)."},
          {"name": "severity", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Incident severity or priority label."},
          {"name": "urgency", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Incident urgency (for example high, low)."},
          {"name": "service_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Provider service identifier."},
          {"name": "service_name", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Exact provider service name."},
          {"name": "escalation_policy_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty escalation policy identifier."},
          {"name": "team_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty team identifier."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Ingestion scope identifier."},
          {"name": "since", "in": "query", "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC3339 lower bound on incident created_at."},
          {"name": "until", "in": "query", "schema": {"type": "string", "format": "date-time"}, "description": "Optional RFC3339 upper bound on incident created_at."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque next_cursor from a truncated page; only valid with the same filters."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Page size; defaults to 50. A value outside 1-200 returns 400."}
        ],
        "responses": {
          "200": {
            "description": "Fleet incidents",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "incidents": {
                      "type": "array",
                      "description": "Page of incidents_current rows emitted as incident.FleetIncidentRow.",
                      "items": {
                        "type": "object",
                        "description": "One current-state incident row emitted as incident.FleetIncidentRow.",
                        "properties": {
                          "scope_id": {"type": "string", "description": "Ingestion scope identifier."},
                          "provider": {"type": "string", "description": "Incident provider."},
                          "incident_id": {"type": "string", "description": "Provider incident identifier."},
                          "incident_number": {"type": "string", "description": "Provider incident number when reported."},
                          "title": {"type": "string", "description": "Incident title."},
                          "status": {"type": "string", "description": "Incident status."},
                          "severity": {"type": "string", "description": "Incident severity when reported."},
                          "urgency": {"type": "string", "description": "Incident urgency when reported."},
                          "service_id": {"type": "string", "description": "Provider service identifier when reported."},
                          "service_name": {"type": "string", "description": "Provider service name when reported."},
                          "escalation_policy_id": {"type": "string", "description": "Escalation policy identifier when reported."},
                          "escalation_policy_name": {"type": "string", "description": "Escalation policy name when reported."},
                          "team_ids": {"type": "array", "items": {"type": "string"}, "description": "Associated team identifiers."},
                          "team_names": {"type": "array", "items": {"type": "string"}, "description": "Associated team names."},
                          "alert_count": {"type": "integer", "description": "Number of alerts associated with the incident."},
                          "triggered_by_rule": {"type": "string", "description": "Observability rule name that triggered the incident when known."},
                          "sanitized_html_url": {"type": "string", "description": "Sanitized provider incident URL when reported."},
                          "triggering_alerts": {
                            "type": "array",
                            "description": "Bounded summaries of triggering alerts emitted as pagerdutyentities.TriggeringAlertSummary.",
                            "items": {
                              "type": "object",
                              "description": "One triggering alert summary.",
                              "properties": {
                                "alert_id": {"type": "string", "description": "Provider alert identifier."},
                                "status": {"type": "string", "description": "Alert status when reported."},
                                "severity": {"type": "string", "description": "Alert severity when reported."},
                                "summary": {"type": "string", "description": "Alert summary when reported."},
                                "source": {"type": "string", "description": "Alert source when reported."},
                                "integration_name": {"type": "string", "description": "PagerDuty integration name when reported."},
                                "rule_name": {"type": "string", "description": "Triggering alert rule name when reported."},
                                "sanitized_source_url": {"type": "string", "description": "Sanitized alert source URL when reported."},
                                "created_at": {"type": "string", "description": "Alert creation timestamp when reported."}
                              },
                              "required": ["alert_id"]
                            }
                          },
                          "created_at": {"type": "string", "format": "date-time", "description": "Incident creation timestamp when reported."},
                          "incident_updated_at": {"type": "string", "format": "date-time", "description": "Incident last update timestamp when reported."},
                          "resolved_at": {"type": "string", "format": "date-time", "description": "Incident resolution timestamp when reported."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the collector last observed the incident."}
                        },
                        "required": ["scope_id", "provider", "incident_id", "title", "status", "team_ids", "team_names", "alert_count", "triggering_alerts", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the fleet incidents handler."}
                  },
                  "required": ["incidents", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + incidentFleetErrorResponses + `
        }
      }
    },
    "/api/v0/incidents/services": {
      "get": {
        "tags": ["incidents"],
        "summary": "List PagerDuty services",
        "description": "Lists PagerDuty technical and business services backed by the PagerDuty entities read model in browse keyset order (entity_kind, name, entity_id, scope_id). Pages with an opaque filter-bound cursor. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listPagerDutyServices",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "q", "in": "query", "schema": {"type": "string", "minLength": 3, "maxLength": 512}, "description": "Case-insensitive substring of the service name; at least 3 characters, at most 512 bytes."},
          {"name": "service_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty service identifier."},
          {"name": "escalation_policy_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty escalation policy identifier."},
          {"name": "team_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty team identifier."},
          {"name": "service_type", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty service type (for example service or business_service)."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Ingestion scope identifier."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque next_cursor from a truncated page; only valid with the same filters."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Page size; defaults to 50. A value outside 1-200 returns 400."}
        ],
        "responses": {
          "200": {
            "description": "PagerDuty services",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "services": {
                      "type": "array",
                      "description": "Page of PagerDuty services emitted as incident.FleetPagerDutyServiceRow.",
                      "items": {
                        "type": "object",
                        "description": "One projected PagerDuty service row emitted as incident.FleetPagerDutyServiceRow.",
                        "properties": {
                          "service_id": {"type": "string", "description": "PagerDuty service identifier."},
                          "scope_id": {"type": "string", "description": "Ingestion scope identifier."},
                          "entity_kind": {"type": "string", "enum": ["service", "business_service"], "description": "PagerDuty entity kind."},
                          "provider": {"type": "string", "description": "Incident provider."},
                          "name": {"type": "string", "description": "Service name."},
                          "description": {"type": "string", "description": "Service description when reported."},
                          "service_type": {"type": "string", "description": "Provider service type when reported."},
                          "status": {"type": "string", "description": "Service status when reported."},
                          "alert_creation": {"type": "string", "description": "Alert creation mode when reported."},
                          "declared_match_state": {"type": "string", "description": "Declared catalog match state when reported."},
                          "escalation_policy_id": {"type": "string", "description": "Escalation policy identifier when reported."},
                          "escalation_policy_name": {"type": "string", "description": "Escalation policy name when reported."},
                          "team_ids": {"type": "array", "items": {"type": "string"}, "description": "Associated team identifiers."},
                          "team_names": {"type": "array", "items": {"type": "string"}, "description": "Associated team names."},
                          "sanitized_html_url": {"type": "string", "description": "Sanitized PagerDuty URL when reported."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the collector last observed the service."}
                        },
                        "required": ["service_id", "scope_id", "entity_kind", "provider", "name", "team_ids", "team_names", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the PagerDuty services handler."}
                  },
                  "required": ["services", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + incidentFleetErrorResponses + `
        }
      }
    },
    "/api/v0/incidents/escalation-policies": {
      "get": {
        "tags": ["incidents"],
        "summary": "List PagerDuty escalation policies",
        "description": "Lists PagerDuty escalation policies backed by the PagerDuty entities read model in browse keyset order (entity_kind, name, entity_id, scope_id). Pages with an opaque filter-bound cursor. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "listEscalationPolicies",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "q", "in": "query", "schema": {"type": "string", "minLength": 3, "maxLength": 512}, "description": "Case-insensitive substring of the escalation policy name; at least 3 characters, at most 512 bytes."},
          {"name": "service_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty service identifier linked to the escalation policy."},
          {"name": "team_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty team identifier."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Ingestion scope identifier."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque next_cursor from a truncated page; only valid with the same filters."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Page size; defaults to 50. A value outside 1-200 returns 400."}
        ],
        "responses": {
          "200": {
            "description": "PagerDuty escalation policies",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "escalation_policies": {
                      "type": "array",
                      "description": "Page of PagerDuty escalation policies emitted as incident.FleetEscalationPolicyRow.",
                      "items": {
                        "type": "object",
                        "description": "One projected escalation policy row emitted as incident.FleetEscalationPolicyRow.",
                        "properties": {
                          "escalation_policy_id": {"type": "string", "description": "PagerDuty escalation policy identifier."},
                          "scope_id": {"type": "string", "description": "Ingestion scope identifier."},
                          "provider": {"type": "string", "description": "Incident provider."},
                          "name": {"type": "string", "description": "Escalation policy name."},
                          "description": {"type": "string", "description": "Escalation policy description when reported."},
                          "num_loops": {"type": "integer", "description": "Configured repeat loop count when reported."},
                          "service_ids": {"type": "array", "items": {"type": "string"}, "description": "Linked PagerDuty service identifiers."},
                          "service_names": {"type": "array", "items": {"type": "string"}, "description": "Linked PagerDuty service names."},
                          "team_ids": {"type": "array", "items": {"type": "string"}, "description": "Associated team identifiers."},
                          "team_names": {"type": "array", "items": {"type": "string"}, "description": "Associated team names."},
                          "sanitized_html_url": {"type": "string", "description": "Sanitized PagerDuty URL when reported."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the collector last observed the escalation policy."}
                        },
                        "required": ["escalation_policy_id", "scope_id", "provider", "name", "service_ids", "service_names", "team_ids", "team_names", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the escalation policies handler."}
                  },
                  "required": ["escalation_policies", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + incidentFleetErrorResponses + `
        }
      }
    },
    "/api/v0/incidents/oncall": {
      "get": {
        "tags": ["incidents"],
        "summary": "Get PagerDuty on-call schedules",
        "description": "Lists PagerDuty on-call schedules and active responder rosters backed by the PagerDuty entities read model in browse keyset order. Responders are redacted by construction to display names, user IDs, escalation metadata, and shift timestamps — phone numbers, SMS endpoints, and private email addresses are never returned. Pages with an opaque filter-bound cursor. Scoped tokens read only rows within granted repositories or ingestion scopes; an empty grant returns an empty result without a backend read.",
        "operationId": "getOnCallSchedule",
        "x-scoped-token-support": true,
        "parameters": [
          {"name": "q", "in": "query", "schema": {"type": "string", "minLength": 3, "maxLength": 512}, "description": "Case-insensitive substring of the schedule name; at least 3 characters, at most 512 bytes."},
          {"name": "schedule_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty schedule identifier."},
          {"name": "escalation_policy_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty escalation policy identifier."},
          {"name": "service_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty service identifier whose escalation policy routes to the schedule."},
          {"name": "team_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "PagerDuty team identifier."},
          {"name": "scope_id", "in": "query", "schema": {"type": "string", "maxLength": 512}, "description": "Ingestion scope identifier."},
          {"name": "cursor", "in": "query", "schema": {"type": "string"}, "description": "Opaque next_cursor from a truncated page; only valid with the same filters."},
          {"name": "limit", "in": "query", "schema": {"type": "integer", "default": 50, "minimum": 1, "maximum": 200}, "description": "Page size; defaults to 50. A value outside 1-200 returns 400."}
        ],
        "responses": {
          "200": {
            "description": "PagerDuty on-call schedules",
            "content": {
              "application/json": {
                "schema": {
                  "type": "object",
                  "properties": {
                    "schedules": {
                      "type": "array",
                      "description": "Page of sanitized on-call schedules emitted as incident.FleetOnCallScheduleRow.",
                      "items": {
                        "type": "object",
                        "description": "One sanitized on-call schedule row emitted as incident.FleetOnCallScheduleRow.",
                        "properties": {
                          "schedule_id": {"type": "string", "description": "PagerDuty schedule identifier."},
                          "scope_id": {"type": "string", "description": "Ingestion scope identifier."},
                          "provider": {"type": "string", "description": "Incident provider."},
                          "name": {"type": "string", "description": "Schedule name."},
                          "description": {"type": "string", "description": "Schedule description when reported."},
                          "time_zone": {"type": "string", "description": "Schedule time zone when reported."},
                          "escalation_policy_ids": {"type": "array", "items": {"type": "string"}, "description": "Linked escalation policy identifiers."},
                          "current_on_calls": {
                            "type": "array",
                            "description": "Redacted active responder shifts emitted as incident.FleetOnCallResponder (display names and user IDs only; no contact endpoints).",
                            "items": {
                              "type": "object",
                              "description": "One sanitized on-call responder shift.",
                              "properties": {
                                "user_id": {"type": "string", "description": "PagerDuty user identifier when reported."},
                                "display_name": {"type": "string", "description": "Responder display name when reported."},
                                "escalation_level": {"type": "integer", "description": "Escalation policy level when reported."},
                                "escalation_policy_id": {"type": "string", "description": "Escalation policy identifier when reported."},
                                "start": {"type": "string", "description": "Shift start timestamp when reported."},
                                "end": {"type": "string", "description": "Shift end timestamp when reported."}
                              }
                            }
                          },
                          "team_ids": {"type": "array", "items": {"type": "string"}, "description": "Associated team identifiers."},
                          "team_names": {"type": "array", "items": {"type": "string"}, "description": "Associated team names."},
                          "sanitized_html_url": {"type": "string", "description": "Sanitized PagerDuty URL when reported."},
                          "observed_at": {"type": "string", "format": "date-time", "description": "When the collector last observed the schedule."}
                        },
                        "required": ["schedule_id", "scope_id", "provider", "name", "escalation_policy_ids", "current_on_calls", "team_ids", "team_names", "observed_at"]
                      }
                    },
                    "count": {"type": "integer", "description": "Rows in this page."},
                    "limit": {"type": "integer", "description": "Echo of the page size."},
                    "truncated": {"type": "boolean", "description": "True when more rows exist past this page."},
                    "next_cursor": {"type": "string", "description": "Opaque cursor for the next page; present only when truncated."},
                    "pagination": {"$ref": "#/components/schemas/PaginationMetadata", "description": "Canonical pagination metadata emitted by the on-call schedules handler."}
                  },
                  "required": ["schedules", "count", "limit", "truncated", "pagination"]
                }
              }
            }
          },` + incidentFleetErrorResponses + `
        }
      }
    },
`
