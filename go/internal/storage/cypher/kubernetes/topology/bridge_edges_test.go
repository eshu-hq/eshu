// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	reducertopology "github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func bridgeRow(relType, source, target, sourceUID, targetKey, method string) map[string]any {
	return map[string]any{
		"relationship_type": relType,
		"source_label":      source,
		"target_label":      target,
		"source_uid":        sourceUID,
		"target_key":        targetKey,
		"resolution_method": method,
		"match_key":         "evidence",
		"cluster_id":        "c1",
	}
}

func TestWriteBridgesMatchesBothEndpointsByTheirIdentityKey(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	rows := []map[string]any{
		bridgeRow(string(edgetype.BackedBy), NodeLabel, CloudResourceLabel, "node-1", "cr-1", "provider_id_ec2_instance_id"),
		bridgeRow(string(edgetype.DeploysFrom), GitOpsApplicationLabel, RepositoryLabel, "app-1", "repo-1", "gitops_repo_url"),
		bridgeRow(string(edgetype.SyncsResource), GitOpsApplicationLabel, WorkloadLabel, "app-1", "wl-1", "argocd_tracking_annotation"),
		bridgeRow(string(edgetype.BindsLiveWorkload), WorkloadLabel, WorkloadInstanceLabel, "wl-1", "wi-1", "gitops_repo_workload_name"),
	}
	if err := w.WriteKubernetesTopologyBridges(t.Context(), rows, "scope-1", "gen-1", EvidenceSource); err != nil {
		t.Fatalf("WriteKubernetesTopologyBridges() error = %v", err)
	}
	if len(exec.grouped) != 1 || len(exec.grouped[0]) != 4 {
		t.Fatalf("grouped = %v, want one group of four shape statements", len(exec.grouped))
	}
	want := map[string]string{
		"BACKED_BY":           "MATCH (target:CloudResource {uid: row.target_key})",
		"DEPLOYS_FROM":        "MATCH (target:Repository {id: row.target_key})",
		"SYNCS_RESOURCE":      "MATCH (target:KubernetesWorkload {uid: row.target_key})",
		"BINDS_LIVE_WORKLOAD": "MATCH (target:WorkloadInstance {id: row.target_key})",
	}
	for _, stmt := range exec.grouped[0] {
		relType, _ := stmt.Parameters[sourcecypher.StatementMetadataEntityLabelKey].(string)
		anchor, ok := want[relType]
		if !ok {
			t.Fatalf("unexpected bridge statement %q", relType)
		}
		if !strings.Contains(stmt.Cypher, anchor) {
			t.Errorf("%s cypher lacks %q:\n%s", relType, anchor, stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "MERGE (target:") || strings.Contains(stmt.Cypher, "MERGE (source:") {
			t.Errorf("%s bridge must never MERGE an endpoint:\n%s", relType, stmt.Cypher)
		}
		row := stmt.Parameters["rows"].([]map[string]any)[0]
		for key, value := range map[string]any{"scope_id": "scope-1", "generation_id": "gen-1", "evidence_source": EvidenceSource} {
			if row[key] != value {
				t.Errorf("%s row[%s] = %v, want %v", relType, key, row[key], value)
			}
		}
		for _, key := range []string{"relationship_type", "source_label", "target_label"} {
			if _, ok := row[key]; ok {
				t.Errorf("%s row still carries routing key %q", relType, key)
			}
		}
	}
}

func TestWriteBridgesRejectsShapesOutsideTheVocabulary(t *testing.T) {
	t.Parallel()
	w := NewClusterGraphWriter(&spyExecutor{}, 10)
	for name, row := range map[string]map[string]any{
		"intra type":       bridgeRow(string(edgetype.SelectsPod), ServiceLabel, WorkloadLabel, "s", "w", "x"),
		"wrong target":     bridgeRow(string(edgetype.BackedBy), NodeLabel, RepositoryLabel, "n", "r", "x"),
		"wrong source":     bridgeRow(string(edgetype.ReadsRemoteSecret), ServiceLabel, CloudResourceLabel, "s", "c", "x"),
		"blank target key": bridgeRow(string(edgetype.BackedBy), NodeLabel, CloudResourceLabel, "n", "", "x"),
		"blank method":     bridgeRow(string(edgetype.BackedBy), NodeLabel, CloudResourceLabel, "n", "c", ""),
	} {
		if err := w.WriteKubernetesTopologyBridges(t.Context(), []map[string]any{row}, "s", "g", EvidenceSource); err == nil {
			t.Errorf("%s: WriteKubernetesTopologyBridges() error = nil, want rejection", name)
		}
	}
}

// TestRetractBridgesKeepsOnlyTheCurrentTargetsOfObservedSources proves the
// desired-set retract: a reopen re-runs the same generation, so the retract
// must key on the current target set, never on generation_id.
func TestRetractBridgesKeepsOnlyTheCurrentTargetsOfObservedSources(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	rows := []map[string]any{
		bridgeRow(string(edgetype.BackedBy), NodeLabel, CloudResourceLabel, "node-1", "cr-1", "provider_id_ec2_instance_id"),
	}
	sources := map[string][]string{NodeLabel: {"node-1", "node-2"}}
	if err := w.RetractStaleKubernetesTopologyBridges(t.Context(), rows, sources, "k8s://c1", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyBridges() error = %v", err)
	}
	if len(exec.grouped) != 0 {
		t.Fatalf("bridge retract must run sequential Execute, got %d groups", len(exec.grouped))
	}
	if len(exec.executed) != 1 {
		t.Fatalf("executed = %d, want one desired-set retract for the one observed source label", len(exec.executed))
	}
	stmt := exec.executed[0]
	if !strings.Contains(stmt.Cypher, "(source:"+NodeLabel+" {uid: row.source_uid})-[rel:"+bridgeAlternation()+"]->()") {
		t.Errorf("desired-set retract does not anchor the node source on the bridge alternation:\n%s", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "generation_id") {
		t.Errorf("desired-set retract must not key on generation_id:\n%s", stmt.Cypher)
	}
	for _, fence := range []string{"rel.evidence_source = $evidence_source", "rel.scope_id = $scope_id"} {
		if !strings.Contains(stmt.Cypher, fence) {
			t.Errorf("bridge retract is missing fence %q:\n%s", fence, stmt.Cypher)
		}
	}
	if stmt.Parameters["scope_id"] != "k8s://c1" {
		t.Errorf("scope_id param = %v, want k8s://c1", stmt.Parameters["scope_id"])
	}
	keep := map[string][]string{}
	for _, row := range stmt.Parameters["rows"].([]map[string]any) {
		keep[row["source_uid"].(string)] = row["keep_keys"].([]string)
	}
	if got := keep["node-1"]; len(got) != 1 || got[0] != "BACKED_BY|cr-1" {
		t.Errorf("node-1 keep = %v, want [BACKED_BY|cr-1]", got)
	}
	if got, ok := keep["node-2"]; !ok || len(got) != 0 {
		t.Errorf("node-2 keep = %v (present=%v), want an empty keep so its stale bridges go", got, ok)
	}
	for _, stmt := range exec.executed {
		if strings.Contains(stmt.Cypher, "(source:KubernetesPVC") {
			t.Errorf("retract touched unobserved source label PVC:\n%s", stmt.Cypher)
		}
	}
}

func TestRetractBridgesRejectsUnknownSourceLabels(t *testing.T) {
	t.Parallel()
	w := NewClusterGraphWriter(&spyExecutor{}, 10)
	err := w.RetractStaleKubernetesTopologyBridges(t.Context(), nil, map[string][]string{"Repository": {"r"}}, "k8s://c1", EvidenceSource)
	if err == nil {
		t.Fatal("RetractStaleKubernetesTopologyBridges() error = nil, want unknown source label rejection")
	}
}

func TestRetractBridgesInClusterSweepsEveryBridgeSourceLabel(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	if err := w.RetractStaleKubernetesTopologyBridgesInCluster(t.Context(), "scope-1", "c1", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyBridgesInCluster() error = %v", err)
	}
	wantCount := len(bridgeSourceLabels()) + 1
	if len(exec.executed) != wantCount {
		t.Fatalf("executed = %d, want one outbound sweep per bridge source label plus one inbound workload sweep (%d)", len(exec.executed), wantCount)
	}
	sawInbound := false
	for _, stmt := range exec.executed {
		if !strings.Contains(stmt.Cypher, "[rel:"+bridgeAlternation()+"]") {
			t.Errorf("sweep does not name the bridge vocabulary:\n%s", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, string(edgetype.SelectsPod)) {
			t.Errorf("bridge sweep names an intra-cluster type:\n%s", stmt.Cypher)
		}
		if strings.Contains(stmt.Cypher, "MATCH (t:"+WorkloadLabel+" {cluster_id: $cluster_id})") &&
			strings.Contains(stmt.Cypher, "MATCH ()-[rel:"+bridgeAlternation()+"]->(t)") {
			sawInbound = true
		}
	}
	if !sawInbound {
		t.Error("cluster sweep did not emit inbound KubernetesWorkload-anchored retract")
	}
	if err := w.RetractStaleKubernetesTopologyBridgesInCluster(t.Context(), "scope-1", "", "gen-2", EvidenceSource); err == nil {
		t.Error("cluster sweep without cluster_id error = nil, want rejection")
	}
}

func TestRetractBridgesRunsInboundDesiredSetRetractForObservedWorkloads(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	rows := []map[string]any{
		bridgeRow(string(edgetype.SyncsResource), GitOpsApplicationLabel, WorkloadLabel, "hub-app-1", "wl-1", "argocd_tracking_annotation"),
		bridgeRow(string(edgetype.BindsLiveWorkload), WorkloadLabel, WorkloadInstanceLabel, "wl-1", "wi-1", "gitops_repo_workload_name"),
	}
	// Spoke scope observes workloads only; hub-app-1 lives in another cluster scope.
	sources := map[string][]string{WorkloadLabel: {"wl-1", "wl-2"}}
	if err := w.RetractStaleKubernetesTopologyBridges(t.Context(), rows, sources, "k8s://spoke", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyBridges() error = %v", err)
	}
	if len(exec.executed) != 2 {
		t.Fatalf("executed = %d, want outbound + inbound desired-set retracts for KubernetesWorkload", len(exec.executed))
	}
	var inbound *sourcecypher.Statement
	for i := range exec.executed {
		stmt := &exec.executed[i]
		if strings.Contains(stmt.Cypher, "->(target:"+WorkloadLabel+" {uid: row.target_uid})") {
			inbound = stmt
		}
	}
	if inbound == nil {
		t.Fatalf("missing inbound KubernetesWorkload desired-set retract in %+v", exec.executed)
	}
	for _, needle := range []string{
		"MATCH (source)-[rel:" + bridgeAlternation() + "]->(target:" + WorkloadLabel + " {uid: row.target_uid})",
		"rel.scope_id = $scope_id",
		"rel.evidence_source = $evidence_source",
		"AND NOT (type(rel) + '|' + coalesce(source.uid, '')) IN row.keep_keys",
	} {
		if !strings.Contains(inbound.Cypher, needle) {
			t.Errorf("inbound desired-set retract lacks %q:\n%s", needle, inbound.Cypher)
		}
	}
	if strings.Contains(inbound.Cypher, "generation_id") {
		t.Errorf("inbound desired-set retract must not key on generation_id:\n%s", inbound.Cypher)
	}
	keep := map[string][]string{}
	for _, row := range inbound.Parameters["rows"].([]map[string]any) {
		keep[row["target_uid"].(string)] = row["keep_keys"].([]string)
	}
	if got := keep["wl-1"]; len(got) != 1 || got[0] != "SYNCS_RESOURCE|hub-app-1" {
		t.Errorf("wl-1 inbound keep_keys = %v, want [SYNCS_RESOURCE|hub-app-1]", got)
	}
	if got, ok := keep["wl-2"]; !ok || len(got) != 0 {
		t.Errorf("wl-2 inbound keep_keys = %v (present=%v), want empty keep_keys", got, ok)
	}
}

func TestBridgeRetractVariantsIncludeBothInboundWorkloadTemplates(t *testing.T) {
	t.Parallel()
	variants := BridgeRetractVariants()
	wantCount := 2*len(bridgeSourceLabels()) + 2
	if len(variants) != wantCount {
		t.Fatalf("BridgeRetractVariants() len = %d, want %d", len(variants), wantCount)
	}
	var hasInboundDesired, hasInboundSweep bool
	for _, v := range variants {
		if !strings.Contains(v, "[rel:"+bridgeAlternation()+"]") {
			t.Errorf("variant does not name full bridge alternation:\n%s", v)
		}
		if strings.Contains(v, "->(target:"+WorkloadLabel+" {uid: row.target_uid})") {
			hasInboundDesired = true
		}
		if strings.Contains(v, "MATCH (t:"+WorkloadLabel+" {cluster_id: $cluster_id})") &&
			strings.Contains(v, "MATCH ()-[rel:"+bridgeAlternation()+"]->(t)") {
			hasInboundSweep = true
		}
	}
	if !hasInboundDesired || !hasInboundSweep {
		t.Fatalf("BridgeRetractVariants missing inbound templates: desired=%v sweep=%v", hasInboundDesired, hasInboundSweep)
	}
}

func TestBridgeAndIntraVocabulariesAreDisjoint(t *testing.T) {
	t.Parallel()
	for relType := range bridgeVocabulary {
		if _, ok := edgeVocabulary[relType]; ok {
			t.Errorf("%s is in both vocabularies; intra sweeps would retract bridges by generation", relType)
		}
	}
	if !strings.Contains(bridgeAlternation(), string(edgetype.SyncsResource)) {
		t.Error("SYNCS_RESOURCE must belong to bridgeVocabulary for unified single-cluster and hub-and-spoke projection")
	}
	if strings.Contains(edgeAlternation(), string(edgetype.SyncsResource)) {
		t.Error("SYNCS_RESOURCE must not remain in edgeVocabulary")
	}
}

type fakeReader struct {
	calls []string
	rows  map[string][]map[string]any
	err   error
}

func (f *fakeReader) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	f.calls = append(f.calls, cypher)
	if f.err != nil {
		return nil, f.err
	}
	for marker, rows := range f.rows {
		if strings.Contains(cypher, marker) {
			return rows, nil
		}
	}
	return nil, nil
}

func TestLookupWorkloadInstancesReadsBothAnchoredPaths(t *testing.T) {
	t.Parallel()
	reader := &fakeReader{rows: map[string][]map[string]any{
		"{repo_id: row.repo_id}": {{"matched_repo_id": "r1", "instance_id": "wi-1", "instance_name": "api", "instance_environment": "prod"}},
		"DEPLOYMENT_SOURCE": {
			{"matched_repo_id": "r1", "instance_id": "wi-2", "instance_name": "api", "instance_environment": nil},
		},
	}}
	got, err := NewWorkloadInstanceReader(reader).LookupWorkloadInstances(t.Context(), []string{"r1", "r1", " "}, nil, nil)
	if err != nil {
		t.Fatalf("LookupWorkloadInstances() error = %v", err)
	}
	if len(reader.calls) != 2 {
		t.Fatalf("reader calls = %d, want the repo_id seek and the DEPLOYMENT_SOURCE seek", len(reader.calls))
	}
	for _, cypher := range reader.calls {
		if !strings.HasPrefix(cypher, "UNWIND $rows AS row\nMATCH (") {
			t.Errorf("read is not an UNWIND-row anchored seek:\n%s", cypher)
		}
	}
	if len(got) != 2 || got[0].Via != reducertopology.WorkloadInstanceViaRepoID || got[1].Via != reducertopology.WorkloadInstanceViaDeploymentSource {
		t.Fatalf("candidates = %+v, want one repo_id and one deployment_source candidate", got)
	}
	if got[1].Environment != "" {
		t.Errorf("nil environment = %q, want empty", got[1].Environment)
	}
	empty, err := NewWorkloadInstanceReader(reader).LookupWorkloadInstances(t.Context(), nil, nil, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty lookup = %v, %v; want no read", empty, err)
	}
	failing := &fakeReader{err: errors.New("boom")}
	if _, err := NewWorkloadInstanceReader(failing).LookupWorkloadInstances(t.Context(), []string{"r1"}, nil, nil); err == nil {
		t.Fatal("LookupWorkloadInstances() error = nil, want the read error")
	}
}

func TestLookupWorkloadInstancesByEnvironmentAnchorsOnEnvironmentIndex(t *testing.T) {
	t.Parallel()
	reader := &fakeReader{rows: map[string][]map[string]any{
		"{environment: row.environment}": {
			{"matched_repo_id": "repo-billing", "instance_id": "wi-billing-spoke-b-qa", "instance_name": "billing-api", "instance_environment": "spoke-b-qa"},
		},
	}}
	got, err := NewWorkloadInstanceReader(reader).LookupWorkloadInstances(t.Context(), nil, []string{"SPOKE-B-QA", "spoke-b-qa", "qa"}, []string{"billing-api", " "})
	if err != nil {
		t.Fatalf("LookupWorkloadInstances(by env) error = %v", err)
	}
	if len(reader.calls) != 1 {
		t.Fatalf("reader calls = %d, want 1", len(reader.calls))
	}
	if !strings.HasPrefix(reader.calls[0], "UNWIND $rows AS row\nMATCH (wi:WorkloadInstance {environment: row.environment})\nWHERE wi.name IN $workload_names") {
		t.Fatalf("cypher does not anchor on workload_instance_environment index:\n%s", reader.calls[0])
	}
	if len(got) != 1 || got[0].InstanceID != "wi-billing-spoke-b-qa" || got[0].RepoID != "repo-billing" || got[0].Environment != "spoke-b-qa" || got[0].Via != reducertopology.WorkloadInstanceViaEnvironmentName {
		t.Fatalf("candidates = %+v, want wi-billing-spoke-b-qa via %s", got, reducertopology.WorkloadInstanceViaEnvironmentName)
	}
	if empty, err := NewWorkloadInstanceReader(reader).LookupWorkloadInstances(t.Context(), nil, nil, []string{"api"}); err != nil || len(empty) != 0 {
		t.Fatalf("empty env lookup = %v, %v; want nil, nil", empty, err)
	}
	if empty, err := NewWorkloadInstanceReader(reader).LookupWorkloadInstances(t.Context(), nil, []string{"spoke-b-qa"}, nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty names lookup = %v, %v; want nil, nil", empty, err)
	}
	failing := &fakeReader{err: errors.New("boom")}
	if _, err := NewWorkloadInstanceReader(failing).LookupWorkloadInstances(t.Context(), nil, []string{"spoke-b-qa"}, []string{"api"}); err == nil {
		t.Fatal("LookupWorkloadInstances(by env) error = nil, want wrapped read error")
	}
}
