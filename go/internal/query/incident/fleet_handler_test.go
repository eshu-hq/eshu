// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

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

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type fakeFleetStore struct {
	incidents     []FleetIncidentRow
	entities      []FleetEntityRow
	err           error
	lastIncident  *FleetIncidentFilter
	lastEntity    *FleetEntityFilter
	incidentCalls int
	entityCalls   int
}

func (f *fakeFleetStore) ListIncidents(_ context.Context, filter FleetIncidentFilter) ([]FleetIncidentRow, error) {
	f.incidentCalls++
	f.lastIncident = &filter
	if f.err != nil {
		return nil, f.err
	}
	if len(f.incidents) > filter.Limit {
		return f.incidents[:filter.Limit], nil
	}
	return f.incidents, nil
}

func (f *fakeFleetStore) ListPagerDutyEntities(_ context.Context, filter FleetEntityFilter) ([]FleetEntityRow, error) {
	f.entityCalls++
	f.lastEntity = &filter
	if f.err != nil {
		return nil, f.err
	}
	if len(f.entities) > filter.Limit {
		return f.entities[:filter.Limit], nil
	}
	return f.entities, nil
}

func serveFleet(t *testing.T, h *FleetHandler, target string, scoped *auth.AuthContext) (*httptest.ResponseRecorder, map[string]any) {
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

func TestFleetHandlerIncidentsPaginationAndCursorRoundTrip(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC)
	store := &fakeFleetStore{
		incidents: []FleetIncidentRow{
			{ScopeID: "pd:prod", Provider: "pagerduty", IncidentID: "PINC-1", Title: "db error", Status: "triggered", TeamIDs: []string{}, TeamNames: []string{}, CreatedAt: &t1, ObservedAt: t1},
			{ScopeID: "pd:prod", Provider: "pagerduty", IncidentID: "PINC-2", Title: "api error", Status: "triggered", TeamIDs: []string{}, TeamNames: []string{}, CreatedAt: &t2, ObservedAt: t2},
		},
	}
	h := &FleetHandler{Store: store, Profile: querycontract.ProfileProduction}
	w, body := serveFleet(t, h, "/api/v0/incidents?status=triggered&limit=1", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	data := body["data"].(map[string]any)
	if got := int(data["count"].(float64)); got != 1 {
		t.Fatalf("count = %d, want 1", got)
	}
	if truncated := data["truncated"].(bool); !truncated {
		t.Fatal("truncated = false, want true")
	}
	cursor, ok := data["next_cursor"].(string)
	if !ok || cursor == "" {
		t.Fatalf("missing next_cursor in %#v", data)
	}
	pm, ok := data["pagination"].(map[string]any)
	if !ok || pm["mode"] != "cursor" || pm["has_more"] != true || pm["next_args"].(map[string]any)["cursor"] != cursor {
		t.Fatalf("incidents pagination = %+v", pm)
	}
	truth := body["truth"].(map[string]any)
	if got := truth["capability"]; got != CapabilityListIncidents {
		t.Fatalf("truth.capability = %v, want %q", got, CapabilityListIncidents)
	}

	// Page 2 with matching filters decodes cursor and passes After to store.
	w2, _ := serveFleet(t, h, "/api/v0/incidents?status=triggered&limit=1&cursor="+cursor, nil)
	if w2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, want 200; body=%s", w2.Code, w2.Body.String())
	}
	if store.lastIncident == nil || store.lastIncident.After == nil || store.lastIncident.After.IncidentID != "PINC-1" {
		t.Fatalf("page 2 After = %+v, want PINC-1", store.lastIncident)
	}

	// Page 2 with changed filter rejects cursor with 400.
	wBad, _ := serveFleet(t, h, "/api/v0/incidents?status=resolved&limit=1&cursor="+cursor, nil)
	if wBad.Code != http.StatusBadRequest {
		t.Fatalf("mismatched filter cursor status = %d, want 400", wBad.Code)
	}
}

