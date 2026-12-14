// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"context"
	"strings"
	"testing"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
)

func topologyNodeRow(label, uid string) map[string]any {
	return map[string]any{
		"label":              label,
		"uid":                uid,
		"name":               "checkout",
		"provider":           "grafana",
		"source_instance_id": "graf-1",
		"provider_uid":       "dash-1",
		"source_fact_id":     "f-1",
	}
}

func TestObservabilityTopologyWriterNodesMergeByUIDOnly(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	nodes := []map[string]any{topologyNodeRow("GrafanaDashboard", "uid-dash")}
	if err := writer.WriteObservabilityTopology(context.Background(), nodes, nil, "scope-1", "gen-1", "reducer/observability-topology", false); err != nil {
		t.Fatalf("WriteObservabilityTopology: %v", err)
	}
	if len(executor.calls) == 0 {
		t.Fatal("no statements dispatched")
	}
	cypher := executor.calls[0].Cypher
	if !strings.Contains(cypher, "UNWIND $rows AS row") || !strings.Contains(cypher, "MERGE (n:GrafanaDashboard {uid: row.uid})") {
		t.Fatalf("node upsert must batch MERGE on uid only:\n%s", cypher)
	}
	if !strings.Contains(cypher, "n.evidence_source = row.evidence_source") {
		t.Fatalf("node upsert must stamp evidence_source:\n%s", cypher)
	}
}

func TestObservabilityTopologyWriterRejectsUndeclaredProperty(t *testing.T) {
	t.Parallel()

	// A row carrying a non-allowlisted key (for example a raw log body or a
	// routing key) must be rejected, never written: the vocabulary is the
	// redaction fence for #12236 graph properties.
	executor := &recordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	row := topologyNodeRow("GrafanaDashboard", "uid-dash")
	row["routing_key"] = "secret-value"
	err := writer.WriteObservabilityTopology(context.Background(), []map[string]any{row}, nil, "scope-1", "gen-1", "reducer/observability-topology", false)
	if err == nil {
		t.Fatal("expected rejection of undeclared property routing_key")
	}
	if len(executor.calls) != 0 {
		t.Fatalf("rejected row dispatched %d statements", len(executor.calls))
	}
}

func TestObservabilityTopologyWriterRejectsUnknownLabelAndEdge(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	if err := writer.WriteObservabilityTopology(context.Background(), []map[string]any{topologyNodeRow("NotALabel", "u")}, nil, "s", "g", "e", false); err == nil {
		t.Fatal("expected rejection of unknown node label")
	}
	edge := map[string]any{
		"relationship_type": "QUERIES_DATASOURCE",
		"source_label":      "PagerDutyService",
		"target_label":      "ObservabilitySource",
		"source_uid":        "svc",
		"target_key":        "ds",
		"resolution_method": "exact_datasource_uid",
	}
	if err := writer.WriteObservabilityTopology(context.Background(), nil, []map[string]any{edge}, "s", "g", "e", false); err == nil {
		t.Fatal("expected rejection of edge shape outside the vocabulary")
	}
	edge["relationship_type"] = "INVENTED_EDGE"
	edge["source_label"] = "GrafanaDashboard"
	if err := writer.WriteObservabilityTopology(context.Background(), nil, []map[string]any{edge}, "s", "g", "e", false); err == nil {
		t.Fatal("expected rejection of unregistered relationship type")
	}
}

