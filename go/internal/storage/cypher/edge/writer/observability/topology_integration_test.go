// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability_test

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	factsincident "github.com/eshu-hq/eshu/go/internal/facts/incident"
	reducerincident "github.com/eshu-hq/eshu/go/internal/reducer/incident"
	obscoverage "github.com/eshu-hq/eshu/go/internal/reducer/observability/coverage"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/observability"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
)

// TestTopologyExtractorsMatchWriterVocabulary proves the hand-mirrored
// reducer extraction vocabularies and the writer's closed vocabulary still
// agree: every row both extractors produce must pass production writer
// screening. It lives here because the reducer packages cannot import the
// writer (the storage/cypher parent imports the reducer root).
func TestTopologyExtractorsMatchWriterVocabulary(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	obsEnvelopes := []facts.Envelope{
		{
			FactID: "f-dash", FactKind: facts.ObservabilityObservedDashboardFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id":  "graf-1",
				"provider_object_uid": "dash-1",
				"provider":            "grafana",
				"title":               "Checkout",
				"datasource_uids":     []any{"ds-1"},
				"referenced_labels": []any{
					map[string]any{"name": "cluster", "values": []any{"prod-1"}},
					map[string]any{"name": "namespace", "values": []any{"payments"}},
					map[string]any{"name": "service", "values": []any{"checkout"}},
				},
			},
		},
		{
			FactID: "f-src", FactKind: facts.ObservabilitySourceInstanceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id":  "graf-1",
				"provider_object_uid": "ds-1",
				"name":                "Mimir",
				"provider":            "grafana",
			},
		},
		{
			FactID: "f-rule", FactKind: facts.ObservabilityObservedRuleFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id":  "graf-1",
				"provider_object_uid": "rule-1",
				"provider":            "grafana",
				"rule_name":           "CheckoutHigh5xx",
				"labels":              map[string]any{"service": "checkout", "namespace": "payments", "cluster": "prod-1"},
				"annotations":         map[string]any{"runbook_url": "https://github.com/acme/checkout/blob/main/runbook.md"},
			},
		},
		{
			FactID: "f-log", FactKind: facts.ObservabilityObservedLogSignalFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id":  "loki-1",
				"provider_object_uid": "stream-1",
				"provider":            "loki",
				"stream_labels":       map[string]any{"cluster": "prod-1", "namespace": "payments", "app": "checkout"},
			},
		},
		{
			FactID: "f-trace", FactKind: facts.ObservabilityObservedTraceSignalFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id":  "tempo-1",
				"provider_object_uid": "svc-1",
				"provider":            "tempo",
				"service_name":        "checkout",
				"k8s_namespace_name":  "payments",
				"k8s_cluster_name":    "prod-1",
			},
		},
		{
			FactID: "f-graph", FactKind: facts.ObservabilityServiceGraphEdgeFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"source_instance_id": "tempo-1",
				"provider":           "tempo",
				"client_service":     "gateway",
				"server_service":     "checkout",
				"server_namespace":   "payments",
			},
		},
	}
	obsNodes, obsEdges, _, _, err := obscoverage.ExtractObservabilityTopologyRows(obsEnvelopes)
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if len(obsNodes) == 0 || len(obsEdges) == 0 {
		t.Fatalf("extraction empty: nodes=%d edges=%d", len(obsNodes), len(obsEdges))
	}
	obsExecutor := &testkit.RecordingExecutor{}
	if err := observability.NewObservabilityCoverageEdgeWriter(obsExecutor, 0).WriteObservabilityTopology(ctx, obsNodes, obsEdges, "scope-1", "gen-1", "reducer/observability-topology", true); err != nil {
		t.Fatalf("observability rows rejected by writer: %v", err)
	}

	pdFacts := []facts.Envelope{
		{
			FactID: "f-svc", FactKind: factsincident.IncidentRoutingObservedPagerDutyServiceFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "source_class": "observed", "source_kind": "pagerduty",
				"outcome": "observed", "resource_class": "service", "provider_object_id": "P1",
				"scope_id": "scope-1", "declared_match_state": "matched", "redaction_state": "sanitized",
				"service_id": "P1", "name": "Checkout API", "escalation_policy_id": "EP1",
			},
		},
		{
			FactID: "f-pol", FactKind: factsincident.IncidentRoutingObservedPagerDutyEscalationPolicyFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{"provider": "pagerduty", "policy_id": "EP1", "name": "Payments Escalation"},
		},
		{
			FactID: "f-inc", FactKind: factsincident.IncidentRecordFactKind, SchemaVersion: "1.0.0",
			Payload: map[string]any{
				"provider": "pagerduty", "provider_incident_id": "INC1", "title": "5xx",
				"service_id": "P1", "triggered_by_rule": "CheckoutHigh5xx",
			},
		},
	}
	pdNodes, pdEdges, _, _, err := reducerincident.ExtractPagerDutyTopologyRows(nil, pdFacts)
	if err != nil {
		t.Fatalf("ExtractPagerDutyTopologyRows: %v", err)
	}
	pdExecutor := &testkit.RecordingExecutor{}
	if err := incident.NewIncidentRoutingEvidenceWriter(pdExecutor, 0).WritePagerDutyTopology(ctx, pdNodes, pdEdges, "scope-1", "gen-1", "reducer/pagerduty-topology", true); err != nil {
		t.Fatalf("pagerduty rows rejected by writer: %v", err)
	}
	foundPages := false
	for _, call := range pdExecutor.Calls {
		if strings.Contains(call.Cypher, "PAGES_SERVICE") {
			foundPages = true
		}
		if strings.Contains(call.Cypher, "routing_key") || strings.Contains(call.Cypher, "current_on_calls") {
			t.Fatalf("statement leaks a redacted field:\n%s", call.Cypher)
		}
	}
	if !foundPages {
		t.Fatal("PAGES_SERVICE bridge never reached the writer")
	}
}
