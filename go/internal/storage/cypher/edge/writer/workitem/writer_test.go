// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	documentwriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/document"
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

var _ graphmodel.Writer = (*Writer)(nil)

var observed = time.Date(2026, 12, 14, 2, 0, 0, 0, time.UTC)

func sampleWrite() graphmodel.Write {
	return graphmodel.Write{
		ScopeID:      "jira:acme",
		GenerationID: "gen-write",
		Nodes: []graphmodel.Node{{
			UID:           "work_item:b",
			Provider:      "jira",
			Key:           "PROJ-5",
			ParentKey:     "PROJ-1",
			Fence:         graphmodel.Fence{Token: 2, ObservedAt: observed},
			Properties:    map[string]any{"work_item_key": "PROJ-5", "summary": "Fix login"},
			RepositoryIDs: []string{"repo-a"},
			Edges: []graphmodel.Edge{
				{Type: graphmodel.RelBlocks, Direction: graphmodel.Outbound, TargetKey: "PROJ-9"},
				{Type: graphmodel.RelBlocks, Direction: graphmodel.Inbound, TargetKey: "PROJ-2"},
				{Type: graphmodel.RelRelatesTo, Direction: graphmodel.Inbound, TargetKey: "PROJ-3"},
			},
		}},
		Deletions: []graphmodel.Deletion{{UID: "work_item:z", Fence: graphmodel.Fence{GenerationID: "gen-own", Token: 4, ObservedAt: observed}}},
	}
}

func summaries(stmts []sourcecypher.Statement) []string {
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		summary := s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string)
		out = append(out, summary[strings.Index(summary, " ")+1:])
	}
	return out
}

func TestWriteWorkItemGraphRunsStatementsInContractOrder(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewWorkItemGraphWriter(exec, 0).WriteWorkItemGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"rows=1 node_create", "rows=1 node_update",
		"rows=1 edge_merge LINKED_TO_REPO", "rows=1 edge_merge CHILD_OF",
		"rows=1 edge_merge BLOCKS out", "rows=1 edge_merge BLOCKS in", "rows=1 edge_merge RELATES_TO in",
		"rows=1 edge_merge CHILD_OF children", "rows=1 edge_retract CHILD_OF children",
		"rows=1 edge_retract outbound", "rows=1 edge_retract inbound",
		"rows=1 edge_retract REFERENCES_WORK_ITEM work_item_source",
		"rows=1 edge_merge REFERENCES_WORK_ITEM work_item_source",
		"rows=1 node_delete",
	}
	if got := summaries(exec.stmts); !slices.Equal(got, want) {
		t.Fatalf("statements =\n%v\nwant\n%v", got, want)
	}
	for _, s := range exec.stmts {
		wantPhase := Phase
		if s.Cypher == documentwriter.WorkItemSourceRetractCypher || s.Cypher == documentwriter.WorkItemSourceMergeCypher {
			wantPhase = documentwriter.Phase
		}
		if s.Parameters[sourcecypher.StatementMetadataPhaseKey] != wantPhase {
			t.Fatalf("statement phase = %v, want %v", s.Parameters[sourcecypher.StatementMetadataPhaseKey], wantPhase)
		}
		retract := strings.Contains(s.Cypher, "DELETE")
		if retract != (s.Operation == sourcecypher.OperationCanonicalRetract) {
			t.Fatalf("operation %v does not match cypher:\n%s", s.Operation, s.Cypher)
		}
	}
}

func TestWriteWorkItemGraphKeepListMatchesTheRetractKeys(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewWorkItemGraphWriter(exec, 0).WriteWorkItemGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	var keep []string
	for _, s := range exec.stmts {
		if s.Cypher == OutboundRetractCypher {
			keep = s.Parameters["rows"].([]map[string]any)[0]["keep"].([]string)
		}
	}
	want := []string{"BLOCKS|in|PROJ-2", "BLOCKS|out|PROJ-9", "CHILD_OF|out|PROJ-1", "LINKED_TO_REPO|out|repo-a", "RELATES_TO|in|PROJ-3"}
	if !slices.Equal(keep, want) {
		t.Fatalf("keep = %v, want %v", keep, want)
	}
	if !strings.Contains(OutboundRetractCypher, "type(e) + '|out|'") || !strings.Contains(InboundRetractCypher, "type(e) + '|in|'") {
		t.Fatal("retract keys must use the type|direction|target shape graphmodel.EdgeKey builds")
	}
	if strings.Contains(InboundRetractCypher, "CHILD_OF") {
		t.Fatal("the parent must never retract a child's CHILD_OF by its keep list")
	}
}