func TestObservabilityTopologyWriterK8sBridgeGuardsUniqueMatch(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	edge := map[string]any{
		"relationship_type": "MONITORS_WORKLOAD",
		"source_label":      "AlertRule",
		"target_label":      "KubernetesWorkload",
		"source_uid":        "rule-uid",
		"target_key":        "checkout",
		"cluster":           "prod-1",
		"namespace":         "payments",
		"resolution_method": "exact_cluster_namespace_name",
	}
	if err := writer.WriteObservabilityTopology(context.Background(), nil, []map[string]any{edge}, "scope-1", "gen-1", "reducer/observability-topology", false); err != nil {
		t.Fatalf("WriteObservabilityTopology: %v", err)
	}
	var bridge string
	for _, call := range executor.calls {
		if strings.Contains(call.Cypher, "MONITORS_WORKLOAD") && strings.Contains(call.Cypher, "MERGE") {
			bridge = call.Cypher
		}
	}
	if bridge == "" {
		t.Fatal("no MONITORS_WORKLOAD upsert statement")
	}
	// Ambiguity fails closed in the graph: zero or multiple exact matches
	// write no edge, and the target is MATCHed, never MERGEd into being.
	if !strings.Contains(bridge, "collect(target) AS targets") || !strings.Contains(bridge, "size(targets) = 1") {
		t.Fatalf("bridge must guard on exactly one target match:\n%s", bridge)
	}
	if strings.Contains(bridge, "MERGE (target") {
		t.Fatalf("bridge must not fabricate the target node:\n%s", bridge)
	}
	if !strings.Contains(bridge, "target.cluster_id = row.cluster") || !strings.Contains(bridge, "target.namespace = row.namespace") || !strings.Contains(bridge, "target.name = row.target_key") {
		t.Fatalf("bridge must match on exact cluster/namespace/name:\n%s", bridge)
	}
}

func TestObservabilityTopologyWriterBlankK8sKeyRejected(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	edge := map[string]any{
		"relationship_type": "LOGS_FOR",
		"source_label":      "LokiLogStream",
		"target_label":      "KubernetesWorkload",
		"source_uid":        "stream-uid",
		"target_key":        "checkout",
		"namespace":         "payments",
		"resolution_method": "exact_cluster_namespace_name",
	}
	if err := writer.WriteObservabilityTopology(context.Background(), nil, []map[string]any{edge}, "s", "g", "e", false); err == nil {
		t.Fatal("expected rejection: k8s bridge without cluster is a partial key")
	}
}

func TestObservabilityTopologyWriterCompleteSweepOnlyWhenComplete(t *testing.T) {
	t.Parallel()

	nodes := []map[string]any{topologyNodeRow("GrafanaDashboard", "uid-dash")}

	delta := &recordingExecutor{}
	if err := NewObservabilityCoverageEdgeWriter(delta, 0).WriteObservabilityTopology(context.Background(), nodes, nil, "scope-1", "gen-2", "reducer/observability-topology", false); err != nil {
		t.Fatalf("delta write: %v", err)
	}
	for _, call := range delta.calls {
		if strings.Contains(call.Cypher, "DETACH DELETE") {
			t.Fatalf("delta generation must never sweep nodes:\n%s", call.Cypher)
		}
	}

	complete := &recordingExecutor{}
	if err := NewObservabilityCoverageEdgeWriter(complete, 0).WriteObservabilityTopology(context.Background(), nodes, nil, "scope-1", "gen-2", "reducer/observability-topology", true); err != nil {
		t.Fatalf("complete write: %v", err)
	}
	sawNodeSweep, sawEdgeSweep := false, false
	for _, call := range complete.calls {
		if strings.Contains(call.Cypher, "DETACH DELETE n") && strings.Contains(call.Cypher, "generation_id") {
			sawNodeSweep = true
		}
		if strings.Contains(call.Cypher, "DELETE rel") && strings.Contains(call.Cypher, "rel.generation_id") {
			sawEdgeSweep = true
		}
	}
	if !sawNodeSweep || !sawEdgeSweep {
		t.Fatalf("complete generation must sweep stale nodes and edges (node=%v edge=%v)", sawNodeSweep, sawEdgeSweep)
	}
}

func TestObservabilityTopologyWriterIdempotentRowShape(t *testing.T) {
	t.Parallel()

	// Applying the same batch twice must dispatch byte-identical statements:
	// MERGE on stable uid/endpoint identity converges on one graph state.
	nodes := []map[string]any{topologyNodeRow("GrafanaDashboard", "uid-dash")}
	edges := []map[string]any{{
		"relationship_type": "QUERIES_DATASOURCE",
		"source_label":      "GrafanaDashboard",
		"target_label":      "ObservabilitySource",
		"source_uid":        "uid-dash",
		"target_key":        "uid-ds",
		"resolution_method": "exact_datasource_uid",
	}}
	run := func() []string {
		executor := &recordingExecutor{}
		writer := NewObservabilityCoverageEdgeWriter(executor, 0)
		if err := writer.WriteObservabilityTopology(context.Background(), nodes, edges, "scope-1", "gen-1", "reducer/observability-topology", true); err != nil {
			t.Fatalf("WriteObservabilityTopology: %v", err)
		}
		out := make([]string, 0, len(executor.calls))
		for _, call := range executor.calls {
			out = append(out, call.Cypher)
		}
		return out
	}
	first, second := run(), run()
	if len(first) != len(second) {
		t.Fatalf("statement count drifted between identical writes: %d vs %d", len(first), len(second))
	}
	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("statement %d drifted between identical writes:\n%s\n---\n%s", i, first[i], second[i])
		}
	}
}

