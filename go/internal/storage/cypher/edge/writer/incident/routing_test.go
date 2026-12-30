// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"

	"github.com/eshu-hq/eshu/go/internal/reducer/contract"
	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
)

func incidentRoutingEvidenceRows() []map[string]any {
	return []map[string]any{{
		"uid":                  "routing-evidence-1",
		"incident_uid":         "incident-evidence-1",
		"slot":                 "intended_routing",
		"source_class":         "declared",
		"truth_label":          "exact",
		"provider":             "pagerduty",
		"provider_incident_id": "PINCIDENT1",
		"service_id":           "PSERVICE1",
		"service_name_hash":    "hash1",
		"evidence_kind":        "content_entity.PagerDutyDeclaration",
		"evidence_id":          "declared-entity-1",
	}}
}

func TestIncidentRoutingEvidenceWriterUsesEvidenceNodesAndStaticEdges(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)

	if err := writer.WriteIncidentRoutingEvidence(
		context.Background(),
		incidentRoutingEvidenceRows(),
		"scope-1",
		"gen-1",
		"reducer/incident-routing",
	); err != nil {
		t.Fatalf("WriteIncidentRoutingEvidence returned error: %v", err)
	}
	// Two-phase write: the incident anchor commits first so the edge
	// statements' per-slot incident MERGE only ever matches. NornicDB
	// does not provide read-your-writes across statements in one
	// transaction, so grouping the anchor create with the edge MERGEs
	// fails deterministically with a UNIQUE violation on commit.
	if len(executor.Calls) != 2 {
		t.Fatalf("len(calls) = %d, want 2 (incident anchor, then edge)", len(executor.Calls))
	}
	incidentCypher := executor.Calls[0].Cypher
	if !strings.Contains(incidentCypher, "UNWIND $incidents AS row") {
		t.Fatalf("incident phase must UNWIND distinct incidents, got:\n%s", incidentCypher)
	}
	if !strings.Contains(incidentCypher, "MERGE (incident:IncidentRoutingEvidence {uid: row.incident_uid})") {
		t.Fatalf("incident phase must MERGE the anchor, got:\n%s", incidentCypher)
	}
	if strings.Contains(incidentCypher, ")-[rel:") {
		t.Fatalf("incident phase must not MERGE edges, got:\n%s", incidentCypher)
	}
	cypher := executor.Calls[1].Cypher
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MERGE (incident:IncidentRoutingEvidence {uid: row.incident_uid})",
		"MERGE (routing:IncidentRoutingEvidence {uid: row.uid})",
		"MERGE (incident)-[rel:HAS_INTENDED_ROUTING]->(routing)",
		"routing.source_class = row.source_class",
		"routing.truth_label = row.truth_label",
		"rel.scope_id = row.scope_id",
		"rel.generation_id = row.generation_id",
		"rel.evidence_source = row.evidence_source",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, cypher)
		}
	}
	for _, forbidden := range []string{
		"CloudResource",
		"KubernetesWorkload",
		"ContainerImage",
		"WorkItem",
		"PullRequest",
		"Commit",
	} {
		if strings.Contains(cypher, forbidden) {
			t.Fatalf("incident routing writer must not fabricate downstream %s nodes:\n%s", forbidden, cypher)
		}
	}
}

func TestIncidentRoutingEvidenceWriterRejectsOutOfVocabularySlot(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)
	rows := incidentRoutingEvidenceRows()
	rows[0]["slot"] = "commit"

	err := writer.WriteIncidentRoutingEvidence(context.Background(), rows, "scope-1", "gen-1", "reducer/incident-routing")
	if err == nil {
		t.Fatal("WriteIncidentRoutingEvidence returned nil, want invalid slot error")
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for invalid slot", len(executor.Calls))
	}
}

func TestIncidentRoutingEvidenceWriterRejectsUnsafeSlot(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)
	rows := incidentRoutingEvidenceRows()
	rows[0]["slot"] = "live_routing`) DELETE n //"

	err := writer.WriteIncidentRoutingEvidence(context.Background(), rows, "scope-1", "gen-1", "reducer/incident-routing")
	if err == nil {
		t.Fatal("WriteIncidentRoutingEvidence returned nil, want unsafe slot error")
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for unsafe slot", len(executor.Calls))
	}
}

func TestIncidentRoutingEvidenceWriterRetractsReducerOwnedEvidence(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)

	if err := writer.RetractIncidentRoutingEvidence(
		context.Background(),
		[]string{"scope-1"},
		"gen-2",
		"reducer/incident-routing",
	); err != nil {
		t.Fatalf("RetractIncidentRoutingEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"MATCH (n:IncidentRoutingEvidence)",
		"n.scope_id IN $scope_ids",
		"n.evidence_source = $evidence_source",
		"DETACH DELETE n",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, cypher)
		}
	}
}

