// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeCloudResourceTypeStore serves canned triple-grouped observed counts
// for the resource-types endpoint and canned single-dimension summaries for
// the include_catalog summary path.
type fakeCloudResourceTypeStore struct {
	stubCloudResourceListStore
	typeGroups []CloudResourceTypeGroup
	typeErr    error
	typeFilter CloudResourceTypeSummaryFilter
	summary    CloudResourceSummary
	summaryErr error
}

func (s *fakeCloudResourceTypeStore) SummarizeCloudResourceTypes(
	_ context.Context,
	filter CloudResourceTypeSummaryFilter,
) (CloudResourceTypeSummary, error) {
	s.typeFilter = filter
	if s.typeErr != nil {
		return CloudResourceTypeSummary{}, s.typeErr
	}
	return CloudResourceTypeSummary{Groups: append([]CloudResourceTypeGroup(nil), s.typeGroups...)}, nil
}

func (s *fakeCloudResourceTypeStore) SummarizeCloudResources(
	_ context.Context,
	_ CloudResourceSummaryFilter,
) (CloudResourceSummary, error) {
	if s.summaryErr != nil {
		return CloudResourceSummary{}, s.summaryErr
	}
	return s.summary, nil
}

func newResourceTypeHandler(graph GraphQuery, store *fakeCloudResourceTypeStore) http.Handler {
	handler := &InfraHandler{Neo4j: graph, CloudResources: store}
	mux := http.NewServeMux()
	handler.Mount(mux)
	return mux
}

func typeRow(provider, serviceKind, resourceType string, count int64) map[string]any {
	return map[string]any{
		"provider":      provider,
		"service_kind":  serviceKind,
		"resource_type": resourceType,
		"count":         count,
	}
}

