// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestGenericEdgeWriterMatchMatchMergeAndProvenance(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericEdgeWriter(exec, 500)
	spec := EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "ExternalPrincipal",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		SourceRowKeys:      []string{"bucket_uid"},
		TargetRowKeys:      []string{"principal_uid"},
		EdgeType:           string(edgetype.GrantsAccessTo),
		Properties:         []string{"actions", "resolution_mode", "optional_note"},
		PropertyDefaults:   map[string]any{"resolution_mode": "exact"},
		Phase:              "s3_external_grant",
	}

	rows := []map[string]any{
		{
			"bucket_uid":    "bucket-1",
			"principal_uid": "principal-1",
			"actions":       []string{"s3:GetObject"},
			"attributes":    map[string]any{"raw": "stripped"},
			"optional_note": map[string]string{"nested": "stripped"},
		},
	}
	prov := Provenance{
		ScopeID:         "aws:123:us-east-1:s3",
		GenerationID:    "gen-1",
		EvidenceSource:  "reducer/s3-external-grant",
		TruthLevel:      TruthLevelDerived,
		SourceFactID:    "fact-s3-1",
		RulePack:        "aws-s3-external-grant",
		RulePackVersion: "1.0.0",
	}

	if err := writer.WriteEdges(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteEdges() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("groupCalls = %d, executeCalls = %d, want 1 atomic group with 1 statement", len(exec.groupCalls), len(exec.executeCalls))
	}

	stmt := exec.groupCalls[0][0]
	if stmt.Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalUpsert)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (source:CloudResource {uid: row.bucket_uid})",
		"MATCH (target:ExternalPrincipal {uid: row.principal_uid})",
		"MERGE (source)-[rel:GRANTS_ACCESS_TO]->(target)",
		"rel.actions = row.actions",
		"rel.resolution_mode = row.resolution_mode",
		"rel.optional_note = row.optional_note",
		"rel.scope_id = $scope_id",
		"rel.generation_id = $generation_id",
		"rel.evidence_source = $evidence_source",
		"rel.truth_level = $truth_level",
		"rel.source_fact_id = $source_fact_id",
		"rel.rule_pack = $rule_pack",
		"rel.rule_pack_version = $rule_pack_version",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("edge upsert cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if strings.Contains(stmt.Cypher, "MERGE (source:") || strings.Contains(stmt.Cypher, "MERGE (target:") {
		t.Fatalf("edge writer must never fabricate endpoints via node MERGE:\n%s", stmt.Cypher)
	}

	paramRows := stmt.Parameters["rows"].([]map[string]any)
	got := paramRows[0]
	if _, hasAttr := got["attributes"]; hasAttr {
		t.Fatal("attributes leaked into edge row parameters")
	}
	if _, intact := rows[0]["attributes"]; !intact {
		t.Fatal("WriteEdges mutated caller input row by removing attributes")
	}
	if val, ok := got["optional_note"]; !ok || val != nil {
		t.Fatalf("nested map optional_note = (%#v, %v), want (nil, true)", val, ok)
	}
	if got["resolution_mode"] != "exact" {
		t.Fatalf("defaulted resolution_mode = %#v, want exact", got["resolution_mode"])
	}
	if stmt.Parameters[PropTruthLevel] != "derived" ||
		stmt.Parameters[PropScopeID] != "aws:123:us-east-1:s3" ||
		stmt.Parameters[PropGenerationID] != "gen-1" ||
		stmt.Parameters[PropEvidenceSource] != "reducer/s3-external-grant" ||
		stmt.Parameters[PropSourceFactID] != "fact-s3-1" ||
		stmt.Parameters[PropRulePack] != "aws-s3-external-grant" ||
		stmt.Parameters[PropRulePackVersion] != "1.0.0" {
		t.Fatalf("statement provenance mismatch: %+v", stmt.Parameters)
	}
}

func TestGenericEdgeWriterPerRowProvenanceOverridesAndExplicitNil(t *testing.T) {
	t.Parallel()

	spec := EdgeWriteSpec{
		SourceLabel:        "CloudResource",
		TargetLabel:        "CloudResource",
		SourceIdentityKeys: []string{"uid"},
		TargetIdentityKeys: []string{"uid"},
		EdgeType:           string(edgetype.CanAssume),
	}

	t.Run("batch constant explicit nil optional provenance", func(t *testing.T) {
		t.Parallel()
		exec := &recordingGroupExecutor{}
		w := NewGenericEdgeWriter(exec, 500)
		err := w.WriteEdges(
			context.Background(),
			spec,
			[]map[string]any{{"source_uid": "s1", "target_uid": "t1"}},
			Provenance{ScopeID: "scope-1", EvidenceSource: "reducer/iam", TruthLevel: TruthLevelExact},
		)
		if err != nil {
			t.Fatalf("WriteEdges() error = %v", err)
		}
		stmt := exec.groupCalls[0][0]
		for _, optKey := range []string{PropGenerationID, PropSourceFactID, PropRulePack, PropRulePackVersion} {
			if val, present := stmt.Parameters[optKey]; !present || val != nil {
				t.Errorf("stmt.Parameters[%q] = (%#v, present=%v), want explicit (nil, true)", optKey, val, present)
			}
		}
	})

	t.Run("per-row optional provenance override backfills earlier rows", func(t *testing.T) {
		t.Parallel()
		exec := &recordingGroupExecutor{}
		w := NewGenericEdgeWriter(exec, 500)
		rows := []map[string]any{
			{"source_uid": "s0", "target_uid": "t0"},
			{
				"source_uid":        "s1",
				"target_uid":        "t1",
				"generation_id":     " row-gen-1 ",
				"source_fact_id":    "row-fact-1",
				"rule_pack":         "row-pack",
				"rule_pack_version": "2.0.0",
			},
			{"source_uid": "s2", "target_uid": "t2", "source_fact_id": "   "},
		}
		err := w.WriteEdges(
			context.Background(),
			spec,
			rows,
			Provenance{
				ScopeID:        "scope-1",
				EvidenceSource: "reducer/iam",
				TruthLevel:     TruthLevelDerived,
				RulePack:       "default-pack",
			},
		)
		if err != nil {
			t.Fatalf("WriteEdges() error = %v", err)
		}
		stmt := exec.groupCalls[0][0]
		for _, want := range []string{
			"rel.scope_id = $scope_id",
			"rel.evidence_source = $evidence_source",
			"rel.truth_level = $truth_level",
			"rel.generation_id = row.generation_id",
			"rel.source_fact_id = row.source_fact_id",
			"rel.rule_pack = row.rule_pack",
			"rel.rule_pack_version = row.rule_pack_version",
		} {
			if !strings.Contains(stmt.Cypher, want) {
				t.Fatalf("row-prov cypher missing %q:\n%s", want, stmt.Cypher)
			}
		}
		if stmt.Parameters[PropScopeID] != "scope-1" ||
			stmt.Parameters[PropEvidenceSource] != "reducer/iam" ||
			stmt.Parameters[PropTruthLevel] != string(TruthLevelDerived) {
			t.Fatalf("invariant statement provenance mismatch: %+v", stmt.Parameters)
		}
		gotRows := stmt.Parameters["rows"].([]map[string]any)
		if len(gotRows) != 3 {
			t.Fatalf("len(rows) = %d, want 3", len(gotRows))
		}
		// Row 0 backfilled with batch defaults + explicit nil.
		if gotRows[0][PropRulePack] != "default-pack" {
			t.Errorf("row[0].rule_pack = %#v, want default-pack", gotRows[0][PropRulePack])
		}
		for _, nilKey := range []string{PropGenerationID, PropSourceFactID, PropRulePackVersion} {
			if val, present := gotRows[0][nilKey]; !present || val != nil {
				t.Errorf("row[0][%q] = (%#v, present=%v), want explicit (nil, true)", nilKey, val, present)
			}
		}
		// Row 1 carries trimmed per-row overrides.
		if gotRows[1][PropGenerationID] != "row-gen-1" ||
			gotRows[1][PropSourceFactID] != "row-fact-1" ||
			gotRows[1][PropRulePack] != "row-pack" ||
			gotRows[1][PropRulePackVersion] != "2.0.0" {
			t.Errorf("row[1] overrides mismatch: %+v", gotRows[1])
		}
		// Row 2 blank override falls back to explicit nil / batch default.
		if gotRows[2][PropRulePack] != "default-pack" {
			t.Errorf("row[2].rule_pack = %#v, want default-pack", gotRows[2][PropRulePack])
		}
		if val, present := gotRows[2][PropSourceFactID]; !present || val != nil {
			t.Errorf("row[2].source_fact_id = (%#v, present=%v), want explicit (nil, true)", val, present)
		}
		// Caller input not mutated.
		if rows[1]["generation_id"] != " row-gen-1 " {
			t.Fatalf("caller row[1][generation_id] was mutated to %#v", rows[1]["generation_id"])
		}
	})

	t.Run("unicode whitespace and non-ASCII identity values", func(t *testing.T) {
		t.Parallel()
		exec := &recordingExecutor{}
		w := NewGenericEdgeWriter(exec, 500)
		prov := Provenance{ScopeID: "s1", EvidenceSource: "reducer/iam", TruthLevel: TruthLevelExact}
		if err := w.WriteEdges(context.Background(), spec, []map[string]any{{"source_uid": "\u00a0", "target_uid": "t1"}}, prov); err == nil {
			t.Fatal("WriteEdges(NBSP source_uid) = nil, want blank error")
		}
		if err := w.WriteEdges(context.Background(), spec, []map[string]any{{"source_uid": "α-1", "target_uid": "β-2"}}, prov); err != nil {
			t.Fatalf("WriteEdges(non-ASCII valid ids) error = %v", err)
		}
	})
}

func TestGenericEdgeWriterValidationFailsClosed(t *testing.T) {
	t.Parallel()

	prov := Provenance{ScopeID: "scope-1", EvidenceSource: "reducer/test", TruthLevel: TruthLevelExact}
	validRow := []map[string]any{{"source_uid": "s1", "target_uid": "t1"}}

	cases := []struct {
		name     string
		executor sourcecypher.Executor
		spec     EdgeWriteSpec
		rows     []map[string]any
		prov     Provenance
	}{
		{
			name:     "nil executor",
			executor: nil,
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     validRow,
			prov:     prov,
		},
		{
			name:     "unregistered edge type",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: "AWS_unregistered_edge"},
			rows:     validRow,
			prov:     prov,
		},
		{
			name:     "unregistered source label",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "FakeLabel", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     validRow,
			prov:     prov,
		},
		{
			name:     "unregistered target label",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "FakeLabel", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     validRow,
			prov:     prov,
		},
		{
			name:     "mismatched source row keys",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, SourceRowKeys: []string{"a", "b"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     validRow,
			prov:     prov,
		},
		{
			name:     "missing scope_id on edge write",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     validRow,
			prov:     Provenance{EvidenceSource: "reducer/test", TruthLevel: TruthLevelExact},
		},
		{
			name:     "missing source identity value in row",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     []map[string]any{{"target_uid": "t1"}},
			prov:     prov,
		},
		{
			name:     "missing target identity value in row",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "CloudResource", TargetLabel: "CloudResource", SourceIdentityKeys: []string{"uid"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.UsesProfile)},
			rows:     []map[string]any{{"source_uid": "s1"}},
			prov:     prov,
		},
		{
			name:     "partial composite source identity key rejected (Function name only)",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "Function", TargetLabel: "Function", SourceIdentityKeys: []string{"name"}, TargetIdentityKeys: []string{"uid"}, EdgeType: string(edgetype.Calls)},
			rows:     []map[string]any{{"source_name": "fn", "target_uid": "u2"}},
			prov:     prov,
		},
		{
			name:     "cross-group target identity keys rejected (Repository id and path)",
			executor: &recordingExecutor{},
			spec:     EdgeWriteSpec{SourceLabel: "Repository", TargetLabel: "Repository", SourceIdentityKeys: []string{"id"}, TargetIdentityKeys: []string{"id", "path"}, EdgeType: string(edgetype.DependsOn)},
			rows:     []map[string]any{{"source_id": "r1", "target_id": "r2", "target_path": "/r2"}},
			prov:     prov,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := NewGenericEdgeWriter(tc.executor, 100)
			if err := w.WriteEdges(context.Background(), tc.spec, tc.rows, tc.prov); err == nil {
				t.Fatalf("WriteEdges(%s) = nil, want error", tc.name)
			}
			if rec, ok := tc.executor.(*recordingExecutor); ok && len(rec.calls) != 0 {
				t.Fatalf("WriteEdges(%s) executed %d calls on failure, want 0", tc.name, len(rec.calls))
			}
		})
	}
}

