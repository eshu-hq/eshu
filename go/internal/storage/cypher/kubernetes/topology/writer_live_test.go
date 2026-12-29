// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package topology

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

func (r *liveRunner) ExecuteCypher(ctx context.Context, stmt sdkgraph.CypherStatement) error {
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
		ServiceLabel:            {nodeRow("svc", cluster, nil), nodeRow("svc-gone", cluster, nil)},
		IngressLabel:            {nodeRow("ing", cluster, nil)},
		GatewayRouteLabel:       {nodeRow("route", cluster, nil)},
		NodeLabel:               {nodeRow("node", cluster, nil)},
		PVCLabel:                {nodeRow("pvc", cluster, nil)},
		SecretLabel:             {nodeRow("sec", cluster, map[string]any{"observation_source": "inferred_ref"})},
		ExternalSecretLabel:     {nodeRow("es", cluster, nil)},
		GitOpsApplicationLabel:  {nodeRow("app", cluster, nil)},
		CrossplaneResourceLabel: {nodeRow("cr", cluster, map[string]any{"kind": "Instance", "api_version": "rds.aws.upbound.io/v1beta1", "group_version_resource": "rds.aws.upbound.io/v1beta1/instances"})},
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

func bridgeLiveRow(relType, sourceLabel, sourceUID, targetLabel, targetKey string) map[string]any {
	return map[string]any{
		"relationship_type": relType, "source_label": sourceLabel, "source_uid": sourceUID,
		"target_label": targetLabel, "target_key": targetKey, "resolution_method": "live_test",
		"match_key": targetKey, "cluster_id": "c12231b",
	}
}

// TestKubernetesTopologyBridgesLiveDeltaTombstone proves on live Neo4j that
// the cross-domain bridges are idempotent under retry, never fabricate a
// target, that the desired-set retract removes only the stale bridge of an
// observed source, that the cluster sweep removes prior-generation bridges,
// and that EXPOSED_VIA and DEPLOYS_FROM edges another producer wrote survive
// every bridge retract. The retracts must anchor on an index seek.
func TestKubernetesTopologyBridgesLiveDeltaTombstone(t *testing.T) {
	ctx := context.Background()
	runner := openLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}
	const scope, cluster = "k8s:c12231b", "c12231b"
	const foreign = "foreign_producer"
	seed := `
MERGE (n:KubernetesNode {uid: 'b-node'}) SET n.cluster_id = $cluster
MERGE (p:KubernetesPVC {uid: 'b-pvc'}) SET p.cluster_id = $cluster
MERGE (s:KubernetesService {uid: 'b-svc'}) SET s.cluster_id = $cluster
MERGE (i:KubernetesIngress {uid: 'b-ing'}) SET i.cluster_id = $cluster
MERGE (e:KubernetesExternalSecret {uid: 'b-es'}) SET e.cluster_id = $cluster
MERGE (a:KubernetesGitOpsApplication {uid: 'b-app'}) SET a.cluster_id = $cluster
MERGE (hub:KubernetesGitOpsApplication {uid: 'b-hub-app'}) SET hub.cluster_id = 'hub-cluster'
MERGE (w:KubernetesWorkload {uid: 'b-w'}) SET w.cluster_id = $cluster
MERGE (ec2:CloudResource {uid: 'b-cr-ec2'})
MERGE (ebs:CloudResource {uid: 'b-cr-ebs'})
MERGE (lb:CloudResource {uid: 'b-cr-lb'})
MERGE (lb2:CloudResource {uid: 'b-cr-lb2'})
MERGE (sm:CloudResource {uid: 'b-cr-sm'})
MERGE (d:DNSRecord {uid: 'b-dns'})
MERGE (r:Repository {id: 'b-repo'})
MERGE (r2:Repository {id: 'b-repo-src'})
MERGE (wi:WorkloadInstance {id: 'b-wi'})
MERGE (a)-[f1:DEPLOYS_FROM]->(r2) SET f1.evidence_source = $foreign, f1.scope_id = $scope
MERGE (s)-[f2:EXPOSED_VIA]->(lb2) SET f2.evidence_source = $foreign, f2.scope_id = $scope`
	cleanup := func() {
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher: `MATCH (n) WHERE n.uid STARTS WITH 'b-' OR n.id STARTS WITH 'b-' DETACH DELETE n`,
		})
	}
	t.Cleanup(cleanup)
	cleanup()
	if err := runner.Execute(ctx, sourcecypher.Statement{Cypher: seed, Parameters: map[string]any{
		"cluster": cluster, "foreign": foreign, "scope": scope,
	}}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	w := NewClusterGraphWriter(runner, 2)
	gen1 := []map[string]any{
		bridgeLiveRow("BACKED_BY", NodeLabel, "b-node", CloudResourceLabel, "b-cr-ec2"),
		bridgeLiveRow("BACKED_BY", PVCLabel, "b-pvc", CloudResourceLabel, "b-cr-ebs"),
		bridgeLiveRow("EXPOSED_VIA", ServiceLabel, "b-svc", CloudResourceLabel, "b-cr-lb"),
		bridgeLiveRow("EXPOSED_VIA", IngressLabel, "b-ing", DNSRecordLabel, "b-dns"),
		bridgeLiveRow("READS_REMOTE_SECRET", ExternalSecretLabel, "b-es", CloudResourceLabel, "b-cr-sm"),
		bridgeLiveRow("DEPLOYS_FROM", GitOpsApplicationLabel, "b-app", RepositoryLabel, "b-repo"),
		bridgeLiveRow("SYNCS_RESOURCE", GitOpsApplicationLabel, "b-hub-app", WorkloadLabel, "b-w"),
		bridgeLiveRow("BINDS_LIVE_WORKLOAD", WorkloadLabel, "b-w", WorkloadInstanceLabel, "b-wi"),
		// The target is not in the graph: MATCH-MATCH-MERGE must write nothing.
		bridgeLiveRow("BACKED_BY", PVCLabel, "b-pvc", CloudResourceLabel, "b-cr-missing"),
	}
	for attempt := 0; attempt < 2; attempt++ {
		if err := w.WriteKubernetesTopologyBridges(ctx, gen1, scope, "gen-1", EvidenceSource); err != nil {
			t.Fatalf("write bridges (attempt %d): %v", attempt, err)
		}
	}
	bridgeCount := "MATCH ()-[r]->() WHERE r.scope_id = $scope AND r.evidence_source = $source RETURN count(r) AS cnt"
	ours := map[string]any{"scope": scope, "source": EvidenceSource}
	theirs := map[string]any{"scope": scope, "source": foreign}
	if got := runner.count(t, bridgeCount, ours); got != 8 {
		t.Fatalf("gen-1 bridges = %d, want 8 (retry idempotent, missing target not written)", got)
	}
	if got := runner.count(t, "MATCH (c:CloudResource {uid: 'b-cr-missing'}) RETURN count(c) AS cnt", nil); got != 0 {
		t.Fatalf("fabricated missing CloudResource target count = %d", got)
	}

	keepRows := map[string]any{
		"rows":            []map[string]any{{"source_uid": "b-svc", "keep_keys": []string{}}},
		"scope_id":        scope,
		"evidence_source": EvidenceSource,
	}
	inboundKeepRows := map[string]any{
		"rows":            []map[string]any{{"target_uid": "b-w", "keep_keys": []string{}}},
		"scope_id":        scope,
		"evidence_source": EvidenceSource,
	}
	sweepParams := map[string]any{"scope_id": scope, "cluster_id": cluster, "generation_id": "gen-2", "evidence_source": EvidenceSource}
	for cypher, params := range map[string]map[string]any{
		bridgeDesiredSetRetractCypher(ServiceLabel): keepRows,
		bridgeClusterSweepCypher(ServiceLabel):      sweepParams,
		bridgeInboundDesiredSetRetractCypher():      inboundKeepRows,
		bridgeInboundClusterSweepCypher():           sweepParams,
	} {
		ops := runner.profileOps(t, cypher, params)
		t.Logf("PROFILE ops: %s", ops)
		if !strings.Contains(ops, "NodeIndexSeek") && !strings.Contains(ops, "NodeUniqueIndexSeek") {
			t.Errorf("bridge retract does not anchor on an index seek: %s", ops)
		}
		if strings.Contains(ops, "AllNodesScan") || strings.Contains(ops, "NodeByLabelScan") {
			t.Errorf("bridge retract scans a whole label: %s", ops)
		}
	}
	// The PROFILE runs executed the retracts; restore gen-1 before the delta.
	if err := w.WriteKubernetesTopologyBridges(ctx, gen1, scope, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("rewrite gen-1 bridges: %v", err)
	}

	// Same-generation reopen: the Service is observed with no bridge now, the
	// Node is observed and keeps its bridge, the Workload is observed with
	// BINDS_LIVE_WORKLOAD kept and hub SYNCS_RESOURCE dropped, every other
	// source is not observed. Service EXPOSED_VIA and hub SYNCS_RESOURCE go.
	desired := []map[string]any{gen1[0], gen1[7]}
	sources := map[string][]string{NodeLabel: {"b-node"}, ServiceLabel: {"b-svc"}, WorkloadLabel: {"b-w"}}
	if err := w.RetractStaleKubernetesTopologyBridges(ctx, desired, sources, scope, EvidenceSource); err != nil {
		t.Fatalf("desired-set retract: %v", err)
	}
	if got := runner.count(t, "MATCH (:KubernetesService {uid: 'b-svc'})-[r:EXPOSED_VIA]->() WHERE r.evidence_source = $source RETURN count(r) AS cnt", ours); got != 0 {
		t.Fatalf("stale Service EXPOSED_VIA survived the desired-set retract")
	}
	if got := runner.count(t, "MATCH (:KubernetesGitOpsApplication {uid: 'b-hub-app'})-[r:SYNCS_RESOURCE]->(:KubernetesWorkload {uid: 'b-w'}) WHERE r.evidence_source = $source RETURN count(r) AS cnt", ours); got != 0 {
		t.Fatalf("stale cross-cluster SYNCS_RESOURCE survived the inbound desired-set retract")
	}
	if got := runner.count(t, bridgeCount, ours); got != 6 {
		t.Fatalf("after desired-set retract bridges = %d, want 6", got)
	}

	// Generation 2 (complete snapshot): restore hub SYNCS_RESOURCE on gen-1,
	// write only BACKED_BY on the Node and BINDS_LIVE_WORKLOAD on gen-2; the
	// cluster sweep (including inbound workload sweep) reaps the rest.
	if err := w.WriteKubernetesTopologyBridges(ctx, []map[string]any{gen1[6]}, scope, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("seed stale gen-1 cross-cluster SYNCS_RESOURCE: %v", err)
	}
	gen2 := []map[string]any{gen1[0], gen1[7]}
	if err := w.WriteKubernetesTopologyBridges(ctx, gen2, scope, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("write gen-2 bridges: %v", err)
	}
	if err := w.RetractStaleKubernetesTopologyBridgesInCluster(ctx, scope, cluster, "gen-2", EvidenceSource); err != nil {
		t.Fatalf("cluster sweep: %v", err)
	}
	if got := runner.count(t, bridgeCount, ours); got != 2 {
		t.Fatalf("gen-2 bridges = %d, want 2", got)
	}
	if got := runner.count(t, bridgeCount, theirs); got != 2 {
		t.Fatalf("foreign DEPLOYS_FROM/EXPOSED_VIA = %d, want 2: bridge retracts must never touch another producer's edges", got)
	}
}
