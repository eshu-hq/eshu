// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func pairSpec() EdgePairRetractSpec {
	return EdgePairRetractSpec{
		SourceLabel: "Workload", TargetLabel: "Workload",
		SourceIdentityKeys: []string{"id"}, TargetIdentityKeys: []string{"id"},
		EdgeType: "DEPENDS_ON", ScopeIDs: []string{"scope-1"},
		EvidenceSource: "reducer/plugin/dev.acme.widgets", RulePack: "dev.acme.widgets",
		GenerationID: "gen-1",
	}
}

func TestRetractEdgesByPairsAnchorsOnTheExactPairAndFencesOwnership(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	w := NewGenericEdgeWriter(exec, 0)
	rows := []map[string]any{{"source_id": "c", "target_id": "d"}}
	if err := w.RetractEdgesByPairs(context.Background(), pairSpec(), rows); err != nil {
		t.Fatal(err)
	}
	if len(exec.calls) != 1 {
		t.Fatalf("statements = %d, want 1", len(exec.calls))
	}
	stmt := exec.calls[0]
	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("operation = %v", stmt.Operation)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:Workload {id: row.source_id})-[rel:DEPENDS_ON]->(target:Workload {id: row.target_id})",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"rel.rule_pack = $rule_pack",
		"DELETE rel",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Errorf("cypher is missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if strings.Contains(stmt.Cypher, "DETACH") {
		t.Errorf("a pair retract must never delete a node:\n%s", stmt.Cypher)
	}
	if got := stmt.Parameters["rows"]; !reflect.DeepEqual(got, rows) {
		t.Errorf("rows = %#v", got)
	}
	if got := stmt.Parameters["rule_pack"]; got != "dev.acme.widgets" {
		t.Errorf("rule_pack = %v", got)
	}
}

func TestRetractEdgesByPairsBatchesAndNoOps(t *testing.T) {
	t.Parallel()
	exec := &recordingExecutor{}
	w := NewGenericEdgeWriter(exec, 2)
	if err := w.RetractEdgesByPairs(context.Background(), pairSpec(), nil); err != nil || len(exec.calls) != 0 {
		t.Fatalf("empty rows: err=%v calls=%d", err, len(exec.calls))
	}
	noScope := pairSpec()
	noScope.ScopeIDs = nil
	rows := []map[string]any{{"source_id": "a", "target_id": "b"}}
	if err := w.RetractEdgesByPairs(context.Background(), noScope, rows); err != nil || len(exec.calls) != 0 {
		t.Fatalf("no scope must be a no-op: err=%v calls=%d", err, len(exec.calls))
	}
	five := make([]map[string]any, 5)
	for i := range five {
		five[i] = map[string]any{"source_id": "s", "target_id": string(rune('a' + i))}
	}
	if err := w.RetractEdgesByPairs(context.Background(), pairSpec(), five); err != nil {
		t.Fatal(err)
	}
	if len(exec.calls) != 3 {
		t.Fatalf("5 rows at batch size 2 = %d statements, want 3", len(exec.calls))
	}
}

func TestRetractEdgesByPairsFailsClosed(t *testing.T) {
	t.Parallel()
	rows := []map[string]any{{"source_id": "a", "target_id": "b"}}
	cases := map[string]func(*EdgePairRetractSpec, *[]map[string]any){
		"no evidence source": func(s *EdgePairRetractSpec, _ *[]map[string]any) { s.EvidenceSource = " " },
		"unregistered label": func(s *EdgePairRetractSpec, _ *[]map[string]any) { s.SourceLabel = "Nope" },
		"bad edge type":      func(s *EdgePairRetractSpec, _ *[]map[string]any) { s.EdgeType = "NOT_A_TYPE" },
		"bad identity key":   func(s *EdgePairRetractSpec, _ *[]map[string]any) { s.TargetIdentityKeys = []string{"nope"} },
		"missing row key": func(_ *EdgePairRetractSpec, r *[]map[string]any) {
			*r = []map[string]any{{"source_id": "a"}}
		},
		"blank row value": func(_ *EdgePairRetractSpec, r *[]map[string]any) {
			*r = []map[string]any{{"source_id": "a", "target_id": "  "}}
		},
		"adopt without rule pack": func(s *EdgePairRetractSpec, _ *[]map[string]any) {
			s.AdoptLegacyUnpackedOwner, s.RulePack = true, ""
		},
	}
	for name, mutate := range cases {
		spec, in := pairSpec(), rows
		mutate(&spec, &in)
		exec := &recordingExecutor{}
		if err := NewGenericEdgeWriter(exec, 0).RetractEdgesByPairs(context.Background(), spec, in); err == nil {
			t.Errorf("%s: accepted", name)
		} else if len(exec.calls) != 0 {
			t.Errorf("%s: executed statements before failing", name)
		}
	}
	if err := (&GenericEdgeWriter{}).RetractEdgesByPairs(context.Background(), pairSpec(), rows); err == nil {
		t.Error("nil executor accepted")
	}
}

func TestRetractEdgesByPairsWrapsExecutorError(t *testing.T) {
	t.Parallel()
	boom := errors.New("boom")
	exec := &recordingExecutor{err: boom}
	err := NewGenericEdgeWriter(exec, 0).RetractEdgesByPairs(context.Background(), pairSpec(),
		[]map[string]any{{"source_id": "a", "target_id": "b"}})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
}
