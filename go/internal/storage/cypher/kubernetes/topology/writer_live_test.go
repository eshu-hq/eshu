// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_nornicdb_answer_truth

package topology

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type liveRunner struct {
	driver   neo4jdriver.DriverWithContext
	database string
}

func openLiveRunner(t *testing.T) *liveRunner {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_CYPHER_BOLT_DSN"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("ESHU_NEO4J_URI"))
	}
	if dsn == "" {
		t.Fatalf("ESHU_CYPHER_BOLT_DSN/ESHU_NEO4J_URI must be set when running -tags live_nornicdb_answer_truth")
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
	return &liveRunner{driver: driver, database: database}
}

func (r *liveRunner) Execute(ctx context.Context, stmt sourcecypher.Statement) error {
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

func (r *liveRunner) ExecuteCypher(ctx context.Context, stmt graph.CypherStatement) error {
	return r.Execute(ctx, sourcecypher.Statement{Cypher: stmt.Cypher, Parameters: stmt.Parameters})
}

func (r *liveRunner) count(t *testing.T, cypher string, params map[string]any) int64 {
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

func (r *liveRunner) profileOps(t *testing.T, cypher string, params map[string]any) string {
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

func edgeRow(relType, sourceLabel, sourceUID, targetLabel, targetUID string) map[string]any {
	return map[string]any{
		"relationship_type": relType, "source_label": sourceLabel, "source_uid": sourceUID,
		"target_label": targetLabel, "target_uid": targetUID, "resolution_method": "live_test", "cluster_id": "c12231",
	}
}

func nodeRow(uid, cluster string, extra map[string]any) map[string]any {
	row := map[string]any{"uid": uid, "cluster_id": cluster, "namespace": "payments", "name": uid, "source_fact_id": "f-" + uid}
	for k, v := range extra {
		row[k] = v
	}
	return row
}

// TestKubernetesTopologyWriterLiveDeltaTombstone proves on live Neo4j that
// the topology writer is idempotent under retry, never fabricates an edge
// endpoint, retracts a removed node and a removed edge of every type on a
// complete snapshot, leaves another cluster and the KubernetesWorkload nodes
// untouched, and that a by-source retract removes only the named sources'
// stale edges. The retract statements must anchor on an index seek.
func TestKubernetesTopologyWriterLiveDeltaTombstone(t *testing.T) {
	ctx := context.Background()
	runner := openLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}
	const scope, cluster, other = "k8s:c12231", "c12231", "c12231-other"
	cleanup := func() {
		for _, label := range append(NodeLabels(), WorkloadLabel) {
			_ = runner.Execute(context.Background(), sourcecypher.Statement{
				Cypher:     "MATCH (n:" + label + ") WHERE n.cluster_id IN $clusters DETACH DELETE n",
				Parameters: map[string]any{"clusters": []string{cluster, other}},
			})
		}
	}
	t.Cleanup(cleanup)
	cleanup()
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher:     "UNWIND $uids AS uid MERGE (w:KubernetesWorkload {uid: uid}) SET w.cluster_id = $cluster",
		Parameters: map[string]any{"uids": []string{"w-owner", "w-pod", "w-other"}, "cluster": cluster},
	}); err != nil {
		t.Fatalf("seed workloads: %v", err)
	}

	w := NewClusterGraphWriter(runner, 2)
	gen1Nodes := map[string][]map[string]any{
		ServiceLabel:           {nodeRow("svc", cluster, nil), nodeRow("svc-gone", cluster, nil)},
		IngressLabel:           {nodeRow("ing", cluster, nil)},
		GatewayRouteLabel:      {nodeRow("route", cluster, nil)},
		NodeLabel:              {nodeRow("node", cluster, nil)},
		PVCLabel:               {nodeRow("pvc", cluster, nil)},
		SecretLabel:            {nodeRow("sec", cluster, map[string]any{"observation_source": "inferred_ref"})},
		ExternalSecretLabel:    {nodeRow("es", cluster, nil)},
		GitOpsApplicationLabel: {nodeRow("app", cluster, nil)},
	}
	gen1Edges := []map[string]any{
		edgeRow("OWNS_WORKLOAD", WorkloadLabel, "w-owner", WorkloadLabel, "w-pod"),
		edgeRow("SELECTS_POD", ServiceLabel, "svc", WorkloadLabel, "w-pod"),
		edgeRow("ROUTES_TO_SERVICE", IngressLabel, "ing", ServiceLabel, "svc"),
		edgeRow("ROUTES_TO_SERVICE", GatewayRouteLabel, "route", ServiceLabel, "svc-gone"),
		edgeRow("SCHEDULED_ON", WorkloadLabel, "w-pod", NodeLabel, "node"),
		edgeRow("MOUNTS_PVC", WorkloadLabel, "w-pod", PVCLabel, "pvc"),
		edgeRow("USES_SECRET_REF", WorkloadLabel, "w-pod", SecretLabel, "sec"),
		edgeRow("MATERIALIZES_SECRET", ExternalSecretLabel, "es", SecretLabel, "sec"),
		// The target node does not exist: MATCH-MATCH-MERGE must write nothing.
		edgeRow("MOUNTS_PVC", WorkloadLabel, "w-pod", PVCLabel, "pvc-missing"),
	}
	for attempt := 0; attempt < 2; attempt++ {
		for _, label := range NodeLabels() {
			if err := w.WriteKubernetesTopologyNodes(ctx, label, gen1Nodes[label], scope, "gen-1", EvidenceSource); err != nil {
				t.Fatalf("write %s nodes (attempt %d): %v", label, attempt, err)
			}
		}
		if err := w.WriteKubernetesTopologyEdges(ctx, gen1Edges, scope, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("write edges (attempt %d): %v", attempt, err)
		}
	}
	if err := w.WriteKubernetesTopologyNodes(ctx, ServiceLabel, []map[string]any{nodeRow("svc-other", other, nil)}, "k8s:other", "gen-o", EvidenceSource); err != nil {
		t.Fatalf("write other cluster: %v", err)
	}

	topologyEdges := "MATCH ()-[r]->() WHERE r.scope_id = $scope AND r.evidence_source = $source RETURN count(r) AS cnt"
	edgeParams := map[string]any{"scope": scope, "source": EvidenceSource}
	if got := runner.count(t, topologyEdges, edgeParams); got != 8 {
		t.Fatalf("gen-1 edges = %d, want 8 (retry idempotent, missing endpoint not written)", got)
	}
	if got := runner.count(t, "MATCH (p:KubernetesPVC {uid: 'pvc-missing'}) RETURN count(p) AS cnt", nil); got != 0 {
		t.Fatalf("fabricated missing PVC endpoint count = %d", got)
	}

	retractParams := map[string]any{"scope_id": scope, "cluster_id": cluster, "generation_id": "gen-2", "evidence_source": EvidenceSource}
	for _, cypher := range []string{staleNodesCypher(ServiceLabel), staleEdgesCypher(WorkloadLabel)} {
		ops := runner.profileOps(t, cypher, retractParams)
		t.Logf("PROFILE ops: %s", ops)
		if !strings.Contains(ops, "NodeIndexSeek") {
			t.Errorf("retract does not anchor on an index seek: %s", ops)
		}
		if strings.Contains(ops, "AllNodesScan") || strings.Contains(ops, "NodeByLabelScan") {
			t.Errorf("retract scans a whole label: %s", ops)
		}
	}

	// Generation 2 (complete snapshot): svc-gone and SCHEDULED_ON disappear.
	gen2Nodes := map[string][]map[string]any{}
	for label, rows := range gen1Nodes {
		gen2Nodes[label] = rows
	}
	gen2Nodes[ServiceLabel] = gen1Nodes[ServiceLabel][:1]
	var gen2Edges []map[string]any
	for _, edge := range gen1Edges {
		if edge["relationship_type"] == "SCHEDULED_ON" || edge["target_uid"] == "svc-gone" {
			continue
		}
		gen2Edges = append(gen2Edges, edge)
	}
	for _, label := range NodeLabels() {
		if err := w.WriteKubernetesTopologyNodes(ctx, label, gen2Nodes[label], scope, "gen-2", EvidenceSource); err != nil {
			t.Fatalf("write gen-2 %s nodes: %v", label, err)
		}
	}
	if err := w.WriteKubernetesTopologyEdges(ctx, gen2Edges, scope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("write gen-2 edges: %v", err)
	}
	if err := w.RetractStaleKubernetesTopologyEdges(ctx, scope, cluster, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("retract stale edges: %v", err)
	}
	if err := w.RetractStaleKubernetesTopologyNodes(ctx, cluster, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("retract stale nodes: %v", err)
	}
	if got := runner.count(t, "MATCH (s:KubernetesService {uid: 'svc-gone'}) RETURN count(s) AS cnt", nil); got != 0 {
		t.Fatalf("stale service survived the complete-snapshot retract")
	}
	if got := runner.count(t, "MATCH ()-[r:SCHEDULED_ON]->() WHERE r.scope_id = $scope RETURN count(r) AS cnt", map[string]any{"scope": scope}); got != 0 {
		t.Fatalf("stale SCHEDULED_ON survived the complete-snapshot retract")
	}
	if got := runner.count(t, topologyEdges, edgeParams); got != 6 {
		t.Fatalf("gen-2 edges = %d, want 6", got)
	}
	if got := runner.count(t, "MATCH (s:KubernetesService {uid: 'svc-other'}) RETURN count(s) AS cnt", nil); got != 1 {
		t.Fatalf("another cluster's node was retracted")
	}
	if got := runner.count(t, "MATCH (w:KubernetesWorkload) WHERE w.cluster_id = $c RETURN count(w) AS cnt", map[string]any{"c": cluster}); got != 3 {
		t.Fatalf("KubernetesWorkload nodes = %d, want 3: the topology writer must never delete them", got)
	}

	// Generation 3 (partial snapshot): only the workload sources are named, so
	// their stale gen-2 edges go and every other source's gen-2 edge stays.
	if err := w.RetractStaleKubernetesTopologyEdgesBySources(ctx, scope, map[string][]string{WorkloadLabel: {"w-owner", "w-pod"}}, "gen-3", EvidenceSource); err != nil {
		t.Fatalf("by-source retract: %v", err)
	}
	if got := runner.count(t, topologyEdges, edgeParams); got != 3 {
		t.Fatalf("after by-source retract edges = %d, want 3 (SELECTS_POD, ROUTES_TO_SERVICE, MATERIALIZES_SECRET)", got)
	}
}
