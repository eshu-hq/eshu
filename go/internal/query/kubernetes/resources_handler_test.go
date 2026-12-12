// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

type fakeLiveObjectStore struct {
	rows        []ResourceRow
	summary     ResourceSummary
	lastList    *ResourceFilter
	lastSummary *ResourceSummaryFilter
	lastLookup  *LiveObjectLookup
	calls       int
}

func (f *fakeLiveObjectStore) ListLiveObjects(_ context.Context, filter ResourceFilter) ([]ResourceRow, error) {
	f.calls++
	f.lastList = &filter
	if len(f.rows) > filter.Limit {
		return f.rows[:filter.Limit], nil
	}
	return f.rows, nil
}

func (f *fakeLiveObjectStore) SummarizeLiveObjects(_ context.Context, filter ResourceSummaryFilter) (ResourceSummary, error) {
	f.calls++
	f.lastSummary = &filter
	return f.summary, nil
}

func (f *fakeLiveObjectStore) LookupLiveObjects(_ context.Context, l LiveObjectLookup) ([]ResourceRow, error) {
	f.calls++
	f.lastLookup = &l
	var out []ResourceRow
	for _, r := range f.rows {
		if r.ObjectID == l.ObjectID && (l.ClusterID == "" || r.ClusterID == l.ClusterID) {
			out = append(out, r)
		}
	}
	return out, nil
}

type fakeRepoBinder struct {
	binding RepoBinding
	repo    string
}

func (f *fakeRepoBinder) BindRepoLiveObjects(_ context.Context, repoID string, _ ResourceGrant, _ int) (RepoBinding, error) {
	f.repo = repoID
	return f.binding, nil
}

func liveRow(cluster, ns, kind, name, id string) ResourceRow {
	return ResourceRow{
		ObjectID: id, ClusterID: cluster, Namespace: ns, Kind: kind, Name: name,
		Labels: map[string]string{}, Images: []string{}, Hostnames: []string{}, LBHostnames: []string{},
		ObservedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), ScopeID: "scope-a",
	}
}

func serve(t *testing.T, h *Handler, target string, scoped *auth.AuthContext) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set("Accept", "application/eshu.envelope+json")
	if scoped != nil {
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), *scoped))
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	var body map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	return w, body
}

func TestListResourcesRejectsInvalidInputWithoutQuerying(t *testing.T) {
	t.Parallel()
	for _, target := range []string{
		"/api/v0/kubernetes/resources",
		"/api/v0/kubernetes/resources?limit=0",
		"/api/v0/kubernetes/resources?limit=201",
		"/api/v0/kubernetes/resources?limit=abc",
		"/api/v0/kubernetes/resources?limit=10&label=app",
		"/api/v0/kubernetes/resources?limit=10&label=a=b&label=c=d",
		"/api/v0/kubernetes/resources?limit=10&q=ab",
		"/api/v0/kubernetes/resources?limit=10&cursor=bogus",
	} {
		store := &fakeLiveObjectStore{}
		w, _ := serve(t, &Handler{LiveObjects: store}, target, nil)
		if w.Code != http.StatusBadRequest || store.calls != 0 {
			t.Errorf("%s: status=%d calls=%d, want 400 and no query", target, w.Code, store.calls)
		}
	}
}

func TestListResourcesNilStoreIs503(t *testing.T) {
	t.Parallel()
	w, _ := serve(t, &Handler{}, "/api/v0/kubernetes/resources?limit=5", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", w.Code)
	}
}

func TestListResourcesEmptyScopedGrantSkipsStore(t *testing.T) {
	t.Parallel()
	store := &fakeLiveObjectStore{rows: []ResourceRow{liveRow("c", "n", "Deployment", "api", "o1")}}
	w, body := serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources?limit=5",
		&auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "t"})
	if w.Code != http.StatusOK || store.calls != 0 || strings.Contains(w.Body.String(), "o1") {
		t.Fatalf("status=%d calls=%d body=%s", w.Code, store.calls, w.Body.String())
	}
	if basis := body["truth"].(map[string]any)["basis"]; basis != "no_backend_read" {
		t.Fatalf("basis = %v", basis)
	}
}

