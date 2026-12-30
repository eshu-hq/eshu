// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
)

// An AlertRule upsert must reconcile the documentation DOCUMENTED_IN bridge
// from the rule side (#12263 ruling F2a): right after the node upserts, the
// rule-side retract then merge run for every upserted AlertRule uid, for a
// delta generation as well as a complete one.
func TestObservabilityTopologyRunsTheDocumentBridgeAfterAlertRuleUpserts(t *testing.T) {
	t.Parallel()
	for _, complete := range []bool{false, true} {
		executor := &testkit.RecordingExecutor{}
		writer := NewObservabilityCoverageEdgeWriter(executor, 0)
		nodes := []map[string]any{
			topologyNodeRow(GrafanaDashboardLabel, "uid-dash"),
			topologyNodeRow(AlertRuleLabel, "uid-rule-b"),
			topologyNodeRow(AlertRuleLabel, "uid-rule-a"),
		}
		if err := writer.WriteObservabilityTopology(context.Background(), nodes, nil, "scope-1", "gen-1", "reducer/observability-topology", complete); err != nil {
			t.Fatalf("complete=%v WriteObservabilityTopology: %v", complete, err)
		}
		if len(executor.Calls) < 4 {
			t.Fatalf("complete=%v dispatched %d statements, want two node upserts then the bridge", complete, len(executor.Calls))
		}
		if executor.Calls[0].Cypher != topologyNodeUpsertCypher(AlertRuleLabel) || executor.Calls[1].Cypher != topologyNodeUpsertCypher(GrafanaDashboardLabel) {
			t.Fatalf("complete=%v the node upserts must run first", complete)
		}
		retract, merge := executor.Calls[2], executor.Calls[3]
		if retract.Cypher != documentwriter.AlertRuleSourceRetractCypher || merge.Cypher != documentwriter.AlertRuleSourceMergeCypher {
			t.Fatalf("complete=%v statements after the node upserts = %q / %q, want the rule-side retract then merge", complete, retract.Cypher, merge.Cypher)
		}
		for _, stmt := range []struct {
			name string
			rows []map[string]any
		}{{"retract", retract.Parameters["rows"].([]map[string]any)}, {"merge", merge.Parameters["rows"].([]map[string]any)}} {
			if len(stmt.rows) != 2 || stmt.rows[0]["uid"] != "uid-rule-a" || stmt.rows[1]["uid"] != "uid-rule-b" {
				t.Fatalf("complete=%v %s rows = %#v, want only the AlertRule uids", complete, stmt.name, stmt.rows)
			}
			if stmt.rows[0]["evidence_source"] != docgraph.EvidenceSourceAlertRule {
				t.Fatalf("complete=%v %s row evidence_source = %#v", complete, stmt.name, stmt.rows[0]["evidence_source"])
			}
		}
	}
}

// A topology batch with no AlertRule writes no documentation bridge
// statement.
func TestObservabilityTopologySkipsTheDocumentBridgeWithoutAlertRules(t *testing.T) {
	t.Parallel()
	executor := &testkit.RecordingExecutor{}
	writer := NewObservabilityCoverageEdgeWriter(executor, 0)
	nodes := []map[string]any{topologyNodeRow(GrafanaDashboardLabel, "uid-dash")}
	if err := writer.WriteObservabilityTopology(context.Background(), nodes, nil, "scope-1", "gen-1", "reducer/observability-topology", true); err != nil {
		t.Fatal(err)
	}
	for _, call := range executor.Calls {
		if call.Cypher == documentwriter.AlertRuleSourceRetractCypher || call.Cypher == documentwriter.AlertRuleSourceMergeCypher {
			t.Fatalf("a batch without AlertRules dispatched the documentation bridge:\n%s", call.Cypher)
		}
	}
}
