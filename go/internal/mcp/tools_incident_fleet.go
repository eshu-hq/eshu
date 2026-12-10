// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	routecontract "github.com/eshu-hq/eshu/go/internal/mcp/contract/route"
)

const incidentFleetDefaultLimit = 50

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
