// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

func TestDocumentationToolsAreRegisteredAndRouted(t *testing.T) {
	t.Parallel()

	tools := documentationTools()
	if got, want := len(tools), 4; got != want {
		t.Fatalf("len(documentationTools()) = %d, want %d", got, want)
	}

	cases := []struct {
		name       string
		args       map[string]any
		wantMethod string
		wantPath   string
	}{
		{
			name:       "list_documentation_findings",
			args:       map[string]any{"status": "contradicted", "limit": 25},
			wantMethod: "GET",
			wantPath:   "/api/v0/documentation/findings",
		},
		{
			name:       "list_documentation_facts",
			args:       map[string]any{"scope_id": "docs-scope", "fact_kind": "documentation_document", "limit": 25},
			wantMethod: "GET",
			wantPath:   "/api/v0/documentation/facts",
		},
		{
			name:       "get_documentation_evidence_packet",
			args:       map[string]any{"finding_id": "finding:docs:1"},
			wantMethod: "GET",
			wantPath:   "/api/v0/documentation/findings/finding:docs:1/evidence-packet",
		},
		{
			name:       "check_documentation_evidence_packet_freshness",
			args:       map[string]any{"packet_id": "doc-packet:1", "packet_version": "1"},
			wantMethod: "GET",
			wantPath:   "/api/v0/documentation/evidence-packets/doc-packet:1/freshness",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			route, err := resolveRoute(tc.name, tc.args)
			if err != nil {
				t.Fatalf("resolveRoute() error = %v, want nil", err)
			}
			if got := route.Method; got != tc.wantMethod {
				t.Fatalf("method = %q, want %q", got, tc.wantMethod)
			}
			if got := route.Path; got != tc.wantPath {
				t.Fatalf("path = %q, want %q", got, tc.wantPath)
			}
		})
	}
}

func TestListDocumentationFactsSchemaIncludesBoundedFilters(t *testing.T) {
	t.Parallel()

	tools := documentationTools()
	schema := tools[1].InputSchema.(map[string]any)
	properties := schema["properties"].(map[string]any)
	for _, name := range []string{"fact_kind", "scope_id", "generation_id", "source_id", "document_id", "section_id", "q", "limit", "cursor"} {
		if _, ok := properties[name]; !ok {
			t.Fatalf("list_documentation_facts InputSchema missing routed filter %q", name)
		}
	}
}

