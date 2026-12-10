// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeFleetGraph struct {
	runFn func(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error)
	calls int
}

func (g *fakeFleetGraph) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	g.calls++
	if g.runFn == nil {
		return nil, nil
	}
	return g.runFn(ctx, cypher, params)
}

func (g *fakeFleetGraph) RunSingle(context.Context, string, map[string]any) (map[string]any, error) {
	return nil, nil
}

type filterAwareFleetStore struct {
	incidents []FleetIncidentRow
	entities  []FleetEntityRow
	err       error
	calls     int
}

func (s *filterAwareFleetStore) ListIncidents(_ context.Context, f FleetIncidentFilter) ([]FleetIncidentRow, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	var out []FleetIncidentRow
	for _, r := range s.incidents {
		if !f.Grant.AllScopes && !slices.Contains(f.Grant.AllowedScopeIDs, r.ScopeID) && !slices.Contains(f.Grant.AllowedRepositoryIDs, r.ScopeID) {
			continue
		}
		if len(f.Match.ServiceIDs) > 0 && !slices.Contains(f.Match.ServiceIDs, r.ServiceID) {
			continue
		}
		if len(f.Match.EscalationPolicyIDs) > 0 && !slices.Contains(f.Match.EscalationPolicyIDs, r.EscalationPolicyID) {
			continue
		}
		out = append(out, r)
		if len(out) == f.Limit {
			break
		}
	}
	return out, nil
}

func (s *filterAwareFleetStore) ListPagerDutyEntities(_ context.Context, f FleetEntityFilter) ([]FleetEntityRow, error) {
	s.calls++
	if s.err != nil {
		return nil, s.err
	}
	var out []FleetEntityRow
	for _, r := range s.entities {
		if !f.Grant.AllScopes && !slices.Contains(f.Grant.AllowedScopeIDs, r.ScopeID) && !slices.Contains(f.Grant.AllowedRepositoryIDs, r.ScopeID) {
			continue
		}
		if !slices.Contains(f.Match.EntityKinds, r.EntityKind) {
			continue
		}
		if len(f.Match.EntityIDs) > 0 && !slices.Contains(f.Match.EntityIDs, r.EntityID) {
			continue
		}
		if len(f.Match.EscalationPolicyIDs) > 0 && !slices.Contains(f.Match.EscalationPolicyIDs, r.EscalationPolicyID) {
			continue
		}
		out = append(out, r)
		if len(out) == f.Limit {
			break
		}
	}
	return out, nil
}

func sampleFleetStore() *filterAwareFleetStore {
	obs := time.Date(2026, 12, 10, 15, 0, 0, 0, time.UTC)
	return &filterAwareFleetStore{
		entities: []FleetEntityRow{
			{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindService, EntityID: "PSVC1",
				Provider: "pagerduty", Name: "checkout-api", ServiceID: "PSVC1", EscalationPolicyID: "PEP1",
				TeamIDs: []string{}, TeamNames: []string{}, MetadataSummary: map[string]any{"status": "active"}, ObservedAt: obs,
			},
			{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindEscalationPolicy, EntityID: "PEP1",
				Provider: "pagerduty", Name: "Checkout Primary", EscalationPolicyID: "PEP1", ServiceID: "PSVC1",
				TeamIDs: []string{}, TeamNames: []string{}, MetadataSummary: map[string]any{"num_loops": float64(2)}, ObservedAt: obs,
			},
			{
				ScopeID: "pd:prod", EntityKind: FleetEntityKindSchedule, EntityID: "PSCH1",
				Provider: "pagerduty", Name: "Checkout Rotation", EscalationPolicyID: "PEP1",
				TeamIDs: []string{}, TeamNames: []string{},
				MetadataSummary: map[string]any{
					"time_zone":             "UTC",
					"escalation_policy_ids": []any{"PEP1"},
					"current_on_calls":      []any{map[string]any{"user_id": "U1", "display_name": "Grace Hopper", "phone": "+1-555-9999"}},
				},
				ObservedAt: obs,
			},
		},
		incidents: []FleetIncidentRow{
			{
				ScopeID: "pd:prod", Provider: "pagerduty", IncidentID: "PINC-1", Title: "5xx spike",
				Status: "triggered", ServiceID: "PSVC1", EscalationPolicyID: "PEP1",
				TeamIDs: []string{}, TeamNames: []string{}, ObservedAt: obs,
			},
		},
	}
}

