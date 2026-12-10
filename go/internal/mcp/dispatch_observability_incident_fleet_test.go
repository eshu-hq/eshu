// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import (
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestObservabilityAssetsDispatchKeepsEveryQueryKey(t *testing.T) {
	t.Parallel()

	filters := []string{
		"asset_kind", "cursor", "namespace", "pagerduty_service_id",
		"provider", "q", "repo_id", "scope_id", "service_name",
		"severity", "state", "workload_id",
	}
	cases := []struct {
		tool string
		path string
	}{
		{tool: "list_observability_dashboards", path: "/api/v0/observability/dashboards"},
		{tool: "list_observability_rules", path: "/api/v0/observability/rules"},
		{tool: "list_observability_signals", path: "/api/v0/observability/signals"},
	}
	for _, tc := range cases {
		args := map[string]any{"limit": float64(15)}
		for _, key := range filters {
			args[key] = key + "-val"
		}
		got, err := resolveRoute(tc.tool, args)
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v", tc.tool, err)
		}
		if got.Method != "GET" || got.Path != tc.path || got.Body != nil {
			t.Fatalf("resolveRoute(%s) = %s %s body=%v, want GET %s", tc.tool, got.Method, got.Path, got.Body, tc.path)
		}
		if len(got.Query) != len(filters)+1 {
			t.Fatalf("%s query carries %d keys (%#v), want %d", tc.tool, len(got.Query), got.Query, len(filters)+1)
		}
		for _, key := range filters {
			if got.Query[key] != key+"-val" {
				t.Errorf("%s query[%s] = %q, want %q", tc.tool, key, got.Query[key], key+"-val")
			}
		}
		if got.Query["limit"] != "15" {
			t.Errorf("%s query[limit] = %q, want 15", tc.tool, got.Query["limit"])
		}

		defaulted, err := resolveRoute(tc.tool, map[string]any{})
		if err != nil {
			t.Fatalf("resolveRoute(%s, empty) error = %v", tc.tool, err)
		}
		if !reflect.DeepEqual(defaulted.Query, map[string]string{"limit": "50"}) {
			t.Errorf("%s default query = %#v, want only limit=50", tc.tool, defaulted.Query)
		}
	}
}

func TestIncidentFleetDispatchKeepsEveryQueryKey(t *testing.T) {
	t.Parallel()

	cases := []struct {
		tool    string
		path    string
		filters []string
	}{
		{
			tool: "list_incidents",
			path: "/api/v0/incidents",
			filters: []string{
				"q", "provider", "status", "severity", "urgency",
				"service_id", "service_name", "escalation_policy_id",
				"team_id", "scope_id", "since", "until", "cursor",
			},
		},
		{
			tool: "list_pagerduty_services",
			path: "/api/v0/incidents/services",
			filters: []string{
				"q", "service_id", "escalation_policy_id",
				"team_id", "service_type", "scope_id", "cursor",
			},
		},
		{
			tool:    "list_escalation_policies",
			path:    "/api/v0/incidents/escalation-policies",
			filters: []string{"q", "service_id", "team_id", "scope_id", "cursor"},
		},
		{
			tool: "get_oncall_schedule",
			path: "/api/v0/incidents/oncall",
			filters: []string{
				"q", "schedule_id", "escalation_policy_id",
				"service_id", "team_id", "scope_id", "cursor",
			},
		},
	}

	for _, tc := range cases {
		args := map[string]any{"limit": float64(20)}
		for _, key := range tc.filters {
			args[key] = key + "-val"
		}
		got, err := resolveRoute(tc.tool, args)
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v", tc.tool, err)
		}
		if got.Method != "GET" || got.Path != tc.path || got.Body != nil {
			t.Fatalf("resolveRoute(%s) = %s %s body=%v, want GET %s", tc.tool, got.Method, got.Path, got.Body, tc.path)
		}
		if len(got.Query) != len(tc.filters)+1 {
			t.Fatalf("%s query carries %d keys (%#v), want %d", tc.tool, len(got.Query), got.Query, len(tc.filters)+1)
		}
		for _, key := range tc.filters {
			if got.Query[key] != key+"-val" {
				t.Errorf("%s query[%s] = %q, want %q", tc.tool, key, got.Query[key], key+"-val")
			}
		}
		if got.Query["limit"] != "20" {
			t.Errorf("%s query[limit] = %q, want 20", tc.tool, got.Query["limit"])
		}

		defaulted, err := resolveRoute(tc.tool, map[string]any{})
		if err != nil {
			t.Fatalf("resolveRoute(%s, empty) error = %v", tc.tool, err)
		}
		if !reflect.DeepEqual(defaulted.Query, map[string]string{"limit": "50"}) {
			t.Errorf("%s default query = %#v, want only limit=50", tc.tool, defaulted.Query)
		}
	}
}

