// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// failingCloudGraphQuery fails the test if any graph read runs. Scoped
// callers must take the grant-enforced Postgres path, never Neo4j.
type failingCloudGraphQuery struct{ t *testing.T }

func (g failingCloudGraphQuery) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	g.t.Fatal("scoped resource-types read called GraphQuery.Run, want Postgres grant path")
	return nil, nil
}

func (g failingCloudGraphQuery) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	g.t.Fatal("scoped resource-types read called GraphQuery.RunSingle, want Postgres grant path")
	return nil, nil
}

func TestBuildCloudResourceTypeSummaryQueryActiveGenerationsDefinedWhenReferenced(t *testing.T) {
	t.Parallel()

	for _, stamped := range []bool{false, true} {
		for _, originStamped := range []bool{false, true} {
			for _, origin := range []string{"", "declared", "applied", "observed"} {
				for _, allScopes := range []bool{true, false} {
					filter := CloudResourceTypeSummaryFilter{ManagementOrigin: origin, AllScopes: allScopes}
					if !allScopes {
						filter.AllowedScopeIDs = []string{"scope:allowed"}
						filter.AllowedRepositoryIDs = []string{"repository:allowed"}
					}
					sql, _ := buildCloudResourceTypeSummaryQuery(filter, stamped, originStamped)
					defined := strings.Contains(sql, "active_generations AS NOT MATERIALIZED")
					referenced := strings.Contains(sql, "JOIN active_generations") ||
						strings.Contains(sql, "active_generations AS ag") ||
						strings.Count(sql, "active_generations") > 1 && strings.Contains(sql, "ag.")
					if referenced && !defined {
						t.Errorf("stamped=%v originStamped=%v origin=%q allScopes=%v: query references active_generations without defining it:\n%s",
							stamped, originStamped, origin, allScopes, sql)
					}
					if strings.Count(sql, "active_generations AS NOT MATERIALIZED") > 1 {
						t.Errorf("stamped=%v originStamped=%v origin=%q allScopes=%v: active_generations CTE defined twice", stamped, originStamped, origin, allScopes)
					}
				}
			}
		}
	}
}

func TestBuildCloudResourceTypesNeo4jQueryBoundedAndDialectClean(t *testing.T) {
	t.Parallel()

	cypher, params := buildCloudResourceTypesNeo4jQuery(cloudResourceListFilter{Provider: "CLOUDFLARE"})
	if !strings.Contains(cypher, "LIMIT $limit") {
		t.Fatalf("cypher missing LIMIT $limit:\n%s", cypher)
	}
	if got := params["limit"]; got != cloudResourceTypeSummaryMaxGroups+1 {
		t.Fatalf("limit param = %v, want %d", got, cloudResourceTypeSummaryMaxGroups+1)
	}
	for _, pg := range []string{"lower(", "nullif("} {
		if strings.Contains(cypher, pg) {
			t.Fatalf("cypher contains Postgres function %q:\n%s", pg, cypher)
		}
	}
	if !strings.Contains(cypher, "toLower(trim(n.collector_kind))") {
		t.Fatalf("cypher provider expr not via summary group expr:\n%s", cypher)
	}
	kinds := cloudResourceProviderCollectorKinds("CLOUDFLARE")
	if len(kinds) != 1 || kinds[0] != "cloudflare" {
		t.Fatalf("CLOUDFLARE collector kinds = %v, want [cloudflare]", kinds)
	}
	sql, _ := buildCloudResourceTypeSummaryQuery(
		CloudResourceTypeSummaryFilter{Provider: "CLOUDFLARE", AllScopes: true}, true, true)
	if !strings.Contains(sql, "collector_kind' = 'cloudflare'") {
		t.Fatalf("CLOUDFLARE owner condition not normalized:\n%s", sql)
	}
}

func TestListCloudResourceTypesExcludeCatalogSupportedFlags(t *testing.T) {
	t.Parallel()

	graph := &stubCloudGraphQuery{rows: []map[string]any{
		typeRow("aws", "ec2", "aws_ec2_instance", 3),
		typeRow("aws", "custom", "aws_unlisted_widget", 1),
	}}
	mux := newResourceTypeHandler(graph, &fakeCloudResourceTypeStore{})
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?include_catalog=false", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", w.Code, w.Body.String())
	}
	types := decodeCloudBody(t, w)["resource_types"].([]any)
	if len(types) != 2 {
		t.Fatalf("resource_types = %d, want 2 observed only", len(types))
	}
	supported := map[string]any{}
	for _, item := range types {
		row := item.(map[string]any)
		supported[row["resource_type"].(string)] = row["supported"]
	}
	if supported["aws_ec2_instance"] != true {
		t.Fatalf("cataloged aws_ec2_instance supported = %v, want true under include_catalog=false", supported["aws_ec2_instance"])
	}
	if supported["aws_unlisted_widget"] != false {
		t.Fatalf("uncataloged aws_unlisted_widget supported = %v, want false", supported["aws_unlisted_widget"])
	}
}

