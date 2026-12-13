// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

const incidentFleetDefaultLimit = 50

func incidentContextTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "get_incident_context",
			Description: "Get a bounded incident context packet from collected incident evidence, including explicit missing slots plus intended/applied/live PagerDuty routing and deployable, runtime, image, build, commit, PR, and work-item slots only when provider or reducer evidence proves them.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"provider_incident_id": map[string]any{
						"type":        "string",
						"description": "Provider incident identifier, such as a PagerDuty incident id.",
					},
					"incident_id": map[string]any{
						"type":        "string",
						"description": "Older incident identifier spelling; the route falls back to it when provider_incident_id is absent, empty, or wrong-typed.",
					},
					"provider": map[string]any{
						"type":        "string",
						"description": "Incident provider. Defaults to pagerduty.",
						"default":     "pagerduty",
					},
					"scope_id": map[string]any{
						"type":        "string",
						"description": "Optional provider scope id to disambiguate duplicate provider incident ids.",
					},
					"service_id": map[string]any{
						"type":        "string",
						"description": "Optional provider service id used to bound fallback change candidates.",
					},
					"since": map[string]any{
						"type":        "string",
						"description": "Optional RFC3339 lower bound for fallback change candidates.",
					},
					"until": map[string]any{
						"type":        "string",
						"description": "Optional RFC3339 upper bound for fallback change candidates.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum timeline and change-candidate rows to return.",
						"default":     25,
						"minimum":     1,
						"maximum":     100,
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Zero-based offset applied to timeline and change-candidate windows (0..10000, default 0).",
						"default":     0,
						"minimum":     0,
						"maximum":     10000,
					},
				},
				"required": []string{"provider_incident_id"},
			},
		},
	}
}

func incidentFleetLimitProperty(description string) map[string]any {
	return map[string]any{
		"type":        "integer",
		"description": description,
		"default":     incidentFleetDefaultLimit,
		"minimum":     1,
		"maximum":     200,
	}
}

func incidentFleetStringProperty(description string) map[string]any {
	return map[string]any{
		"type":        "string",
		"description": description,
	}
}

// incidentFleetTools returns the four fleet incident and PagerDuty read-model
// MCP tool definitions (#12237).
func incidentFleetTools() []ToolDefinition {
	return []ToolDefinition{
		{
			Name:        "list_incidents",
			Description: "List incidents from the indexed incidents_current read model, filtered by title substring, provider, status, severity, urgency, service, escalation policy, team, scope, or creation time window. Pages deterministically with an opaque filter-bound cursor.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q":                    incidentFleetStringProperty("Case-insensitive substring of the incident title; at least 3 characters."),
					"provider":             incidentFleetStringProperty("Incident provider (for example pagerduty)."),
					"status":               incidentFleetStringProperty("Incident status (for example triggered, acknowledged, resolved)."),
					"severity":             incidentFleetStringProperty("Incident severity or priority label."),
					"urgency":              incidentFleetStringProperty("Incident urgency (for example high, low)."),
					"service_id":           incidentFleetStringProperty("Provider service identifier."),
					"service_name":         incidentFleetStringProperty("Exact provider service name."),
					"escalation_policy_id": incidentFleetStringProperty("PagerDuty escalation policy identifier."),
					"team_id":              incidentFleetStringProperty("PagerDuty team identifier."),
					"scope_id":             incidentFleetStringProperty("Ingestion scope identifier."),
					"since":                incidentFleetStringProperty("Optional RFC3339 lower bound on incident created_at."),
					"until":                incidentFleetStringProperty("Optional RFC3339 upper bound on incident created_at."),
					"limit":                incidentFleetLimitProperty("Maximum incident rows to return."),
					"cursor":               incidentFleetStringProperty("next_cursor from a truncated page; only valid with the same filters."),
				},
			},
		},
		{
			Name:        "list_pagerduty_services",
			Description: "List PagerDuty technical and business services from the indexed pagerduty_entities_current read model, filtered by name substring, service ID, escalation policy, team, service type, or scope. Pages with an opaque cursor.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q":                    incidentFleetStringProperty("Case-insensitive substring of the service name; at least 3 characters."),
					"service_id":           incidentFleetStringProperty("PagerDuty service identifier."),
					"escalation_policy_id": incidentFleetStringProperty("PagerDuty escalation policy identifier."),
					"team_id":              incidentFleetStringProperty("PagerDuty team identifier."),
					"service_type":         incidentFleetStringProperty("PagerDuty service type (for example service or business_service)."),
					"scope_id":             incidentFleetStringProperty("Ingestion scope identifier."),
					"limit":                incidentFleetLimitProperty("Maximum PagerDuty services to return."),
					"cursor":               incidentFleetStringProperty("next_cursor from a truncated page; only valid with the same filters."),
				},
			},
		},
		{
			Name:        "list_escalation_policies",
			Description: "List PagerDuty escalation policies from the indexed pagerduty_entities_current read model, filtered by name substring, service ID, team, or scope. Pages with an opaque cursor.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q":          incidentFleetStringProperty("Case-insensitive substring of the escalation policy name; at least 3 characters."),
					"service_id": incidentFleetStringProperty("PagerDuty service identifier linked to the escalation policy."),
					"team_id":    incidentFleetStringProperty("PagerDuty team identifier."),
					"scope_id":   incidentFleetStringProperty("Ingestion scope identifier."),
					"limit":      incidentFleetLimitProperty("Maximum escalation policies to return."),
					"cursor":     incidentFleetStringProperty("next_cursor from a truncated page; only valid with the same filters."),
				},
			},
		},
		{
			Name:        "get_oncall_schedule",
			Description: "Get PagerDuty on-call schedules and active responder rosters (display names and user IDs only; phone numbers, SMS endpoints, and private emails are never returned) from pagerduty_entities_current. Filter by schedule ID, escalation policy, service ID, team, name substring, or scope.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"q":                    incidentFleetStringProperty("Case-insensitive substring of the schedule name; at least 3 characters."),
					"schedule_id":          incidentFleetStringProperty("PagerDuty schedule identifier."),
					"escalation_policy_id": incidentFleetStringProperty("PagerDuty escalation policy identifier."),
					"service_id":           incidentFleetStringProperty("PagerDuty service identifier whose escalation policy routes to the schedule."),
					"team_id":              incidentFleetStringProperty("PagerDuty team identifier."),
					"scope_id":             incidentFleetStringProperty("Ingestion scope identifier."),
					"limit":                incidentFleetLimitProperty("Maximum on-call schedules to return."),
					"cursor":               incidentFleetStringProperty("next_cursor from a truncated page; only valid with the same filters."),
				},
			},
		},
	}
}

