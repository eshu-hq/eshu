// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

import (
	"context"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func kubernetesWorkloadRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"uid":                    "object-" + string(rune('a'+i)),
			"cluster_id":             "prod-eks",
			"namespace":              "payments",
			"name":                   "checkout",
			"workload_uid":           "11111111-2222-3333-4444-555555555555",
			"group_version_resource": "apps/v1/deployments",
			"service_account":        "checkout-sa",
			"image_refs":             []string{"registry.example.com/checkout@sha256:abc"},
			"selector":               []string{"app=checkout"},
			"correlation_anchors":    []string{"object-a", "registry.example.com/checkout@sha256:abc"},
			"source_fact_id":         "fact-1",
			"stable_fact_key":        "key-1",
			"source_system":          "kubernetes_live",
			"source_record_id":       "rec-1",
			"source_confidence":      "reported",
			"collector_kind":         "kubernetes_live",
		})
	}
	return rows
}

func TestKubernetesWorkloadNodeWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewWorkloadNodeWriter(executor, 0)

	if err := writer.WriteKubernetesWorkloadNodes(context.Background(), nil, "reducer/kubernetes-workloads"); err != nil {
		t.Fatalf("WriteKubernetesWorkloadNodes returned error: %v", err)
	}
	if len(executor.calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty rows", len(executor.calls))
	}
}

func TestKubernetesWorkloadNodeWriterMergesOnUID(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewWorkloadNodeWriter(executor, 0)

	if err := writer.WriteKubernetesWorkloadNodes(context.Background(), kubernetesWorkloadRows(1), "reducer/kubernetes-workloads"); err != nil {
		t.Fatalf("WriteKubernetesWorkloadNodes returned error: %v", err)
	}
	if len(executor.calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.calls))
	}
	cypher := executor.calls[0].Cypher
	if !strings.Contains(cypher, "UNWIND $rows AS row") {
		t.Fatalf("cypher missing UNWIND batch shape:\n%s", cypher)
	}
	if !strings.Contains(cypher, "MERGE (w:KubernetesWorkload {uid: row.uid})") {
		t.Fatalf("cypher must MERGE on uid identity only:\n%s", cypher)
	}
	if strings.Contains(cypher, "MERGE (w:KubernetesWorkload {uid: row.uid, name") {
		t.Fatalf("cypher must not MERGE on a wide mutable map:\n%s", cypher)
	}
	for _, required := range []string{
		"w.scope_id = row.scope_id",
		"w.generation_id = row.generation_id",
		"w.source_order_key = row.source_order_key",
		"w.evidence_source = row.evidence_source",
	} {
		if !strings.Contains(cypher, required) {
			t.Fatalf("cypher must set %q:\n%s", required, cypher)
		}
	}
	rows, ok := executor.calls[0].Parameters["rows"].([]map[string]any)
	if !ok {
		t.Fatalf("rows parameter type = %T, want []map[string]any", executor.calls[0].Parameters["rows"])
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if got := rows[0]["evidence_source"]; got != "reducer/kubernetes-workloads" {
		t.Fatalf("evidence_source = %v, want reducer/kubernetes-workloads", got)
	}
}

func TestKubernetesWorkloadNodeWriterBatchesRows(t *testing.T) {
	t.Parallel()

	executor := &recordingExecutor{}
	writer := NewWorkloadNodeWriter(executor, 2)

	if err := writer.WriteKubernetesWorkloadNodes(context.Background(), kubernetesWorkloadRows(5), "reducer/kubernetes-workloads"); err != nil {
		t.Fatalf("WriteKubernetesWorkloadNodes returned error: %v", err)
	}
	// 5 rows at batch size 2 -> 3 statements.
	if len(executor.calls) != 3 {
		t.Fatalf("len(calls) = %d, want 3 batched statements", len(executor.calls))
	}
}

func TestKubernetesWorkloadNodeWriterUsesGroupExecutorAtomically(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewWorkloadNodeWriter(executor, 2)

	if err := writer.WriteKubernetesWorkloadNodes(context.Background(), kubernetesWorkloadRows(5), "reducer/kubernetes-workloads"); err != nil {
		t.Fatalf("WriteKubernetesWorkloadNodes returned error: %v", err)
	}
	if len(executor.groupCalls) != 1 {
		t.Fatalf("len(groupCalls) = %d, want 1 atomic group", len(executor.groupCalls))
	}
	if len(executor.groupCalls[0]) != 3 {
		t.Fatalf("group statement count = %d, want 3", len(executor.groupCalls[0]))
	}
}

