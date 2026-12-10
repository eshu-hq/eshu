// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/testutil/graph"
)

type stubRepoObsStore struct{ rows []obsassets.AssetRow }

func (s *stubRepoObsStore) ListAssets(context.Context, obsassets.AssetFilter) ([]obsassets.AssetRow, error) {
	return nil, errors.New("not used")
}

func (s *stubRepoObsStore) LookupAssets(context.Context, obsassets.AssetLookup) ([]obsassets.AssetRow, error) {
	return s.rows, nil
}

type stubRepoObsBinder struct{ keys []obsassets.AssetKey }

func (b *stubRepoObsBinder) BindWorkloadAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubRepoObsBinder) BindRepoAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{Keys: b.keys}, nil
}

func (b *stubRepoObsBinder) BindPagerDutyServiceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubRepoObsBinder) BindNamespaceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubRepoObsBinder) BindIncidentAssets(context.Context, string, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubRepoObsBinder) BindIncidentUIDAssets(context.Context, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubRepoObsBinder) ListWorkloadObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubRepoObsBinder) ListRepoObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubRepoObsBinder) ListPagerDutyServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubRepoObsBinder) ListTempoServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

type stubRepoFleetStore struct{ entities []incident.FleetEntityRow }

func (s *stubRepoFleetStore) ListIncidents(context.Context, incident.FleetIncidentFilter) ([]incident.FleetIncidentRow, error) {
	return nil, nil
}

func (s *stubRepoFleetStore) ListPagerDutyEntities(_ context.Context, f incident.FleetEntityFilter) ([]incident.FleetEntityRow, error) {
	var out []incident.FleetEntityRow
	for _, row := range s.entities {
		for _, k := range f.Match.EntityKinds {
			if row.EntityKind == k {
				out = append(out, row)
				break
			}
		}
	}
	return out, nil
}

func TestMountForwardsObservabilityAndIncidentFleetToDeployedInfrastructure(t *testing.T) {
	t.Parallel()

	handler := &Handler{
		Neo4j: graph.FakeRepoGraphReader{
			RunSingleFn: func(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
				return map[string]any{"id": "repo-payments", "name": "payments"}, nil
			},
			RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
				if strings.Contains(cypher, "OWNED_BY_REPO") {
					return []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}}, nil
				}
				return nil, nil
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
		Observability: obsassets.ObservabilityEnricher{
			Store:  &stubRepoObsStore{rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard, Title: "Payments"}}},
			Binder: &stubRepoObsBinder{keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
		},
		IncidentFleet: incident.FleetEnricher{
			Store: &stubRepoFleetStore{entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1", Name: "payments"}}},
			Graph: graph.FakeRepoGraphReader{
				RunFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
					if strings.Contains(cypher, "OWNED_BY_REPO") {
						return []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}}, nil
					}
					return nil, nil
				},
			},
		},
	}

	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/v0/repositories/repo-payments/deployed-infrastructure", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body = %s", w.Code, w.Body.String())
	}
	var env map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	data := querycontract.MapValue(env, "data")
	if got := querycontract.StringVal(querycontract.MapValue(data, "observability"), "status"); got != string(obsassets.EnrichmentStatusAttached) {
		t.Fatalf("observability.status = %q, want attached", got)
	}
	if got := querycontract.StringVal(querycontract.MapValue(data, "incidents"), "status"); got != string(incident.FleetSectionAttached) {
		t.Fatalf("incidents.status = %q, want attached", got)
	}
}
