// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package obscoverage

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

func topologyEnvelope(id, kind string, payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, FactKind: kind, SchemaVersion: "1.0.0", Payload: payload,
	}
}

func findNodes(nodes []map[string]any, label string) []map[string]any {
	var out []map[string]any
	for _, node := range nodes {
		if node["label"] == label {
			out = append(out, node)
		}
	}
	return out
}

func findEdges(edges []map[string]any, relType string) []map[string]any {
	var out []map[string]any
	for _, edge := range edges {
		if edge["relationship_type"] == relType {
			out = append(out, edge)
		}
	}
	return out
}

func dashboardEnvelope() facts.Envelope {
	return topologyEnvelope("f-dash", facts.ObservabilityObservedDashboardFactKind, map[string]any{
		"source_instance_id":  "graf-1",
		"provider_object_uid": "dash-checkout",
		"provider":            "grafana",
		"title":               "Checkout Latency",
		"datasource_uids":     []any{"ds-mimir"},
		"referenced_labels": []any{
			map[string]any{"name": "cluster", "values": []any{"prod-1"}},
			map[string]any{"name": "namespace", "values": []any{"payments"}},
			map[string]any{"name": "service", "values": []any{"checkout"}},
		},
	})
}

func sourceEnvelope() facts.Envelope {
	return topologyEnvelope("f-src", facts.ObservabilitySourceInstanceFactKind, map[string]any{
		"source_instance_id":  "graf-1",
		"provider_object_uid": "ds-mimir",
		"name":                "Mimir",
		"provider":            "grafana",
		"datasource_type":     "prometheus",
	})
}

func TestExtractObservabilityTopologyRowsDashboardBridges(t *testing.T) {
	t.Parallel()

	nodes, edges, tally, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{dashboardEnvelope(), sourceEnvelope()})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "GrafanaDashboard"); len(got) != 1 || got[0]["name"] != "Checkout Latency" {
		t.Fatalf("GrafanaDashboard nodes = %v", got)
	}
	if got := findNodes(nodes, "ObservabilitySource"); len(got) != 1 {
		t.Fatalf("ObservabilitySource nodes = %v", got)
	}
	queries := findEdges(edges, "QUERIES_DATASOURCE")
	if len(queries) != 1 {
		t.Fatalf("QUERIES_DATASOURCE edges = %v", queries)
	}
	dashUID := findNodes(nodes, "GrafanaDashboard")[0]["uid"]
	sourceUID := findNodes(nodes, "ObservabilitySource")[0]["uid"]
	if queries[0]["source_uid"] != dashUID || queries[0]["target_key"] != sourceUID {
		t.Fatalf("QUERIES_DATASOURCE must join dashboard uid to source uid exactly: %v", queries[0])
	}
	k8s := findEdges(edges, "OBSERVES_WORKLOAD")
	foundK8s := false
	for _, edge := range k8s {
		if edge["target_label"] == "KubernetesWorkload" && edge["cluster"] == "prod-1" && edge["namespace"] == "payments" && edge["target_key"] == "checkout" {
			foundK8s = true
		}
	}
	if !foundK8s {
		t.Fatalf("missing exact OBSERVES_WORKLOAD k8s bridge in %v", k8s)
	}
	if got := findEdges(edges, "OBSERVES_NAMESPACE"); len(got) != 1 || got[0]["target_key"] != "payments" {
		t.Fatalf("OBSERVES_NAMESPACE edges = %v", got)
	}
	if tally.ambiguous != 0 {
		t.Fatalf("ambiguous = %d, want 0", tally.ambiguous)
	}
}

