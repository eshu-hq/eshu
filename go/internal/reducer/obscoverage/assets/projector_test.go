// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package assets

import (
	"context"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	pgobs "github.com/eshu-hq/eshu/go/internal/storage/postgres/observabilityassets"
)

type recordingWriter struct {
	writes []pgobs.GenerationWrite
	result pgobs.WriteResult
}

func (w *recordingWriter) ReplaceScopeGeneration(_ context.Context, write pgobs.GenerationWrite) (pgobs.WriteResult, error) {
	w.writes = append(w.writes, write)
	res := w.result
	if res.Upserted == 0 {
		res.Upserted = int64(len(write.Assets))
	}
	return res, nil
}

func TestProjectorProjectsExpandedAndNewObservabilityKinds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{result: pgobs.WriteResult{Pruned: 1, PruneStatus: pgobs.PruneStatusApplied}}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:grafana:prod",
		GenerationID:      "gen-1",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				FactID: "f-dash", FactKind: facts.ObservabilityObservedDashboardFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id":  "graf-1",
					"provider_object_uid": "dash-checkout",
					"provider":            "grafana",
					"title":               "Checkout Latency",
					"folder_title":        "Payments",
					"tags":                []any{"payments"},
					"panel_count":         8,
					"referenced_metrics":  []any{"http_request_duration_seconds"},
				},
			},
			{
				FactID: "f-cp", FactKind: facts.ObservabilityContactPointFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id": "graf-1",
					"contact_point_uid":  "cp-pd-payments",
					"provider":           "grafana",
					"name":               "PagerDuty Payments",
					"integration_type":   "pagerduty",
					"target_identifier":  "Checkout API",
				},
			},
			{
				FactID: "f-alert", FactKind: facts.ObservabilityActiveAlertFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id": "graf-1",
					"alert_uid":          "alert-1",
					"provider":           "grafana",
					"rule_name":          "CheckoutHigh5xx",
					"state":              "firing",
					"severity":           "critical",
					"labels":             map[string]any{"service": "checkout", "namespace": "prod"},
				},
			},
			{
				FactID: "f-edge", FactKind: facts.ObservabilityServiceGraphEdgeFactKind,
				SchemaVersion: "1.0.0", FencingToken: 7, ObservedAt: now,
				Payload: map[string]any{
					"source_instance_id": "tempo-1",
					"provider":           "tempo",
					"client_service":     "api-gateway",
					"server_service":     "checkout",
					"server_namespace":   "prod",
					"request_rate":       42.5,
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if !res.Complete || res.Built != 4 || res.Pruned != 1 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if len(writer.writes) != 1 || len(writer.writes[0].Assets) != 4 {
		t.Fatalf("writes = %+v", writer.writes)
	}
	kinds := map[string]pgobs.Asset{}
	for _, a := range writer.writes[0].Assets {
		kinds[a.AssetKind] = a
	}
	if kinds["dashboard"].Title != "Checkout Latency" {
		t.Fatalf("dashboard = %+v", kinds["dashboard"])
	}
	if kinds["contact_point"].Title != "PagerDuty Payments" {
		t.Fatalf("contact_point = %+v", kinds["contact_point"])
	}
	if kinds["active_alert"].Severity != "critical" || kinds["active_alert"].ServiceName != "checkout" {
		t.Fatalf("active_alert = %+v", kinds["active_alert"])
	}
	if kinds["service_graph_edge"].ServiceName != "checkout" {
		t.Fatalf("service_graph_edge = %+v", kinds["service_graph_edge"])
	}
}

func TestProjectorQuarantinesMalformedAndBlocksPruneOnPartialWarning(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:grafana:prod",
		GenerationID:      "gen-partial",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				FactID: "f-bad-cp", FactKind: facts.ObservabilityContactPointFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{"source_instance_id": "graf-1"}, // missing required contact_point_uid
			},
			{
				FactID: "f-warn", FactKind: facts.ObservabilityCoverageWarningFactKind,
				SchemaVersion: "1.0.0", FencingToken: 1, ObservedAt: now,
				Payload: map[string]any{"source_instance_id": "graf-1", "outcome": "partial"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if res.Complete {
		t.Fatal("Complete = true, want false when quarantined facts and partial warning exist")
	}
	if len(res.Quarantined) != 1 || res.BlockingWarnings != 1 {
		t.Fatalf("quarantined=%d blocking=%d, want 1/1", len(res.Quarantined), res.BlockingWarnings)
	}
}

// TestProjectorQuarantinesBlankIdentityFact locks the blank-identity
// contract: a fact with no stable object uid is quarantined per-fact (today
// at schema decode, and by the projector's own guard if a future schema
// loosens uid requiredness) instead of producing a blank-keyed asset row
// that collapses with every other blank-uid asset.
func TestProjectorQuarantinesBlankIdentityFact(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:grafana:prod",
		GenerationID:      "gen-blank",
		ReconcileComplete: true,
		Envelopes: []facts.Envelope{
			{
				// No provider/dashboard/folder/datasource uid at all: every uid
				// field is optional, so decode succeeds but no stable object
				// identity exists.
				FactID: "f-blank-dash", FactKind: facts.ObservabilityObservedDashboardFactKind,
				SchemaVersion: "1.0.0", FencingToken: 3, ObservedAt: now,
				Payload: map[string]any{"source_instance_id": "graf-1", "title": "orphan"},
			},
			{
				FactID: "f-good-cp", FactKind: facts.ObservabilityContactPointFactKind,
				SchemaVersion: "1.0.0", FencingToken: 3, ObservedAt: now,
				Payload: map[string]any{"source_instance_id": "graf-1", "contact_point_uid": "cp-good", "name": "primary"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(res.Quarantined) != 1 || res.Quarantined[0].FactID != "f-blank-dash" || res.Quarantined[0].Field != "provider_object_uid" {
		t.Fatalf("quarantined = %+v, want [f-blank-dash/provider_object_uid]", res.Quarantined)
	}
	if len(writer.writes) != 1 || len(writer.writes[0].Assets) != 1 {
		t.Fatalf("writes = %+v, want exactly the valid asset", writer.writes)
	}
	if got := writer.writes[0].Assets[0].ProviderObjectUID; got != "cp-good" {
		t.Fatalf("written asset uid = %q, want cp-good", got)
	}
	if res.Complete {
		t.Fatal("Complete = true, want false when a fact was quarantined")
	}
}

// TestProjectorDistinguishesSameNameRulesAcrossGroups proves two observed
// rules that share a rule name but live in different rule groups (and carry
// no provider uid, the Mimir ruler shape) project to distinct asset rows
// instead of overwriting each other under one name-only key.
func TestProjectorDistinguishesSameNameRulesAcrossGroups(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	rule := func(factID, group string) facts.Envelope {
		return facts.Envelope{
			FactID: factID, FactKind: facts.ObservabilityObservedRuleFactKind,
			SchemaVersion: "1.0.0", FencingToken: 4, ObservedAt: now,
			Payload: map[string]any{
				"source_instance_id": "mimir-1",
				"rule_name":          "HighErrorRate",
				"rule_group":         group,
				"rule_type":          "alerting",
			},
		}
	}
	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:mimir:prod",
		GenerationID:      "gen-rules",
		ReconcileComplete: true,
		Envelopes:         []facts.Envelope{rule("f-rule-a", "checkout"), rule("f-rule-b", "payments")},
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(res.Quarantined) != 0 {
		t.Fatalf("quarantined = %+v, want none", res.Quarantined)
	}
	if len(writer.writes) != 1 || len(writer.writes[0].Assets) != 2 {
		t.Fatalf("assets = %+v, want 2 distinct rule rows", writer.writes)
	}
	ids := map[string]struct{}{}
	for _, a := range writer.writes[0].Assets {
		ids[a.AssetID] = struct{}{}
	}
	if len(ids) != 2 {
		t.Fatalf("distinct asset ids = %d (%v), want 2", len(ids), ids)
	}
}

// TestProjectorRuleFallbackUIDIsInjective proves the no-provider-uid
// fallback key cannot collapse distinct rules whose anchors contain the
// separator or shift across positions: slashes inside namespace/file/group
// values are normal (tenant paths, rule files), so the encoding must be
// position-preserving and escaped, not a bare slash join.
func TestProjectorRuleFallbackUIDIsInjective(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	writer := &recordingWriter{}
	projector := NewProjector(writer, nil)

	rule := func(factID string, payload map[string]any) facts.Envelope {
		base := map[string]any{"source_instance_id": "mimir-1", "rule_type": "alerting"}
		for k, v := range payload {
			base[k] = v
		}
		return facts.Envelope{
			FactID: factID, FactKind: facts.ObservabilityObservedRuleFactKind,
			SchemaVersion: "1.0.0", FencingToken: 4, ObservedAt: now, Payload: base,
		}
	}
	envs := []facts.Envelope{
		// Separator shift: (ns=a/b, group=c, name=d) vs (ns=a, file=b, group=c, name=d).
		rule("f-1", map[string]any{"namespace": "a/b", "rule_group": "c", "rule_name": "d"}),
		rule("f-2", map[string]any{"namespace": "a", "file": "b", "rule_group": "c", "rule_name": "d"}),
		// Boundary shift: (group=g/x, name=y) vs (group=g, name=x/y).
		rule("f-3", map[string]any{"rule_group": "g/x", "rule_name": "y"}),
		rule("f-4", map[string]any{"rule_group": "g", "rule_name": "x/y"}),
		// Position shift: nameless rule in group "solo" vs rule named "solo" with no group.
		rule("f-5", map[string]any{"rule_group": "solo"}),
		rule("f-6", map[string]any{"rule_name": "solo"}),
	}
	res, err := projector.Project(context.Background(), Request{
		ScopeID:           "obs:mimir:prod",
		GenerationID:      "gen-injective",
		ReconcileComplete: true,
		Envelopes:         envs,
	})
	if err != nil {
		t.Fatalf("Project() error = %v", err)
	}
	if len(res.Quarantined) != 0 {
		t.Fatalf("quarantined = %+v, want none", res.Quarantined)
	}
	if len(writer.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(writer.writes))
	}
	ids := map[string]string{}
	for _, a := range writer.writes[0].Assets {
		if prev, dup := ids[a.AssetID]; dup {
			t.Fatalf("asset id %q shared by %q and %+v", a.AssetID, prev, a)
		}
		ids[a.AssetID] = a.ProviderObjectUID
	}
	if len(ids) != len(envs) {
		t.Fatalf("distinct asset ids = %d (%v), want %d", len(ids), ids, len(envs))
	}
}

// TestAssetKeyIsInjectiveAcrossInstanceAndUID proves the store row key
// cannot collapse when the colon separator shifts between the source
// instance and the object uid: git-declared instances are
// "repo:relative/path", so colons inside parts are the normal case.
func TestAssetKeyIsInjectiveAcrossInstanceAndUID(t *testing.T) {
	t.Parallel()

	pairs := [][2][3]string{
		{{"dashboard", "a:b", "c"}, {"dashboard", "a", "b:c"}},
		{{"dashboard", "repo-1:dash/a.json", "team:billing"}, {"dashboard", "repo-1:dash/a.json:team", "billing"}},
		{{"dashboard", "graf-1", "a%3Ab"}, {"dashboard", "graf-1", "a:b"}},
	}
	for _, pair := range pairs {
		left := assetKey(pair[0][0], pair[0][1], pair[0][2])
		right := assetKey(pair[1][0], pair[1][1], pair[1][2])
		if left == right {
			t.Fatalf("assetKey collision: %v and %v both = %q", pair[0], pair[1], left)
		}
	}
}

// ProbeScope satisfies the Writer probe; these tests never call it.
func (*recordingWriter) ProbeScope(context.Context, string, string) (ScopeProbe, error) {
	return ScopeProbe{}, nil
}
