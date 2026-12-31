// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package kubernetes

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	sdkgraph "github.com/eshu-hq/eshu-sdk/runtimecontract/graph"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type workloadLiveRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openWorkloadLiveRunner(t *testing.T) *workloadLiveRunner {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_neo4j_answer_truth")
	}
	database := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DATABASE"))
	if database == "" {
		database = "neo4j"
	}
	driver, err := neo4jdriver.NewDriverWithContext(dsn, neo4jdriver.NoAuth())
	if err != nil {
		t.Fatalf("open bolt driver %q: %v", dsn, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := driver.VerifyConnectivity(ctx); err != nil {
		_ = driver.Close(ctx)
		t.Fatalf("verify bolt connectivity %q: %v", dsn, err)
	}
	t.Cleanup(func() { _ = driver.Close(context.Background()) })
	return &workloadLiveRunner{driver: driver, database: database}
}

func (r *workloadLiveRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	_, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		res, err := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
		if err != nil {
			return nil, err
		}
		_, err = res.Consume(ctx)
		return nil, err
	})
	return err
}

func (r *workloadLiveRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *workloadLiveRunner) count(t *testing.T, cypher string, params map[string]any) int64 {
	t.Helper()
	session := r.driver.NewSession(context.Background(), neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(context.Background(), cypher, params)
	if err != nil {
		t.Fatalf("query %q: %v", cypher, err)
	}
	rec, err := res.Single(context.Background())
	if err != nil {
		t.Fatalf("query %q: %v", cypher, err)
	}
	value, _ := rec.Get("cnt")
	return value.(int64)
}

func (r *workloadLiveRunner) profileOps(t *testing.T, cypher string, params map[string]any) string {
	t.Helper()
	session := r.driver.NewSession(context.Background(), neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeWrite, DatabaseName: r.database})
	defer func() { _ = session.Close(context.Background()) }()
	res, err := session.Run(context.Background(), "PROFILE "+cypher, params)
	if err != nil {
		t.Fatalf("PROFILE %q: %v", cypher, err)
	}
	summary, err := res.Consume(context.Background())
	if err != nil || summary.Profile() == nil {
		t.Fatalf("PROFILE %q: summary=%v err=%v", cypher, summary, err)
	}
	var ops []string
	var walk func(p neo4jdriver.ProfiledPlan)
	walk = func(p neo4jdriver.ProfiledPlan) {
		ops = append(ops, p.Operator())
		for _, child := range p.Children() {
			walk(child)
		}
	}
	walk(summary.Profile())
	return strings.Join(ops, " ")
}

func liveWorkloadRow(uid, name, clusterID, scopeID, generationID, orderKey string) map[string]any {
	return map[string]any{
		"uid":              uid,
		"name":             name,
		"kind":             "Deployment",
		"namespace":        "default",
		"cluster_id":       clusterID,
		"scope_id":         scopeID,
		"generation_id":    generationID,
		"source_order_key": orderKey,
		"api_version":      "apps/v1",
		"labels_json":      "{}",
		"annotations_json": "{}",
	}
}

