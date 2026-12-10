// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package infra

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident"
	obsassets "github.com/eshu-hq/eshu/go/internal/query/observability/assets"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

type stubInfraObsStore struct {
	rows       []obsassets.AssetRow
	err        error
	lastLookup *obsassets.AssetLookup
}

func (s *stubInfraObsStore) ListAssets(context.Context, obsassets.AssetFilter) ([]obsassets.AssetRow, error) {
	return nil, errors.New("not used")
}

func (s *stubInfraObsStore) LookupAssets(_ context.Context, l obsassets.AssetLookup) ([]obsassets.AssetRow, error) {
	s.lastLookup = &l
	return s.rows, s.err
}

type stubInfraObsBinder struct {
	binding obsassets.AssetBinding
	calls   obsassets.ObservedCallResult
	err     error
	repo    string
}

func (b *stubInfraObsBinder) BindWorkloadAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubInfraObsBinder) BindRepoAssets(_ context.Context, repoID string, _ obsassets.AssetGrant, _ []string, _ int) (obsassets.AssetBinding, error) {
	b.repo = repoID
	return b.binding, b.err
}

func (b *stubInfraObsBinder) BindPagerDutyServiceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubInfraObsBinder) BindNamespaceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubInfraObsBinder) BindIncidentAssets(context.Context, string, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubInfraObsBinder) BindIncidentUIDAssets(context.Context, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return obsassets.AssetBinding{}, nil
}

func (b *stubInfraObsBinder) ListWorkloadObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubInfraObsBinder) ListRepoObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return b.calls, nil
}

func (b *stubInfraObsBinder) ListPagerDutyServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubInfraObsBinder) ListTempoServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

type stubInfraFleetStore struct {
	entities  []incident.FleetEntityRow
	incidents []incident.FleetIncidentRow
	err       error
	lastGrant *incident.FleetGrant
}

func (s *stubInfraFleetStore) ListIncidents(_ context.Context, f incident.FleetIncidentFilter) ([]incident.FleetIncidentRow, error) {
	s.lastGrant = &f.Grant
	return s.incidents, s.err
}

func (s *stubInfraFleetStore) ListPagerDutyEntities(_ context.Context, f incident.FleetEntityFilter) ([]incident.FleetEntityRow, error) {
	s.lastGrant = &f.Grant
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

type stubInfraFleetGraph struct {
	rows []map[string]any
	err  error
}

func (g *stubInfraFleetGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if g.err != nil {
		return nil, g.err
	}
	if strings.Contains(cypher, "OWNED_BY_REPO") {
		return g.rows, nil
	}
	return nil, nil
}

func (g *stubInfraFleetGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestDeployedInfrastructureAttachesObservabilityAndIncidents(t *testing.T) {
	t.Parallel()

	obsStore := &stubInfraObsStore{
		rows: []obsassets.AssetRow{{AssetID: "dashboard:g:d1", AssetKind: obsassets.AssetKindDashboard, Title: "Payments Overview"}},
	}
	obsBinder := &stubInfraObsBinder{
		binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
	}
	fleetStore := &stubInfraFleetStore{
		entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1", Name: "payments"}},
	}
	fleetGraph := &stubInfraFleetGraph{
		rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}},
	}
	data := serveDeployedInfra(t, &Handler{
		Neo4j:         newDefaultDeployedInfraGraph(),
		Profile:       querycontract.ProfileLocalAuthoritative,
		Observability: obsassets.ObservabilityEnricher{Store: obsStore, Binder: obsBinder},
		IncidentFleet: incident.FleetEnricher{Store: fleetStore, Graph: fleetGraph},
	}, nil)

	if obsBinder.repo != "repo-payments" {
		t.Fatalf("obsBinder.repo = %q, want repo-payments", obsBinder.repo)
	}
	obs := querycontract.MapValue(data, "observability")
	if got := querycontract.StringVal(obs, "status"); got != string(obsassets.EnrichmentStatusAttached) {
		t.Fatalf("observability.status = %q, want attached", got)
	}
	inc := querycontract.MapValue(data, "incidents")
	if got := querycontract.StringVal(inc, "status"); got != string(incident.FleetSectionAttached) {
		t.Fatalf("incidents.status = %q, want attached", got)
	}
}