func TestFleetEnricherForRepositoryAttachesFullChain(t *testing.T) {
	t.Parallel()

	graph := &fakeFleetGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "OWNED_BY_REPO"):
				return []map[string]any{{"service_uid": "suid-1", "service_id": "PSVC1"}}, nil
			case strings.Contains(cypher, "ESCALATES_VIA"):
				return []map[string]any{{"policy_uid": "puid-1", "escalation_policy_id": "PEP1"}}, nil
			case strings.Contains(cypher, "ROUTES_TO_SCHEDULE"):
				return []map[string]any{{"schedule_id": "PSCH1"}}, nil
			default:
				return nil, nil
			}
		},
	}
	enricher := NewFleetEnricher(sampleFleetStore(), graph)
	section, err := enricher.ForRepository(context.Background(), "repo-1", FleetGrant{AllScopes: true})
	if err != nil {
		t.Fatalf("ForRepository: %v", err)
	}
	if section.Status != FleetSectionAttached {
		t.Fatalf("status = %q, want attached", section.Status)
	}
	if section.Source != FleetEnrichmentSource {
		t.Fatalf("source = %q, want %q", section.Source, FleetEnrichmentSource)
	}
	if len(section.Services) != 1 || len(section.EscalationPolicies) != 1 || len(section.CurrentOnCalls) != 1 || len(section.RecentIncidents) != 1 {
		t.Fatalf("unexpected section counts: %+v", section)
	}
	if section.Count != 4 || section.Truncated || section.BindingTruncated {
		t.Fatalf("count=%d truncated=%v binding_truncated=%v, want 4/false/false", section.Count, section.Truncated, section.BindingTruncated)
	}
	m := section.Map()
	for _, key := range []string{"status", "source", "services", "escalation_policies", "current_on_calls", "recent_incidents", "count", "limit", "truncated", "binding_truncated"} {
		if _, ok := m[key]; !ok {
			t.Errorf("Map() missing key %q", key)
		}
	}
}

func TestFleetEnricherForRepositoryFailClosedOnUngrantedRepo(t *testing.T) {
	t.Parallel()

	store := sampleFleetStore()
	graph := &fakeFleetGraph{}
	enricher := NewFleetEnricher(store, graph)

	section, err := enricher.ForRepository(context.Background(), "repo-secret", FleetGrant{AllowedRepositoryIDs: []string{"repo-other"}})
	if err != nil || section.Status != FleetSectionNotGranted || graph.calls != 0 || store.calls != 0 {
		t.Fatalf("ungranted repo: section=%+v err=%v graphCalls=%d storeCalls=%d", section, err, graph.calls, store.calls)
	}
}

func TestFleetEnricherForWorkloadAndGraphTargets(t *testing.T) {
	t.Parallel()

	graph := &fakeFleetGraph{
		runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
			switch {
			case strings.Contains(cypher, "SUPPORTS_WORKLOAD"):
				return []map[string]any{{"service_uid": "suid-1", "service_id": "PSVC1"}}, nil
			case strings.Contains(cypher, "AFFECTS_SERVICE"):
				return []map[string]any{{"service_uid": "suid-1", "service_id": "PSVC1"}}, nil
			case strings.Contains(cypher, "ESCALATES_VIA") && strings.Contains(cypher, "UNWIND"):
				return []map[string]any{{"policy_uid": "puid-1", "escalation_policy_id": "PEP1"}}, nil
			case strings.Contains(cypher, "ROUTES_TO_SCHEDULE"):
				return []map[string]any{{"schedule_id": "PSCH1"}}, nil
			default:
				return nil, nil
			}
		},
	}
	enricher := NewFleetEnricher(sampleFleetStore(), graph)

	wSec, err := enricher.ForWorkload(context.Background(), "wl-1", FleetGrant{AllScopes: true})
	if err != nil || wSec.Status != FleetSectionAttached || len(wSec.Services) != 1 {
		t.Fatalf("ForWorkload = (%+v, %v)", wSec, err)
	}

	incSec, err := enricher.ForGraphTarget(context.Background(), "Incident", "inc-uid-1", "", FleetGrant{AllScopes: true})
	if err != nil || incSec.Status != FleetSectionAttached || len(incSec.RecentIncidents) != 1 {
		t.Fatalf("ForGraphTarget(Incident) = (%+v, %v)", incSec, err)
	}

	noneSec, err := enricher.ForGraphTarget(context.Background(), "UnrelatedNode", "uid-1", "", FleetGrant{AllScopes: true})
	if err != nil || noneSec.Status != FleetSectionNoBinding {
		t.Fatalf("ForGraphTarget(UnrelatedNode) = (%+v, %v), want no_binding", noneSec, err)
	}
}

func TestFleetEnricherForIncidentWorksWithoutGraph(t *testing.T) {
	t.Parallel()

	enricher := NewFleetEnricher(sampleFleetStore(), nil)
	section, err := enricher.ForIncident(context.Background(), "PSVC1", "PEP1", FleetGrant{AllowedScopeIDs: []string{"pd:prod"}})
	if err != nil {
		t.Fatalf("ForIncident: %v", err)
	}
	if section.Status != FleetSectionAttached || len(section.Services) != 1 || len(section.EscalationPolicies) != 1 || len(section.CurrentOnCalls) != 1 || len(section.RecentIncidents) != 1 {
		t.Fatalf("ForIncident section = %+v", section)
	}

	// Empty grant fails closed without reading Postgres.
	store := sampleFleetStore()
	emptySec, err := NewFleetEnricher(store, nil).ForIncident(context.Background(), "PSVC1", "PEP1", FleetGrant{})
	if err != nil || emptySec.Status != FleetSectionNotGranted || store.calls != 0 {
		t.Fatalf("empty grant ForIncident = (%+v, %v) calls=%d", emptySec, err, store.calls)
	}
}

