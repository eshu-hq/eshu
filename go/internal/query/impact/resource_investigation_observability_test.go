// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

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

type stubImpactObsStore struct {
	rows []obsassets.AssetRow
	err  error
}

func (s *stubImpactObsStore) ListAssets(context.Context, obsassets.AssetFilter) ([]obsassets.AssetRow, error) {
	return nil, errors.New("not used")
}

func (s *stubImpactObsStore) LookupAssets(context.Context, obsassets.AssetLookup) ([]obsassets.AssetRow, error) {
	return s.rows, s.err
}

type stubImpactObsBinder struct {
	binding obsassets.AssetBinding
	err     error
}

func (b *stubImpactObsBinder) BindWorkloadAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) BindRepoAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) BindPagerDutyServiceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) BindNamespaceAssets(context.Context, string, obsassets.AssetGrant, []string, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) BindIncidentAssets(context.Context, string, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) BindIncidentUIDAssets(context.Context, string, obsassets.AssetGrant, int) (obsassets.AssetBinding, error) {
	return b.binding, b.err
}

func (b *stubImpactObsBinder) ListWorkloadObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubImpactObsBinder) ListRepoObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubImpactObsBinder) ListPagerDutyServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

func (b *stubImpactObsBinder) ListTempoServiceObservedCalls(context.Context, string, obsassets.AssetGrant, int) (obsassets.ObservedCallResult, error) {
	return obsassets.ObservedCallResult{Calls: []obsassets.ObservedCall{}}, nil
}

type stubImpactFleetStore struct {
	entities []incident.FleetEntityRow
	err      error
}

func (s *stubImpactFleetStore) ListIncidents(context.Context, incident.FleetIncidentFilter) ([]incident.FleetIncidentRow, error) {
	return nil, s.err
}

func (s *stubImpactFleetStore) ListPagerDutyEntities(_ context.Context, f incident.FleetEntityFilter) ([]incident.FleetEntityRow, error) {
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

type stubImpactFleetGraph struct {
	rows []map[string]any
	err  error
}

func (g *stubImpactFleetGraph) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if g.err != nil {
		return nil, g.err
	}
	if strings.Contains(cypher, "OWNED_BY_REPO") || strings.Contains(cypher, "SUPPORTS_WORKLOAD") {
		return g.rows, nil
	}
	return nil, nil
}

func (g *stubImpactFleetGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestResourceInvestigationAttachObservabilityAndIncidents(t *testing.T) {
	t.Parallel()

	t.Run("attached via repo fallback on CloudResource", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubImpactObsStore{rows: []obsassets.AssetRow{{AssetID: "alert_rule:p:r1", AssetKind: obsassets.AssetKindAlertRule, Title: "High5xx", State: "firing"}}},
				Binder: &stubImpactObsBinder{binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "alert_rule:p:r1"}}}},
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubImpactFleetStore{entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1", Name: "payments"}}},
				Graph: &stubImpactFleetGraph{rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}}},
			},
		}
		resp := map[string]any{}
		h.attachObservability(context.Background(), resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")
		h.attachIncidents(context.Background(), resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")

		obs := querycontract.MapValue(resp, "observability")
		if got := querycontract.StringVal(obs, "status"); got != string(obsassets.EnrichmentStatusAttached) {
			t.Fatalf("observability.status = %q, want attached", got)
		}
		if got := querycontract.IntVal(obs, "firing_alert_count"); got != 1 {
			t.Fatalf("observability.firing_alert_count = %d, want 1", got)
		}
		inc := querycontract.MapValue(resp, "incidents")
		if got := querycontract.StringVal(inc, "status"); got != string(incident.FleetSectionAttached) {
			t.Fatalf("incidents.status = %q, want attached", got)
		}
	})

	t.Run("empty no_binding omitted", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{Store: &stubImpactObsStore{}, Binder: &stubImpactObsBinder{}},
			IncidentFleet: incident.FleetEnricher{Store: &stubImpactFleetStore{}, Graph: &stubImpactFleetGraph{}},
		}
		resp := map[string]any{}
		h.attachObservability(context.Background(), resp, []string{"DNSRecord"}, "dns:1", "repo-payments")
		h.attachIncidents(context.Background(), resp, []string{"DNSRecord"}, "dns:1", "repo-payments")
		if _, ok := resp["observability"]; ok {
			t.Fatalf("observability attached on no_binding: %#v", resp["observability"])
		}
		if _, ok := resp["incidents"]; ok {
			t.Fatalf("incidents attached on no_binding: %#v", resp["incidents"])
		}
	})

	t.Run("read_failed non-fatal attaches status", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{Store: &stubImpactObsStore{}, Binder: &stubImpactObsBinder{err: errors.New("graph down")}},
			IncidentFleet: incident.FleetEnricher{Store: &stubImpactFleetStore{}, Graph: &stubImpactFleetGraph{err: errors.New("graph down")}},
		}
		resp := map[string]any{}
		h.attachObservability(context.Background(), resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")
		h.attachIncidents(context.Background(), resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")
		if got := querycontract.StringVal(querycontract.MapValue(resp, "observability"), "status"); got != string(obsassets.EnrichmentStatusReadFailed) {
			t.Fatalf("observability.status = %q, want read_failed", got)
		}
		if got := querycontract.StringVal(querycontract.MapValue(resp, "incidents"), "status"); got != string(incident.FleetSectionReadFailed) {
			t.Fatalf("incidents.status = %q, want read_failed", got)
		}
	})

	t.Run("scoped not_granted omitted", func(t *testing.T) {
		t.Parallel()
		ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped, AllowedRepositoryIDs: []string{"repo-other"}})
		h := &Handler{
			Observability: obsassets.ObservabilityEnricher{
				Store:  &stubImpactObsStore{rows: []obsassets.AssetRow{{AssetID: "alert_rule:p:r1", AssetKind: obsassets.AssetKindAlertRule}}},
				Binder: &stubImpactObsBinder{binding: obsassets.AssetBinding{Keys: []obsassets.AssetKey{{ScopeID: "scope-1", AssetID: "alert_rule:p:r1"}}}},
			},
			IncidentFleet: incident.FleetEnricher{
				Store: &stubImpactFleetStore{entities: []incident.FleetEntityRow{{ScopeID: "scope-1", EntityKind: incident.FleetEntityKindService, EntityID: "PSVC1"}}},
				Graph: &stubImpactFleetGraph{rows: []map[string]any{{"service_uid": "pd:svc:PSVC1", "service_id": "PSVC1"}}},
			},
		}
		resp := map[string]any{}
		h.attachObservability(ctx, resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")
		h.attachIncidents(ctx, resp, []string{"CloudResource"}, "cloud:uid-1", "repo-payments")
		if _, ok := resp["observability"]; ok {
			t.Fatalf("observability leaked for ungranted repo: %#v", resp["observability"])
		}
		if _, ok := resp["incidents"]; ok {
			t.Fatalf("incidents leaked for ungranted repo: %#v", resp["incidents"])
		}
	})
}
