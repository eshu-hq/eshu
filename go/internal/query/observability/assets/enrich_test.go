// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestObservabilityEnricherForWorkloadAndFiringCount(t *testing.T) {
	t.Parallel()

	dash := sampleRow(AssetKindDashboard, "grafana", "g1", "Checkout Dash", "d1", "scope-1")
	ruleFiring := sampleRow(AssetKindAlertRule, "grafana", "g1", "High 5xx", "r1", "scope-1")
	ruleFiring.State = "firing"
	ruleWithSummary := sampleRow(AssetKindAlertRule, "mimir", "m1", "Latency", "r2", "scope-1")
	ruleWithSummary.MetadataSummary = map[string]any{"active_alert_count": 3}
	ruleQuiet := sampleRow(AssetKindAlertRule, "grafana", "g1", "Disk", "r3", "scope-1")
	ruleQuiet.State = "inactive"
	activeAlert := sampleRow(AssetKindActiveAlert, "grafana", "g1", "High 5xx", "a1", "scope-1")
	activeAlert.State = "firing"

	rows := []AssetRow{dash, ruleFiring, ruleWithSummary, ruleQuiet, activeAlert}
	keys := make([]AssetKey, 0, len(rows))
	for _, r := range rows {
		keys = append(keys, AssetKey{ScopeID: r.ScopeID, AssetID: r.AssetID})
	}

	store := &fakeAssetStore{rows: rows}
	binder := &fakeAssetBinder{
		workloadBinding: AssetBinding{Keys: keys},
		observedCalls: ObservedCallResult{
			Calls: []ObservedCall{{
				Direction:     "outbound",
				SourceService: "checkout",
				TargetService: "payments",
			}},
		},
	}

	sec, err := (ObservabilityEnricher{Store: store, Binder: binder}).ForWorkload(context.Background(), "wl-checkout", AssetGrant{AllScopes: true})
	if err != nil {
		t.Fatalf("ForWorkload() error = %v", err)
	}
	if sec.Status != EnrichmentStatusAttached || sec.Source != EnrichmentSectionSource {
		t.Fatalf("status/source = %s/%s, want attached/%s", sec.Status, sec.Source, EnrichmentSectionSource)
	}
	if len(sec.Dashboards) != 1 || len(sec.AlertRules) != 4 || len(sec.ObservedCalls) != 1 {
		t.Fatalf("counts: dashboards=%d rules=%d calls=%d, want 1/4/1", len(sec.Dashboards), len(sec.AlertRules), len(sec.ObservedCalls))
	}
	// 1 (ruleFiring) + 3 (ruleWithSummary) + 0 (ruleQuiet) + 1 (activeAlert) = 5.
	if sec.FiringAlertCount != 5 {
		t.Fatalf("FiringAlertCount = %d, want 5", sec.FiringAlertCount)
	}
	if sec.Count != 6 || sec.Limit != EnrichmentMaxAssets || sec.Truncated || sec.BindingTruncated {
		t.Fatalf("section meta = %+v", sec)
	}

	m := sec.Map()
	if m["status"] != "attached" || m["source"] != EnrichmentSectionSource || m["firing_alert_count"] != 5 || m["count"] != 6 {
		t.Fatalf("Map() = %#v", m)
	}
}

func TestObservabilityEnricherStatusesAndTruncation(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// Zero value reports unavailable without error.
	sec, err := (ObservabilityEnricher{}).ForRepository(ctx, "repo-1", AssetGrant{AllScopes: true})
	if err != nil || sec.Status != EnrichmentStatusUnavailable || sec.Dashboards == nil || sec.AlertRules == nil || sec.ObservedCalls == nil {
		t.Fatalf("zero enricher = (%+v, %v), want unavailable with non-nil slices", sec, err)
	}

	// NewObservabilityEnricher(nil, nil) also reports unavailable.
	sec, err = NewObservabilityEnricher(nil, nil).ForWorkload(ctx, "wl-1", AssetGrant{AllScopes: true})
	if err != nil || sec.Status != EnrichmentStatusUnavailable {
		t.Fatalf("nil deps enricher = (%+v, %v), want unavailable", sec, err)
	}

	// Empty grant reports not_granted without reading store or binder.
	store := &fakeAssetStore{}
	binder := &fakeAssetBinder{}
	sec, err = (ObservabilityEnricher{Store: store, Binder: binder}).ForWorkload(ctx, "wl-1", AssetGrant{})
	if err != nil || sec.Status != EnrichmentStatusNotGranted || store.calls != 0 || binder.workloadCalled != 0 {
		t.Fatalf("empty grant = (%+v, %v) calls=(%d,%d)", sec, err, store.calls, binder.workloadCalled)
	}

	// Ungranted repository reports not_granted without reading binder.
	sec, err = (ObservabilityEnricher{Store: store, Binder: binder}).ForRepository(ctx, "repo-secret", AssetGrant{AllowedRepositoryIDs: []string{"repo-other"}})
	if err != nil || sec.Status != EnrichmentStatusNotGranted || binder.repoCalled != 0 {
		t.Fatalf("ungranted repo = (%+v, %v) repoCalled=%d", sec, err, binder.repoCalled)
	}

	// Empty binding + empty observed calls reports no_binding without querying store.
	sec, err = (ObservabilityEnricher{Store: store, Binder: binder}).ForRepository(ctx, "repo-1", AssetGrant{AllScopes: true})
	if err != nil || sec.Status != EnrichmentStatusNoBinding || store.calls != 0 {
		t.Fatalf("no binding = (%+v, %v) storeCalls=%d", sec, err, store.calls)
	}

	// Truncation flags propagate from both binding and lookup.
	rows := make([]AssetRow, 0, EnrichmentMaxAssets+3)
	keys := make([]AssetKey, 0, EnrichmentMaxAssets+3)
	for i := range EnrichmentMaxAssets + 3 {
		r := sampleRow(AssetKindDashboard, "grafana", "g1", fmt.Sprintf("D%02d", i), fmt.Sprintf("d-%02d", i), "scope-1")
		rows = append(rows, r)
		keys = append(keys, AssetKey{ScopeID: r.ScopeID, AssetID: r.AssetID})
	}
	store = &fakeAssetStore{rows: rows}
	binder = &fakeAssetBinder{repoBinding: AssetBinding{Keys: keys, Truncated: true}}
	sec, err = (ObservabilityEnricher{Store: store, Binder: binder}).ForRepository(ctx, "repo-1", AssetGrant{AllScopes: true})
	if err != nil || sec.Status != EnrichmentStatusAttached || !sec.Truncated || !sec.BindingTruncated || len(sec.Dashboards) != EnrichmentMaxAssets {
		t.Fatalf("truncated section = (%+v, %v)", sec, err)
	}

	// Read failures return EnrichmentStatusReadFailed and wrapped error.
	boom := errors.New("db down")
	sec, err = (ObservabilityEnricher{Store: &fakeAssetStore{err: boom}, Binder: binder}).ForRepository(ctx, "repo-1", AssetGrant{AllScopes: true})
	if !errors.Is(err, boom) || sec.Status != EnrichmentStatusReadFailed || !sec.BindingTruncated {
		t.Fatalf("store failure = (%+v, %v), want read_failed with wrapped boom", sec, err)
	}
}