func TestFleetHandlerPagerDutyServicesPoliciesAndRedactedOnCall(t *testing.T) {
	t.Parallel()

	obs := time.Date(2026, 12, 10, 14, 0, 0, 0, time.UTC)

	t.Run("services", func(t *testing.T) {
		store := &fakeFleetStore{
			entities: []FleetEntityRow{{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindService, EntityID: "PSVC1",
				Provider: "pagerduty", Name: "checkout-api", ServiceID: "PSVC1",
				EscalationPolicyID: "PEP1", EscalationPolicyName: "Primary",
				ServiceType: "service", TeamIDs: []string{"PT1"}, TeamNames: []string{"Core"},
				MetadataSummary: map[string]any{"status": "active", "alert_creation": "create_alerts_and_incidents"},
				ObservedAt:      obs,
			}},
		}
		w, body := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents/services?service_id=PSVC1", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		if store.lastEntity.Limit != FleetDefaultLimit+1 {
			t.Fatalf("default limit sent to store = %d, want %d", store.lastEntity.Limit, FleetDefaultLimit+1)
		}
		data := body["data"].(map[string]any)
		services := data["services"].([]any)
		if len(services) != 1 {
			t.Fatalf("services = %#v, want 1", services)
		}
		if pm, ok := data["pagination"].(map[string]any); !ok || pm["mode"] != "cursor" || pm["total_count"].(float64) != 1 || pm["total_count_accuracy"] != "exact" {
			t.Fatalf("services pagination = %+v", data["pagination"])
		}
	})

	t.Run("escalation-policies", func(t *testing.T) {
		store := &fakeFleetStore{
			entities: []FleetEntityRow{{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindEscalationPolicy, EntityID: "PEP1",
				Provider: "pagerduty", Name: "Primary", EscalationPolicyID: "PEP1",
				ServiceID: "PSVC1", ServiceName: "checkout-api",
				TeamIDs: []string{"PT1"}, TeamNames: []string{"Core"},
				MetadataSummary: map[string]any{"num_loops": float64(3), "service_ids": []any{"PSVC1", "PSVC2"}},
				ObservedAt:      obs,
			}},
		}
		w, body := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents/escalation-policies?service_id=PSVC1", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		data := body["data"].(map[string]any)
		policies := data["escalation_policies"].([]any)
		if len(policies) != 1 {
			t.Fatalf("escalation_policies = %#v, want 1", policies)
		}
		p0 := policies[0].(map[string]any)
		if int(p0["num_loops"].(float64)) != 3 {
			t.Fatalf("num_loops = %v, want 3", p0["num_loops"])
		}
	})

	t.Run("oncall-redacts-contact-info", func(t *testing.T) {
		store := &fakeFleetStore{
			entities: []FleetEntityRow{{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindSchedule, EntityID: "PSCH1",
				Provider: "pagerduty", Name: "Primary On-Call", EscalationPolicyID: "PEP1",
				TeamIDs: []string{"PT1"}, TeamNames: []string{"Core"},
				MetadataSummary: map[string]any{
					"time_zone":             "America/New_York",
					"escalation_policy_ids": []any{"PEP1", "PEP2"},
					"current_on_calls": []any{
						map[string]any{
							"user_id":              "PUSER1",
							"display_name":         "Ada Lovelace",
							"escalation_level":     float64(1),
							"escalation_policy_id": "PEP1",
							"start":                "2026-12-10T00:00:00Z",
							"end":                  "2026-12-17T00:00:00Z",
							"email":                "ada.private@example.com",
							"phone":                "+1-555-0100",
							"sms":                  "+1-555-0199",
						},
					},
					"routing_key": "secret-routing-key",
				},
				ObservedAt: obs,
			}},
		}
		w, body := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents/oncall?schedule_id=PSCH1", nil)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", w.Code, w.Body.String())
		}
		raw := w.Body.String()
		for _, forbidden := range []string{"ada.private@example.com", "+1-555-0100", "+1-555-0199", "secret-routing-key"} {
			if strings.Contains(raw, forbidden) {
				t.Fatalf("response leaked sensitive field %q: %s", forbidden, raw)
			}
		}
		data := body["data"].(map[string]any)
		schedules := data["schedules"].([]any)
		if len(schedules) != 1 {
			t.Fatalf("schedules = %#v, want 1", schedules)
		}
		s0 := schedules[0].(map[string]any)
		if s0["time_zone"] != "America/New_York" {
			t.Fatalf("time_zone = %v, want America/New_York", s0["time_zone"])
		}
		onCalls := s0["current_on_calls"].([]any)
		if len(onCalls) != 1 || onCalls[0].(map[string]any)["display_name"] != "Ada Lovelace" {
			t.Fatalf("current_on_calls = %#v, want Ada Lovelace", onCalls)
		}
	})
}

