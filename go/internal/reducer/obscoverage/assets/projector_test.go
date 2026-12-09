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