func TestObservabilityEnricherForGraphTargetAndForIncident(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	grant := AssetGrant{AllScopes: true}
	rule := sampleRow(AssetKindAlertRule, "grafana", "g1", "CheckoutDown", "r1", "scope-1")
	rule.State = "alerting"
	dash := sampleRow(AssetKindDashboard, "grafana", "g1", "Checkout", "d1", "scope-1")
	ruleKey := AssetKey{ScopeID: "scope-1", AssetID: rule.AssetID}
	dashKey := AssetKey{ScopeID: "scope-1", AssetID: dash.AssetID}

	store := &fakeAssetStore{rows: []AssetRow{rule, dash}}
	binder := &fakeAssetBinder{
		incidentBinding: AssetBinding{Keys: []AssetKey{ruleKey, dashKey}},
		nsBinding:       AssetBinding{Keys: []AssetKey{dashKey}},
		incUIDBinding:   AssetBinding{Keys: []AssetKey{ruleKey}},
		repoBinding:     AssetBinding{Keys: []AssetKey{dashKey}},
		observedCalls: ObservedCallResult{
			Calls: []ObservedCall{{Direction: "inbound", SourceService: "edge", TargetService: "checkout"}},
		},
	}
	enricher := ObservabilityEnricher{Store: store, Binder: binder}

	// ForIncident binds both pagerdutyServiceID and ruleName plus observed calls.
	sec, err := enricher.ForIncident(ctx, "PSVC1", "CheckoutDown", grant)
	if err != nil || sec.Status != EnrichmentStatusAttached || len(sec.Dashboards) != 1 || len(sec.AlertRules) != 1 || sec.FiringAlertCount != 1 || len(sec.ObservedCalls) != 1 {
		t.Fatalf("ForIncident = (%+v, %v)", sec, err)
	}
	if binder.lastPDServiceID != "PSVC1" || binder.lastRuleName != "CheckoutDown" {
		t.Fatalf("incident args = (%q, %q)", binder.lastPDServiceID, binder.lastRuleName)
	}

	// Empty incident identifiers return no_binding without querying.
	sec, err = enricher.ForIncident(ctx, "", "", grant)
	if err != nil || sec.Status != EnrichmentStatusNoBinding {
		t.Fatalf("empty ForIncident = (%+v, %v)", sec, err)
	}

	// ForGraphTarget dispatches KubernetesNamespace, Incident, TempoService, and unknown label -> repoID fallback.
	sec, err = enricher.ForGraphTarget(ctx, "KubernetesNamespace", "ns-prod", "", grant)
	if err != nil || sec.Status != EnrichmentStatusAttached || len(sec.Dashboards) != 1 {
		t.Fatalf("ForGraphTarget(KubernetesNamespace) = (%+v, %v)", sec, err)
	}
	sec, err = enricher.ForGraphTarget(ctx, "Incident", "inc-1", "", grant)
	if err != nil || sec.Status != EnrichmentStatusAttached || len(sec.AlertRules) != 1 {
		t.Fatalf("ForGraphTarget(Incident) = (%+v, %v)", sec, err)
	}
	sec, err = enricher.ForGraphTarget(ctx, "TempoService", "ts-1", "", grant)
	if err != nil || sec.Status != EnrichmentStatusAttached || len(sec.ObservedCalls) != 1 {
		t.Fatalf("ForGraphTarget(TempoService) = (%+v, %v)", sec, err)
	}
	sec, err = enricher.ForGraphTarget(ctx, "CloudResource", "arn:aws:rds:...", "repo-1", grant)
	if err != nil || sec.Status != EnrichmentStatusAttached || len(sec.Dashboards) != 1 {
		t.Fatalf("ForGraphTarget(fallback repo) = (%+v, %v)", sec, err)
	}
	sec, err = enricher.ForGraphTarget(ctx, "CloudResource", "arn:aws:rds:...", "", grant)
	if err != nil || sec.Status != EnrichmentStatusNoBinding {
		t.Fatalf("ForGraphTarget(unkeyed no repo) = (%+v, %v)", sec, err)
	}
}