func TestListDocumentationFactsRouteIncludesScopeAndSearchFilters(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("list_documentation_facts", map[string]any{
		"fact_kind":   "documentation_section",
		"scope_id":    "docs-scope",
		"document_id": "doc:confluence:123",
		"section_id":  "body",
		"q":           "deployment",
		"limit":       25,
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	for _, key := range []string{"fact_kind", "scope_id", "document_id", "section_id", "q", "limit"} {
		if got := route.Query[key]; got == "" {
			t.Fatalf("route.Query[%q] = empty, want routed filter", key)
		}
	}
}

func TestListDocumentationFactsRouteIncludesDiagramReadbackFilters(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("list_documentation_facts", map[string]any{
		"fact_kind":   "section",
		"repo":        "repository:r_diagram",
		"source_id":   "doc-source:git:repository:r_diagram",
		"document_id": "doc:git:repository:r_diagram:docs/architecture.mmd",
		"q":           "Documentation API",
		"limit":       float64(10),
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	if got, want := route.Method, "GET"; got != want {
		t.Fatalf("method = %q, want %q", got, want)
	}
	if got, want := route.Path, "/api/v0/documentation/facts"; got != want {
		t.Fatalf("path = %q, want %q", got, want)
	}
	for key, want := range map[string]string{
		"fact_kind":   "section",
		"repo":        "repository:r_diagram",
		"source_id":   "doc-source:git:repository:r_diagram",
		"document_id": "doc:git:repository:r_diagram:docs/architecture.mmd",
		"q":           "Documentation API",
		"limit":       "10",
	} {
		if got := route.Query[key]; got != want {
			t.Fatalf("route.Query[%q] = %#v, want %#v", key, got, want)
		}
	}
}

func TestListDocumentationFindingsSchemaIncludesRoutedFilters(t *testing.T) {
	t.Parallel()

	tools := documentationTools()
	schema := tools[0].InputSchema.(map[string]any)
	properties := schema["properties"].(map[string]any)
	for _, name := range []string{"freshness_state", "updated_since", "scope_id", "generation_id", "repo"} {
		if _, ok := properties[name]; !ok {
			t.Fatalf("list_documentation_findings InputSchema missing routed filter %q", name)
		}
	}
}

func TestListDocumentationFindingsRouteIncludesPersistedScopeFilters(t *testing.T) {
	t.Parallel()

	route, err := resolveRoute("list_documentation_findings", map[string]any{
		"scope_id":      "docs-scope",
		"generation_id": "gen-1",
		"repo":          "acme/api",
	})
	if err != nil {
		t.Fatalf("resolveRoute() error = %v, want nil", err)
	}
	for _, key := range []string{"scope_id", "generation_id", "repo"} {
		if got := route.Query[key]; got == "" {
			t.Fatalf("route.Query[%q] = empty, want routed filter", key)
		}
	}
}

func TestGoal5SearchWorkItemAndCloudFilterRouting(t *testing.T) {
	t.Parallel()

	searchRoute, err := resolveRoute("search_documentation", map[string]any{
		"q":              "failover",
		"source_system":  "confluence",
		"space_key":      "OPS",
		"document_class": "runbook",
		"limit":          float64(20),
	})
	if err != nil || searchRoute.Path != "/api/v0/documentation/search" {
		t.Fatalf("search_documentation = (%#v, %v)", searchRoute, err)
	}
	for k, want := range map[string]string{"q": "failover", "source_system": "confluence", "space_key": "OPS", "document_class": "runbook", "limit": "20"} {
		if got := searchRoute.Query[k]; got != want {
			t.Fatalf("search_documentation query[%q] = %q, want %q", k, got, want)
		}
	}

	for _, toolName := range []string{"list_documentation_facts", "list_documentation_findings"} {
		r, err := resolveRoute(toolName, map[string]any{"source_system": "confluence", "space_key": "OPS", "document_class": "runbook", "limit": float64(15)})
		if err != nil {
			t.Fatalf("resolveRoute(%s) error = %v", toolName, err)
		}
		for k, want := range map[string]string{"source_system": "confluence", "space_key": "OPS", "document_class": "runbook"} {
			if got := r.Query[k]; got != want {
				t.Fatalf("%s query[%q] = %q, want %q", toolName, k, got, want)
			}
		}
	}

	wiList, err := resolveRoute("list_work_items", map[string]any{
		"project_key": "PLAT", "status": "In Progress", "epic_key": "PLAT-1", "label": "vault", "q": "rotation", "limit": float64(25),
	})
	if err != nil || wiList.Path != "/api/v0/work-items" || wiList.Query["project_key"] != "PLAT" || wiList.Query["q"] != "rotation" {
		t.Fatalf("list_work_items = (%#v, %v)", wiList, err)
	}
	wiDetail, err := resolveRoute("get_work_item_detail", map[string]any{"work_item_key": "PLAT-42", "scope_id": "scope:jira:1", "provider": "jira"})
	if err != nil || wiDetail.Path != "/api/v0/work-items/PLAT-42" || wiDetail.Query["scope_id"] != "scope:jira:1" || wiDetail.Query["provider"] != "jira" {
		t.Fatalf("get_work_item_detail = (%#v, %v)", wiDetail, err)
	}

	invRoute, err := resolveRoute("list_cloud_resource_inventory", map[string]any{
		"provider": "gcp", "project_id": "proj-1", "resource_type": "gcp_cloud_run_service", "region": "us-central1", "q": "payments",
	})
	if err != nil || invRoute.Query["resource_type"] != "gcp_cloud_run_service" || invRoute.Query["region"] != "us-central1" || invRoute.Query["q"] != "payments" {
		t.Fatalf("list_cloud_resource_inventory = (%#v, %v)", invRoute, err)
	}
	for _, toolName := range []string{"list_cloud_resources", "count_cloud_resources"} {
		r, err := resolveRoute(toolName, map[string]any{"provider": "gcp", "project_id": "proj-1", "subscription_id": "sub-1"})
		if err != nil || r.Query["project_id"] != "proj-1" || r.Query["subscription_id"] != "sub-1" {
			t.Fatalf("%s = (%#v, %v)", toolName, r, err)
		}
	}

	// F11: non-positive limit must be forwarded verbatim so HTTP 400 rejects it.
	for _, toolName := range []string{"list_work_items", "search_documentation", "list_documentation_facts", "list_documentation_findings"} {
		for _, badLimit := range []float64{0, -5} {
			r, err := resolveRoute(toolName, map[string]any{"limit": badLimit})
			if err != nil {
				t.Fatalf("resolveRoute(%s, limit=%v) error = %v", toolName, badLimit, err)
			}
			want := "0"
			if badLimit < 0 {
				want = "-5"
			}
			if got := r.Query["limit"]; got != want {
				t.Fatalf("%s query[limit] = %q, want %q", toolName, got, want)
			}
		}
	}

	// F11: blank or reserved "evidence" work_item_key fails validation instead of hitting /evidence or /work-items/.
	for _, badKey := range []string{"", "   ", "evidence", "EVIDENCE"} {
		if _, err := resolveRoute("get_work_item_detail", map[string]any{"work_item_key": badKey}); err == nil {
			t.Fatalf("get_work_item_detail(work_item_key=%q) succeeded, want validation error", badKey)
		}
	}
}