// incidentFleetRoute selects the internal HTTP request for the incident and
// PagerDuty fleet read-model tools (#12237). It matches the selectRoute family
// selector signature in dispatch.go so wiring requires a single check.
func incidentFleetRoute(toolName string, args map[string]any) (*routecontract.Request, bool) {
	switch toolName {
	case "list_incidents":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/incidents",
			Query: incidentFleetQuery(args,
				"q", "provider", "status", "severity", "urgency",
				"service_id", "service_name", "escalation_policy_id",
				"team_id", "scope_id", "since", "until", "cursor",
			),
		}, true
	case "list_pagerduty_services":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/incidents/services",
			Query: incidentFleetQuery(args,
				"q", "service_id", "escalation_policy_id",
				"team_id", "service_type", "scope_id", "cursor",
			),
		}, true
	case "list_escalation_policies":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/incidents/escalation-policies",
			Query: incidentFleetQuery(args,
				"q", "service_id", "team_id", "scope_id", "cursor",
			),
		}, true
	case "get_oncall_schedule":
		return &routecontract.Request{
			Method: "GET",
			Path:   "/api/v0/incidents/oncall",
			Query: incidentFleetQuery(args,
				"q", "schedule_id", "escalation_policy_id",
				"service_id", "team_id", "scope_id", "cursor",
			),
		}, true
	default:
		return nil, false
	}
}

func incidentFleetQuery(args map[string]any, keys ...string) map[string]string {
	q := make(map[string]string, len(keys)+1)
	for _, key := range keys {
		if value := str(args, key); value != "" {
			q[key] = value
		}
	}
	q["limit"] = intString(args, "limit", incidentFleetDefaultLimit)
	return q
}

func incidentContextQuery(args map[string]any) map[string]string {
	q := map[string]string{
		"provider":   str(args, "provider"),
		"scope_id":   str(args, "scope_id"),
		"service_id": str(args, "service_id"),
		"since":      str(args, "since"),
		"until":      str(args, "until"),
		"limit":      intString(args, "limit", 25),
	}
	if raw, ok := args["offset"]; ok && raw != nil {
		q["offset"] = formatRawQueryParam(raw)
	}
	return q
}