func TestListCloudResourceTypesNeo4jMergesCatalogZeros(t *testing.T) {
	t.Parallel()

	graph := &stubCloudGraphQuery{rows: []map[string]any{
		typeRow("aws", "ec2", "aws_ec2_instance", 3),
	}}
	store := &fakeCloudResourceTypeStore{}
	mux := newResourceTypeHandler(graph, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?limit=500", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	types, ok := body["resource_types"].([]any)
	if !ok || len(types) == 0 {
		t.Fatalf("resource_types = %#v, want merged catalog rows", body["resource_types"])
	}
	first := types[0].(map[string]any)
	if got, want := first["provider"], "aws"; got != want {
		t.Fatalf("first provider = %v, want %v (canonical order)", got, want)
	}
	// The observed ec2 instance row must carry its count and supported=true.
	found := false
	zeroOnPageOne := false
	for _, item := range types {
		row := item.(map[string]any)
		if row["resource_type"] == "aws_ec2_instance" {
			found = true
			if got, want := row["count"], float64(3); got != want {
				t.Fatalf("aws_ec2_instance count = %v, want %v", got, want)
			}
			if got := row["supported"]; got != true {
				t.Fatalf("aws_ec2_instance supported = %v, want true", got)
			}
		}
		if row["resource_type"] == "aws_ec2_ami" {
			zeroOnPageOne = true
			if got := row["count"]; got != float64(0) {
				t.Fatalf("catalog zero count = %v, want 0", got)
			}
		}
	}
	if !found {
		t.Fatal("observed aws_ec2_instance missing from merged rows")
	}
	if !zeroOnPageOne {
		t.Fatal("catalog zero row (aws_ec2_ami) missing with include_catalog default true")
	}
	if got := body["total_types"]; got == nil {
		t.Fatal("total_types missing")
	}
}

func TestListCloudResourceTypesExcludeCatalogOmitsZeros(t *testing.T) {
	t.Parallel()

	graph := &stubCloudGraphQuery{rows: []map[string]any{
		typeRow("aws", "ec2", "aws_ec2_instance", 3),
	}}
	mux := newResourceTypeHandler(graph, &fakeCloudResourceTypeStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?include_catalog=false", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	types := body["resource_types"].([]any)
	if got, want := len(types), 1; got != want {
		t.Fatalf("resource_types count = %d, want %d (observed only)", got, want)
	}
	if got, want := types[0].(map[string]any)["resource_type"], "aws_ec2_instance"; got != want {
		t.Fatalf("resource_type = %v, want %v", got, want)
	}
}

func TestListCloudResourceTypesKeysetPagesZeroRow(t *testing.T) {
	t.Parallel()

	graph := &stubCloudGraphQuery{rows: []map[string]any{
		typeRow("aws", "ec2", "aws_ec2_instance", 1),
	}}
	store := &fakeCloudResourceTypeStore{}
	mux := newResourceTypeHandler(graph, store)

	// Page 1 with limit=1 over the merged (observed + catalog) ordering.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?provider=aws&service_kind=ec2&limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	first := decodeCloudBody(t, w)
	types := first["resource_types"].([]any)
	if got, want := len(types), 1; got != want {
		t.Fatalf("page 1 size = %d, want %d", got, want)
	}
	if got := first["truncated"]; got != true {
		t.Fatalf("page 1 truncated = %v, want true", got)
	}
	cursor, ok := first["next_cursor"].(map[string]any)
	if !ok {
		t.Fatalf("page 1 next_cursor = %#v, want triple cursor", first["next_cursor"])
	}
	// Page 2 continues from the cursor and must surface a catalog zero row.
	after := "after_provider=" + cursor["after_provider"].(string) +
		"&after_service_kind=" + cursor["after_service_kind"].(string) +
		"&after_resource_type=" + cursor["after_resource_type"].(string)
	req = httptest.NewRequest(http.MethodGet,
		"/api/v0/cloud/resource-types?provider=aws&service_kind=ec2&limit=1&"+after, nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("page 2 status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	second := decodeCloudBody(t, w)
	types = second["resource_types"].([]any)
	if got, want := len(types), 1; got != want {
		t.Fatalf("page 2 size = %d, want %d", got, want)
	}
	// total_types must count the merged set, not the page.
	if first["total_types"] != second["total_types"] {
		t.Fatalf("total_types changed across pages: %v vs %v", first["total_types"], second["total_types"])
	}
}

func TestListCloudResourceTypesEmptyGrantSeesNothing(t *testing.T) {
	t.Parallel()

	graph := &stubCloudGraphQuery{rows: []map[string]any{
		typeRow("aws", "ec2", "aws_ec2_instance", 3),
	}}
	mux := newResourceTypeHandler(graph, &fakeCloudResourceTypeStore{})

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		AllowedRepositoryIDs: []string{},
		AllowedScopeIDs:      []string{},
	}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	if types, ok := body["resource_types"].([]any); !ok || len(types) != 0 {
		t.Fatalf("resource_types = %#v, want empty for empty grant", body["resource_types"])
	}
}

func TestListCloudResourceTypesScopedGrantEnforced(t *testing.T) {
	t.Parallel()

	store := &fakeCloudResourceTypeStore{typeGroups: []CloudResourceTypeGroup{
		{Provider: "aws", ServiceKind: "ec2", ResourceType: "aws_ec2_instance", Count: 2},
	}}
	mux := newResourceTypeHandler(failingCloudGraphQuery{t: t}, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resource-types?limit=500", nil)
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode:                 AuthModeScoped,
		TenantID:             "tenant-a",
		AllowedRepositoryIDs: []string{"repository:allowed"},
		AllowedScopeIDs:      []string{"scope:allowed"},
	}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	if store.typeFilter.AllScopes {
		t.Fatal("store AllScopes = true, want grant-enforced read for scoped caller")
	}
	if len(store.typeFilter.AllowedRepositoryIDs) != 1 || store.typeFilter.AllowedRepositoryIDs[0] != "repository:allowed" {
		t.Fatalf("store AllowedRepositoryIDs = %#v, want scoped grant", store.typeFilter.AllowedRepositoryIDs)
	}
	// Catalog zero-count rows still merge for the partial grant (they carry
	// no tenant data), but the observed counts stay grant-enforced.
	body := decodeCloudBody(t, w)
	types := body["resource_types"].([]any)
	if len(types) == 0 {
		t.Fatal("resource_types empty, want grant-enforced counts plus catalog zeros")
	}
	foundObserved := false
	for _, item := range types {
		if item.(map[string]any)["resource_type"] == "aws_ec2_instance" {
			foundObserved = true
		}
	}
	if !foundObserved {
		t.Fatal("grant-enforced observed row missing for partial-grant caller")
	}
}

func TestSummarizeCloudResourcesIncludeCatalogMergesZeros(t *testing.T) {
	t.Parallel()

	store := &fakeCloudResourceTypeStore{
		summary: CloudResourceSummary{
			Total:          5,
			Groups:         []CloudResourceSummaryGroup{{Key: "ec2", Count: 5}},
			TotalGroups:    1,
			HasTotalGroups: true,
		},
	}
	mux := newResourceTypeHandler(nil, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=service_kind&include_catalog=true&limit=1", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	first := decodeCloudBody(t, w)
	if got := first["truncated"]; got != true {
		t.Fatalf("truncated = %v, want true (catalog zeros widen the group set)", got)
	}
	// Page 2 must surface a catalog zero-count service_kind row.
	req = httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=service_kind&include_catalog=true&limit=1&offset=1", nil)
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("page 2 status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	second := decodeCloudBody(t, w)
	groups := second["groups"].([]any)
	if got, want := len(groups), 1; got != want {
		t.Fatalf("page 2 groups = %d, want %d", got, want)
	}
	if got := groups[0].(map[string]any)["count"]; got != float64(0) {
		t.Fatalf("page 2 count = %v, want catalog zero", got)
	}
	if first["total"] != second["total"] {
		t.Fatalf("total changed across pages: %v vs %v", first["total"], second["total"])
	}
}

func TestSummarizeCloudResourcesServiceKindGroupBy(t *testing.T) {
	t.Parallel()

	store := &fakeCloudResourceTypeStore{
		summary: CloudResourceSummary{
			Total:          5,
			Groups:         []CloudResourceSummaryGroup{{Key: "ec2", Count: 5}},
			TotalGroups:    1,
			HasTotalGroups: true,
		},
	}
	mux := newResourceTypeHandler(nil, store)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/resources/summary?group_by=service_kind", nil)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if got, want := w.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, w.Body.String())
	}
	body := decodeCloudBody(t, w)
	if got, want := body["group_by"], "service_kind"; got != want {
		t.Fatalf("group_by = %v, want %v", got, want)
	}
	groups := body["groups"].([]any)
	if got, want := len(groups), 1; got != want {
		t.Fatalf("groups = %d, want %d", got, want)
	}
}