func TestGenericEdgeWriterRetractScopeFencedAndSequential(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericEdgeWriter(exec, 2)

	spec := EdgeRetractSpec{
		SourceLabel:       "CloudResource",
		TargetLabel:       "CloudResource",
		EdgeTypes:         []string{string(edgetype.LogsTo), string(edgetype.UsesProfile), string(edgetype.LogsTo)},
		SourceIdentityKey: "uid",
		ScopeIDs:          []string{"scope-1", "scope-2"},
		EvidenceSource:    "reducer/s3-logging",
		RulePack:          "aws-s3-logging",
		GenerationID:      "gen-2",
	}

	if err := writer.RetractEdges(context.Background(), spec); err != nil {
		t.Fatalf("RetractEdges() error = %v", err)
	}
	if len(exec.groupCalls) != 0 || len(exec.executeCalls) != 1 {
		t.Fatalf("RetractEdges execute=%d group=%d, want 1/0", len(exec.executeCalls), len(exec.groupCalls))
	}
	stmt := exec.executeCalls[0]
	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
	}
	for _, want := range []string{
		"MATCH (source:CloudResource)-[rel:LOGS_TO|USES_PROFILE]->(:CloudResource)",
		"WHERE rel.scope_id IN $scope_ids",
		"AND rel.evidence_source = $evidence_source",
		"coalesce(rel.rule_pack, $rule_pack) = $rule_pack",
		"DELETE rel",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}
	if strings.Contains(stmt.Cypher, "DETACH DELETE") {
		t.Fatalf("edge retract must never DETACH DELETE nodes:\n%s", stmt.Cypher)
	}

	// Anchored retract by source IDs batches cleanly and runs sequentially.
	exec2 := &recordingGroupExecutor{}
	writer2 := NewGenericEdgeWriter(exec2, 2)
	spec2 := EdgeRetractSpec{
		SourceLabel:       "CloudResource",
		EdgeTypes:         []string{string(edgetype.LogsTo)},
		SourceIdentityKey: "uid",
		ScopeIDs:          []string{"scope-1"},
		EvidenceSource:    "reducer/s3-logging",
	}
	if err := writer2.RetractEdgesBySourceIDs(context.Background(), spec2, []string{"s1", "s2", "s3"}); err != nil {
		t.Fatalf("RetractEdgesBySourceIDs() error = %v", err)
	}
	if len(exec2.groupCalls) != 0 || len(exec2.executeCalls) != 2 {
		t.Fatalf("RetractEdgesBySourceIDs execute=%d group=%d, want 2/0", len(exec2.executeCalls), len(exec2.groupCalls))
	}
	for _, want := range []string{
		"MATCH (source:CloudResource)-[rel:LOGS_TO]->()",
		"WHERE source.uid IN $source_ids",
		"AND rel.scope_id IN $scope_ids",
		"AND rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(exec2.executeCalls[0].Cypher, want) {
			t.Fatalf("anchored retract cypher missing %q:\n%s", want, exec2.executeCalls[0].Cypher)
		}
	}

	// Fail closed on unregistered edge type, missing evidence_source, or partial identity key on anchored retract.
	if err := writer2.RetractEdges(context.Background(), EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{"UNREGISTERED_TYPE"}, ScopeIDs: []string{"s1"}, EvidenceSource: "reducer/x",
	}); err == nil {
		t.Fatal("RetractEdges(unregistered) = nil, want error")
	}
	if err := writer2.RetractEdges(context.Background(), EdgeRetractSpec{
		SourceLabel: "CloudResource", TargetLabel: "CloudResource",
		EdgeTypes: []string{string(edgetype.LogsTo)}, ScopeIDs: []string{"s1"},
	}); err == nil {
		t.Fatal("RetractEdges(missing evidence_source) = nil, want error")
	}
	if err := writer2.RetractEdgesBySourceIDs(context.Background(), EdgeRetractSpec{
		SourceLabel: "Function", EdgeTypes: []string{string(edgetype.Calls)},
		SourceIdentityKey: "name", ScopeIDs: []string{"s1"}, EvidenceSource: "reducer/x",
	}, []string{"fn"}); err == nil {
		t.Fatal("RetractEdgesBySourceIDs(Function{name}) = nil, want uniqueness-group error")
	}
}

