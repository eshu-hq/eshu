// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"strings"
	"testing"
	"time"

	bridge "github.com/eshu-hq/eshu/go/internal/reducer/incident/finding"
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

type captureQueryRunner struct {
	cyphers []string
	params  []map[string]any
	rows    []map[string]any
}

func (r *captureQueryRunner) Run(_ context.Context, cypher string, params map[string]any) ([]map[string]any, error) {
	r.cyphers = append(r.cyphers, cypher)
	r.params = append(r.params, params)
	return r.rows, nil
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
	w := NewIncidentFindingGraphWriter(exec, 0)
	ctx := context.Background()
	if _, err := w.ClaimIncidentFinding(ctx, []bridge.IncidentSet{testSet()}, "claim-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteIncidentFinding(ctx, []bridge.IncidentSet{testSet()}, "claim-1"); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 5 {
		t.Fatalf("statements = %d, want claim + merge + props + retract + release", len(exec.stmts))
	}
	for _, stmt := range exec.stmts {
		if strings.Contains(stmt.Cypher, "CREATE (") || strings.Contains(stmt.Cypher, "MERGE (n:") || strings.Contains(stmt.Cypher, "MERGE (f:") {
			t.Errorf("statement creates an anchor node: %s", stmt.Cypher)
		}
		if stmt.Parameters[sourcecypher.StatementMetadataPhaseKey] != Phase {
			t.Errorf("statement phase = %v, want %s", stmt.Parameters[sourcecypher.StatementMetadataPhaseKey], Phase)
		}
		if strings.Contains(stmt.Cypher, "matched_at") {
			t.Errorf("statement must not stamp a wall-clock matched_at: %s", stmt.Cypher)
		}
		// row must be the only map binding a write stores (#6782 F-6), so
		// no statement may nest edges under row or UNWIND them as edge.
		if strings.Contains(stmt.Cypher, "row.edges") || strings.Contains(stmt.Cypher, "AS edge") {
			t.Errorf("statement nests edges instead of flat rows: %s", stmt.Cypher)
		}
		for _, row := range stmt.Parameters["rows"].([]map[string]any) {
			if _, nested := row["edges"]; nested {
				t.Errorf("row carries nested edges key: %v", row)
			}
		}
	}
	merge := exec.stmts[1].Cypher
	for _, want := range []string{"MATCH (f:CloudSecurityFinding {uid: row.finding_uid})", "TRIGGERED_BY_FINDING", "n.finding_claim = row.claim"} {
		if !strings.Contains(merge, want) {
			t.Errorf("merge missing %q:\n%s", want, merge)
		}
	}
	props := exec.stmts[2].Cypher
	for _, want := range []string{
		"n.finding_claim = row.claim", "e.resolution_method = row.resolution_method",
		"e.source_confidence = row.source_confidence", "e.matched_key = row.matched_key",
		"e.matched_field = row.matched_field", "e.finding_scope_id = row.finding_scope_id",
		"e.generation_id = row.edge_generation_id", "uid: row.finding_uid",
	} {
		if !strings.Contains(props, want) {
			t.Errorf("props missing %q:\n%s", want, props)
		}
	}
	retract := exec.stmts[3].Cypher
	if !strings.Contains(retract, "e.scope_id = row.scope_id") || !strings.Contains(retract, "e.evidence_source = row.evidence_source") {
		t.Errorf("retract must be scope- and evidence-scoped:\n%s", retract)
	}
}

// TestSetParamsSortsKeepListAndRejectsBlankFence proves setParams sorts the
// retract keep list and rejects blank fences or claims.
func TestSetParamsSortsKeepListAndRejectsBlankFence(t *testing.T) {
	t.Parallel()
	bad := testSet()
	bad.GenerationID = ""
	if _, err := incidentFindingSetParams([]bridge.IncidentSet{bad}, "claim-1"); err == nil {
		t.Fatal("setParams accepted a blank generation fence")
	}
	if _, err := incidentFindingSetParams([]bridge.IncidentSet{testSet()}, ""); err == nil {
		t.Fatal("setParams accepted a blank claim")
	}
	unsorted := testSet()
	unsorted.Edges = []bridge.Edge{
		{FindingUID: "cloud-security-finding:z"},
		{FindingUID: "cloud-security-finding:a"},
		{FindingUID: "cloud-security-finding:m"},
	}
	params, err := incidentFindingSetParams([]bridge.IncidentSet{unsorted}, "claim-1")
	if err != nil {
		t.Fatal(err)
	}
	keep := params[0]["keep_finding_uids"].([]string)
	want := []string{"cloud-security-finding:a", "cloud-security-finding:m", "cloud-security-finding:z"}
	for i, w := range want {
		if keep[i] != w {
			t.Fatalf("keep_finding_uids[%d] = %v, want %s", i, keep[i], w)
		}
	}
}

