// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestStrictRequestSchemasClosed pins the closed field set for this
// package's strict-decoded runtime-declarations query (#11766): the
// handler decodes through listRequest with DisallowUnknownFields
// (query/runtime/declaration/request.go:83), so the request schema
// must declare additionalProperties:false with exactly the seven
// decoded listRequest fields (cursor is an opaque string; the route
// carries no nested request objects).
func TestStrictRequestSchemasClosed(t *testing.T) {
	t.Parallel()

	trimmed := strings.TrimSpace(RuntimeDeclarations)
	trimmed = strings.TrimSuffix(trimmed, ",")
	var doc map[string]any
	if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
		t.Fatalf("RuntimeDeclarations: fragment is not valid JSON: %v", err)
	}

	child := func(t *testing.T, node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object property %q", where, key)
		}
		return next
	}

	const path = "/api/v0/runtime-declarations/query"
	route, ok := doc[path].(map[string]any)
	if !ok {
		t.Fatalf("fragment paths missing %s", path)
	}
	op := child(t, route, "post", path)
	body := child(t, op, "requestBody", path+" post")
	content := child(t, body, "content", path+" post")
	schema := child(t, child(t, content, "application/json", path+" post"), "schema", path+" post")

	if schema["additionalProperties"] != false {
		t.Errorf("post %s request schema additionalProperties = %#v, want false (handler strict-decodes)",
			path, schema["additionalProperties"])
	}
	props := child(t, schema, "properties", path+" post")
	// Owner: declaration listRequest (request.go).
	want := map[string]bool{
		"runtime": true, "version_below": true, "major_below": true,
		"source_kind": true, "repo_ids": true, "limit": true, "cursor": true,
	}
	for key := range want {
		if _, ok := props[key]; !ok {
			t.Errorf("post %s request schema missing property %q (listRequest field)", path, key)
		}
	}
	for key := range props {
		if !want[key] {
			t.Errorf("post %s request schema phantom property %q not accepted by listRequest", path, key)
		}
	}
}