func TestDeployedInfrastructurePassesScopedGrantToObservabilityAndIncidents(t *testing.T) {
	t.Parallel()

	obsStore := &stubInfraObsStore{}
	obsBinder := &stubInfraObsBinder{
		binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "dashboard:g:d1"}}},
	}
	fleetStore := &stubInfraFleetStore{}
	fleetGraph := &stubInfraFleetGraph{
		rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}},
	}
	serveDeployedInfra(t, &Handler{
		Neo4j:         newDefaultDeployedInfraGraph(),
		Profile:       querycontract.ProfileLocalAuthoritative,
		Observability: obsassets.ObservabilityEnricher{Store: obsStore, Binder: obsBinder},
		IncidentFleet: incident.FleetEnricher{Store: fleetStore, Graph: fleetGraph},
	}, &auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-payments"}})

	if obsStore.lastLookup == nil || obsStore.lastLookup.Grant.AllScopes ||
		!slices.Contains(obsStore.lastLookup.Grant.AllowedRepositoryIDs, "repo-payments") {
		t.Fatalf("scoped obs lookup grant = %+v, want caller repo grant", obsStore.lastLookup)
	}
	if fleetStore.lastGrant == nil || fleetStore.lastGrant.AllScopes ||
		!slices.Contains(fleetStore.lastGrant.AllowedRepositoryIDs, "repo-payments") {
		t.Fatalf("scoped fleet grant = %+v, want caller repo grant", fleetStore.lastGrant)
	}
}

func TestDeployedInfrastructureKeepsServingWhenObservabilityAndIncidentsFail(t *testing.T) {
	t.Parallel()

	data := serveDeployedInfra(t, &Handler{
		Neo4j:         newDefaultDeployedInfraGraph(),
		Profile:       querycontract.ProfileLocalAuthoritative,
		Observability: obsassets.ObservabilityEnricher{Store: &stubInfraObsStore{}, Binder: &stubInfraObsBinder{err: errors.New("obs down")}},
		IncidentFleet: incident.FleetEnricher{Store: &stubInfraFleetStore{}, Graph: &stubInfraFleetGraph{err: errors.New("pd down")}},
	}, nil)

	if got := querycontract.StringVal(querycontract.MapValue(data, "observability"), "status"); got != string(obsassets.EnrichmentStatusReadFailed) {
		t.Fatalf("observability.status = %q, want read_failed", got)
	}
	if got := querycontract.StringVal(querycontract.MapValue(data, "incidents"), "status"); got != string(incident.FleetSectionReadFailed) {
		t.Fatalf("incidents.status = %q, want read_failed", got)
	}
	reasons := querycontract.StringSliceVal(data, "partial_reasons")
	if !slices.Contains(reasons, PartialReasonObservabilityReadFailed) {
		t.Fatalf("partial_reasons = %v, want %q", reasons, PartialReasonObservabilityReadFailed)
	}
	if !slices.Contains(reasons, PartialReasonIncidentsReadFailed) {
		t.Fatalf("partial_reasons = %v, want %q", reasons, PartialReasonIncidentsReadFailed)
	}
	if len(querycontract.MapSliceValue(data, "items")) != 9 {
		t.Fatalf("graph items dropped on enrichment failure: %v", data["items"])
	}
}

func TestDeployedInfrastructureReportsUnwiredObservabilityAndIncidents(t *testing.T) {
	t.Parallel()

	data := serveDeployedInfra(t, &Handler{
		Neo4j:   newDefaultDeployedInfraGraph(),
		Profile: querycontract.ProfileLocalAuthoritative,
	}, nil)
	if got := querycontract.StringVal(querycontract.MapValue(data, "observability"), "status"); got != string(obsassets.EnrichmentStatusUnavailable) {
		t.Fatalf("observability.status = %q, want unavailable", got)
	}
	if got := querycontract.StringVal(querycontract.MapValue(data, "incidents"), "status"); got != string(incident.FleetSectionUnavailable) {
		t.Fatalf("incidents.status = %q, want unavailable", got)
	}
}
