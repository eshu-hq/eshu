// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type fakeAssetStore struct {
	rows       []AssetRow
	err        error
	lastList   *AssetFilter
	lastLookup *AssetLookup
	calls      int
}

func (f *fakeAssetStore) ListAssets(_ context.Context, filter AssetFilter) ([]AssetRow, error) {
	f.calls++
	cp := filter
	f.lastList = &cp
	if f.err != nil {
		return nil, f.err
	}
	if len(f.rows) > filter.Limit {
		return f.rows[:filter.Limit], nil
	}
	return f.rows, nil
}

func (f *fakeAssetStore) LookupAssets(_ context.Context, lookup AssetLookup) ([]AssetRow, error) {
	f.calls++
	cp := lookup
	f.lastLookup = &cp
	if f.err != nil {
		return nil, f.err
	}
	want := make(map[AssetKey]struct{}, len(lookup.Keys))
	for _, k := range lookup.Keys {
		want[k] = struct{}{}
	}
	var out []AssetRow
	for _, r := range f.rows {
		if len(lookup.Keys) > 0 {
			if _, ok := want[AssetKey{ScopeID: r.ScopeID, AssetID: r.AssetID}]; !ok {
				continue
			}
		}
		if lookup.AssetID != "" && r.AssetID != lookup.AssetID {
			continue
		}
		if len(lookup.AssetKinds) > 0 && !slices.Contains(lookup.AssetKinds, r.AssetKind) {
			continue
		}
		if !lookup.Grant.AllScopes &&
			!slices.Contains(lookup.Grant.AllowedScopeIDs, r.ScopeID) &&
			!slices.Contains(lookup.Grant.AllowedRepositoryIDs, r.ScopeID) {
			continue
		}
		out = append(out, r)
		if len(out) == lookup.Limit {
			break
		}
	}
	return out, nil
}

type fakeAssetBinder struct {
	workloadBinding AssetBinding
	repoBinding     AssetBinding
	pdBinding       AssetBinding
	nsBinding       AssetBinding
	incidentBinding AssetBinding
	incUIDBinding   AssetBinding
	observedCalls   ObservedCallResult
	err             error
	callsErr        error
	workloadCalled  int
	repoCalled      int
	pdCalled        int
	lastWorkloadID  string
	lastRepoID      string
	lastPDServiceID string
	lastRuleName    string
}

func (f *fakeAssetBinder) BindWorkloadAssets(_ context.Context, workloadID string, _ AssetGrant, _ []string, _ int) (AssetBinding, error) {
	f.workloadCalled++
	f.lastWorkloadID = workloadID
	return f.workloadBinding, f.err
}

func (f *fakeAssetBinder) BindRepoAssets(_ context.Context, repoID string, _ AssetGrant, _ []string, _ int) (AssetBinding, error) {
	f.repoCalled++
	f.lastRepoID = repoID
	return f.repoBinding, f.err
}

func (f *fakeAssetBinder) BindPagerDutyServiceAssets(_ context.Context, serviceID string, _ AssetGrant, _ []string, _ int) (AssetBinding, error) {
	f.pdCalled++
	f.lastPDServiceID = serviceID
	return f.pdBinding, f.err
}

func (f *fakeAssetBinder) BindNamespaceAssets(_ context.Context, _ string, _ AssetGrant, _ []string, _ int) (AssetBinding, error) {
	return f.nsBinding, f.err
}

func (f *fakeAssetBinder) BindIncidentAssets(_ context.Context, serviceID, ruleName string, _ AssetGrant, _ int) (AssetBinding, error) {
	f.lastPDServiceID = serviceID
	f.lastRuleName = ruleName
	return f.incidentBinding, f.err
}

func (f *fakeAssetBinder) BindIncidentUIDAssets(_ context.Context, _ string, _ AssetGrant, _ int) (AssetBinding, error) {
	return f.incUIDBinding, f.err
}

func (f *fakeAssetBinder) ListWorkloadObservedCalls(_ context.Context, _ string, _ AssetGrant, _ int) (ObservedCallResult, error) {
	return f.observedCalls, f.callsErr
}

func (f *fakeAssetBinder) ListRepoObservedCalls(_ context.Context, _ string, _ AssetGrant, _ int) (ObservedCallResult, error) {
	return f.observedCalls, f.callsErr
}

func (f *fakeAssetBinder) ListPagerDutyServiceObservedCalls(_ context.Context, _ string, _ AssetGrant, _ int) (ObservedCallResult, error) {
	return f.observedCalls, f.callsErr
}

func (f *fakeAssetBinder) ListTempoServiceObservedCalls(_ context.Context, _ string, _ AssetGrant, _ int) (ObservedCallResult, error) {
	return f.observedCalls, f.callsErr
}