func TestKubernetesWorkloadNodeWriterSatisfiesReducerInterface(t *testing.T) {
	t.Parallel()

	// Compile-time guarantee that the cypher writer satisfies the reducer-owned
	// consumer interface. This test fails to compile if the method set drifts.
	var _ interface {
		WriteKubernetesWorkloadNodes(ctx context.Context, rows []map[string]any, evidenceSource string) error
		RetractStaleKubernetesWorkloadNodes(ctx context.Context, clusterID, scopeID, generationID, maxSourceOrderKey, evidenceSource string) error
	} = NewWorkloadNodeWriter(&recordingExecutor{}, 0)
}

func TestKubernetesWorkloadNodeWriterRetractsOnlyAbsentOwnedScopeNodes(t *testing.T) {
	t.Parallel()

	executor := &recordingGroupExecutor{}
	writer := NewWorkloadNodeWriter(executor, 0)
	if err := writer.RetractStaleKubernetesWorkloadNodes(
		context.Background(),
		"prod-eks",
		"k8s://prod-eks",
		"gen-current",
		"2026-12-31T18:00:00.000000000Z}",
		"reducer/kubernetes-workloads",
	); err != nil {
		t.Fatalf("RetractStaleKubernetesWorkloadNodes() error = %v", err)
	}
	if len(executor.groupCalls) != 0 {
		t.Fatalf("groupCalls = %d, want 0 (retract must dispatch sequentially via Execute)", len(executor.groupCalls))
	}
	if len(executor.executeCalls) != 1 {
		t.Fatalf("Execute calls = %d, want 1", len(executor.executeCalls))
	}
	stmt := executor.executeCalls[0]
	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
	}
	for _, required := range []string{
		"MATCH (w:KubernetesWorkload {cluster_id: $cluster_id})",
		"w.evidence_source = $evidence_source",
		"(w.scope_id IS NULL OR w.scope_id = $scope_id)",
		"coalesce(w.generation_id, \"\") <> $generation_id",
		"($max_source_order_key = \"\" OR coalesce(w.source_order_key, \"\") <= $max_source_order_key)",
		"DETACH DELETE w",
	} {
		if !strings.Contains(stmt.Cypher, required) {
			t.Fatalf("retract Cypher missing %q:\n%s", required, stmt.Cypher)
		}
	}
	if got := stmt.Parameters["cluster_id"]; got != "prod-eks" {
		t.Fatalf("cluster_id = %#v, want prod-eks", got)
	}
	if got := stmt.Parameters["scope_id"]; got != "k8s://prod-eks" {
		t.Fatalf("scope_id = %#v, want k8s://prod-eks", got)
	}
	if got := stmt.Parameters["generation_id"]; got != "gen-current" {
		t.Fatalf("generation_id = %#v, want gen-current", got)
	}
	if got := stmt.Parameters["max_source_order_key"]; got != "2026-12-31T18:00:00.000000000Z}" {
		t.Fatalf("max_source_order_key = %#v, want fence", got)
	}
	if got := stmt.Parameters["evidence_source"]; got != "reducer/kubernetes-workloads" {
		t.Fatalf("evidence_source = %#v, want reducer/kubernetes-workloads", got)
	}
}

func TestKubernetesWorkloadNodeWriterRetractRequiresIdentity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		writer         *WorkloadNodeWriter
		clusterID      string
		scopeID        string
		generationID   string
		evidenceSource string
		wantError      string
	}{
		{name: "cluster", writer: NewWorkloadNodeWriter(&recordingExecutor{}, 0), scopeID: "s", generationID: "g", evidenceSource: "e", wantError: "cluster_id"},
		{name: "scope", writer: NewWorkloadNodeWriter(&recordingExecutor{}, 0), clusterID: "c", generationID: "g", evidenceSource: "e", wantError: "scope_id"},
		{name: "generation", writer: NewWorkloadNodeWriter(&recordingExecutor{}, 0), clusterID: "c", scopeID: "s", evidenceSource: "e", wantError: "generation_id"},
		{name: "evidence", writer: NewWorkloadNodeWriter(&recordingExecutor{}, 0), clusterID: "c", scopeID: "s", generationID: "g", wantError: "evidence_source"},
		{name: "executor", writer: NewWorkloadNodeWriter(nil, 0), clusterID: "c", scopeID: "s", generationID: "g", evidenceSource: "e", wantError: "executor"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := tt.writer.RetractStaleKubernetesWorkloadNodes(
				context.Background(), tt.clusterID, tt.scopeID, tt.generationID, "", tt.evidenceSource,
			)
			if err == nil || !strings.Contains(err.Error(), tt.wantError) {
				t.Fatalf("error = %v, want %q", err, tt.wantError)
			}
		})
	}
}