func TestFleetHandlerRejectsBadInputWith400(t *testing.T) {
	t.Parallel()

	for _, target := range []string{
		"/api/v0/incidents?limit=0",
		"/api/v0/incidents?limit=201",
		"/api/v0/incidents?limit=abc",
		"/api/v0/incidents?q=ab",
		"/api/v0/incidents?since=not-a-date",
		"/api/v0/incidents?until=not-a-date",
		"/api/v0/incidents?since=2026-12-10T00:00:00Z&until=2026-12-01T00:00:00Z",
		"/api/v0/incidents?cursor=bogus",
		"/api/v0/incidents/services?q=ab",
		"/api/v0/incidents/services?limit=201",
		"/api/v0/incidents/escalation-policies?cursor=bogus",
		"/api/v0/incidents/oncall?limit=-1",
	} {
		store := &fakeFleetStore{}
		w, _ := serveFleet(t, &FleetHandler{Store: store}, target, nil)
		if w.Code != http.StatusBadRequest || store.incidentCalls != 0 || store.entityCalls != 0 {
			t.Errorf("%s: status=%d calls=(%d,%d), want 400 with 0 store calls", target, w.Code, store.incidentCalls, store.entityCalls)
		}
	}
}

func TestFleetHandlerProfile501AndNilStore503(t *testing.T) {
	t.Parallel()

	routes := []string{
		"/api/v0/incidents",
		"/api/v0/incidents/services",
		"/api/v0/incidents/escalation-policies",
		"/api/v0/incidents/oncall",
	}
	for _, route := range routes {
		w501, _ := serveFleet(t, &FleetHandler{Store: &fakeFleetStore{}, Profile: querycontract.ProfileLocalLightweight}, route, nil)
		if w501.Code != http.StatusNotImplemented {
			t.Errorf("%s local_lightweight status = %d, want 501", route, w501.Code)
		}
		w503, _ := serveFleet(t, &FleetHandler{Store: nil, Profile: querycontract.ProfileProduction}, route, nil)
		if w503.Code != http.StatusServiceUnavailable {
			t.Errorf("%s nil store status = %d, want 503", route, w503.Code)
		}
	}
}