func TestListResourcesPagesWithBoundCursor(t *testing.T) {
	t.Parallel()
	store := &fakeLiveObjectStore{rows: []ResourceRow{
		liveRow("c", "n", "Deployment", "a", "o1"),
		liveRow("c", "n", "Deployment", "b", "o2"),
		liveRow("c", "n", "Deployment", "c", "o3"),
	}}
	h := &Handler{LiveObjects: store}
	w, body := serve(t, h, "/api/v0/kubernetes/resources?limit=2&kind=Deployment&label=app=api", &auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope-a"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", w.Code, w.Body.String())
	}
	data := body["data"].(map[string]any)
	if data["truncated"] != true || data["count"].(float64) != 2 || store.lastList.Limit != 3 {
		t.Fatalf("page = %+v limit sent=%d", data, store.lastList.Limit)
	}
	if !store.lastList.Match.HasLabel || store.lastList.Match.LabelKey != "app" || store.lastList.Grant.AllScopes {
		t.Fatalf("filter = %+v", store.lastList)
	}
	resource := data["resources"].([]any)[0].(map[string]any)
	for _, field := range []string{
		"object_id", "cluster_id", "namespace", "kind", "api_version", "name", "labels",
		"desired_replicas", "ready_replicas", "pod_phase", "images", "service_account", "node_name", "hostnames",
		"lb_hostnames", "owning_repo_id", "workload_id", "argocd_app", "observed_at",
	} {
		if _, ok := resource[field]; !ok {
			t.Errorf("resource missing field %q", field)
		}
	}
	if _, ok := resource["scope_id"]; ok {
		t.Error("resource leaked scope_id")
	}
	token := data["next_cursor"].(string)
	w, _ = serve(t, h, "/api/v0/kubernetes/resources?limit=2&kind=Deployment&label=app=api&cursor="+token, nil)
	if w.Code != http.StatusOK || store.lastList.After == nil || store.lastList.After.ObjectID != "o2" {
		t.Fatalf("second page status=%d after=%+v", w.Code, store.lastList.After)
	}
	w, _ = serve(t, h, "/api/v0/kubernetes/resources?limit=2&kind=Service&cursor="+token, nil)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("cursor reused with other filters: status=%d", w.Code)
	}
}

func TestListResourcesRepoFilterUsesGraphBinding(t *testing.T) {
	t.Parallel()
	store := &fakeLiveObjectStore{}
	w, _ := serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources?limit=5&repo_id=repo-1", nil)
	if w.Code != http.StatusServiceUnavailable || store.calls != 0 {
		t.Fatalf("repo_id without binder: status=%d calls=%d", w.Code, store.calls)
	}
	binder := &fakeRepoBinder{binding: RepoBinding{Keys: []ObjectKey{{ClusterID: "c", ObjectID: "o1"}}, Truncated: true}}
	w, body := serve(t, &Handler{LiveObjects: store, RepoBinder: binder}, "/api/v0/kubernetes/resources?limit=5&repo_id=repo-1", nil)
	if w.Code != http.StatusOK || binder.repo != "repo-1" || len(store.lastList.Match.RepoObjectKeys) != 1 {
		t.Fatalf("status=%d binder=%q keys=%v", w.Code, binder.repo, store.lastList.Match.RepoObjectKeys)
	}
	omissions := body["truth"].(map[string]any)["omissions"].([]any)
	if omissions[0].(map[string]any)["section"] != "repo_binding" {
		t.Fatalf("truncated binding not reported: %v", omissions)
	}
}

func TestSummarizeResourcesGroupByAllowlistAndFreshness(t *testing.T) {
	t.Parallel()
	store := &fakeLiveObjectStore{}
	w, _ := serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources/summary?limit=5&group_by=name", nil)
	if w.Code != http.StatusBadRequest || store.calls != 0 {
		t.Fatalf("unknown group_by status=%d calls=%d", w.Code, store.calls)
	}
	observed := time.Date(2026, 12, 2, 3, 4, 5, 0, time.UTC)
	store.summary = ResourceSummary{
		Buckets: []ResourceSummaryBucket{
			{Value: "", Count: 4, LatestObservedAt: observed},
			{Value: "prod", Count: 6, LatestObservedAt: observed},
		},
		TotalBuckets: 2, TotalObjects: 10, MaxObservedAt: observed,
	}
	w, body := serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources/summary?limit=1&group_by=environment&cluster_id=c", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	data := body["data"].(map[string]any)
	if data["truncated"] != true || data["total_objects"].(float64) != 10 || store.lastSummary.Limit != 2 {
		t.Fatalf("summary = %+v", data)
	}
	if bucket := data["buckets"].([]any)[0].(map[string]any); bucket["value"] != "" {
		t.Fatalf("unbound bucket dropped: %v", bucket)
	}
	fresh := body["truth"].(map[string]any)["freshness"].(map[string]any)
	if fresh["state"] != "fresh" || fresh["observed_at"] != "2026-12-02T03:04:05Z" {
		t.Fatalf("freshness = %v", fresh)
	}
	store.summary = ResourceSummary{Buckets: []ResourceSummaryBucket{}}
	_, body = serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources/summary?limit=5&group_by=kind", nil)
	if state := body["truth"].(map[string]any)["freshness"].(map[string]any)["state"]; state != "unavailable" {
		t.Fatalf("empty summary freshness = %v", state)
	}
}

