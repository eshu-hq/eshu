// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package entity

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubStoryObsStore struct {
	rows []obsassets.AssetRow
	err  error
}

func (s *stubStoryObsStore) ListAssets(context.Context, obsassets.AssetFilter) ([]obsassets.AssetRow, error) {
	return nil, errors.New("not used")
}

func (s *stubStoryObsStore) LookupAssets(context.Context, obsassets.AssetLookup) ([]obsassets.AssetRow, error) {
	return s.rows, s.err
}

type stubStoryObsBinder struct {
	binding   obsassets.AssetBinding
	calls     obsassets.ObservedCallResult
	err       error
	lastBound string
}

func (b *stubStoryObsBinder) BindWorkloadAssets(_ context.Context, workloadID string, grant obsassets.AssetGrant, _ []string, _ int) (obsassets.AssetBinding, error) {
	b.lastBound = "workload:" + workloadID
	if grant.Empty() {
		return obsassets.AssetBinding{NotGranted: true}, nil
	}
	return b.binding, b.err
}

func (b *stubStoryObsBinder) BindRepoAssets(_ context.Context, repoID string, grant obsassets.AssetGrant, _ []string, _ int) (obsassets.AssetBinding, error) {
	b.lastBound = "repo:" + repoID
	if grant.Empty() {
		return obsassets.AssetBinding{NotGranted: true}, nil
	}
	return b.binding, b.err
}

func (b *stubStoryObsBinder) BindPagerDutyServiceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubStoryObsBinder) BindNamespaceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubStoryObsBinder) BindIncidentAssets(context.Context, string, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubStoryObsBinder) BindIncidentUIDAssets(context.Context, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubStoryObsBinder) ListWorkloadObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

func (b *stubStoryObsBinder) ListRepoObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

func (b *stubStoryObsBinder) ListPagerDutyServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

func (b *stubStoryObsBinder) ListTempoServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

type stubStoryFleetStore struct {
	entities  []incident.FleetEntityRow
	incidents []incident.FleetIncidentRow
	err       error
}

func (s *stubStoryFleetStore) ListIncidents(context.Context, incident.FleetIncidentFilter) ([]incident.FleetIncidentRow, error) {
	return s.incidents, s.err
}