func TestExtractObservabilityTopologyRowsAmbiguousLabelFailsClosed(t *testing.T) {
	t.Parallel()

	env := dashboardEnvelope()
	env.Payload["referenced_labels"] = []any{
		map[string]any{"name": "cluster", "values": []any{"prod-1"}},
		map[string]any{"name": "namespace", "values": []any{"payments"}},
		map[string]any{"name": "service", "values": []any{"checkout", "checkout-canary"}},
	}
	_, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findEdges(edges, "OBSERVES_WORKLOAD"); len(got) != 0 {
		t.Fatalf("ambiguous service label must emit no workload bridge, got %v", got)
	}
}

func TestExtractObservabilityTopologyRowsPartialKeyFailsClosed(t *testing.T) {
	t.Parallel()

	// Namespace and service without cluster cannot prove the exact
	// (cluster, namespace, name) KubernetesWorkload key.
	env := dashboardEnvelope()
	env.Payload["referenced_labels"] = []any{
		map[string]any{"name": "namespace", "values": []any{"payments"}},
		map[string]any{"name": "service", "values": []any{"checkout"}},
	}
	_, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	for _, edge := range findEdges(edges, "OBSERVES_WORKLOAD") {
		if edge["target_label"] == "KubernetesWorkload" {
			t.Fatalf("partial key must not emit a KubernetesWorkload bridge: %v", edge)
		}
	}
	if got := findEdges(edges, "OBSERVES_NAMESPACE"); len(got) != 0 {
		t.Fatalf("namespace bridge without cluster must fail closed, got %v", got)
	}
}

func TestExtractObservabilityTopologyRowsConflictingIdentityIsAmbiguous(t *testing.T) {
	t.Parallel()

	second := dashboardEnvelope()
	second.FactID = "f-dash-2"
	second.Payload["title"] = "Different Dashboard"
	nodes, _, tally, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{dashboardEnvelope(), second})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "GrafanaDashboard"); len(got) != 0 {
		t.Fatalf("same provider uid with conflicting titles must drop the node, got %v", got)
	}
	if tally.ambiguous == 0 {
		t.Fatal("conflicting identity must be counted ambiguous")
	}
}

func TestExtractObservabilityTopologyRowsRuleRunbookAndMonitor(t *testing.T) {
	t.Parallel()

	rule := topologyEnvelope("f-rule", facts.ObservabilityObservedRuleFactKind, map[string]any{
		"source_instance_id":  "graf-1",
		"provider_object_uid": "rule-5xx",
		"provider":            "grafana",
		"rule_name":           "CheckoutHigh5xx",
		"title":               "CheckoutHigh5xx",
		"datasource_uids":     []any{"ds-mimir"},
		"labels":              map[string]any{"service": "checkout", "namespace": "payments", "cluster": "prod-1", "severity": "critical"},
		"annotations":         map[string]any{"runbook_url": "https://github.com/acme/checkout/blob/main/runbooks/5xx.md"},
	})
	nodes, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{rule})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "AlertRule"); len(got) != 1 || got[0]["name"] != "CheckoutHigh5xx" {
		t.Fatalf("AlertRule nodes = %v", got)
	}
	doc := findEdges(edges, "DOCUMENTED_IN")
	if len(doc) != 1 || doc[0]["target_key"] != "https://github.com/acme/checkout" {
		t.Fatalf("DOCUMENTED_IN must key on the exact repository URL: %v", doc)
	}
	found := false
	for _, edge := range findEdges(edges, "MONITORS_WORKLOAD") {
		if edge["target_label"] == "KubernetesWorkload" && edge["target_key"] == "checkout" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing MONITORS_WORKLOAD bridge in %v", edges)
	}
	// The node must not carry the full annotations map or expression bodies.
	for key := range findNodes(nodes, "AlertRule")[0] {
		if key == "annotations" || key == "expression" || key == "labels" {
			t.Fatalf("AlertRule node carries non-allowlisted key %q", key)
		}
	}
}