func sampleRow(kind, provider, inst, title, uid, scope string) AssetRow {
	return AssetRow{
		AssetID:           FormatAssetID(kind, inst, uid),
		AssetKind:         kind,
		Provider:          provider,
		SourceClass:       "observed",
		SourceInstanceID:  inst,
		ProviderObjectUID: uid,
		Title:             title,
		Name:              title,
		Tags:              []string{},
		DatasourceUIDs:    []string{},
		ReferencedMetrics: []string{},
		Labels:            map[string]string{},
		MetadataSummary:   map[string]any{},
		ObservedAt:        time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC),
		ScopeID:           scope,
	}
}

func serveRequest(t *testing.T, h *Handler, target string, scoped *auth.AuthContext) (*httptest.ResponseRecorder, map[string]any) {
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

func TestHandlerThreeEndpointsAndPaginationCursor(t *testing.T) {
	t.Parallel()

	cases := []struct {
		path        string
		responseKey string
		rows        []AssetRow
		wantKinds   []string
	}{
		{
			path:        "/api/v0/observability/dashboards",
			responseKey: "dashboards",
			rows: []AssetRow{
				sampleRow(AssetKindDashboard, "grafana", "g1", "API", "d1", "scope-1"),
				sampleRow(AssetKindDashboard, "grafana", "g1", "DB", "d2", "scope-1"),
			},
			wantKinds: DashboardAssetKinds,
		},
		{
			path:        "/api/v0/observability/rules",
			responseKey: "rules",
			rows: []AssetRow{
				sampleRow(AssetKindAlertRule, "grafana", "g1", "HighErrors", "r1", "scope-1"),
				sampleRow(AssetKindRecordingRule, "mimir", "m1", "ReqRate", "r2", "scope-1"),
			},
			wantKinds: RuleAssetKinds,
		},
		{
			path:        "/api/v0/observability/signals",
			responseKey: "signals",
			rows: []AssetRow{
				sampleRow(AssetKindLogStream, "loki", "l1", "checkout", "s1", "scope-1"),
				sampleRow(AssetKindTracedService, "tempo", "t1", "checkout", "s2", "scope-1"),
			},
			wantKinds: SignalAssetKinds,
		},
	}

	for _, tc := range cases {
		t.Run(tc.responseKey, func(t *testing.T) {
			store := &fakeAssetStore{rows: tc.rows}
			h := &Handler{Assets: store}

			// Default limit is 50 when omitted.
			w, body := serveRequest(t, h, tc.path, nil)
			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body=%s)", w.Code, w.Body.String())
			}
			data := body["data"].(map[string]any)
			if data["limit"].(float64) != DefaultLimit || data["count"].(float64) != 2 || data["truncated"].(bool) {
				t.Fatalf("unexpected default page: %#v", data)
			}
			if !slices.Equal(store.lastList.Match.AssetKinds, tc.wantKinds) {
				t.Fatalf("asset kinds = %v, want %v", store.lastList.Match.AssetKinds, tc.wantKinds)
			}

			// Limit=1 truncates and mints next_cursor.
			w, body = serveRequest(t, h, tc.path+"?limit=1", nil)
			if w.Code != http.StatusOK {
				t.Fatalf("paged status = %d, want 200", w.Code)
			}
			data = body["data"].(map[string]any)
			if !data["truncated"].(bool) || data["count"].(float64) != 1 {
				t.Fatalf("want truncated count=1, got %#v", data)
			}
			cursor, _ := data["next_cursor"].(string)
			if cursor == "" {
				t.Fatal("missing next_cursor on truncated page")
			}
			pm, ok := data["pagination"].(map[string]any)
			if !ok || pm["mode"] != "cursor" || pm["has_more"] != true || pm["next_args"].(map[string]any)["cursor"] != cursor {
				t.Fatalf("truncated pagination = %+v", pm)
			}

			// Following the cursor with the same filters succeeds and forwards After.
			w, _ = serveRequest(t, h, tc.path+"?limit=1&cursor="+cursor, nil)
			if w.Code != http.StatusOK || store.lastList.After == nil || store.lastList.After.AssetID != tc.rows[0].AssetID {
				t.Fatalf("cursor follow status=%d after=%+v", w.Code, store.lastList.After)
			}

			// Changing a filter while keeping the cursor fails closed with 400.
			w, _ = serveRequest(t, h, tc.path+"?limit=1&provider=other&cursor="+cursor, nil)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("cursor filter mismatch status = %d, want 400", w.Code)
			}
		})
	}
}