func TestWriteWorkItemGraphBindsFenceAndScopeOnEveryRow(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	if _, err := NewWorkItemGraphWriter(exec, 0).WriteWorkItemGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	for _, s := range exec.stmts {
		if s.Cypher == documentwriter.WorkItemSourceRetractCypher || s.Cypher == documentwriter.WorkItemSourceMergeCypher {
			continue
		}
		for _, row := range s.Parameters["rows"].([]map[string]any) {
			want := "gen-write"
			if s.Cypher == NodeDeleteCypher {
				want = "gen-own"
			}
			if row["generation_id"] != want {
				t.Fatalf("%s generation_id = %v, want %s", summaries([]sourcecypher.Statement{s}), row["generation_id"], want)
			}
			if s.Cypher != NodeDeleteCypher && (row["scope_id"] != "jira:acme" || row["provider"] != "jira") {
				t.Fatalf("row scope/provider = %v/%v", row["scope_id"], row["provider"])
			}
		}
	}
}

func TestWriteWorkItemGraphIsDeterministicAcrossReplays(t *testing.T) {
	t.Parallel()
	first, second := &recordingExecutor{}, &recordingExecutor{}
	writer := NewWorkItemGraphWriter(first, 0)
	if _, err := writer.WriteWorkItemGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	writer = NewWorkItemGraphWriter(second, 0)
	if _, err := writer.WriteWorkItemGraph(context.Background(), sampleWrite()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first.stmts, second.stmts) {
		t.Fatal("a replay of the same write must bind identical statements, so NodeUpdateCypher's content_hash guard sets nothing")
	}
}

func TestWriterCountsFenceRejectedNodeUpdatesAndDeletes(t *testing.T) {
	t.Parallel()
	exec := &countedExecutor{perCall: 3}
	got, err := NewWorkItemGraphWriter(exec, 0).WriteWorkItemGraph(context.Background(), sampleWrite())
	if err != nil {
		t.Fatal(err)
	}
	if steps := summaries(exec.counted); !slices.Equal(steps, []string{"rows=1 node_update", "rows=1 node_delete"}) {
		t.Fatalf("counted steps = %v", steps)
	}
	if got.FenceRejected != 6 {
		t.Fatalf("FenceRejected = %d, want 6", got.FenceRejected)
	}
	for _, s := range append(append([]sourcecypher.Statement{}, exec.stmts...), exec.counted...) {
		if _, leaked := s.Parameters[countedKey]; leaked {
			t.Fatalf("writer-internal marker reached the executor: %s", s.Cypher)
		}
	}
}

func TestWriteWorkItemGraphRejectsMalformedInput(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*graphmodel.Write){
		"blank uid":       func(w *graphmodel.Write) { w.Nodes[0].UID = " " },
		"blank key":       func(w *graphmodel.Write) { w.Nodes[0].Key = "" },
		"unowned edge":    func(w *graphmodel.Write) { w.Nodes[0].Edges[0].Type = "DUPLICATES" },
		"blank deletion":  func(w *graphmodel.Write) { w.Deletions[0].UID = "" },
		"edge no target":  func(w *graphmodel.Write) { w.Nodes[0].Edges[0].TargetKey = "" },
		"edge bad direct": func(w *graphmodel.Write) { w.Nodes[0].Edges[0].Direction = "sideways" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			write := sampleWrite()
			mutate(&write)
			exec := &recordingExecutor{}
			if _, err := NewWorkItemGraphWriter(exec, 0).WriteWorkItemGraph(context.Background(), write); err == nil {
				t.Fatal("want an error")
			}
			if len(exec.stmts) != 0 {
				t.Fatalf("a malformed write ran %d statements, want 0", len(exec.stmts))
			}
		})
	}
}

func TestWriterWrapsExecutorErrors(t *testing.T) {
	t.Parallel()
	sentinel := errors.New("bolt closed")
	_, err := NewWorkItemGraphWriter(&recordingExecutor{err: sentinel}, 0).WriteWorkItemGraph(context.Background(), sampleWrite())
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
}

