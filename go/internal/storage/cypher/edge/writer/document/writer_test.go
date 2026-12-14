// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package document

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

type recordingExecutor struct {
	stmts []sourcecypher.Statement
	err   error
}

func (e *recordingExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	e.stmts = append(e.stmts, stmt)
	return e.err
}

type countedExecutor struct {
	recordingExecutor
	counted []sourcecypher.Statement
	perCall int64
}

func (e *countedExecutor) ExecuteCountedWrite(_ context.Context, stmt sourcecypher.Statement) (int64, error) {
	e.counted = append(e.counted, stmt)
	return e.perCall, nil
}

var _ docgraph.Writer = (*Writer)(nil)

var observed = time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)

func sampleWrite() docgraph.Write {
	fence := docgraph.Fence{Token: 2, ObservedAt: observed}
	return docgraph.Write{
		ScopeID:      "confluence:acme",
		GenerationID: "gen-write",
		Documents: []docgraph.Document{{
			UID: "docdocument:doc-1", DocumentID: "doc-1", SourceURL: "https://wiki.invalid/1",
			Fence: fence, Properties: map[string]any{"title": "Runbook", "source_url": "https://wiki.invalid/1"},
		}},
		Deletions: []docgraph.Deletion{{UID: "docdocument:doc-9", Fence: docgraph.Fence{GenerationID: "gen-own", Token: 4, ObservedAt: observed}}},
		Sweep:     &docgraph.Sweep{Keep: []string{"docdocument:doc-1"}, Fence: fence},
	}
}

func steps(stmts []sourcecypher.Statement) []string {
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		summary := s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string)
		out = append(out, summary[strings.Index(summary, " ")+1:])
	}
	return out
}

func TestWriteDocumentGraphRunsStatementsInContractOrder(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewDocumentGraphWriter(exec, 0).WriteDocumentGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(exec.stmts))
	for _, s := range exec.stmts {
		got = append(got, s.Cypher)
	}
	want := []string{
		NodeCreateCypher, NodeUpdateCypher,
		AlertRuleRetractCypher, AlertRuleMergeCypher,
		WorkItemRetractCypher, WorkItemMergeCypher,
		NodeDeleteCypher, NodeSweepCypher,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("statement order = %v", steps(exec.stmts))
	}
	for _, s := range exec.stmts {
		if s.Parameters[sourcecypher.StatementMetadataPhaseKey] != Phase {
			t.Fatalf("statement %q lacks phase metadata", s.Cypher)
		}
		if _, leaked := s.Parameters[fenceCountedKey]; leaked {
			t.Fatal("writer-internal fence marker reached the executor")
		}
	}
}

func TestWriteDocumentGraphBindsEachRowItsOwnFence(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewDocumentGraphWriter(exec, 0).WriteDocumentGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	node := exec.stmts[0].Parameters["rows"].([]map[string]any)[0]
	if node["generation_id"] != "gen-write" || node["fencing_token"] != int64(2) || node["observed_at_ns"] != observed.UnixNano() {
		t.Fatalf("node fence = %#v", node)
	}
	if node["source_url"] != "https://wiki.invalid/1" || node["evidence_source"] != docgraph.EvidenceSourceDocument {
		t.Fatalf("node row = %#v", node)
	}
	if node["content_hash"] == "" {
		t.Fatal("node row has no content hash")
	}
	bridge := exec.stmts[3].Parameters["rows"].([]map[string]any)[0]
	if bridge["evidence_source"] != docgraph.EvidenceSourceAlertRule || bridge["scope_id"] != "confluence:acme" {
		t.Fatalf("alert rule bridge row = %#v", bridge)
	}
	wiBridge := exec.stmts[5].Parameters["rows"].([]map[string]any)[0]
	if wiBridge["evidence_source"] != docgraph.EvidenceSourceWorkItem || wiBridge["scope_id"] != "confluence:acme" {
		t.Fatalf("work item bridge row = %#v", wiBridge)
	}
	del := exec.stmts[6].Parameters["rows"].([]map[string]any)[0]
	if del["generation_id"] != "gen-own" || del["fencing_token"] != int64(4) {
		t.Fatalf("deletion keeps its own fence: %#v", del)
	}
	sweep := exec.stmts[7].Parameters["rows"].([]map[string]any)[0]
	if !reflect.DeepEqual(sweep["keep"], []string{"docdocument:doc-1"}) || sweep["scope_id"] != "confluence:acme" ||
		sweep["generation_id"] != "gen-write" {
		t.Fatalf("sweep row = %#v", sweep)
	}
}

func TestWriteDocumentGraphCountsFenceRejections(t *testing.T) {
	t.Parallel()
	exec := &countedExecutor{perCall: 1}
	stats, err := NewDocumentGraphWriter(exec, 0).WriteDocumentGraph(context.Background(), sampleWrite())
	if err != nil {
		t.Fatal(err)
	}
	if len(exec.counted) != 3 || stats.FenceRejected != 3 {
		t.Fatalf("counted = %d rejected = %d, want update, delete, and sweep counted", len(exec.counted), stats.FenceRejected)
	}
}

func TestWriteDocumentGraphWrapsExecutorErrors(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("boom")
	_, err := NewDocumentGraphWriter(&recordingExecutor{err: sentinel}, 0).WriteDocumentGraph(context.Background(), sampleWrite())
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteDocumentGraphRejectsRowsWithoutIdentity(t *testing.T) {
	t.Parallel()
	write := sampleWrite()
	write.Documents[0].UID = ""
	if _, err := NewDocumentGraphWriter(&recordingExecutor{}, 0).WriteDocumentGraph(context.Background(), write); err == nil {
		t.Fatal("document without uid accepted")
	}
}

func TestDocumentCypherShapes(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		cypher string
		want   []string
	}{
		"create": {NodeCreateCypher, []string{"MERGE (n:DocumentationDocument {uid: row.uid})", "ON CREATE SET"}},
		"update": {NodeUpdateCypher, []string{"MATCH (n:DocumentationDocument {uid: row.uid})", "AS admitted", sourcecypher.MatchedCountColumn}},
		"merge": {AlertRuleMergeCypher, []string{
			"MATCH (twin:DocumentationDocument {source_url: n.source_url})",
			"WHERE holders = 1",
			"MATCH (a:AlertRule {runbook_url: n.source_url})",
			"MERGE (a)-[e:DOCUMENTED_IN]->(n)",
		}},
		"retract": {AlertRuleRetractCypher, []string{
			"MATCH (a:AlertRule)-[e:DOCUMENTED_IN]->(d:DocumentationDocument)",
			"e.evidence_source = row.evidence_source",
		}},
		"delete": {NodeDeleteCypher, []string{"DETACH DELETE n", "AS admitted"}},
		"sweep": {NodeSweepCypher, []string{
			"MATCH (n:DocumentationDocument {scope_id: row.scope_id})",
			"NOT n.uid IN row.keep",
			"n.evidence_source = row.evidence_source",
			"DETACH DELETE n",
		}},
	} {
		for _, want := range c.want {
			if !strings.Contains(c.cypher, want) {
				t.Errorf("%s cypher missing %q:\n%s", name, want, c.cypher)
			}
		}
	}
	if strings.Contains(AlertRuleMergeCypher, "MERGE (a:AlertRule") {
		t.Error("the bridge must never create an AlertRule")
	}
}
