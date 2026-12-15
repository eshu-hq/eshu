// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"strings"
	"testing"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// captureExecutor records statements instead of running them.
type captureExecutor struct {
	stmts []sourcecypher.Statement
}

// Execute records one statement.
func (c *captureExecutor) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	c.stmts = append(c.stmts, stmt)
	return nil
}

// testSet is one incident set with a single exact edge.
func testSet() bridge.IncidentSet {
	return bridge.IncidentSet{
		IncidentUID: "incident:pagerduty:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-1",
		Edges: []bridge.Edge{{
			IncidentUID: "incident:pagerduty:P1", FindingUID: "cloud-security-finding:f1",
			ResolutionMethod: bridge.ResolutionFindingARNExact, SourceConfidence: bridge.ConfidenceExact,
			MatchedKey:   "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/abc",
			MatchedField: bridge.MatchedFieldAlertKey, ScopeID: "pagerduty:svc",
			FindingScopeID: "aws:123456789012:us-east-1", GenerationID: "gen-1",
		}},
	}
}

// TestWriteStatementsAreFencedAndAnchorOnly pins the write shape: claim
// fence on every statement, both anchors MATCHed, and no node ever created.
func TestWriteStatementsAreFencedAndAnchorOnly(t *testing.T) {
	t.Parallel()
	exec := &captureExecutor{}
	w := NewWriter(exec, 0)
	ctx := context.Background()
	if _, err := w.ClaimIncidentFinding(ctx, []bridge.IncidentSet{testSet()}, "claim-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteIncidentFinding(ctx, []bridge.IncidentSet{testSet()}, "claim-1"); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 4 {
		t.Fatalf("statements = %d, want claim + merge + retract + release", len(exec.stmts))
	}
	for _, stmt := range exec.stmts {
		if strings.Contains(stmt.Cypher, "CREATE (") || strings.Contains(stmt.Cypher, "MERGE (n:") || strings.Contains(stmt.Cypher, "MERGE (f:") {
			t.Errorf("statement creates an anchor node: %s", stmt.Cypher)
		}
		if stmt.Parameters[sourcecypher.StatementMetadataPhaseKey] != Phase {
			t.Errorf("statement phase = %v, want %s", stmt.Parameters[sourcecypher.StatementMetadataPhaseKey], Phase)
		}
	}
	merge := exec.stmts[1].Cypher
	for _, want := range []string{"MATCH (f:CloudSecurityFinding {uid: edge.finding_uid})", "TRIGGERED_BY_FINDING", "n.finding_claim = row.claim", "matched_at"} {
		present := strings.Contains(merge, want)
		if want == "matched_at" && present {
			t.Error("merge must not stamp a wall-clock matched_at")
		}
		if want != "matched_at" && !present {
			t.Errorf("merge missing %q:\n%s", want, merge)
		}
	}
	if !strings.Contains(exec.stmts[2].Cypher, "e.evidence_source = row.evidence_source") {
		t.Error("retract must be evidence-scoped")
	}
}

// TestSetParamsRejectsBlankFence proves a set without its fence never
// reaches the graph.
func TestSetParamsRejectsBlankFence(t *testing.T) {
	t.Parallel()
	bad := testSet()
	bad.GenerationID = ""
	if _, err := setParams([]bridge.IncidentSet{bad}, "claim-1"); err == nil {
		t.Fatal("setParams accepted a blank generation fence")
	}
	if _, err := setParams([]bridge.IncidentSet{testSet()}, ""); err == nil {
		t.Fatal("setParams accepted a blank claim")
	}
}

// TestCandidateCypherIsBounded pins the LIMIT on both candidate reads.
func TestCandidateCypherIsBounded(t *testing.T) {
	t.Parallel()
	for name, cypher := range map[string]string{"exact": ExactCandidatesCypher, "derived": DerivedCandidatesCypher} {
		if !strings.Contains(cypher, "LIMIT $limit") {
			t.Errorf("%s candidate read is unbounded", name)
		}
	}
}
