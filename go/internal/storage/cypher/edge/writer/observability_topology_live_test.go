// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package writer

import (
	"context"
	"sync"
	"testing"
)

// TestLiveObservabilityTopologyAmbiguousBridgeAndSweep is the live-backend
// half of the #12236 proof: an exact (cluster, namespace, name) key matching
// two KubernetesWorkload nodes writes no bridge; with one match the bridge
// lands exactly once across replays; a complete later generation sweeps
// the stale node and edge while a delta generation never does. It skips
// unless ESHU_CYPHER_BOLT_DSN names a reachable backend.
func TestLiveObservabilityTopologyAmbiguousBridgeAndSweep(t *testing.T) {
	runner := openBoltTestRunner(t)
	t.Cleanup(func() { runner.close(context.Background()) })
	ctx := context.Background()

	const (
		scopeID  = "scope-12236-live"
		evidence = "reducer/observability-topology"
		ruleUID  = "12236-live-rule"
		w1       = "12236-live-workload-1"
		w2       = "12236-live-workload-2"
	)
	cleanup := func() {
		_ = boltWriteStatement(context.Background(), runner,
			`MATCH (n) WHERE n.uid IN [$a, $b, $c] DETACH DELETE n`,
			map[string]any{"a": ruleUID, "b": w1, "c": w2})
	}
	cleanup()
	t.Cleanup(cleanup)

	for _, uid := range []string{w1, w2} {
		if err := boltWriteStatement(ctx, runner,
			`MERGE (w:KubernetesWorkload {uid: $uid}) SET w.cluster_id = 'prod-1', w.namespace = 'payments', w.name = 'checkout'`,
			map[string]any{"uid": uid}); err != nil {
			t.Fatalf("seed workload %s: %v", uid, err)
		}
	}

	writer := NewObservabilityCoverageEdgeWriter(&boltProbeTestExecutor{runner: runner}, 0)
	nodes := []map[string]any{{
		"label": "AlertRule", "uid": ruleUID, "name": "CheckoutHigh5xx",
		"provider": "grafana", "source_instance_id": "graf-live", "provider_uid": "rule-live",
	}}
	edges := []map[string]any{{
		"relationship_type": "MONITORS_WORKLOAD", "source_label": "AlertRule",
		"target_label": "KubernetesWorkload", "source_uid": ruleUID,
		"target_key": "checkout", "cluster": "prod-1", "namespace": "payments",
		"resolution_method": "exact_cluster_namespace_name",
	}}
	countEdges := func() int64 {
		n, err := boltCount(ctx, runner,
			`MATCH (:AlertRule {uid: $uid})-[r:MONITORS_WORKLOAD]->() RETURN count(r) AS count`,
			map[string]any{"uid": ruleUID})
		if err != nil {
			t.Fatalf("count bridges: %v", err)
		}
		return n
	}
	countRule := func() int64 {
		n, err := boltCount(ctx, runner,
			`MATCH (n:AlertRule {uid: $uid}) RETURN count(n) AS count`,
			map[string]any{"uid": ruleUID})
		if err != nil {
			t.Fatalf("count rule nodes: %v", err)
		}
		return n
	}

	// Ambiguous: two exact matches must write no bridge.
	if err := writer.WriteObservabilityTopology(ctx, nodes, edges, scopeID, "gen-1", evidence, false); err != nil {
		t.Fatalf("ambiguous write: %v", err)
	}
	if got := countEdges(); got != 0 {
		t.Fatalf("ambiguous exact key wrote %d bridges, want 0", got)
	}

	// Unique: one match lands the bridge; replaying the same batch keeps
	// exactly one edge (idempotency).
	if err := boltWriteStatement(ctx, runner, `MATCH (w:KubernetesWorkload {uid: $uid}) DETACH DELETE w`, map[string]any{"uid": w2}); err != nil {
		t.Fatalf("delete duplicate workload: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := writer.WriteObservabilityTopology(ctx, nodes, edges, scopeID, "gen-1", evidence, false); err != nil {
			t.Fatalf("unique write %d: %v", i, err)
		}
	}
	if got := countEdges(); got != 1 {
		t.Fatalf("unique exact key wrote %d bridges after replay, want 1", got)
	}

	// Contention: concurrent duplicate delivery of the same generation
	// through the one shared writer (the correlation and materialization
	// handlers both call it) must converge to the same single bridge with
	// no error and no duplicate node or edge.
	const contenders = 8
	var wg sync.WaitGroup
	errs := make(chan error, contenders)
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- writer.WriteObservabilityTopology(ctx, nodes, edges, scopeID, "gen-1", evidence, false)
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent duplicate delivery: %v", err)
		}
	}
	if got := countEdges(); got != 1 {
		t.Fatalf("concurrent duplicate delivery wrote %d bridges, want 1", got)
	}
	if got := countRule(); got != 1 {
		t.Fatalf("concurrent duplicate delivery wrote %d rule nodes, want 1", got)
	}

	// Delta: an empty partial generation must not sweep.
	if err := writer.WriteObservabilityTopology(ctx, nil, nil, scopeID, "gen-2", evidence, false); err != nil {
		t.Fatalf("delta write: %v", err)
	}
	if got := countRule(); got != 1 {
		t.Fatalf("delta generation swept the rule node (count=%d)", got)
	}

	// Complete: an empty complete generation sweeps stale node and edge.
	if err := writer.WriteObservabilityTopology(ctx, nil, nil, scopeID, "gen-2", evidence, true); err != nil {
		t.Fatalf("complete write: %v", err)
	}
	if got := countRule(); got != 0 {
		t.Fatalf("complete generation left a stale rule node (count=%d)", got)
	}
}