func TestExtractObservabilityTopologyRowsLogTraceAndServiceGraph(t *testing.T) {
	t.Parallel()

	logSignal := topologyEnvelope("f-log", facts.ObservabilityObservedLogSignalFactKind, map[string]any{
		"source_instance_id":  "loki-1",
		"provider_object_uid": "stream-checkout",
		"provider":            "loki",
		"stream_labels":       map[string]any{"cluster": "prod-1", "namespace": "payments", "app": "checkout"},
	})
	traceSignal := topologyEnvelope("f-trace", facts.ObservabilityObservedTraceSignalFactKind, map[string]any{
		"source_instance_id":  "tempo-1",
		"provider_object_uid": "svc-checkout",
		"provider":            "tempo",
		"service_name":        "checkout",
		"k8s_namespace_name":  "payments",
		"k8s_cluster_name":    "prod-1",
		"k8s_deployment_name": "checkout",
	})
	graph := topologyEnvelope("f-graph", facts.ObservabilityServiceGraphEdgeFactKind, map[string]any{
		"source_instance_id": "tempo-1",
		"provider":           "tempo",
		"client_service":     "api-gateway",
		"server_service":     "checkout",
		"client_namespace":   "payments",
		"server_namespace":   "payments",
	})
	nodes, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{logSignal, traceSignal, graph})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if got := findNodes(nodes, "LokiLogStream"); len(got) != 1 {
		t.Fatalf("LokiLogStream nodes = %v", got)
	}
	if got := findEdges(edges, "LOGS_FOR"); len(got) == 0 {
		t.Fatalf("missing LOGS_FOR bridges in %v", edges)
	}
	if got := findEdges(edges, "TRACES_WORKLOAD"); len(got) == 0 {
		t.Fatalf("missing TRACES_WORKLOAD bridges in %v", edges)
	}
	calls := findEdges(edges, "OBSERVED_CALLS")
	if len(calls) != 1 {
		t.Fatalf("OBSERVED_CALLS edges = %v", calls)
	}
	tempo := findNodes(nodes, "TempoService")
	if len(tempo) != 2 {
		t.Fatalf("TempoService nodes = %v, want checkout + api-gateway", tempo)
	}
	uids := map[string]string{}
	for _, node := range tempo {
		uids[node["name"].(string)] = node["uid"].(string)
	}
	if calls[0]["source_uid"] != uids["api-gateway"] || calls[0]["target_key"] != uids["checkout"] {
		t.Fatalf("OBSERVED_CALLS must join exact TempoService uids: %v uids=%v", calls[0], uids)
	}
}

func TestExtractObservabilityTopologyRowsTombstoneAndSubstringNeverEmit(t *testing.T) {
	t.Parallel()

	env := dashboardEnvelope()
	env.IsTombstone = true
	nodes, edges, _, _, err := ExtractObservabilityTopologyRows([]facts.Envelope{env})
	if err != nil {
		t.Fatalf("ExtractObservabilityTopologyRows: %v", err)
	}
	if len(nodes) != 0 || len(edges) != 0 {
		t.Fatalf("tombstoned fact emitted topology: nodes=%v edges=%v", nodes, edges)
	}
}

func TestExtractObservabilityTopologyRowsDeterministic(t *testing.T) {
	t.Parallel()

	envs := []facts.Envelope{dashboardEnvelope(), sourceEnvelope()}
	nodesA, edgesA, _, _, err := ExtractObservabilityTopologyRows(envs)
	if err != nil {
		t.Fatalf("first extract: %v", err)
	}
	nodesB, edgesB, _, _, err := ExtractObservabilityTopologyRows(envs)
	if err != nil {
		t.Fatalf("second extract: %v", err)
	}
	if len(nodesA) != len(nodesB) || len(edgesA) != len(edgesB) {
		t.Fatalf("extract not deterministic: %d/%d nodes, %d/%d edges", len(nodesA), len(nodesB), len(edgesA), len(edgesB))
	}
	for i := range nodesA {
		if nodesA[i]["uid"] != nodesB[i]["uid"] {
			t.Fatalf("node %d uid drifted", i)
		}
	}
}