func (s *stubStoryFleetStore) ListPagerDutyEntities(_ context.Context, f incident.FleetEntityFilter) ([]incident.FleetEntityRow, error) {
	if s.err != nil {
		return nil, s.err
	}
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

type stubStoryFleetGraph struct {
	rows []map[string]any
	err  error
}

func (g *stubStoryFleetGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if g.err != nil {
		return nil, g.err
	}
	if strings.Contains(cypher, "SUPPORTS_WORKLOAD") || strings.Contains(cypher, "OWNED_BY_REPO") {
		return g.rows, nil
	}
	return nil, nil
}

func (g *stubStoryFleetGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestAttachServiceStoryObservabilityAndIncidents(t *testing.T) {
	t.Parallel()

	t.Run("attached via workload id", func(t *testing.T) {
		t.Parallel()
		binder := &stubStoryObsBinder{
			binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
		}
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubStoryObsStore{rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard, Title: "Checkout Latency"}}},
				Binder: binder,
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubStoryFleetStore{
					entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1", Name: "checkout"}},
				},
				Graph: &stubStoryFleetGraph{
					rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}},
				},
			},
		}
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(context.Background(), workloadCtx, "service_story", "workload:checkout", "repo-checkout")

		if binder.lastBound != "workload:workload:checkout" {
			t.Fatalf("binder.lastBound = %q, want workload:workload:checkout", binder.lastBound)
		}
		obs := querycontract.MapValue(workloadCtx, "observability")
		if got := querycontract.StringVal(obs, "status"); got != string(obsassets.EnrichmentStatusAttached) {
			t.Fatalf("observability.status = %q, want attached", got)
		}
		inc := querycontract.MapValue(workloadCtx, "incidents")
		if got := querycontract.StringVal(inc, "status"); got != string(incident.FleetSectionAttached) {
			t.Fatalf("incidents.status = %q, want attached", got)
		}
	})

	t.Run("falls back to repo id when workload id empty", func(t *testing.T) {
		t.Parallel()
		binder := &stubStoryObsBinder{
			binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
		}
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubStoryObsStore{rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard, Title: "Checkout Latency"}}},
				Binder: binder,
			},
		}
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(context.Background(), workloadCtx, "service_story", "", "repo-checkout")
		if binder.lastBound != "repo:repo-checkout" {
			t.Fatalf("binder.lastBound = %q, want repo:repo-checkout", binder.lastBound)
		}
	})

	t.Run("empty no_binding omitted", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubStoryObsStore{},
				Binder: &stubStoryObsBinder{},
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubStoryFleetStore{},
				Graph: &stubStoryFleetGraph{},
			},
		}
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(context.Background(), workloadCtx, "service_story", "workload:checkout", "repo-checkout")
		if _, ok := workloadCtx["observability"]; ok {
			t.Fatalf("observability attached on no_binding: %#v", workloadCtx["observability"])
		}
		if _, ok := workloadCtx["incidents"]; ok {
			t.Fatalf("incidents attached on no_binding: %#v", workloadCtx["incidents"])
		}
	})

	t.Run("read_failed non-fatal attaches status", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubStoryObsStore{},
				Binder: &stubStoryObsBinder{err: errors.New("neo4j down")},
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubStoryFleetStore{},
				Graph: &stubStoryFleetGraph{err: errors.New("neo4j down")},
			},
		}
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(context.Background(), workloadCtx, "service_story", "workload:checkout", "repo-checkout")
		if got := querycontract.StringVal(querycontract.MapValue(workloadCtx, "observability"), "status"); got != string(obsassets.EnrichmentStatusReadFailed) {
			t.Fatalf("observability.status = %q, want read_failed", got)
		}
		if got := querycontract.StringVal(querycontract.MapValue(workloadCtx, "incidents"), "status"); got != string(incident.FleetSectionReadFailed) {
			t.Fatalf("incidents.status = %q, want read_failed", got)
		}
	})

	t.Run("scoped empty grant not_granted omitted", func(t *testing.T) {
		t.Parallel()
		ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubStoryObsStore{rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard}}},
				Binder: &stubStoryObsBinder{binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}}},
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubStoryFleetStore{entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1"}}},
				Graph: &stubStoryFleetGraph{rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}}},
			},
		}
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(ctx, workloadCtx, "service_story", "workload:checkout", "repo-checkout")
		if _, ok := workloadCtx["observability"]; ok {
			t.Fatalf("observability leaked for empty scoped grant: %#v", workloadCtx["observability"])
		}
		if _, ok := workloadCtx["incidents"]; ok {
			t.Fatalf("incidents leaked for empty scoped grant: %#v", workloadCtx["incidents"])
		}
	})
}

func BenchmarkServiceStoryObservabilityAndIncidentsAttach(b *testing.B) {
	h := &Handler{
		Observability: obsassets.ObservabilityEnricher{
			Store: &stubStoryObsStore{rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard, Title: "Checkout Latency"}}},
			Binder: &stubStoryObsBinder{
				binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
			},
		},
		IncidentFleet: incident.FleetEnricher{
			Store: &stubStoryFleetStore{
				entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1", Name: "checkout"}},
			},
			Graph: &stubStoryFleetGraph{
				rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}},
			},
		},
	}
	ctx := context.Background()
	b.ResetTimer()
	for range b.N {
		workloadCtx := map[string]any{"name": "checkout"}
		h.attachServiceStoryObservabilityAndIncidents(ctx, workloadCtx, "service_story", "workload:checkout", "repo-checkout")
	}
}