// TestWriteFlattensEdgesIntoSortedRows proves the merge and props statements
// get one flat row per edge, sorted by incident then finding uid, with the
// incident fence and the edge generation kept apart. An incident with no
// edge still retracts and releases, but it contributes no edge row.
func TestWriteFlattensEdgesIntoSortedRows(t *testing.T) {
	t.Parallel()
	edge := func(incident, finding string) bridge.Edge {
		return bridge.Edge{
			IncidentUID: incident, FindingUID: finding,
			ResolutionMethod: bridge.ResolutionFindingARNExact, SourceConfidence: bridge.ConfidenceExact,
			MatchedKey: "key-" + finding, MatchedField: bridge.MatchedFieldAlertKey,
			ScopeID: "pagerduty:svc", FindingScopeID: "aws:1:us-east-1", GenerationID: "gen-edge",
		}
	}
	sets := []bridge.IncidentSet{
		{
			IncidentUID: "incident:P2", ScopeID: "pagerduty:svc", GenerationID: "gen-p2",
			Edges: []bridge.Edge{edge("incident:P2", "finding:b")},
		},
		{IncidentUID: "incident:P0", ScopeID: "pagerduty:svc", GenerationID: "gen-p0"},
		{
			IncidentUID: "incident:P1", ScopeID: "pagerduty:svc", GenerationID: "gen-p1",
			Edges: []bridge.Edge{edge("incident:P1", "finding:z"), edge("incident:P1", "finding:a")},
		},
	}
	exec := &captureExecutor{}
	if _, err := NewIncidentFindingGraphWriter(exec, 0).WriteIncidentFinding(context.Background(), sets, "claim-1"); err != nil {
		t.Fatal(err)
	}
	if len(exec.stmts) != 4 {
		t.Fatalf("statements = %d, want merge + props + retract + release", len(exec.stmts))
	}
	rowsOf := func(i int) []map[string]any { return exec.stmts[i].Parameters["rows"].([]map[string]any) }
	want := [][2]string{{"incident:P1", "finding:a"}, {"incident:P1", "finding:z"}, {"incident:P2", "finding:b"}}
	for _, stmt := range []int{0, 1} {
		rows := rowsOf(stmt)
		if len(rows) != len(want) {
			t.Fatalf("statement %d rows = %d, want %d flat edge rows", stmt, len(rows), len(want))
		}
		for i, w := range want {
			if rows[i]["uid"] != w[0] || rows[i]["finding_uid"] != w[1] {
				t.Fatalf("statement %d rows[%d] = (%v, %v), want %v", stmt, i, rows[i]["uid"], rows[i]["finding_uid"], w)
			}
		}
	}
	first := rowsOf(0)[0]
	for key, w := range map[string]any{
		"scope_id": "pagerduty:svc", "generation_id": "gen-p1", "edge_generation_id": "gen-edge",
		"evidence_source": bridge.EvidenceSource, "claim": "claim-1",
		"resolution_method": bridge.ResolutionFindingARNExact, "source_confidence": bridge.ConfidenceExact,
		"matched_key": "key-finding:a", "matched_field": bridge.MatchedFieldAlertKey,
		"finding_scope_id": "aws:1:us-east-1",
	} {
		if first[key] != w {
			t.Errorf("edge row %s = %v, want %v", key, first[key], w)
		}
	}
	if len(first) != 12 {
		t.Errorf("edge row keys = %d, want the 12 flat keys: %v", len(first), first)
	}
	for _, stmt := range []int{2, 3} {
		if rows := rowsOf(stmt); len(rows) != 3 {
			t.Fatalf("statement %d rows = %d, want all 3 incidents, empty included", stmt, len(rows))
		}
	}
}

// TestCandidateCypherIsBoundedAndOrdered pins the UNION index-seek shape,
// deterministic ORDER BY f.uid ASC, and LIMIT $limit on candidate reads.
func TestCandidateCypherIsBoundedAndOrdered(t *testing.T) {
	t.Parallel()
	if !strings.Contains(ExactCandidatesCypher, "UNION") {
		t.Errorf("exact candidate read must use UNION for dual index seeks:\n%s", ExactCandidatesCypher)
	}
	for name, cypher := range map[string]string{"exact": ExactCandidatesCypher, "derived": DerivedCandidatesCypher} {
		orderIdx := strings.Index(cypher, "ORDER BY f.uid ASC")
		limitIdx := strings.Index(cypher, "LIMIT $limit")
		if orderIdx < 0 || limitIdx < 0 || orderIdx > limitIdx {
			t.Errorf("%s candidate read must ORDER BY f.uid ASC before LIMIT $limit:\n%s", name, cypher)
		}
	}
}

