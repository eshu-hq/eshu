// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubIncidentObsStore struct {
	rows []obsassets.AssetRow
	err  error
}

func (s *stubIncidentObsStore) ListAssets(context.Context, obsassets.AssetFilter) ([]obsassets.AssetRow, error) {
	return nil, errors.New("not used")
}

func (s *stubIncidentObsStore) LookupAssets(context.Context, obsassets.AssetLookup) ([]obsassets.AssetRow, error) {
	return s.rows, s.err
}

type stubIncidentObsBinder struct {
	binding     obsassets.AssetBinding
	calls       obsassets.ObservedCallResult
	err         error
	lastService string
	lastRule    string
}

func (b *stubIncidentObsBinder) BindWorkloadAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubIncidentObsBinder) BindRepoAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubIncidentObsBinder) BindPagerDutyServiceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubIncidentObsBinder) BindNamespaceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubIncidentObsBinder) BindIncidentAssets(_ context.Context, serviceID, ruleName string, _ obsassets.AssetGrant, _ int) (obsassets.AssetBinding, error) {
	b.lastService = serviceID
	b.lastRule = ruleName
	return b.binding, b.err
}

func (b *stubIncidentObsBinder) BindIncidentUIDAssets(context.Context, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubIncidentObsBinder) ListWorkloadObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubIncidentObsBinder) ListRepoObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubIncidentObsBinder) ListPagerDutyServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

func (b *stubIncidentObsBinder) ListTempoServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

type stubIncidentContextAuthorizer struct{ repos []string }

func (a stubIncidentContextAuthorizer) ResolveDurableIncidentRepositories(context.Context, string, string, string) ([]string, error) {
	return a.repos, nil
}

func baseIncidentSnapshot() model.IncidentContextSnapshot {
	return model.IncidentContextSnapshot{
		Query: model.IncidentContextQuery{
			Provider:           "pagerduty",
			ProviderIncidentID: "P-INC-1",
			ScopeID:            "pd-scope",
			ServiceID:          "P-SVC-1",
			Limit:              25,
		},
		Incident: model.IncidentContextIncident{
			Provider:           "pagerduty",
			ProviderIncidentID: "P-INC-1",
			Title:              "Checkout 5xx spike",
			Service:            model.IncidentContextReference{ID: "P-SVC-1", Summary: "checkout"},
			EscalationPolicy:   model.IncidentContextReference{ID: "P-EP-1", Summary: "checkout-oncall"},
		},
	}
}