func TestIncidentRoutingEvidenceWriterUsesGroupExecutorAtomically(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingGroupExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 1)
	rows := append(incidentRoutingEvidenceRows(), map[string]any{
		"uid":                  "routing-evidence-2",
		"incident_uid":         "incident-evidence-1",
		"slot":                 "live_routing",
		"source_class":         "observed",
		"truth_label":          "exact",
		"provider":             "pagerduty",
		"provider_incident_id": "PINCIDENT1",
		"service_id":           "PSERVICE1",
		"evidence_kind":        "incident_routing.observed_pagerduty_service",
		"evidence_id":          "observed-fact-1",
	})

	if err := writer.WriteIncidentRoutingEvidence(context.Background(), rows, "scope-1", "gen-1", "reducer/incident-routing"); err != nil {
		t.Fatalf("WriteIncidentRoutingEvidence returned error: %v", err)
	}
	// The incident anchor commits in its own Execute before the edge group
	// runs: both rows share incident-evidence-1, so the group would recreate
	// it without this phase on a backend without cross-statement
	// read-your-writes.
	if len(executor.ExecuteCalls) != 1 {
		t.Fatalf("len(executeCalls) = %d, want 1 incident-anchor commit", len(executor.ExecuteCalls))
	}
	if !strings.Contains(executor.ExecuteCalls[0].Cypher, "UNWIND $incidents AS row") {
		t.Fatalf("anchor commit must UNWIND distinct incidents, got:\n%s", executor.ExecuteCalls[0].Cypher)
	}
	if len(executor.GroupCalls) != 1 {
		t.Fatalf("len(groupCalls) = %d, want 1 atomic group", len(executor.GroupCalls))
	}
	if len(executor.GroupCalls[0]) != 2 {
		t.Fatalf("group statements = %d, want 2 batches", len(executor.GroupCalls[0]))
	}
}

func TestIncidentRoutingEvidenceWriterDedupesIncidentAnchors(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingGroupExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 1)

	rows := append(incidentRoutingEvidenceRows(), map[string]any{
		"uid":                  "routing-evidence-2",
		"incident_uid":         "incident-evidence-2",
		"slot":                 "live_routing",
		"source_class":         "observed",
		"truth_label":          "exact",
		"provider":             "pagerduty",
		"provider_incident_id": "PINCIDENT2",
		"service_id":           "PSERVICE2",
		"evidence_kind":        "incident_routing.observed_pagerduty_service",
		"evidence_id":          "observed-fact-2",
	})

	if err := writer.WriteIncidentRoutingEvidence(context.Background(), rows, "scope-1", "gen-1", "reducer/incident-routing"); err != nil {
		t.Fatalf("WriteIncidentRoutingEvidence returned error: %v", err)
	}
	if len(executor.ExecuteCalls) != 1 {
		t.Fatalf("len(executeCalls) = %d, want 1 incident-anchor commit", len(executor.ExecuteCalls))
	}
	incidents, ok := executor.ExecuteCalls[0].Parameters["incidents"].([]map[string]any)
	if !ok {
		t.Fatalf("anchor commit params carry no incidents list: %#v", executor.ExecuteCalls[0].Parameters)
	}
	if len(incidents) != 2 {
		t.Fatalf("anchor incidents = %d, want 2 distinct", len(incidents))
	}
	if incidents[0]["incident_uid"] != "incident-evidence-1" || incidents[1]["incident_uid"] != "incident-evidence-2" {
		t.Fatalf("anchor incidents not deduped and sorted: %#v", incidents)
	}
}

func TestIncidentRoutingEvidenceWriterAnchorErrorIsRetryable(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{ErrAtCall: &neo4jdriver.ConnectivityError{
		Inner: errors.New("dial tcp 10.0.0.1:7687: connect: connection refused"),
	}}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)

	err := writer.WriteIncidentRoutingEvidence(
		context.Background(),
		incidentRoutingEvidenceRows(),
		"scope-1",
		"gen-1",
		"reducer/incident-routing",
	)
	if err == nil {
		t.Fatal("WriteIncidentRoutingEvidence returned nil error, want connectivity failure")
	}
	if !contract.IsRetryable(err) {
		t.Fatalf("anchor-commit error Retryable() = false, want true: %v", err)
	}
}

func TestPagerDutyTopologyWriterSharesVocabulary(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewIncidentRoutingEvidenceWriter(executor, 0)
	nodes := []map[string]any{{
		"label": "PagerDutyService", "uid": "pd-uid", "name": "Checkout API",
		"provider": "pagerduty", "provider_id": "P123", "source_fact_id": "f-1",
	}}
	edges := []map[string]any{{
		"relationship_type": "OWNED_BY_REPO",
		"source_label":      "PagerDutyService",
		"target_label":      "Repository",
		"source_uid":        "pd-uid",
		"target_key":        "repo-1",
		"resolution_method": "exact_declared_applied_observed_convergence",
	}}
	if err := writer.WritePagerDutyTopology(context.Background(), nodes, edges, "scope-1", "gen-1", "reducer/pagerduty-topology", true); err != nil {
		t.Fatalf("WritePagerDutyTopology: %v", err)
	}
	found := false
	for _, call := range executor.Calls {
		if strings.Contains(call.Cypher, "OWNED_BY_REPO") && strings.Contains(call.Cypher, "MATCH (target:Repository {id: row.target_key})") {
			found = true
		}
	}
	if !found {
		t.Fatal("OWNED_BY_REPO must MATCH Repository by exact id")
	}
}