func TestHandlerValidationRejectsBadInputsWithoutQuerying(t *testing.T) {
	t.Parallel()

	oversized := strings.Repeat("x", FilterMaxBytes+1)
	badTargets := []string{
		"/api/v0/observability/dashboards?limit=0",
		"/api/v0/observability/dashboards?limit=-5",
		"/api/v0/observability/dashboards?limit=201",
		"/api/v0/observability/dashboards?limit=abc",
		"/api/v0/observability/dashboards?q=ab",
		"/api/v0/observability/dashboards?provider=" + oversized,
		"/api/v0/observability/dashboards?asset_kind=alert_rule",
		"/api/v0/observability/rules?asset_kind=dashboard",
		"/api/v0/observability/signals?asset_kind=alert_rule",
		"/api/v0/observability/rules?cursor=not-a-valid-cursor",
	}

	for _, target := range badTargets {
		store := &fakeAssetStore{}
		w, _ := serveRequest(t, &Handler{Assets: store}, target, nil)
		if w.Code != http.StatusBadRequest || store.calls != 0 {
			t.Errorf("%s: status=%d calls=%d, want 400 and 0 calls", target, w.Code, store.calls)
		}
	}
}

func TestHandlerStatusCodes501_503_500_499(t *testing.T) {
	t.Parallel()

	// 501 on local-lightweight profile.
	w, body := serveRequest(t, &Handler{Assets: &fakeAssetStore{}, Profile: querycontract.ProfileLocalLightweight}, "/api/v0/observability/dashboards", nil)
	if w.Code != http.StatusNotImplemented {
		t.Fatalf("501 status = %d, want 501 (body=%#v)", w.Code, body)
	}

	// 503 on nil store.
	w, _ = serveRequest(t, &Handler{}, "/api/v0/observability/rules", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d, want 503", w.Code)
	}

	// 503 on nil binder when graph filter is set.
	store := &fakeAssetStore{}
	w, _ = serveRequest(t, &Handler{Assets: store}, "/api/v0/observability/signals?workload_id=wl-1", nil)
	if w.Code != http.StatusServiceUnavailable || store.calls != 0 {
		t.Fatalf("nil binder status = %d calls = %d, want 503 and 0 calls", w.Code, store.calls)
	}

	// 500 does not leak internal error details.
	store = &fakeAssetStore{err: errors.New("pq: secret password in connection string")}
	w, _ = serveRequest(t, &Handler{Assets: store}, "/api/v0/observability/dashboards", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("store err status = %d, want 500", w.Code)
	}
	if strings.Contains(w.Body.String(), "secret password") || !strings.Contains(w.Body.String(), listDashboardsFailedMessage) {
		t.Fatalf("500 body leaked or wrong message: %s", w.Body.String())
	}

	// 499 on caller context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mux := http.NewServeMux()
	(&Handler{Assets: &fakeAssetStore{err: context.Canceled}}).Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/observability/rules", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != querycontract.StatusClientClosedRequest {
		t.Fatalf("canceled status = %d, want %d", rec.Code, querycontract.StatusClientClosedRequest)
	}
}