func TestPagerDutyTopologyWriterSharesVocabulary(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)
	nodes := []map[string]any{{
		"label": "PagerDutyService", "uid": "pd-uid", "name": "Checkout API",
		"provider": "pagerduty", "provider_id": "P123", "source_fact_id": "f-1",
	}}
	edges := []map[string]any{{
		"relationship_type": "OWNED_BY_REPO",
		"source_label":      "PagerDutyService",
		"target_label":      "Repository",
		"source_uid":        "pd-uid",
		"target_key":        "repo-1",
		"resolution_method": "exact_declared_applied_observed_convergence",
	}}
	if err := writer.WritePagerDutyTopology(context.Background(), nodes, edges, "scope-1", "gen-1", "reducer/pagerduty-topology", true); err != nil {
		t.Fatalf("WritePagerDutyTopology: %v", err)
	}
	found := false
	for _, call := range executor.calls {
		if strings.Contains(call.Cypher, "OWNED_BY_REPO") && strings.Contains(call.Cypher, "MATCH (target:Repository {id: row.target_key})") {
			found = true
		}
	}
	if !found {
		t.Fatal("OWNED_BY_REPO must MATCH Repository by exact id")
	}
}

// TestObservabilityTopologyWriterDeltaNeverRetracts is the #12236 review
// regression for the delta contract: a delta generation upserts what is
// present and deletes nothing — neither the generation sweeps nor the
// per-source desired-set retract (a delta containing a source through one
// fact kind must not delete that source's edges from absent fact kinds).
func TestObservabilityTopologyWriterDeltaNeverRetracts(t *testing.T) {
	t.Parallel()

	nodes := []map[string]any{topologyNodeRow("AlertRule", "rule-uid")}
	edges := []map[string]any{{
		"relationship_type": "MONITORS_WORKLOAD",
		"source_label":      "AlertRule",
		"target_label":      "KubernetesWorkload",
		"source_uid":        "rule-uid",
		"target_key":        "checkout",
		"cluster":           "prod-1",
		"namespace":         "payments",
		"resolution_method": "exact_cluster_namespace_name",
	}}

	delta := &recordingExecutor{}
	if err := NewObservabilityCoverageEdgeWriter(delta, 0).WriteObservabilityTopology(context.Background(), nodes, edges, "scope-1", "gen-2", "reducer/observability-topology", false); err != nil {
		t.Fatalf("delta write: %v", err)
	}
	for _, call := range delta.calls {
		// The documentation bridge's rule-side retract (#12263 ruling F2a)
		// is not an absence retract: it compares the runbook_url this very
		// upsert stored with the document's source_url, and it deletes only
		// edges stamped with the documentation bridge's evidence source.
		if call.Cypher == documentwriter.AlertRuleSourceRetractCypher {
			for _, row := range call.Parameters["rows"].([]map[string]any) {
				if row["evidence_source"] != docgraph.EvidenceSourceAlertRule {
					t.Fatalf("documentation bridge retract carries evidence_source %#v", row["evidence_source"])
				}
			}
			continue
		}
		if strings.Contains(call.Cypher, "_DELETE") || strings.Contains(call.Cypher, "DELETE ") {
			t.Fatalf("delta generation must never retract:\n%s", call.Cypher)
		}
	}

	complete := &recordingExecutor{}
	if err := NewObservabilityCoverageEdgeWriter(complete, 0).WriteObservabilityTopology(context.Background(), nodes, edges, "scope-1", "gen-2", "reducer/observability-topology", true); err != nil {
		t.Fatalf("complete write: %v", err)
	}
	sawDesiredRetract := false
	for _, call := range complete.calls {
		if strings.Contains(call.Cypher, "NOT rel.keep_key IN") {
			sawDesiredRetract = true
		}
	}
	if !sawDesiredRetract {
		t.Fatal("complete generation must run the desired-set retract")
	}
}