// TestDerivedWindowFormattedInUTC verifies non-UTC incident timestamps are
// normalized to UTC RFC3339 before querying DerivedCandidatesCypher.
func TestDerivedWindowFormattedInUTC(t *testing.T) {
	t.Parallel()
	runner := &captureQueryRunner{}
	ix := Index{Runner: runner}
	est := time.FixedZone("EST", -5*3600)
	inc := bridge.IncidentEvidence{
		IncidentUID: "incident:pagerduty:P1",
		CreatedAt:   time.Date(2026, 12, 8, 11, 5, 0, 0, est), // 16:05:00Z
	}
	if _, err := ix.CandidatesForIncident(context.Background(), inc, []string{"account_type:123456789012:UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration"}); err != nil {
		t.Fatal(err)
	}
	if len(runner.params) != 1 {
		t.Fatalf("runner calls = %d, want 1", len(runner.params))
	}
	if got := runner.params[0]["window_start"]; got != "2026-12-08T15:50:00Z" {
		t.Fatalf("window_start = %v, want 2026-12-08T15:50:00Z", got)
	}
	if got := runner.params[0]["window_end"]; got != "2026-12-08T16:20:00Z" {
		t.Fatalf("window_end = %v, want 2026-12-08T16:20:00Z", got)
	}
	if got := runner.params[0]["limit"]; got != candidateLimit {
		t.Fatalf("derived limit = %v, want %d", got, candidateLimit)
	}
}

// TestIndexExactCandidateLimitScalesWithKeyCount verifies the exact-tier read
// scales its LIMIT with len(exactKeys) so multi-alert incidents naming more
// than candidateLimit distinct findings return and link every exact match,
// while small exact key sets keep candidateLimit as the floor.
func TestIndexExactCandidateLimitScalesWithKeyCount(t *testing.T) {
	t.Parallel()
	const totalFindings = 10
	keys := make([]string, 0, totalFindings)
	allRows := make([]map[string]any, 0, totalFindings)
	for i := range totalFindings {
		id := "finding-id-" + string(rune('a'+i))
		arn := "arn:aws:guardduty:us-east-1:123456789012:detector/d1/finding/" + id
		keys = append(keys, arn)
		allRows = append(allRows, map[string]any{
			"uid":          "cloud-security-finding:" + id,
			"finding_id":   id,
			"finding_arn":  arn,
			"account_id":   "123456789012",
			"finding_type": "UnauthorizedAccess:IAMUser/InstanceCredentialExfiltration",
			"scope_id":     "aws:123456789012:us-east-1",
		})
	}
	limitEnforcingRunner := &limitEnforcingQueryRunner{rows: allRows}
	ix := Index{Runner: limitEnforcingRunner}
	inc := bridge.IncidentEvidence{
		IncidentUID:  "incident:pagerduty:P-multi",
		ScopeID:      "pagerduty:svc",
		GenerationID: "gen-1",
		Summary:      strings.Join(keys, " "),
	}
	candidates, err := ix.CandidatesForIncident(context.Background(), inc, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got := limitEnforcingRunner.lastLimit; got != totalFindings {
		t.Fatalf("exact query limit = %d, want %d", got, totalFindings)
	}
	if len(candidates) != totalFindings {
		t.Fatalf("candidates = %d, want %d", len(candidates), totalFindings)
	}
	edges, ambiguous := bridge.Match(inc, candidates)
	if ambiguous {
		t.Fatalf("ambiguous = true, want false for exact matches")
	}
	if len(edges) != totalFindings {
		t.Fatalf("matched edges = %d, want %d", len(edges), totalFindings)
	}

	// Small exact key sets retain candidateLimit as the floor.
	smallRunner := &limitEnforcingQueryRunner{rows: allRows[:2]}
	if _, err := (Index{Runner: smallRunner}).CandidatesForIncident(context.Background(), inc, keys[:2]); err != nil {
		t.Fatal(err)
	}
	if smallRunner.lastLimit != candidateLimit {
		t.Fatalf("small exact query limit = %d, want floor %d", smallRunner.lastLimit, candidateLimit)
	}
}

type limitEnforcingQueryRunner struct {
	rows      []map[string]any
	lastLimit int
}

func (r *limitEnforcingQueryRunner) Run(_ context.Context, _ string, params map[string]any) ([]map[string]any, error) {
	limit, _ := params["limit"].(int)
	r.lastLimit = limit
	if limit > 0 && len(r.rows) > limit {
		return r.rows[:limit], nil
	}
	return r.rows, nil
}
