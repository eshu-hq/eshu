// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observabilityassettools

import (
	"reflect"
	"testing"
)

func TestToolsReturnsFleetObservabilityDefinitionsInOrder(t *testing.T) {
	t.Parallel()

	defs := Tools()
	var got []string
	for _, d := range defs {
		got = append(got, d.Name)
	}
	want := []string{
		"list_observability_dashboards",
		"list_observability_rules",
		"list_observability_signals",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Tools() names = %q, want %q", got, want)
	}

	requiredProps := []string{
		"q", "provider", "state", "severity", "namespace", "service_name",
		"scope_id", "asset_kind", "workload_id", "repo_id", "pagerduty_service_id",
		"cursor", "limit",
	}
	wantEnums := map[string][]string{
		"list_observability_dashboards": {"dashboard"},
		"list_observability_rules":      {"alert_rule", "recording_rule", "active_alert"},
		"list_observability_signals":    {"log_stream", "traced_service", "service_graph_edge", "scrape_target"},
	}

	for _, d := range defs {
		if d.Description == "" {
			t.Errorf("%s: empty description", d.Name)
		}
		schema, ok := d.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s: InputSchema is %T, want map[string]any", d.Name, d.InputSchema)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing properties map", d.Name)
		}
		for _, key := range requiredProps {
			if _, ok := props[key]; !ok {
				t.Errorf("%s: missing schema property %q", d.Name, key)
			}
		}
		kindProp := props["asset_kind"].(map[string]any)
		if !reflect.DeepEqual(kindProp["enum"], wantEnums[d.Name]) {
			t.Errorf("%s: asset_kind enum = %#v, want %#v", d.Name, kindProp["enum"], wantEnums[d.Name])
		}
	}
}
