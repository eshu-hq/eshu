// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"context"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
)

// BenchmarkObservabilityTopologyWriter measures the statement-construction,
// screening, and batching cost of one complete topology generation at a
// production-like per-scope cardinality (5000 dashboard nodes, 5000
// datasource nodes, 5000 uid bridges, 5000 guarded workload bridges). The
// backend executor is a no-op so the benchmark isolates Eshu-owned
// write-path work — node upserts, desired-set retracts, edge upserts, and
// stale sweeps — from graph round trips, proving the write side has no
// per-row statement fan-out (#12236 scaled-perf tier; backend timing is
// measured in the live run named in the PR).
func BenchmarkObservabilityTopologyWriter(b *testing.B) {
	const n = 5000
	nodes := make([]map[string]any, 0, 2*n)
	edges := make([]map[string]any, 0, 2*n)
	for i := 0; i < n; i++ {
		nodes = append(nodes, map[string]any{
			"label": "GrafanaDashboard", "uid": fmt.Sprintf("dash-%d", i),
			"name": fmt.Sprintf("Dashboard %d", i), "provider": "grafana",
			"source_instance_id": "graf-1", "provider_uid": fmt.Sprintf("dash-%d", i),
			"cluster": "prod-1", "namespace": "payments", "service_name": "checkout",
		})
		nodes = append(nodes, map[string]any{
			"label": "ObservabilitySource", "uid": fmt.Sprintf("ds-%d", i),
			"name": fmt.Sprintf("Source %d", i), "provider": "grafana",
			"source_instance_id": "graf-1", "provider_uid": fmt.Sprintf("ds-%d", i),
		})
		edges = append(edges, map[string]any{
			"relationship_type": "QUERIES_DATASOURCE",
			"source_label":      "GrafanaDashboard", "target_label": "ObservabilitySource",
			"source_uid": fmt.Sprintf("dash-%d", i), "target_key": fmt.Sprintf("ds-%d", i),
			"resolution_method": "exact_datasource_uid",
		})
		edges = append(edges, map[string]any{
			"relationship_type": "OBSERVES_WORKLOAD",
			"source_label":      "GrafanaDashboard", "target_label": "KubernetesWorkload",
			"source_uid": fmt.Sprintf("dash-%d", i), "target_key": "checkout",
			"cluster": "prod-1", "namespace": "payments",
			"resolution_method": "exact_cluster_namespace_name",
		})
	}
	writer := NewObservabilityCoverageEdgeWriter(testkit.NoopGroupExecutor{}, 500)
	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := writer.WriteObservabilityTopology(ctx, nodes, edges, "scope-1", "gen-1", "reducer/observability-topology", true); err != nil {
			b.Fatalf("WriteObservabilityTopology: %v", err)
		}
	}
}