func TestGenericEdgeWriterAcceptsCompleteIdentityKeyGroups(t *testing.T) {
	t.Parallel()

	prov := Provenance{ScopeID: "scope-1", EvidenceSource: "reducer/test", TruthLevel: TruthLevelExact}
	cases := []struct {
		name string
		spec EdgeWriteSpec
		row  map[string]any
	}{
		{
			name: "Function uid to Function composite key",
			spec: EdgeWriteSpec{
				SourceLabel:        "Function",
				TargetLabel:        "Function",
				SourceIdentityKeys: []string{"uid"},
				TargetIdentityKeys: []string{"name", "path", "line_number"},
				EdgeType:           string(edgetype.Calls),
			},
			row: map[string]any{
				"source_uid":         "fn-1",
				"target_name":        "helper",
				"target_path":        "a.go",
				"target_line_number": 10,
			},
		},
		{
			name: "Repository id to Repository path",
			spec: EdgeWriteSpec{
				SourceLabel:        "Repository",
				TargetLabel:        "Repository",
				SourceIdentityKeys: []string{"id"},
				TargetIdentityKeys: []string{"path"},
				EdgeType:           string(edgetype.DependsOn),
			},
			row: map[string]any{
				"source_id":   "repo-1",
				"target_path": "/repos/lib",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			w := NewGenericEdgeWriter(exec, 100)
			if err := w.WriteEdges(context.Background(), tc.spec, []map[string]any{tc.row}, prov); err != nil {
				t.Fatalf("WriteEdges(%s) error = %v", tc.name, err)
			}
			if len(exec.calls) != 1 {
				t.Fatalf("len(calls) = %d, want 1", len(exec.calls))
			}
		})
	}
}