func TestHandlerEmptyGrantAndGraphBindingSemantics(t *testing.T) {
	t.Parallel()

	// Empty scoped grant skips both binder and Postgres.
	store := &fakeAssetStore{rows: []AssetRow{sampleRow(AssetKindDashboard, "grafana", "g1", "API", "d1", "scope-1")}}
	binder := &fakeAssetBinder{
		repoBinding: AssetBinding{Keys: []AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g1:d1"}}},
	}
	emptyScoped := &auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "t"}
	w, body := serveRequest(t, &Handler{Assets: store, Binder: binder}, "/api/v0/observability/dashboards?repo_id=repo-1", emptyScoped)
	if w.Code != http.StatusOK || store.calls != 0 || binder.repoCalled != 0 {
		t.Fatalf("empty grant: status=%d storeCalls=%d binderCalls=%d", w.Code, store.calls, binder.repoCalled)
	}
	truth := body["truth"].(map[string]any)
	if truth["basis"] != string(querycontract.TruthBasisNoBackendRead) {
		t.Fatalf("empty grant basis = %#v, want no_backend_read", truth["basis"])
	}

	// Empty graph binding skips Postgres cleanly.
	store = &fakeAssetStore{rows: []AssetRow{sampleRow(AssetKindAlertRule, "grafana", "g1", "R1", "r1", "scope-1")}}
	binder = &fakeAssetBinder{workloadBinding: AssetBinding{Keys: []AssetKey{}}}
	w, body = serveRequest(t, &Handler{Assets: store, Binder: binder}, "/api/v0/observability/rules?workload_id=wl-missing", nil)
	if w.Code != http.StatusOK || store.calls != 0 || binder.workloadCalled != 1 {
		t.Fatalf("empty binding: status=%d storeCalls=%d binderCalls=%d", w.Code, store.calls, binder.workloadCalled)
	}
	data := body["data"].(map[string]any)
	if data["count"].(float64) != 0 {
		t.Fatalf("empty binding count = %#v, want 0", data["count"])
	}

	// Truncated binding records explicit truth.omissions entry with total=GraphBindingMaxAssets.
	boundKey := AssetKey{ScopeID: "scope-1", AssetID: FormatAssetID(AssetKindAlertRule, "g1", "r1")}
	store = &fakeAssetStore{rows: []AssetRow{sampleRow(AssetKindAlertRule, "grafana", "g1", "R1", "r1", "scope-1")}}
	binder = &fakeAssetBinder{
		pdBinding: AssetBinding{Keys: []AssetKey{boundKey}, Truncated: true},
	}
	w, body = serveRequest(t, &Handler{Assets: store, Binder: binder}, "/api/v0/observability/rules?pagerduty_service_id=PSVC1", nil)
	if w.Code != http.StatusOK || store.calls != 1 {
		t.Fatalf("truncated binding: status=%d storeCalls=%d", w.Code, store.calls)
	}
	omissions := body["truth"].(map[string]any)["omissions"].([]any)
	if len(omissions) != 1 || omissions[0].(map[string]any)["section"] != omissionPagerDutyBinding {
		t.Fatalf("omissions = %#v, want %s", omissions, omissionPagerDutyBinding)
	}

	// NotGranted repo binding records repo_binding.not_granted omission and skips Postgres.
	store = &fakeAssetStore{}
	binder = &fakeAssetBinder{repoBinding: AssetBinding{NotGranted: true}}
	w, body = serveRequest(t, &Handler{Assets: store, Binder: binder}, "/api/v0/observability/dashboards?repo_id=repo-secret", &auth.AuthContext{
		Mode: auth.AuthModeScoped, TenantID: "t", AllowedScopeIDs: []string{"scope-1"},
	})
	if w.Code != http.StatusOK || store.calls != 0 {
		t.Fatalf("not_granted: status=%d storeCalls=%d", w.Code, store.calls)
	}
	omissions = body["truth"].(map[string]any)["omissions"].([]any)
	if len(omissions) != 1 || omissions[0].(map[string]any)["section"] != omissionRepoBindingNotGranted {
		t.Fatalf("omissions = %#v, want %s", omissions, omissionRepoBindingNotGranted)
	}

	// Combined graph filters intersect resolved keys before querying Postgres.
	shared := AssetKey{ScopeID: "scope-1", AssetID: FormatAssetID(AssetKindAlertRule, "g1", "shared")}
	onlyWL := AssetKey{ScopeID: "scope-1", AssetID: FormatAssetID(AssetKindAlertRule, "g1", "wl-only")}
	onlyPD := AssetKey{ScopeID: "scope-1", AssetID: FormatAssetID(AssetKindAlertRule, "g1", "pd-only")}
	store = &fakeAssetStore{rows: []AssetRow{sampleRow(AssetKindAlertRule, "grafana", "g1", "Shared", "shared", "scope-1")}}
	binder = &fakeAssetBinder{
		workloadBinding: AssetBinding{Keys: []AssetKey{shared, onlyWL}},
		pdBinding:       AssetBinding{Keys: []AssetKey{shared, onlyPD}},
	}
	w, _ = serveRequest(t, &Handler{Assets: store, Binder: binder}, "/api/v0/observability/rules?workload_id=wl-1&pagerduty_service_id=PSVC1", nil)
	if w.Code != http.StatusOK || store.calls != 1 {
		t.Fatalf("intersect: status=%d calls=%d", w.Code, store.calls)
	}
	if !slices.Equal(store.lastList.Match.BoundKeys, []AssetKey{shared}) {
		t.Fatalf("intersected BoundKeys = %+v, want [%+v]", store.lastList.Match.BoundKeys, shared)
	}
}

func TestHandlerEmitsNamedSpans(t *testing.T) {
	// Not parallel: swaps package-local assetsHandlerTracer seam.
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := assetsHandlerTracer
	assetsHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		assetsHandlerTracer = prev
		_ = tp.Shutdown(context.Background())
	})

	h := &Handler{Assets: &fakeAssetStore{}}
	for _, target := range []string{
		"/api/v0/observability/dashboards",
		"/api/v0/observability/rules",
		"/api/v0/observability/signals",
	} {
		w, _ := serveRequest(t, h, target, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", target, w.Code)
		}
	}

	ended := recorder.Ended()
	got := make([]string, 0, len(ended))
	for _, s := range ended {
		got = append(got, s.Name())
	}
	want := []string{
		SpanQueryObservabilityDashboardsList,
		SpanQueryObservabilityRulesList,
		SpanQueryObservabilitySignalsList,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("emitted spans = %q, want %q", got, want)
	}
}