func TestSummarizeToolTextObservabilityAndIncidentFleet(t *testing.T) {
	t.Parallel()

	truth := &querycontract.TruthEnvelope{
		Level:     querycontract.TruthLevelExact,
		Freshness: querycontract.TruthFreshness{State: querycontract.FreshnessFresh},
	}
	cases := []struct {
		tool     string
		data     map[string]any
		wantSub  []string
		wantZero string
	}{
		{
			tool: "list_observability_dashboards",
			data: map[string]any{
				"dashboards": []any{map[string]any{"title": "Payments Latency"}},
				"count":      float64(1),
				"truncated":  true,
			},
			wantSub:  []string{"exact/fresh", "1 observability dashboard(s)", "Payments Latency", "truncated"},
			wantZero: "0 observability dashboard(s)",
		},
		{
			tool: "list_observability_rules",
			data: map[string]any{
				"rules":     []any{map[string]any{"title": "HighErrorRate"}},
				"count":     float64(2),
				"truncated": false,
			},
			wantSub:  []string{"2 observability rule(s)", "HighErrorRate"},
			wantZero: "0 observability rule(s)",
		},
		{
			tool: "list_observability_signals",
			data: map[string]any{
				"signals":   []any{map[string]any{"title": "payments-api"}},
				"count":     float64(3),
				"truncated": false,
			},
			wantSub:  []string{"3 observability signal(s)", "payments-api"},
			wantZero: "0 observability signal(s)",
		},
		{
			tool: "list_incidents",
			data: map[string]any{
				"incidents": []any{map[string]any{"title": "Checkout 5xx spike"}},
				"count":     float64(1),
				"truncated": true,
			},
			wantSub:  []string{"1 incident(s)", "Checkout 5xx spike", "truncated"},
			wantZero: "0 incident(s)",
		},
		{
			tool: "list_pagerduty_services",
			data: map[string]any{
				"services":  []any{map[string]any{"name": "Checkout API"}},
				"count":     float64(4),
				"truncated": false,
			},
			wantSub:  []string{"4 PagerDuty service(s)", "Checkout API"},
			wantZero: "0 PagerDuty service(s)",
		},
		{
			tool: "list_escalation_policies",
			data: map[string]any{
				"escalation_policies": []any{map[string]any{"name": "Payments Primary"}},
				"count":               float64(2),
				"truncated":           false,
			},
			wantSub:  []string{"2 escalation policy(s)", "Payments Primary"},
			wantZero: "0 escalation policy(s)",
		},
		{
			tool: "get_oncall_schedule",
			data: map[string]any{
				"schedules": []any{
					map[string]any{
						"name": "Payments On-Call",
						"current_on_calls": []any{
							map[string]any{"user_id": "PUSER1", "display_name": "Ada"},
							map[string]any{"user_id": "PUSER2", "display_name": "Grace"},
						},
					},
				},
				"count":     float64(1),
				"truncated": false,
			},
			wantSub:  []string{"1 on-call schedule(s)", "2 active responder(s)", "Payments On-Call"},
			wantZero: "0 on-call schedule(s), 0 active responder(s)",
		},
	}

	for _, tc := range cases {
		got := summarizeToolText(tc.tool, &querycontract.ResponseEnvelope{Truth: truth, Data: tc.data})
		for _, sub := range tc.wantSub {
			if !strings.Contains(got, sub) {
				t.Errorf("summarizeToolText(%s) = %q, want substring %q", tc.tool, got, sub)
			}
		}
		if len(got) > maxSummaryLength {
			t.Errorf("summarizeToolText(%s) len = %d, exceeds %d", tc.tool, len(got), maxSummaryLength)
		}

		empty := summarizeToolText(tc.tool, &querycontract.ResponseEnvelope{Truth: truth, Data: map[string]any{"count": float64(0)}})
		if !strings.Contains(empty, tc.wantZero) {
			t.Errorf("summarizeToolText(%s, empty) = %q, want substring %q", tc.tool, empty, tc.wantZero)
		}
	}
}