func TestIncidentContextAttachesObservabilityAndPagerDutyContext(t *testing.T) {
	t.Parallel()

	obsBinder := &stubIncidentObsBinder{
		binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "obs-scope", AssetID: "alert_rule:prom:high5xx"}}},
		calls: obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{{
			Direction:     "outbound",
			SourceService: "checkout",
			TargetService: "payments",
		}}},
	}
	obsStore := &stubIncidentObsStore{
		rows: []obsassets.AssetRow{{AssetID: "alert_rule:prom:high5xx", AssetKind: obsassets.AssetKindAlertRule, Title: "CheckoutHigh5xx", State: "firing"}},
	}
	fleetStore := &fakeFleetStore{
		entities: []FleetEntityRow{
			{ScopeID: "pd-scope", EntityKind: FleetEntityKindService, EntityID: "P-SVC-1", Name: "checkout", EscalationPolicyID: "P-EP-1"},
			{ScopeID: "pd-scope", EntityKind: FleetEntityKindEscalationPolicy, EntityID: "P-EP-1", Name: "checkout-oncall"},
		},
		incidents: []FleetIncidentRow{
			{ScopeID: "pd-scope", Provider: "pagerduty", IncidentID: "P-INC-1", Title: "Checkout 5xx spike", Status: "triggered", ServiceID: "P-SVC-1", TriggeredByRule: "CheckoutHigh5xx"},
		},
	}
	handler := &IncidentHandler{
		Context:       &recordingIncidentContextStore{snapshot: baseIncidentSnapshot()},
		Fleet:         &FleetHandler{Store: fleetStore, Profile: querycontract.ProfileLocalAuthoritative},
		Observability: obsassets.ObservabilityEnricher{Store: obsStore, Binder: obsBinder},
		IncidentFleet: NewFleetEnricher(fleetStore, nil),
		Profile:       querycontract.ProfileLocalAuthoritative,
	}

	mux := http.NewServeMux()
	handler.Mount(mux)

	// Verify Fleet routes are mounted alongside context route.
	fleetReq := httptest.NewRequest(http.MethodGet, "/api/v0/incidents", nil)
	fleetW := httptest.NewRecorder()
	mux.ServeHTTP(fleetW, fleetReq)
	if fleetW.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/incidents status = %d, want 200; body = %s", fleetW.Code, fleetW.Body.String())
	}

	// Verify incident context attaches both observability and pagerduty_context.
	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/P-INC-1/context", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/v0/incidents/P-INC-1/context status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if obsBinder.lastService != "P-SVC-1" || obsBinder.lastRule != "P-INC-1" {
		t.Fatalf("obsBinder got (%q, %q), want (P-SVC-1, P-INC-1)", obsBinder.lastService, obsBinder.lastRule)
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data := querycontract.MapValue(env, "data")
	obs := querycontract.MapValue(data, "observability")
	if got := querycontract.StringVal(obs, "status"); got != string(obsassets.EnrichmentStatusAttached) {
		t.Fatalf("observability.status = %q, want attached", got)
	}
	if got := querycontract.IntVal(obs, "firing_alert_count"); got != 1 {
		t.Fatalf("observability.firing_alert_count = %d, want 1", got)
	}
	pd := querycontract.MapValue(data, "pagerduty_context")
	if got := querycontract.StringVal(pd, "status"); got != string(FleetSectionAttached) {
		t.Fatalf("pagerduty_context.status = %q, want attached", got)
	}
}

func TestIncidentContextEnrichmentReadFailedIsNonFatal(t *testing.T) {
	t.Parallel()

	handler := &IncidentHandler{
		Context:       &recordingIncidentContextStore{snapshot: baseIncidentSnapshot()},
		Observability: obsassets.ObservabilityEnricher{Store: &stubIncidentObsStore{}, Binder: &stubIncidentObsBinder{err: errors.New("neo4j down")}},
		IncidentFleet: NewFleetEnricher(&fakeFleetStore{err: errors.New("pg down")}, nil),
		Profile:       querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/P-INC-1/context", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 on enrichment read failure; body = %s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data := querycontract.MapValue(env, "data")
	if got := querycontract.StringVal(querycontract.MapValue(data, "observability"), "status"); got != string(obsassets.EnrichmentStatusReadFailed) {
		t.Fatalf("observability.status = %q, want read_failed", got)
	}
	if got := querycontract.StringVal(querycontract.MapValue(data, "pagerduty_context"), "status"); got != string(FleetSectionReadFailed) {
		t.Fatalf("pagerduty_context.status = %q, want read_failed", got)
	}
}

func TestIncidentContextEnrichmentRespectsScopedGrant(t *testing.T) {
	t.Parallel()

	fleetStore := &fakeFleetStore{
		entities: []FleetEntityRow{
			{ScopeID: "pd-scope", EntityKind: FleetEntityKindService, EntityID: "P-SVC-1", Name: "checkout"},
		},
	}
	handler := &IncidentHandler{
		Context:       &recordingIncidentContextStore{snapshot: baseIncidentSnapshot()},
		Authorizer:    stubIncidentContextAuthorizer{repos: []string{"repo-checkout"}},
		Observability: obsassets.ObservabilityEnricher{Store: &stubIncidentObsStore{}, Binder: &stubIncidentObsBinder{}},
		IncidentFleet: NewFleetEnricher(fleetStore, nil),
		Profile:       querycontract.ProfileLocalAuthoritative,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/P-INC-1/context", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		AllowedRepositoryIDs: []string{"repo-checkout"},
	}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	if fleetStore.lastEntity == nil || fleetStore.lastEntity.Grant.AllScopes {
		t.Fatalf("fleetStore.lastEntity.Grant = %+v, want scoped grant", fleetStore.lastEntity)
	}
}