// TestKubernetesWorkloadRetractStaleNodesLive proves on live Neo4j that:
//  1. WriteKubernetesWorkloadNodes stamps scope_id, generation_id, and
//     source_order_key onto canonical KubernetesWorkload nodes.
//  2. RetractStaleKubernetesWorkloadNodes anchors on NodeIndexSeek over
//     kubernetes_workload_cluster_id (no AllNodesScan/NodeByLabelScan).
//  3. Complete-snapshot retraction deletes absent prior-generation and legacy
//     unstamped nodes (detaching incident edges) while sparing current-gen
//     nodes, newer source_order_key nodes (late stale replay fence), other
//     clusters, other scopes, and foreign evidence sources.
func TestKubernetesWorkloadRetractStaleNodesLive(t *testing.T) {
	ctx := context.Background()
	runner := openWorkloadLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		cluster      = "c13713-live"
		otherCluster = "c13713-other"
		scope        = "k8s:c13713"
		otherScope   = "k8s:c13713-other"
		evidenceSrc  = "reducer/kubernetes-workloads"
		foreignSrc   = "foreign_producer_13713"
		gen1         = "gen-13713-1"
		gen2         = "gen-13713-2"
		gen3         = "gen-13713-3"
	)

	cleanup := func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     "MATCH (w:KubernetesWorkload) WHERE w.cluster_id IN $clusters DETACH DELETE w",
			Parameters: map[string]any{"clusters": []string{cluster, otherCluster}},
		})
	}
	t.Cleanup(cleanup)
	cleanup()

	writer := NewWorkloadNodeWriter(runner, 10)
	// Seed generation 1 (surviving + deleted), a newer gen-3 node (must survive
	// a gen-2 fence), another cluster, another scope, and a foreign producer.
	if err := writer.WriteKubernetesWorkloadNodes(ctx, []map[string]any{
		liveWorkloadRow("k8s:13713:keep", "api", cluster, scope, gen1, "2026-04-20T00:00:01.000000000Z|f1"),
		liveWorkloadRow("k8s:13713:deleted", "old-worker", cluster, scope, gen1, "2026-04-20T00:00:01.000000000Z|f2"),
		liveWorkloadRow("k8s:13713:newer", "future-api", cluster, scope, gen3, "2026-04-20T00:00:03.000000000Z|f3"),
		liveWorkloadRow("k8s:13713:other-cluster", "other", otherCluster, scope, gen1, "2026-04-20T00:00:01.000000000Z|f4"),
		liveWorkloadRow("k8s:13713:other-scope", "sibling", cluster, otherScope, gen1, "2026-04-20T00:00:01.000000000Z|f5"),
	}, evidenceSrc); err != nil {
		t.Fatalf("seed gen-1 workload nodes: %v", err)
	}
	if err := writer.WriteKubernetesWorkloadNodes(ctx, []map[string]any{
		liveWorkloadRow("k8s:13713:foreign", "foreign", cluster, scope, gen1, "2026-04-20T00:00:01.000000000Z|f6"),
	}, foreignSrc); err != nil {
		t.Fatalf("seed foreign workload node: %v", err)
	}
	// Seed a legacy pre-#13713 unstamped node (NULL scope_id/generation_id/source_order_key)
	// plus an incident edge on the deleted node to prove DETACH DELETE cleans both.
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher: `
MERGE (legacy:KubernetesWorkload {uid: 'k8s:13713:legacy'})
  SET legacy.name = 'legacy-pod',
      legacy.kind = 'Pod',
      legacy.namespace = 'default',
      legacy.cluster_id = $cluster_id,
      legacy.evidence_source = $evidence_source
WITH legacy
MATCH (del:KubernetesWorkload {uid: 'k8s:13713:deleted'})
MERGE (del)-[:TEST_INCIDENT_13713]->(legacy)`,
		Parameters: map[string]any{
			"cluster_id":      cluster,
			"evidence_source": evidenceSrc,
		},
	}); err != nil {
		t.Fatalf("seed legacy unstamped workload node: %v", err)
	}

	// Verify generation 2 upsert stamps scope_id, generation_id, source_order_key.
	if err := writer.WriteKubernetesWorkloadNodes(ctx, []map[string]any{
		liveWorkloadRow("k8s:13713:keep", "api", cluster, scope, gen2, "2026-04-20T00:00:02.000000000Z|f7"),
	}, evidenceSrc); err != nil {
		t.Fatalf("upsert gen-2 surviving workload node: %v", err)
	}
	if got := runner.count(t,
		`MATCH (w:KubernetesWorkload {uid: 'k8s:13713:keep'})
		 WHERE w.scope_id = $scope_id AND w.generation_id = $generation_id
		   AND w.source_order_key = '2026-04-20T00:00:02.000000000Z|f7'
		 RETURN count(w) AS cnt`,
		map[string]any{"scope_id": scope, "generation_id": gen2},
	); got != 1 {
		t.Fatalf("stamped gen-2 surviving node count = %d, want 1", got)
	}

	// Execute production retraction method and prove deleted prior-gen and legacy
	// unstamped nodes are removed while all fenced/surviving nodes remain.
	if err := writer.RetractStaleKubernetesWorkloadNodes(
		ctx,
		cluster,
		scope,
		gen2,
		"2026-04-20T00:00:02.000000000Z}",
		evidenceSrc,
	); err != nil {
		t.Fatalf("RetractStaleKubernetesWorkloadNodes: %v", err)
	}

	// PROFILE retraction statement (also proves retry idempotency): must anchor on
	// kubernetes_workload_cluster_id.
	profileOps := runner.profileOps(t, retractStaleKubernetesWorkloadNodesCypher, map[string]any{
		"cluster_id":           cluster,
		"scope_id":             scope,
		"generation_id":        gen2,
		"max_source_order_key": "2026-04-20T00:00:02.000000000Z}",
		"evidence_source":      evidenceSrc,
	})
	t.Logf("retractStaleKubernetesWorkloadNodesCypher PROFILE ops: %s", profileOps)
	if !strings.Contains(profileOps, "NodeIndexSeek") && !strings.Contains(profileOps, "NodeUniqueIndexSeek") {
		t.Errorf("retractStaleKubernetesWorkloadNodesCypher does not anchor on an index seek: %s", profileOps)
	}
	if strings.Contains(profileOps, "AllNodesScan") || strings.Contains(profileOps, "NodeByLabelScan") {
		t.Errorf("retractStaleKubernetesWorkloadNodesCypher scans a whole label: %s", profileOps)
	}

	// Assert deleted prior-gen and legacy unstamped nodes are gone.
	for _, goneUID := range []string{"k8s:13713:deleted", "k8s:13713:legacy"} {
		if got := runner.count(t, "MATCH (w:KubernetesWorkload {uid: $uid}) RETURN count(w) AS cnt", map[string]any{"uid": goneUID}); got != 0 {
			t.Fatalf("retracted workload %s count = %d, want 0", goneUID, got)
		}
	}

	// Assert surviving gen-2, newer gen-3, other cluster, other scope, and foreign producer remain.
	for _, keepUID := range []string{
		"k8s:13713:keep",
		"k8s:13713:newer",
		"k8s:13713:other-cluster",
		"k8s:13713:other-scope",
		"k8s:13713:foreign",
	} {
		if got := runner.count(t, "MATCH (w:KubernetesWorkload {uid: $uid}) RETURN count(w) AS cnt", map[string]any{"uid": keepUID}); got != 1 {
			t.Fatalf("surviving workload %s count = %d, want 1", keepUID, got)
		}
	}
}