// TestRepoBindingFailureNamesTheFailingRoute pins that a repo_id binding
// failure on the summary route reports the summary failure, not the list
// failure, so an operator reading the 500 body knows which read failed.
func TestRepoBindingFailureNamesTheFailingRoute(t *testing.T) {
	t.Parallel()
	for target, want := range map[string]string{
		"/api/v0/kubernetes/resources?limit=5&repo_id=repo-1":                       listResourcesFailedMessage,
		"/api/v0/kubernetes/resources/summary?limit=5&group_by=kind&repo_id=repo-1": summaryResourcesFailedMessage,
	} {
		h := &Handler{LiveObjects: &fakeLiveObjectStore{}, RepoBinder: errRepoBinder{err: errors.New("graph read failed")}}
		w, _ := serve(t, h, target, nil)
		if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: status=%d body=%s, want 500 naming %q", target, w.Code, w.Body.String(), want)
		}
	}
}

func TestSummarizeResourcesGroupByKindCoversAllPlatformResourceKinds(t *testing.T) {
	t.Parallel()
	observed := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	wantKinds := []string{
		"AppProject",
		"ApplicationSet",
		"Configuration",
		"EC2NodeClass",
		"GrafanaDashboard",
		"GrafanaFolder",
		"NodePool",
		"ProviderConfig",
		"XIRSARole",
	}
	buckets := make([]ResourceSummaryBucket, 0, len(wantKinds))
	for _, k := range wantKinds {
		buckets = append(buckets, ResourceSummaryBucket{
			Value:            k,
			Count:            1,
			LatestObservedAt: observed,
		})
	}
	store := &fakeLiveObjectStore{
		summary: ResourceSummary{
			Buckets:       buckets,
			TotalBuckets:  int64(len(wantKinds)),
			TotalObjects:  int64(len(wantKinds)),
			MaxObservedAt: observed,
		},
	}
	w, body := serve(t, &Handler{LiveObjects: store}, "/api/v0/kubernetes/resources/summary?limit=20&group_by=kind", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if store.lastSummary == nil || store.lastSummary.GroupBy != GroupByKind {
		t.Fatalf("summary filter = %+v, want group_by=kind", store.lastSummary)
	}
	data := body["data"].(map[string]any)
	gotBuckets := data["buckets"].([]any)
	if len(gotBuckets) != len(wantKinds) {
		t.Fatalf("buckets len = %d, want %d: %v", len(gotBuckets), len(wantKinds), gotBuckets)
	}
	for i, want := range wantKinds {
		b := gotBuckets[i].(map[string]any)
		if b["value"] != want || b["count"].(float64) != 1 {
			t.Errorf("bucket[%d] = %v, want value=%q count=1", i, b, want)
		}
	}
	// Verify SQL query generation binds each of the 9 kinds cleanly as a filter parameter.
	for _, k := range wantKinds {
		q, args, err := BuildResourceSummaryQuery(ResourceSummaryFilter{
			GroupBy: GroupByKind,
			Match:   ResourceMatch{Kind: k},
			Grant:   ResourceGrant{AllScopes: true},
			Limit:   20,
		})
		if err != nil {
			t.Fatalf("BuildResourceSummaryQuery(%q): %v", k, err)
		}
		if !strings.Contains(q, "GROUP BY kind") || !strings.Contains(q, "kind = $1") || len(args) != 2 || args[0] != k {
			t.Fatalf("BuildResourceSummaryQuery(%q) = %q args=%v", k, q, args)
		}
	}
}
