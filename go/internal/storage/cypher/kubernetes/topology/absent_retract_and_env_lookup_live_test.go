// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

//go:build live_neo4j_answer_truth

package topology

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	reducertopology "github.com/eshu-hq/eshu/go/internal/contract/model/kube"
	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func (r *liveRunner) Run(ctx context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	session := r.driver.NewSession(ctx, neo4jdriver.SessionConfig{AccessMode: neo4jdriver.AccessModeRead, DatabaseName: r.database})
	defer func() { _ = session.Close(ctx) }()
	res, err := session.Run(ctx, cypher, params)
	if err != nil {
		return nil, err
	}
	var out []map[string]any
	for res.Next(ctx) {
		rec := res.Record()
		row := make(map[string]any, len(rec.Keys))
		for i, key := range rec.Keys {
			row[key] = rec.Values[i]
		}
		out = append(out, row)
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// TestKubernetesTopologyAbsentRetractAndEnvLookupLive proves on live Neo4j
// that:
//  1. RetractAbsentKubernetesTopologyNodesInLabel deletes absent nodes in the
//     target label even on a same-generation reopen and when keepUIDs is empty,
//     while sparing other clusters, other evidence sources, and other labels,
//     and anchors on a NodeIndexSeek (no AllNodesScan/NodeByLabelScan).
//  2. NewWorkloadInstanceReader.LookupWorkloadInstances by environment+name
//     returns only matching instances stamped with
//     WorkloadInstanceViaEnvironmentName and anchors on a NodeIndexSeek over
//     the workload_instance_environment index (no AllNodesScan/NodeByLabelScan).
func TestKubernetesTopologyAbsentRetractAndEnvLookupLive(t *testing.T) {
	ctx := context.Background()
	runner := openLiveRunner(t)
	if err := graph.EnsureSchema(ctx, runner, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("graph.EnsureSchema: %v", err)
	}

	const (
		scope        = "k8s:c13586"
		cluster      = "c13586-live"
		otherCluster = "c13586-other"
		foreignSrc   = "foreign_producer_13586"
		envQA        = "c13586-spoke-b-qa"
		envDev       = "c13586-spoke-a-dev"
	)

	cleanup := func() {
		for _, label := range []string{GitOpsApplicationLabel, ServiceLabel} {
			_ = runner.Execute(context.Background(), sourcecypher.Statement{
				Cypher:     "MATCH (n:" + label + ") WHERE n.cluster_id IN $clusters DETACH DELETE n",
				Parameters: map[string]any{"clusters": []string{cluster, otherCluster}},
			})
		}
		_ = runner.Execute(context.Background(), sourcecypher.Statement{
			Cypher:     "MATCH (wi:WorkloadInstance) WHERE wi.id STARTS WITH 'wi13586-' DETACH DELETE wi",
			Parameters: nil,
		})
	}
	t.Cleanup(cleanup)
	cleanup()

	w := NewClusterGraphWriter(runner, 10)
	// Seed 3 GitOps apps in cluster on the SAME generation gen-1, plus a
	// Service in cluster, a GitOps app in another cluster, and a GitOps app
	// stamped by a foreign evidence_source in cluster.
	if err := w.WriteKubernetesTopologyNodes(ctx, GitOpsApplicationLabel, []map[string]any{
		nodeRow("c13586-app-keep", cluster, nil),
		nodeRow("c13586-app-appset", cluster, nil),
		nodeRow("c13586-app-stale", cluster, nil),
	}, scope, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("write cluster gitops apps: %v", err)
	}
	if err := w.WriteKubernetesTopologyNodes(ctx, GitOpsApplicationLabel, []map[string]any{
		nodeRow("c13586-app-other", otherCluster, nil),
	}, "k8s:c13586-other", "gen-1", EvidenceSource); err != nil {
		t.Fatalf("write other-cluster gitops app: %v", err)
	}
	if err := w.WriteKubernetesTopologyNodes(ctx, GitOpsApplicationLabel, []map[string]any{
		nodeRow("c13586-app-foreign", cluster, nil),
	}, scope, "gen-1", foreignSrc); err != nil {
		t.Fatalf("write foreign-source gitops app: %v", err)
	}
	if err := w.WriteKubernetesTopologyNodes(ctx, ServiceLabel, []map[string]any{
		nodeRow("c13586-svc-keep", cluster, nil),
	}, scope, "gen-1", EvidenceSource); err != nil {
		t.Fatalf("write cluster service: %v", err)
	}

	// PROFILE absentNodesCypher: must use NodeIndexSeek (no full scan).
	absentProfileOps := runner.profileOps(t, absentNodesCypher(GitOpsApplicationLabel), map[string]any{
		"cluster_id":      cluster,
		"keep_uids":       []string{"c13586-app-keep", "c13586-app-appset", "c13586-app-stale"},
		"evidence_source": EvidenceSource,
	})
	t.Logf("absentNodesCypher PROFILE ops: %s", absentProfileOps)
	if !strings.Contains(absentProfileOps, "NodeIndexSeek") && !strings.Contains(absentProfileOps, "NodeUniqueIndexSeek") {
		t.Errorf("absentNodesCypher does not anchor on an index seek: %s", absentProfileOps)
	}
	if strings.Contains(absentProfileOps, "AllNodesScan") || strings.Contains(absentProfileOps, "NodeByLabelScan") {
		t.Errorf("absentNodesCypher scans a whole label: %s", absentProfileOps)
	}

	// Same-generation reopen: keep only c13586-app-keep; excluded appset and stale app vanish.
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(ctx, cluster, GitOpsApplicationLabel, []string{"c13586-app-keep"}, EvidenceSource); err != nil {
		t.Fatalf("RetractAbsentKubernetesTopologyNodesInLabel(keep 1): %v", err)
	}
	if got := runner.count(t, "MATCH (n:KubernetesGitOpsApplication {cluster_id: $c, evidence_source: $s}) RETURN count(n) AS cnt",
		map[string]any{"c": cluster, "s": EvidenceSource}); got != 1 {
		t.Fatalf("cluster gitops apps after same-gen reopen = %d, want 1", got)
	}
	if got := runner.count(t, "MATCH (n:KubernetesGitOpsApplication {uid: 'c13586-app-keep'}) RETURN count(n) AS cnt", nil); got != 1 {
		t.Fatalf("kept gitops app missing")
	}

	// Empty keepUIDs: deletes remaining owned GitOps app in cluster, spares other cluster, foreign source, and Service.
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(ctx, cluster, GitOpsApplicationLabel, nil, EvidenceSource); err != nil {
		t.Fatalf("RetractAbsentKubernetesTopologyNodesInLabel(empty keep): %v", err)
	}
	if got := runner.count(t, "MATCH (n:KubernetesGitOpsApplication {cluster_id: $c, evidence_source: $s}) RETURN count(n) AS cnt",
		map[string]any{"c": cluster, "s": EvidenceSource}); got != 0 {
		t.Fatalf("cluster gitops apps after empty keepUIDs = %d, want 0", got)
	}
	for _, survivor := range []struct {
		name, cypher string
	}{
		{"other cluster app", "MATCH (n:KubernetesGitOpsApplication {uid: 'c13586-app-other'}) RETURN count(n) AS cnt"},
		{"foreign source app", "MATCH (n:KubernetesGitOpsApplication {uid: 'c13586-app-foreign'}) RETURN count(n) AS cnt"},
		{"other label service", "MATCH (n:KubernetesService {uid: 'c13586-svc-keep'}) RETURN count(n) AS cnt"},
	} {
		if got := runner.count(t, survivor.cypher, nil); got != 1 {
			t.Fatalf("%s count = %d, want 1", survivor.name, got)
		}
	}

	// Seed WorkloadInstances for environment+name lookup and PROFILE verification.
	seedWI := `
MERGE (w1:WorkloadInstance {id: 'wi13586-billing-qa'})
  SET w1.repo_id = 'repo13586-billing', w1.name = 'billing-api', w1.environment = $envQA
MERGE (w2:WorkloadInstance {id: 'wi13586-billing-dev'})
  SET w2.repo_id = 'repo13586-billing', w2.name = 'billing-api', w2.environment = $envDev
MERGE (w3:WorkloadInstance {id: 'wi13586-other-qa'})
  SET w3.repo_id = 'repo13586-other', w3.name = 'other-svc', w3.environment = $envQA`
	if err := runner.Execute(ctx, sourcecypher.Statement{
		Cypher:     seedWI,
		Parameters: map[string]any{"envQA": envQA, "envDev": envDev},
	}); err != nil {
		t.Fatalf("seed WorkloadInstances: %v", err)
	}

	gotWI, err := NewWorkloadInstanceReader(runner).LookupWorkloadInstances(
		ctx, nil, []string{strings.ToUpper(envQA), envQA}, []string{"billing-api"},
	)
	if err != nil {
		t.Fatalf("LookupWorkloadInstances(by env+name) error = %v", err)
	}
	if len(gotWI) != 1 ||
		gotWI[0].InstanceID != "wi13586-billing-qa" ||
		gotWI[0].RepoID != "repo13586-billing" ||
		gotWI[0].Name != "billing-api" ||
		gotWI[0].Environment != envQA ||
		gotWI[0].Via != reducertopology.WorkloadInstanceViaEnvironmentName {
		t.Fatalf("LookupWorkloadInstances(by env+name) = %+v, want single wi13586-billing-qa via %s",
			gotWI, reducertopology.WorkloadInstanceViaEnvironmentName)
	}

	envProfileOps := runner.profileOps(t, workloadInstancesByEnvironmentAndNameCypher, map[string]any{
		"rows":           []map[string]any{{"environment": envQA}},
		"workload_names": []string{"billing-api"},
	})
	t.Logf("workloadInstancesByEnvironmentAndNameCypher PROFILE ops: %s", envProfileOps)
	if !strings.Contains(envProfileOps, "NodeIndexSeek") && !strings.Contains(envProfileOps, "NodeUniqueIndexSeek") {
		t.Errorf("workloadInstancesByEnvironmentAndNameCypher does not anchor on workload_instance_environment index seek: %s", envProfileOps)
	}
	if strings.Contains(envProfileOps, "AllNodesScan") || strings.Contains(envProfileOps, "NodeByLabelScan") {
		t.Errorf("workloadInstancesByEnvironmentAndNameCypher scans a whole label: %s", envProfileOps)
	}
}