// TestCypherMatchesAnchorsAndGatesOnTheFence pins the write-safety shape:
// only WorkItem nodes are MERGEd, every edge write and retract is gated on
// the winning fence, and the fence order is generation-aware (#12769).
func TestCypherMatchesAnchorsAndGatesOnTheFence(t *testing.T) {
	t.Parallel()
	gated := []string{
		LinkedToRepoMergeCypher, ChildOfMergeCypher, BlocksOutMergeCypher, BlocksInMergeCypher,
		RelatesToOutMergeCypher, RelatesToInMergeCypher, ChildrenMergeCypher, ChildrenRetractCypher,
		OutboundRetractCypher, InboundRetractCypher, TrackedByMergeCypher, TrackedByRetractCypher,
	}
	for _, c := range gated {
		if !strings.Contains(c, "WHERE "+fenceIsWinner) {
			t.Errorf("statement is not gated on the winning fence:\n%s", c)
		}
		for _, line := range strings.Split(c, "\n") {
			if strings.HasPrefix(line, "MERGE (") && !strings.Contains(line, ")-[e:") {
				t.Errorf("statement MERGEs a node:\n%s", c)
			}
		}
	}
	for _, c := range []string{ChildOfMergeCypher, BlocksOutMergeCypher, BlocksInMergeCypher, RelatesToOutMergeCypher, RelatesToInMergeCypher} {
		if !strings.Contains(c, "WHERE size(targets) = 1") || !strings.Contains(c, "t.scope_id = row.scope_id AND t.provider = row.provider") {
			t.Errorf("WorkItem target is not unique-guarded within scope and provider:\n%s", c)
		}
	}
	if !strings.Contains(TrackedByRetractCypher, "MATCH (i:Incident)-[e:TRACKED_BY]->(n)") || !strings.Contains(TrackedByRetractCypher, "e.evidence_source = row.evidence_source") {
		t.Error("TRACKED_BY retract must be label- and evidence-scoped")
	}
	for _, want := range []string{
		"coalesce(n.generation_id, '') = row.generation_id AND (row.fencing_token > n.fencing_token",
		"coalesce(n.generation_id, '') <> row.generation_id AND (row.observed_at_ns > n.observed_at_ns OR (row.observed_at_ns = n.observed_at_ns AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.generation_id > coalesce(n.generation_id, '')))))",
	} {
		if !strings.Contains(fenceNewerOrEqual, want) {
			t.Errorf("fenceNewerOrEqual lacks %q", want)
		}
	}
	for _, c := range []string{NodeUpdateCypher, NodeDeleteCypher} {
		if !strings.HasSuffix(c, "AS "+sourcecypher.MatchedCountColumn) {
			t.Errorf("statement does not report the fence-rejected count:\n%s", c)
		}
	}
}

func TestWorkItemCypherEnforcesEvidenceSourceAndCrossEndpointFence(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]string{
		"ChildrenRetractCypher": ChildrenRetractCypher,
		"InboundRetractCypher":  InboundRetractCypher,
		"OutboundRetractCypher": OutboundRetractCypher,
	} {
		if !strings.Contains(c, "e.evidence_source = row.evidence_source") {
			t.Errorf("%s missing evidence_source guard:\n%s", name, c)
		}
	}

	// Cross-endpoint BLOCKS/RELATES_TO merges must gate on target fence AFTER
	// the single-target uniqueness check so an out-of-order older endpoint
	// (gen-1 at T1) cannot resurrect an edge deleted by a newer endpoint
	// (gen-2 at T2 > T1).
	for name, c := range map[string]string{
		"BlocksOutMergeCypher":    BlocksOutMergeCypher,
		"BlocksInMergeCypher":     BlocksInMergeCypher,
		"RelatesToOutMergeCypher": RelatesToOutMergeCypher,
		"RelatesToInMergeCypher":  RelatesToInMergeCypher,
	} {
		uniqueIdx := strings.Index(c, "WHERE size(targets) = 1")
		fenceIdx := strings.Index(c, "t.observed_at_ns")
		mergeIdx := strings.Index(c, "MERGE (")
		if uniqueIdx < 0 || fenceIdx < 0 || mergeIdx < 0 || uniqueIdx >= fenceIdx || fenceIdx >= mergeIdx {
			t.Errorf("%s must check target fence after size(targets)=1 and before MERGE:\n%s", name, c)
		}
	}

	// Cross-endpoint BLOCKS/RELATES_TO retracts must gate on target fence so an
	// out-of-order older endpoint (gen-1 at T1) cannot delete an edge created
	// by a newer endpoint (gen-2 at T2 > T1), while leaving LINKED_TO_REPO and
	// CHILD_OF retracts owned solely by n.
	if !strings.Contains(InboundRetractCypher, "t.observed_at_ns") {
		t.Errorf("InboundRetractCypher missing target fence guard:\n%s", InboundRetractCypher)
	}
	if !strings.Contains(OutboundRetractCypher, "NOT type(e) IN ['BLOCKS', 'RELATES_TO']") || !strings.Contains(OutboundRetractCypher, "t.observed_at_ns") {
		t.Errorf("OutboundRetractCypher missing scoped target fence guard for BLOCKS/RELATES_TO:\n%s", OutboundRetractCypher)
	}
}