func TestFleetEnricherUnavailableTruncatedAndReadFailed(t *testing.T) {
	t.Parallel()

	// Zero-value enricher reports unavailable without error and non-nil slices.
	unavail, err := (FleetEnricher{}).ForRepository(context.Background(), "repo-1", FleetGrant{AllScopes: true})
	if err != nil || unavail.Status != FleetSectionUnavailable || unavail.Services == nil || unavail.RecentIncidents == nil {
		t.Fatalf("unconfigured = (%+v, %v)", unavail, err)
	}

	// Graph failure returns read_failed wrapping the cause.
	graphErr := errors.New("neo4j timeout")
	failedGraph := &fakeFleetGraph{runFn: func(context.Context, string, map[string]any) ([]map[string]any, error) {
		return nil, graphErr
	}}
	sec, err := NewFleetEnricher(sampleFleetStore(), failedGraph).ForRepository(context.Background(), "repo-1", FleetGrant{AllScopes: true})
	if !errors.Is(err, graphErr) || sec.Status != FleetSectionReadFailed || sec.Services == nil {
		t.Fatalf("graph failure = (%+v, %v), want read_failed wrapping %v", sec, err, graphErr)
	}

	// Store failure returns read_failed wrapping the cause.
	pgErr := errors.New("postgres down")
	okGraph := &fakeFleetGraph{runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
		if strings.Contains(cypher, "OWNED_BY_REPO") {
			return []map[string]any{{"service_uid": "suid-1", "service_id": "PSVC1"}}, nil
		}
		return nil, nil
	}}
	sec, err = NewFleetEnricher(&filterAwareFleetStore{err: pgErr}, okGraph).ForRepository(context.Background(), "repo-1", FleetGrant{AllScopes: true})
	if !errors.Is(err, pgErr) || sec.Status != FleetSectionReadFailed {
		t.Fatalf("store failure = (%+v, %v), want read_failed wrapping %v", sec, err, pgErr)
	}

	// Oversized binding and oversized store page set BindingTruncated and Truncated.
	manyRows := make([]map[string]any, FleetBindingMaxEntities+3)
	manyIncidents := make([]FleetIncidentRow, FleetEnrichmentMaxItems+5)
	for i := range manyRows {
		manyRows[i] = map[string]any{"service_uid": fmt.Sprintf("suid-%d", i), "service_id": "PSVC1"}
	}
	for i := range manyIncidents {
		manyIncidents[i] = FleetIncidentRow{ScopeID: "pd:prod", Provider: "pagerduty", IncidentID: fmt.Sprintf("INC-%d", i), ServiceID: "PSVC1", TeamIDs: []string{}, TeamNames: []string{}}
	}
	bigGraph := &fakeFleetGraph{runFn: func(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
		if strings.Contains(cypher, "OWNED_BY_REPO") {
			return manyRows, nil
		}
		return nil, nil
	}}
	bigStore := &filterAwareFleetStore{incidents: manyIncidents}
	sec, err = NewFleetEnricher(bigStore, bigGraph).ForRepository(context.Background(), "repo-1", FleetGrant{AllScopes: true})
	if err != nil {
		t.Fatalf("truncated enrich: %v", err)
	}
	if !sec.BindingTruncated || !sec.Truncated || len(sec.RecentIncidents) != FleetEnrichmentMaxItems {
		t.Fatalf("truncation flags = (binding=%v, truncated=%v, len=%d), want (true, true, %d)",
			sec.BindingTruncated, sec.Truncated, len(sec.RecentIncidents), FleetEnrichmentMaxItems)
	}
}

func TestFleetEnricherScopedPolicyWithoutGrantedServicePreservesPolicy(t *testing.T) {
	t.Parallel()

	graph := &fakeFleetGraph{runFn: func(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
		if all, _ := params["all_scopes"].(bool); all {
			t.Errorf("expected scoped query, got all_scopes=true")
		}
		if strings.Contains(cypher, "MATCH (ep:EscalationPolicy") {
			// OPTIONAL MATCH returns policy with NULL service when no service is granted.
			return []map[string]any{
				{"policy_uid": "puid-1", "escalation_policy_id": "PEP1", "service_uid": nil, "service_id": nil},
			}, nil
		}
		if strings.Contains(cypher, "ROUTES_TO_SCHEDULE") {
			return []map[string]any{{"schedule_id": "PSCHED1"}}, nil
		}
		return nil, nil
	}}
	sec, err := NewFleetEnricher(sampleFleetStore(), graph).ForGraphTarget(
		context.Background(), "EscalationPolicy", "puid-1", "", FleetGrant{AllowedScopeIDs: []string{"pd:prod"}},
	)
	if err != nil {
		t.Fatalf("ForGraphTarget(EscalationPolicy): %v", err)
	}
	if sec.Status != FleetSectionAttached || len(sec.EscalationPolicies) != 1 || len(sec.CurrentOnCalls) != 1 || len(sec.Services) != 0 {
		t.Fatalf("scoped policy section = %+v, want 1 policy, 1 on-call, 0 services", sec)
	}
}
