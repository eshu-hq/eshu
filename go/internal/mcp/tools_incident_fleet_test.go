// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIncidentFleetToolsDefinitions(t *testing.T) {
	t.Parallel()

	tools := incidentFleetTools()
	byName := make(map[string]ToolDefinition, len(tools))
	for _, tool := range tools {
		byName[tool.Name] = tool
	}

	expected := map[string][]string{
		"list_incidents": {
			"q", "provider", "status", "severity", "urgency",
			"service_id", "service_name", "escalation_policy_id",
			"team_id", "scope_id", "since", "until", "limit", "cursor",
		},
		"list_pagerduty_services": {
			"q", "service_id", "escalation_policy_id",
			"team_id", "service_type", "scope_id", "limit", "cursor",
		},
		"list_escalation_policies": {
			"q", "service_id", "team_id", "scope_id", "limit", "cursor",
		},
		"get_oncall_schedule": {
			"q", "schedule_id", "escalation_policy_id",
			"service_id", "team_id", "scope_id", "limit", "cursor",
		},
	}

	if len(tools) != len(expected) {
		t.Fatalf("len(incidentFleetTools()) = %d, want %d", len(tools), len(expected))
	}
	for name, fields := range expected {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("missing tool definition %q", name)
		}
		if tool.Description == "" {
			t.Errorf("%s: empty description", name)
		}
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s: InputSchema type = %T, want map[string]any", name, tool.InputSchema)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: properties type = %T, want map[string]any", name, schema["properties"])
		}
		for _, field := range fields {
			if _, ok := props[field]; !ok {
				t.Errorf("%s: missing property %q", name, field)
			}
		}
		limitProp := props["limit"].(map[string]any)
		if limitProp["default"] != 50 || limitProp["minimum"] != 1 || limitProp["maximum"] != 200 {
			t.Errorf("%s: limit bounds = %#v, want default=50 min=1 max=200", name, limitProp)
		}
	}
}

func TestIncidentFleetRouteEncoding(t *testing.T) {
	t.Parallel()

	cases := []struct {
		tool      string
		args      map[string]any
		wantPath  string
		wantQuery map[string]string
		absentKey string
	}{
		{
			tool: "list_incidents",
			args: map[string]any{
				"q":                    "checkout",
				"provider":             "pagerduty",
				"status":               "triggered",
				"severity":             "P1",
				"urgency":              "high",
				"service_id":           "PSVC1",
				"service_name":         "checkout-api",
				"escalation_policy_id": "PEP1",
				"team_id":              "PTEAM1",
				"scope_id":             "pd:prod",
				"since":                "2026-12-01T00:00:00Z",
				"until":                "2026-12-10T00:00:00Z",
				"limit":                float64(25),
				"cursor":               "opaque-tok",
			},
			wantPath: "/api/v0/incidents",
			wantQuery: map[string]string{
				"q":                    "checkout",
				"provider":             "pagerduty",
				"status":               "triggered",
				"severity":             "P1",
				"urgency":              "high",
				"service_id":           "PSVC1",
				"service_name":         "checkout-api",
				"escalation_policy_id": "PEP1",
				"team_id":              "PTEAM1",
				"scope_id":             "pd:prod",
				"since":                "2026-12-01T00:00:00Z",
				"until":                "2026-12-10T00:00:00Z",
				"limit":                "25",
				"cursor":               "opaque-tok",
			},
		},
		{
			tool: "list_pagerduty_services",
			args: map[string]any{
				"q":                    "payments",
				"service_id":           "PSVC2",
				"escalation_policy_id": "PEP2",
				"team_id":              "PTEAM2",
				"service_type":         "business_service",
				"scope_id":             "pd:prod",
			},
			wantPath: "/api/v0/incidents/services",
			wantQuery: map[string]string{
				"q":                    "payments",
				"service_id":           "PSVC2",
				"escalation_policy_id": "PEP2",
				"team_id":              "PTEAM2",
				"service_type":         "business_service",
				"scope_id":             "pd:prod",
				"limit":                "50",
			},
			absentKey: "cursor",
		},
		{
			tool: "list_escalation_policies",
			args: map[string]any{
				"q":          "primary",
				"service_id": "PSVC2",
				"team_id":    "PTEAM2",
				"scope_id":   "pd:prod",
				"limit":      10,
			},
			wantPath: "/api/v0/incidents/escalation-policies",
			wantQuery: map[string]string{
				"q":          "primary",
				"service_id": "PSVC2",
				"team_id":    "PTEAM2",
				"scope_id":   "pd:prod",
				"limit":      "10",
			},
			absentKey: "cursor",
		},
		{
			tool: "get_oncall_schedule",
			args: map[string]any{
				"schedule_id":          "PSCH1",
				"escalation_policy_id": "PEP1",
				"service_id":           "PSVC1",
				"team_id":              "PTEAM1",
				"scope_id":             "pd:prod",
			},
			wantPath: "/api/v0/incidents/oncall",
			wantQuery: map[string]string{
				"schedule_id":          "PSCH1",
				"escalation_policy_id": "PEP1",
				"service_id":           "PSVC1",
				"team_id":              "PTEAM1",
				"scope_id":             "pd:prod",
				"limit":                "50",
			},
			absentKey: "q",
		},
	}

	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			route, ok := incidentFleetRoute(tc.tool, tc.args)
			if !ok || route == nil {
				t.Fatalf("incidentFleetRoute(%q) = (%v, %v), want handled", tc.tool, route, ok)
			}
			if route.Method != http.MethodGet {
				t.Fatalf("Method = %q, want GET", route.Method)
			}
			if route.Path != tc.wantPath {
				t.Fatalf("Path = %q, want %q", route.Path, tc.wantPath)
			}
			for k, want := range tc.wantQuery {
				if got := route.Query[k]; got != want {
					t.Errorf("Query[%q] = %q, want %q", k, got, want)
				}
			}
			if tc.absentKey != "" {
				if _, exists := route.Query[tc.absentKey]; exists {
					t.Errorf("Query unexpectedly contains empty/omitted key %q", tc.absentKey)
				}
			}
		})
	}

	if route, ok := incidentFleetRoute("unknown_tool", nil); ok || route != nil {
		t.Fatalf("unknown tool = (%v, %v), want (nil, false)", route, ok)
	}
}

func TestIncidentFleetRouteMuxDispatch(t *testing.T) {
	t.Parallel()

	var gotMethod, gotPath, gotStatus, gotLimit string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v0/incidents", func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		gotStatus = r.URL.Query().Get("status")
		gotLimit = r.URL.Query().Get("limit")
		w.WriteHeader(http.StatusOK)
	})

	route, ok := incidentFleetRoute("list_incidents", map[string]any{
		"status": "triggered",
		"limit":  float64(10),
	})
	if !ok {
		t.Fatal("incidentFleetRoute returned false")
	}
	req := httptest.NewRequest(route.Method, route.Path, nil)
	q := req.URL.Query()
	for k, v := range route.Query {
		q.Set(k, v)
	}
	req.URL.RawQuery = q.Encode()

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if gotMethod != http.MethodGet || gotPath != "/api/v0/incidents" || gotStatus != "triggered" || gotLimit != "10" {
		t.Fatalf("dispatched = (%q, %q, status=%q, limit=%q)", gotMethod, gotPath, gotStatus, gotLimit)
	}
}