func TestSummarizeIncludeCatalogHonorsResourceTypeFilter(t *testing.T) {
	t.Parallel()

	store := &fakeCloudResourceTypeStore{summary: CloudResourceSummary{
		Total: 5, Groups: []CloudResourceSummaryGroup{{Key: "aws_ec2_instance", Count: 5}},
		TotalGroups: 1, HasTotalGroups: true,
	}}
	mux := newResourceTypeHandler(nil, store)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/cloud/resources/summary?group_by=resource_type&resource_type=aws_ec2_instance&include_catalog=true&limit=500", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", w.Code, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	groups := body["groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("groups = %d, want 1 (resource_type filter bounds catalog merge)", len(groups))
	}
	if scope, _ := body["scope"].(map[string]any); scope["include_catalog"] != "true" {
		t.Fatalf("scope.include_catalog = %v, want true", body["scope"])
	}
}

func TestWriteCloudResourceTypeResponseScanTruncatedLastPageHasNoCursor(t *testing.T) {
	t.Parallel()

	rows := []cloudResourceTypeRow{{Provider: "aws", ServiceKind: "ec2", ResourceType: "aws_ec2_instance", Count: 1, Supported: true}}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types", nil)
	w := httptest.NewRecorder()
	writeCloudResourceTypeResponse(w, req, ProfileProduction, cloudResourceListFilter{}, true, 100, rows, rows, false, true)
	body := decodeCloudBody(t, w)
	if body["truncated"] != true {
		t.Fatalf("truncated = %v, want true (scan truncated)", body["truncated"])
	}
	if _, ok := body["next_cursor"]; ok {
		t.Fatalf("next_cursor present on scan-truncated final page: %v", body["next_cursor"])
	}
	if page, _ := body["pagination"].(map[string]any); page["has_more"] == true {
		t.Fatalf("pagination.has_more = true on final page: %v", page)
	}
}

func TestSummarizeIncludeCatalogScanTruncatedFinalPageHasNoNextOffset(t *testing.T) {
	t.Parallel()

	store := &fakeCloudResourceTypeStore{summary: CloudResourceSummary{
		Total: 5, Groups: []CloudResourceSummaryGroup{{Key: "aws", Count: 5}},
		TotalGroups: 1, HasTotalGroups: false, Truncated: true,
	}}
	mux := newResourceTypeHandler(nil, store)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/cloud/resources/summary?group_by=provider&include_catalog=true&limit=500", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", w.Code, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	if body["truncated"] != true {
		t.Fatalf("truncated = %v, want true (capped)", body["truncated"])
	}
	if _, ok := body["next_offset"]; ok {
		t.Fatalf("next_offset present on final page: %v", body["next_offset"])
	}
}

func TestCloudResourceTypeSpanSourceAttributes(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	provider := trace.NewTracerProvider(trace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	previous := queryHandlerTracer
	queryHandlerTracer = provider.Tracer("resource-types-test")
	t.Cleanup(func() { queryHandlerTracer = previous })

	graph := &stubCloudGraphQuery{rows: []map[string]any{typeRow("aws", "ec2", "aws_ec2_instance", 1)}}
	mux := newResourceTypeHandler(graph, &fakeCloudResourceTypeStore{})
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("neo4j path status = %d; body = %s", w.Code, w.Body.String())
	}
	assertSummarySource(t, recorder, "neo4j")

	store := &fakeCloudResourceTypeStore{typeGroups: []CloudResourceTypeGroup{
		{Provider: "aws", ServiceKind: "ec2", ResourceType: "aws_ec2_instance", Count: 1},
	}}
	mux = newResourceTypeHandler(failingCloudGraphQuery{t: t}, store)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode: AuthModeScoped, TenantID: "tenant-a",
		AllowedRepositoryIDs: []string{"repository:allowed"}, AllowedScopeIDs: []string{"scope:allowed"},
	}))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("postgres path status = %d; body = %s", w.Code, w.Body.String())
	}
	assertSummarySource(t, recorder, "postgres")
}

func TestSummarizeIncludeCatalogProviderRespectsServiceKindFilter(t *testing.T) {
	t.Parallel()

	// ec2 belongs only to aws in the static catalog (not cloudflare).
	store := &fakeCloudResourceTypeStore{summary: CloudResourceSummary{
		Total: 0, Groups: nil, TotalGroups: 0, HasTotalGroups: true,
	}}
	mux := newResourceTypeHandler(nil, store)
	req := httptest.NewRequest(http.MethodGet,
		"/api/v0/cloud/resources/summary?group_by=provider&service_kind=ec2&include_catalog=true&limit=50", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d; body = %s", w.Code, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	groups, _ := body["groups"].([]any)
	if len(groups) != 1 {
		t.Fatalf("groups = %v, want exactly 1 provider group (aws) for service_kind=ec2", groups)
	}
	first, _ := groups[0].(map[string]any)
	if first["key"] != "aws" {
		t.Fatalf("group[0].key = %v, want aws", first["key"])
	}
}

func assertSummarySource(t *testing.T, recorder *tracetest.SpanRecorder, want string) {
	t.Helper()
	for _, span := range recorder.Ended() {
		for _, attr := range span.Attributes() {
			if string(attr.Key) == "eshu.cloud_resource_summary.source" && attr.Value.AsString() == want {
				return
			}
		}
	}
	t.Fatalf("no ended span carries eshu.cloud_resource_summary.source=%q", want)
}