func TestValidateRowToken(t *testing.T) {
	t.Parallel()

	vocab := map[string]struct{}{string(edgetype.CanAssume): {}}
	got, err := ValidateRowToken(map[string]any{"relationship_type": "CAN_ASSUME"}, "relationship_type", vocab, "edge type")
	if err != nil || got != "CAN_ASSUME" {
		t.Fatalf("ValidateRowToken(valid) = (%q, %v), want (CAN_ASSUME, nil)", got, err)
	}
	if _, err := ValidateRowToken(map[string]any{"relationship_type": "UNKNOWN"}, "relationship_type", vocab, "edge type"); err == nil {
		t.Fatal("ValidateRowToken(out of vocab) = nil, want error")
	}
	if _, err := ValidateRowToken(map[string]any{"relationship_type": "BAD TOKEN"}, "relationship_type", vocab, "edge type"); err == nil {
		t.Fatal("ValidateRowToken(unsafe chars) = nil, want error")
	}
}

func TestGenericEdgeWriterRowProvFastPathGuards(t *testing.T) {
	t.Parallel()

	prov := Provenance{
		ScopeID:        "scope-1",
		GenerationID:   "gen-batch",
		EvidenceSource: "reducer/test",
		TruthLevel:     TruthLevelExact,
		RulePack:       "pack-batch",
	}

	cases := []struct {
		name string
		spec EdgeWriteSpec
		row  map[string]any
	}{
		{
			name: "property name overlaps source endpoint key",
			spec: EdgeWriteSpec{
				SourceLabel:        "CloudResource",
				TargetLabel:        "CloudResource",
				SourceIdentityKeys: []string{"uid"},
				TargetIdentityKeys: []string{"uid"},
				EdgeType:           string(edgetype.UsesProfile),
				Properties:         []string{"source_uid"},
			},
			row: map[string]any{
				"source_uid": "src-1",
				"target_uid": "dst-1",
				"rule_pack":  "override",
			},
		},
		{
			name: "source and target share row key",
			spec: EdgeWriteSpec{
				SourceLabel:        "CloudResource",
				TargetLabel:        "CloudResource",
				SourceIdentityKeys: []string{"uid"},
				TargetIdentityKeys: []string{"uid"},
				SourceRowKeys:      []string{"k"},
				TargetRowKeys:      []string{"k"},
				EdgeType:           string(edgetype.UsesProfile),
			},
			row: map[string]any{
				"k":         "same-1",
				"rule_pack": "override",
			},
		},
		{
			name: "endpoint row key named after optional provenance field",
			spec: EdgeWriteSpec{
				SourceLabel:        "CloudResource",
				TargetLabel:        "CloudResource",
				SourceIdentityKeys: []string{"uid"},
				TargetIdentityKeys: []string{"uid"},
				SourceRowKeys:      []string{"rule_pack"},
				EdgeType:           string(edgetype.UsesProfile),
			},
			row: map[string]any{
				"rule_pack":  "override",
				"target_uid": "dst-1",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			exec := &recordingExecutor{}
			w := NewGenericEdgeWriter(exec, 100)
			if err := w.WriteEdges(context.Background(), tc.spec, []map[string]any{tc.row}, prov); err != nil {
				t.Fatalf("WriteEdges(%s) error = %v", tc.name, err)
			}
			if len(exec.calls) != 1 {
				t.Fatalf("len(calls) = %d, want 1", len(exec.calls))
			}
			cypher := exec.calls[0].Cypher
			if !strings.Contains(cypher, "rel.rule_pack = row.rule_pack") {
				t.Fatalf("Cypher = %s, want per-row provenance promotion with rel.rule_pack = row.rule_pack", cypher)
			}
			rows := exec.calls[0].Parameters["rows"].([]map[string]any)
			if got := rows[0]["rule_pack"]; got != "override" {
				t.Fatalf("rows[0][rule_pack] = %v, want override", got)
			}
		})
	}

	t.Run("batch generation_id wins without promoting to per-row provenance", func(t *testing.T) {
		t.Parallel()
		exec := &recordingExecutor{}
		w := NewGenericEdgeWriter(exec, 100)
		spec := EdgeWriteSpec{
			SourceLabel:        "CloudResource",
			TargetLabel:        "CloudResource",
			SourceIdentityKeys: []string{"uid"},
			TargetIdentityKeys: []string{"uid"},
			EdgeType:           string(edgetype.UsesProfile),
		}
		err := w.WriteEdges(context.Background(), spec, []map[string]any{{
			"source_uid":    "src-1",
			"target_uid":    "dst-1",
			"generation_id": "gen-row-ignored",
		}}, prov)
		if err != nil {
			t.Fatalf("WriteEdges() error = %v", err)
		}
		if len(exec.calls) != 1 {
			t.Fatalf("len(calls) = %d, want 1", len(exec.calls))
		}
		if !strings.Contains(exec.calls[0].Cypher, "rel.generation_id = $generation_id") {
			t.Fatalf("Cypher = %s, want batch provenance mode rel.generation_id = $generation_id", exec.calls[0].Cypher)
		}
		if got := exec.calls[0].Parameters["generation_id"]; got != "gen-batch" {
			t.Fatalf("Parameters[generation_id] = %v, want gen-batch", got)
		}
	})
}