func TestFleetHandlerScopedGrantsEmptyAndPopulated(t *testing.T) {
	t.Parallel()

	emptyScope := &auth.AuthContext{
		Mode:     auth.AuthModeScoped,
		TenantID: "t",
	}
	routes := []struct {
		path string
		key  string
	}{
		{"/api/v0/incidents", "incidents"},
		{"/api/v0/incidents/services", "services"},
		{"/api/v0/incidents/escalation-policies", "escalation_policies"},
		{"/api/v0/incidents/oncall", "schedules"},
	}
	for _, tc := range routes {
		store := &fakeFleetStore{
			incidents: []FleetIncidentRow{{IncidentID: "secret"}},
			entities:  []FleetEntityRow{{EntityID: "secret"}},
		}
		w, body := serveFleet(t, &FleetHandler{Store: store}, tc.path, emptyScope)
		if w.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200", tc.path, w.Code)
		}
		if store.incidentCalls != 0 || store.entityCalls != 0 {
			t.Fatalf("%s queried store with empty grant", tc.path)
		}
		data := body["data"].(map[string]any)
		items, ok := data[tc.key].([]any)
		if !ok || len(items) != 0 {
			t.Fatalf("%s data[%q] = %#v, want empty non-nil array", tc.path, tc.key, data[tc.key])
		}
		truth := body["truth"].(map[string]any)
		if truth["basis"] != string(querycontract.TruthBasisNoBackendRead) {
			t.Fatalf("%s truth.basis = %v, want no_backend_read", tc.path, truth["basis"])
		}
	}

	// Positive pair: scoped caller with granted scope forwards narrowed FleetGrant.
	grantedScope := &auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		TenantID:        "t",
		AllowedScopeIDs: []string{"pd:prod"},
	}
	store := &fakeFleetStore{
		incidents: []FleetIncidentRow{{
			ScopeID: "pd:prod", Provider: "pagerduty", IncidentID: "PINC-OK",
			TeamIDs: []string{}, TeamNames: []string{}, ObservedAt: time.Now().UTC(),
		}},
	}
	w, _ := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents", grantedScope)
	if w.Code != http.StatusOK || store.incidentCalls != 1 || store.lastIncident.Grant.AllScopes ||
		!slices.Equal(store.lastIncident.Grant.AllowedScopeIDs, []string{"pd:prod"}) {
		t.Fatalf("granted scoped read: status=%d calls=%d grant=%+v", w.Code, store.incidentCalls, store.lastIncident)
	}
}

func TestFleetHandlerStoreFailureReturns500AndHidesBackendError(t *testing.T) {
	t.Parallel()

	secretErr := errors.New("pq: password authentication failed for host db-internal.local")
	store := &fakeFleetStore{err: secretErr}
	w, _ := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents", nil)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
	if strings.Contains(w.Body.String(), "db-internal.local") {
		t.Fatalf("500 response leaked backend error: %s", w.Body.String())
	}

	wEnt, _ := serveFleet(t, &FleetHandler{Store: store}, "/api/v0/incidents/services", nil)
	if wEnt.Code != http.StatusInternalServerError {
		t.Fatalf("services status = %d, want 500", wEnt.Code)
	}
	if strings.Contains(wEnt.Body.String(), "db-internal.local") {
		t.Fatalf("services 500 response leaked backend error: %s", wEnt.Body.String())
	}

	// Client-canceled request returns 499 instead of 500.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	mux := http.NewServeMux()
	(&FleetHandler{Store: &fakeFleetStore{err: context.Canceled}}).Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != querycontract.StatusClientClosedRequest {
		t.Fatalf("client cancel status = %d, want %d", rec.Code, querycontract.StatusClientClosedRequest)
	}
}

type noopContextStore struct{}

func (noopContextStore) ReadIncidentContext(context.Context, model.IncidentContextFilter) (model.IncidentContextSnapshot, error) {
	return model.IncidentContextSnapshot{}, model.ErrIncidentContextNotFound
}

func TestFleetHandlerRoutesCoexistWithIncidentContextRoute(t *testing.T) {
	t.Parallel()

	mux := http.NewServeMux()
	(&IncidentHandler{Context: noopContextStore{}, Profile: querycontract.ProfileProduction}).Mount(mux)
	(&FleetHandler{Store: &fakeFleetStore{}, Profile: querycontract.ProfileProduction}).Mount(mux)

	for _, path := range []string{
		"/api/v0/incidents",
		"/api/v0/incidents/services",
		"/api/v0/incidents/escalation-policies",
		"/api/v0/incidents/oncall",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Errorf("%s status = %d, want 200", path, w.Code)
		}
	}
	reqCtx := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PINC-9/context", nil)
	wCtx := httptest.NewRecorder()
	mux.ServeHTTP(wCtx, reqCtx)
	if wCtx.Code != http.StatusNotFound {
		t.Fatalf("/context status = %d, want 404 from IncidentHandler", wCtx.Code)
	}
}