func TestDeployedInfrastructureAndStorySchemas(t *testing.T) {
	t.Parallel()

	parseFragment := func(raw, where string) map[string]any {
		t.Helper()
		trimmed := strings.TrimSpace(raw)
		trimmed = strings.TrimSuffix(trimmed, ",")
		var doc map[string]any
		if err := json.Unmarshal([]byte("{"+trimmed+"}"), &doc); err != nil {
			t.Fatalf("%s: fragment is not valid JSON: %v", where, err)
		}
		return doc
	}

	child := func(node map[string]any, key, where string) map[string]any {
		t.Helper()
		next, ok := node[key].(map[string]any)
		if !ok {
			t.Fatalf("%s: missing or non-object %q", where, key)
		}
		return next
	}

	infraDoc := parseFragment(DeployedInfrastructure, "DeployedInfrastructure")
	const infraPath = "/api/v0/repositories/{repo_id}/deployed-infrastructure"
	infraRoute := child(infraDoc, infraPath, "DeployedInfrastructure")
	infraGet := child(infraRoute, "get", infraPath)
	if infraGet["x-scoped-token-support"] != true {
		t.Errorf("%s get x-scoped-token-support = %#v, want true", infraPath, infraGet["x-scoped-token-support"])
	}
	params, ok := infraGet["parameters"].([]any)
	if !ok {
		t.Fatalf("%s get parameters missing", infraPath)
	}
	paramNames := map[string]bool{}
	for _, rawParam := range params {
		if m, ok := rawParam.(map[string]any); ok {
			if name, _ := m["name"].(string); name != "" {
				paramNames[name] = true
			}
		}
	}
	for _, wantParam := range []string{"provider", "account_id", "region", "resource_type", "environment", "include_dns", "include_security_findings", "limit", "cursor"} {
		if !paramNames[wantParam] {
			t.Errorf("%s get missing parameter %q", infraPath, wantParam)
		}
	}
	infra200 := child(child(child(child(infraGet, "responses", infraPath), "200", infraPath), "content", infraPath), "application/json", infraPath)
	infraProps := child(child(infra200, "schema", infraPath), "properties", infraPath)
	for _, field := range []string{"repository_id", "repository_name", "items", "summary", "filters", "limit", "next_cursor", "truncated", "partial_reasons"} {
		if _, ok := infraProps[field]; !ok {
			t.Errorf("%s 200 schema missing field %q", infraPath, field)
		}
	}
	liveProps := child(child(infraProps, "live_kubernetes", infraPath), "properties", infraPath)
	for _, liveField := range []string{"status", "source", "objects", "count", "limit", "truncated", "binding_truncated"} {
		if _, ok := liveProps[liveField]; !ok {
			t.Errorf("%s live_kubernetes schema missing field %q", infraPath, liveField)
		}
	}
	liveStatus := child(liveProps, "status", infraPath)
	if got := fmt.Sprint(liveStatus["enum"]); got != "[attached no_binding not_granted unavailable read_failed]" {
		t.Errorf("%s live_kubernetes.status enum = %s, want the LiveSectionStatus vocabulary", infraPath, got)
	}
	obsProps := child(child(infraProps, "observability", infraPath), "properties", infraPath)
	for _, obsField := range []string{"status", "source", "dashboards", "alert_rules", "firing_alert_count", "observed_calls", "count", "limit", "truncated", "binding_truncated"} {
		if _, ok := obsProps[obsField]; !ok {
			t.Errorf("%s observability schema missing field %q", infraPath, obsField)
		}
	}
	incProps := child(child(infraProps, "incidents", infraPath), "properties", infraPath)
	for _, incField := range []string{"status", "source", "services", "escalation_policies", "current_on_calls", "recent_incidents", "count", "limit", "truncated", "binding_truncated"} {
		if _, ok := incProps[incField]; !ok {
			t.Errorf("%s incidents schema missing field %q", infraPath, incField)
		}
	}
	itemProps := child(child(child(infraProps, "items", infraPath), "items", infraPath), "properties", infraPath)
	for _, itemField := range []string{"kind", "uid", "id", "provenance_hops", "paths", "dns_records", "security_findings", "record_name", "normalized_record_name"} {
		if _, ok := itemProps[itemField]; !ok {
			t.Errorf("%s item schema missing field %q", infraPath, itemField)
		}
	}

	storyDoc := parseFragment(Story, "Story")
	const storyPath = "/api/v0/repositories/{repo_id}/story"
	storyGet := child(child(storyDoc, storyPath, "Story"), "get", storyPath)
	story200 := child(child(child(child(storyGet, "responses", storyPath), "200", storyPath), "content", storyPath), "application/json", storyPath)
	storyProps := child(child(story200, "schema", storyPath), "properties", storyPath)
	deployedBlock, ok := storyProps["deployed_infrastructure"].(map[string]any)
	if !ok {
		t.Fatalf("%s 200 schema missing deployed_infrastructure block", storyPath)
	}
	if deployedBlock["additionalProperties"] != true {
		t.Errorf("%s deployed_infrastructure.additionalProperties = %#v, want true", storyPath, deployedBlock["additionalProperties"])
	}
	if desc, _ := deployedBlock["description"].(string); desc == "" {
		t.Errorf("%s deployed_infrastructure missing description", storyPath)
	}

	routesDoc := parseFragment(Routes, "Routes")
	const listPath = "/api/v0/repositories"
	listGet := child(child(routesDoc, listPath, "Routes"), "get", listPath)
	listParams, ok := listGet["parameters"].([]any)
	if !ok {
		t.Fatalf("%s get parameters missing", listPath)
	}
	listParamNames := map[string]bool{}
	for _, rawParam := range listParams {
		if m, ok := rawParam.(map[string]any); ok {
			if name, _ := m["name"].(string); name != "" {
				listParamNames[name] = true
			}
		}
	}
	for _, wantParam := range []string{"limit", "offset", "name", "org", "include_stubs", "projection"} {
		if !listParamNames[wantParam] {
			t.Errorf("%s get missing parameter %q", listPath, wantParam)
		}
	}
}
