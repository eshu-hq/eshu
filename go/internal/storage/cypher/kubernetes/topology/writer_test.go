// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type spyExecutor struct {
	executed []sourcecypher.Statement
	grouped  [][]sourcecypher.Statement
	execErr  error
}

func (s *spyExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	s.executed = append(s.executed, stmt)
	return s.execErr
}

func (s *spyExecutor) ExecuteGroup(_ context.Context, stmts []sourcecypher.Statement) error {
	s.grouped = append(s.grouped, stmts)
	return nil
}

// plainExecutor has no ExecuteGroup, so the writer must fall back to Execute.
type plainExecutor struct{ executed []sourcecypher.Statement }

func (p *plainExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	p.executed = append(p.executed, stmt)
	return nil
}

func TestWriteNodesFillsEveryDeclaredKeyAndStampsOwnership(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	err := w.WriteKubernetesTopologyNodes(t.Context(), ServiceLabel, []map[string]any{{
		"uid": "svc-1", "cluster_id": "c1", "namespace": "ns", "name": "checkout",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteKubernetesTopologyNodes() error = %v", err)
	}
	if len(exec.grouped) != 1 || len(exec.grouped[0]) != 1 {
		t.Fatalf("grouped = %d, want one group with one statement", len(exec.grouped))
	}
	stmt := exec.grouped[0][0]
	if !strings.HasPrefix(stmt.Cypher, "UNWIND $rows AS row\nMERGE (n:KubernetesService {uid: row.uid})") {
		t.Fatalf("cypher = %q, want UNWIND/MERGE on KubernetesService uid", stmt.Cypher)
	}
	if strings.Contains(stmt.Cypher, "REMOVE") {
		t.Fatalf("node upsert must clear with SET prop = null, never REMOVE:\n%s", stmt.Cypher)
	}
	row := stmt.Parameters["rows"].([]map[string]any)[0]
	for _, key := range mustDeclared(t, ServiceLabel) {
		if _, ok := row[key]; !ok {
			t.Errorf("row missing declared key %q; an absent key would leave a stale property", key)
		}
	}
	if row["scope_id"] != "scope-1" || row["generation_id"] != "gen-1" || row["evidence_source"] != EvidenceSource {
		t.Fatalf("ownership stamps = %v/%v/%v", row["scope_id"], row["generation_id"], row["evidence_source"])
	}
	if row["service_type"] != nil {
		t.Fatalf("absent service_type = %v, want nil so SET clears it", row["service_type"])
	}
	if row["id"] != "svc-1" {
		t.Fatalf("id = %v, want the uid", row["id"])
	}
}

func TestWriteNodesSetsEveryDeclaredPropertyForEveryLabel(t *testing.T) {
	t.Parallel()
	gitOpsDeclared := map[string]bool{}
	for _, key := range mustDeclared(t, GitOpsApplicationLabel) {
		gitOpsDeclared[key] = true
	}
	for _, want := range []string{"destination_server", "destination_cluster_id", "source_repo_urls"} {
		if !gitOpsDeclared[want] {
			t.Errorf("%s declared properties missing %q", GitOpsApplicationLabel, want)
		}
	}
	for _, label := range NodeLabels() {
		cypher := nodeUpsertCypher(label)
		for _, key := range mustDeclared(t, label) {
			if key == "uid" {
				continue
			}
			if !strings.Contains(cypher, "n."+key+" = row."+key) {
				t.Errorf("%s upsert does not SET %s", label, key)
			}
		}
	}
}

func TestWriteNodesRejectsUndeclaredKeysAndUnknownLabels(t *testing.T) {
	t.Parallel()
	w := NewClusterGraphWriter(&spyExecutor{}, 10)
	err := w.WriteKubernetesTopologyNodes(t.Context(), SecretLabel, []map[string]any{{
		"uid": "sec-1", "cluster_id": "c1", "observation_source": "live_metadata", "data": "c2VjcmV0",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err == nil || !strings.Contains(err.Error(), `"data"`) {
		t.Fatalf("undeclared key error = %v, want rejection naming data", err)
	}
	if err := w.WriteKubernetesTopologyNodes(t.Context(), "Repository", []map[string]any{{"uid": "r"}}, "s", "g", EvidenceSource); err == nil {
		t.Fatal("unknown label accepted; the label is interpolated into Cypher and must be closed")
	}
	if err := w.WriteKubernetesTopologyNodes(t.Context(), ServiceLabel, []map[string]any{{"cluster_id": "c1"}}, "s", "g", EvidenceSource); err == nil {
		t.Fatal("row without uid accepted")
	}
}

func TestSecretNodeIsMetadataOnly(t *testing.T) {
	t.Parallel()
	for _, key := range mustDeclared(t, SecretLabel) {
		switch key {
		case "data", "string_data", "data_keys", "value", "values":
			t.Fatalf("KubernetesSecret declares %q; the node must stay metadata-only", key)
		}
	}
	w := NewClusterGraphWriter(&spyExecutor{}, 10)
	err := w.WriteKubernetesTopologyNodes(t.Context(), SecretLabel, []map[string]any{{
		"uid": "sec-1", "cluster_id": "c1", "observation_source": "annotation",
	}}, "scope-1", "gen-1", EvidenceSource)
	if err == nil {
		t.Fatal("observation_source outside {inferred_ref, live_metadata} accepted")
	}
	for _, source := range []string{"inferred_ref", "live_metadata"} {
		if err := w.WriteKubernetesTopologyNodes(t.Context(), SecretLabel, []map[string]any{{
			"uid": "sec-1", "cluster_id": "c1", "observation_source": source,
		}}, "scope-1", "gen-1", EvidenceSource); err != nil {
			t.Fatalf("observation_source %q rejected: %v", source, err)
		}
	}
}

func TestWriteNodesFallsBackToSequentialExecute(t *testing.T) {
	t.Parallel()
	exec := &plainExecutor{}
	w := NewClusterGraphWriter(exec, 1)
	rows := []map[string]any{{"uid": "a", "cluster_id": "c"}, {"uid": "b", "cluster_id": "c"}}
	if err := w.WriteKubernetesTopologyNodes(t.Context(), NodeLabel, rows, "s", "g", EvidenceSource); err != nil {
		t.Fatalf("WriteKubernetesTopologyNodes() error = %v", err)
	}
	if len(exec.executed) != 2 {
		t.Fatalf("executed = %d, want 2 batches of 1", len(exec.executed))
	}
}

func TestWriteEdgesMatchesBothEndpointsAndGroupsByShape(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	err := w.WriteKubernetesTopologyEdges(t.Context(), []map[string]any{
		{
			"relationship_type": "USES_SECRET_REF", "source_label": IngressLabel, "target_label": SecretLabel,
			"source_uid": "ing-1", "target_uid": "sec-1", "resolution_method": "tls_secret_name",
		},
		{
			"relationship_type": "OWNS_WORKLOAD", "source_label": WorkloadLabel, "target_label": WorkloadLabel,
			"source_uid": "rs-1", "target_uid": "pod-1", "resolution_method": "owner_reference",
		},
		{
			"relationship_type": "USES_SECRET_REF", "source_label": WorkloadLabel, "target_label": SecretLabel,
			"source_uid": "pod-1", "target_uid": "sec-1", "resolution_method": "secret_ref",
		},
	}, "scope-1", "gen-1", EvidenceSource)
	if err != nil {
		t.Fatalf("WriteKubernetesTopologyEdges() error = %v", err)
	}
	stmts := exec.grouped[0]
	if len(stmts) != 3 {
		t.Fatalf("statements = %d, want one per (type, source, target) shape", len(stmts))
	}
	for _, stmt := range stmts {
		if strings.Count(stmt.Cypher, "MATCH (") != 2 || !strings.Contains(stmt.Cypher, "MERGE (source)-[rel:") {
			t.Fatalf("edge upsert is not MATCH-MATCH-MERGE:\n%s", stmt.Cypher)
		}
		for _, key := range []string{"scope_id", "generation_id", "evidence_source", "resolution_method"} {
			if !strings.Contains(stmt.Cypher, "rel."+key+" = row."+key) {
				t.Errorf("edge upsert does not SET %s:\n%s", key, stmt.Cypher)
			}
		}
	}
}

func TestWriteEdgesRejectsShapesOutsideTheVocabulary(t *testing.T) {
	t.Parallel()
	w := NewClusterGraphWriter(&spyExecutor{}, 10)
	cases := []map[string]any{
		{"relationship_type": "RUNS_IMAGE", "source_label": WorkloadLabel, "target_label": WorkloadLabel, "source_uid": "a", "target_uid": "b"},
		{"relationship_type": "SELECTS_POD", "source_label": IngressLabel, "target_label": WorkloadLabel, "source_uid": "a", "target_uid": "b"},
		{"relationship_type": "MOUNTS_PVC", "source_label": WorkloadLabel, "target_label": "CloudResource", "source_uid": "a", "target_uid": "b"},
		{"relationship_type": "MOUNTS_PVC", "source_label": WorkloadLabel, "target_label": PVCLabel, "source_uid": "a", "target_uid": ""},
	}
	for _, edge := range cases {
		if err := w.WriteKubernetesTopologyEdges(t.Context(), []map[string]any{edge}, "s", "g", EvidenceSource); err == nil {
			t.Errorf("edge %v accepted", edge)
		}
	}
}

var relAlternation = regexp.MustCompile(`\[rel:([A-Z_|]+)\]`)

func TestEdgeRetractVariantsNameTheWholeVocabulary(t *testing.T) {
	t.Parallel()
	want := make([]string, 0, len(edgeVocabulary))
	for relType := range RelationshipTypes() {
		want = append(want, relType)
	}
	sort.Strings(want)
	variants := append([]string{RetractStaleEdgesCypher}, RetractEdgeVariants()...)
	if len(variants) != 2*len(edgeSourceLabels()) {
		t.Fatalf("variants = %d, want stale + by-source per source label (%d)", len(variants), 2*len(edgeSourceLabels()))
	}
	for _, variant := range variants {
		match := relAlternation.FindStringSubmatch(variant)
		if match == nil {
			t.Fatalf("variant names no typed alternation:\n%s", variant)
		}
		got := strings.Split(match[1], "|")
		sort.Strings(got)
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("alternation = %v, want %v", got, want)
		}
		for _, needle := range []string{"rel.scope_id = $scope_id", "rel.evidence_source = $evidence_source", "coalesce(rel.generation_id, '') <> $generation_id"} {
			if !strings.Contains(variant, needle) {
				t.Errorf("variant missing %q:\n%s", needle, variant)
			}
		}
		if strings.Contains(variant, "DETACH") || strings.Contains(variant, ":KubernetesService|") {
			t.Errorf("edge retract must DELETE rel only and never use a label disjunction:\n%s", variant)
		}
	}
}

func TestRetractStaleEdgesRunsSequentialExecutePerSourceLabel(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	if err := w.RetractStaleKubernetesTopologyEdges(t.Context(), "scope-1", "c1", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyEdges() error = %v", err)
	}
	if len(exec.grouped) != 0 {
		t.Fatal("retract went through ExecuteGroup; DELETE must run through sequential Execute")
	}
	if len(exec.executed) != len(edgeSourceLabels()) {
		t.Fatalf("executed = %d, want one per source label", len(exec.executed))
	}
	for _, stmt := range exec.executed {
		if stmt.Operation != sourcecypher.OperationCanonicalRetract {
			t.Fatalf("operation = %v, want canonical retract", stmt.Operation)
		}
		if stmt.Parameters["cluster_id"] != "c1" || stmt.Parameters["scope_id"] != "scope-1" || stmt.Parameters["generation_id"] != "gen-2" {
			t.Fatalf("params = %v", stmt.Parameters)
		}
	}
	if err := w.RetractStaleKubernetesTopologyEdges(t.Context(), "", "c1", "gen-2", EvidenceSource); err == nil {
		t.Fatal("blank scope accepted")
	}
}

func TestRetractStaleEdgesBySourcesOnlyTouchesNamedSources(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 1)
	err := w.RetractStaleKubernetesTopologyEdgesBySources(t.Context(), "scope-1", map[string][]string{
		WorkloadLabel: {"pod-1", "pod-2"},
		ServiceLabel:  nil,
	}, "gen-2", EvidenceSource)
	if err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyEdgesBySources() error = %v", err)
	}
	if len(exec.executed) != 2 {
		t.Fatalf("executed = %d, want 2 one-uid batches for the workload label only", len(exec.executed))
	}
	for _, stmt := range exec.executed {
		if !strings.Contains(stmt.Cypher, "MATCH (s:KubernetesWorkload)\nWHERE s.uid IN $uids") {
			t.Fatalf("by-source retract not anchored on the source uid:\n%s", stmt.Cypher)
		}
	}
	if err := w.RetractStaleKubernetesTopologyEdgesBySources(t.Context(), "scope-1", map[string][]string{"CloudResource": {"x"}}, "g", EvidenceSource); err == nil {
		t.Fatal("unknown source label accepted")
	}
}

func TestRetractStaleNodesDetachDeletesPerLabel(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	if err := w.RetractStaleKubernetesTopologyNodes(t.Context(), "c1", "gen-2", EvidenceSource); err != nil {
		t.Fatalf("RetractStaleKubernetesTopologyNodes() error = %v", err)
	}
	if len(exec.executed) != len(NodeLabels()) {
		t.Fatalf("executed = %d, want one per label", len(exec.executed))
	}
	for i, stmt := range exec.executed {
		label := NodeLabels()[i]
		if !strings.HasPrefix(stmt.Cypher, "MATCH (n:"+label+" {cluster_id: $cluster_id})") ||
			!strings.Contains(stmt.Cypher, "coalesce(n.generation_id, '') <> $generation_id") ||
			!strings.Contains(stmt.Cypher, "n.evidence_source = $evidence_source") {
			t.Fatalf("stale node retract for %s is not cluster/generation/evidence scoped:\n%s", label, stmt.Cypher)
		}
	}
	for _, args := range [][3]string{{"", "g", EvidenceSource}, {"c", "", EvidenceSource}, {"c", "g", ""}} {
		if err := w.RetractStaleKubernetesTopologyNodes(t.Context(), args[0], args[1], args[2]); err == nil {
			t.Errorf("RetractStaleKubernetesTopologyNodes(%q, %q, %q) accepted a blank argument", args[0], args[1], args[2])
		}
	}
}

func TestRetractAbsentNodesInLabelDeletesNonKeptUIDsScopedToClusterAndEvidence(t *testing.T) {
	t.Parallel()
	exec := &spyExecutor{}
	w := NewClusterGraphWriter(exec, 10)
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(t.Context(), "hub-qa", GitOpsApplicationLabel, []string{"app-2", "app-1", "app-1", " "}, EvidenceSource); err != nil {
		t.Fatalf("RetractAbsentKubernetesTopologyNodesInLabel() error = %v", err)
	}
	if len(exec.grouped) != 0 || len(exec.executed) != 1 {
		t.Fatalf("grouped=%d executed=%d, want 0 grouped and 1 sequential Execute", len(exec.grouped), len(exec.executed))
	}
	stmt := exec.executed[0]
	if !strings.HasPrefix(stmt.Cypher, "MATCH (n:"+GitOpsApplicationLabel+" {cluster_id: $cluster_id})") ||
		!strings.Contains(stmt.Cypher, "n.evidence_source = $evidence_source") ||
		!strings.Contains(stmt.Cypher, "NOT n.uid IN $keep_uids") ||
		!strings.Contains(stmt.Cypher, "DETACH DELETE n") {
		t.Fatalf("unexpected absent-node retract cypher:\n%s", stmt.Cypher)
	}
	gotKeep, ok := stmt.Parameters["keep_uids"].([]string)
	if !ok || len(gotKeep) != 2 || gotKeep[0] != "app-1" || gotKeep[1] != "app-2" {
		t.Fatalf("keep_uids = %#v, want sorted unique [app-1 app-2]", stmt.Parameters["keep_uids"])
	}
	// Empty keep list must pass an empty non-nil slice so NOT n.uid IN [] evaluates cleanly.
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(t.Context(), "hub-qa", GitOpsApplicationLabel, nil, EvidenceSource); err != nil {
		t.Fatalf("RetractAbsentKubernetesTopologyNodesInLabel(nil) error = %v", err)
	}
	if emptyKeep, ok := exec.executed[1].Parameters["keep_uids"].([]string); !ok || emptyKeep == nil || len(emptyKeep) != 0 {
		t.Fatalf("empty keep_uids = %#v, want non-nil empty []string", exec.executed[1].Parameters["keep_uids"])
	}
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(t.Context(), "hub-qa", "Repository", nil, EvidenceSource); err == nil {
		t.Fatal("unknown label accepted")
	}
	if err := w.RetractAbsentKubernetesTopologyNodesInLabel(t.Context(), "", GitOpsApplicationLabel, nil, EvidenceSource); err == nil {
		t.Fatal("blank cluster_id accepted")
	}
}

func TestRetractWrapsExecutorErrorsAsRetryable(t *testing.T) {
	t.Parallel()
	cause := errors.New("leader switch")
	w := NewClusterGraphWriter(&spyExecutor{execErr: cause}, 10)
	err := w.RetractStaleKubernetesTopologyNodes(t.Context(), "c1", "g", EvidenceSource)
	if !errors.Is(err, cause) {
		t.Fatalf("error = %v, want wrapped cause", err)
	}
}

func TestNodeLabelsAreRetractableInTheRootReplayDenominator(t *testing.T) {
	t.Parallel()
	root := map[string]struct{}{}
	for _, label := range sourcecypher.RetractableNodeEntityLabels() {
		root[label] = struct{}{}
	}
	for _, label := range NodeLabels() {
		if _, ok := root[label]; !ok {
			t.Errorf("topology label %s is swept by RetractStaleKubernetesTopologyNodes but missing from cypher.RetractableNodeEntityLabels", label)
		}
	}
	edges := map[string]struct{}{}
	for _, relType := range sourcecypher.RetractableEdgeTypes() {
		edges[relType] = struct{}{}
	}
	retracted := RelationshipTypes()
	for relType := range BridgeRelationshipTypes() {
		retracted[relType] = "bridge"
	}
	for relType := range retracted {
		if _, ok := edges[relType]; !ok {
			t.Errorf("topology edge %s is retracted but missing from cypher.RetractableEdgeTypes", relType)
		}
	}
}

func mustDeclared(t *testing.T, label string) []string {
	t.Helper()
	declared, ok := declaredProperties(label)
	if !ok {
		t.Fatalf("label %q is not declared", label)
	}
	return declared
}

// TestNodeUpsertSetsCommonAndLabelProperties proves the upsert SETs both the
// shared ownership properties and the label's own properties: the declared
// set is split across two literals, and SETting only one would silently
// leave cluster_id, generation_id, or evidence_source unwritten.
func TestNodeUpsertSetsCommonAndLabelProperties(t *testing.T) {
	t.Parallel()
	for _, label := range NodeLabels() {
		cypher := nodeUpsertCypher(label)
		if !strings.Contains(cypher, "MERGE (n:"+label+" {uid: row.uid})") {
			t.Errorf("%s upsert missing MERGE on uid:\n%s", label, cypher)
		}
		for _, key := range mustDeclared(t, label) {
			if key == "uid" {
				continue
			}
			if !strings.Contains(cypher, "n."+key+" = row."+key) {
				t.Errorf("%s upsert does not SET %s:\n%s", label, key, cypher)
			}
		}
	}
}
