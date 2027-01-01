// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

func TestGenericNodeWriterUpsertStampsProvenanceAndStripsMaps(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	spec := NodeWriteSpec{
		Label:                   "CloudResource",
		IdentityKeys:            []string{"uid"},
		Properties:              []string{"arn", "name", "region", "tags"},
		PropertyDefaults:        map[string]any{"region": ""},
		AliasIDToIdentityKey:    true,
		PreserveExistingScopeID: true,
		Phase:                   "test_cloud_resource",
	}

	inputRow := map[string]any{
		"uid":        "aws:123:us-east-1:aws_s3_bucket:b1",
		"arn":        "arn:aws:s3:::b1",
		"name":       "b1",
		"tags":       map[string]string{"env": "prod"}, // nested map must be stripped -> explicit nil
		"attributes": map[string]any{"nested": true},   // attributes must be stripped
		"extra":      "ignored",
	}
	prov := Provenance{
		ScopeID:         "scope-1",
		GenerationID:    "gen-1",
		EvidenceSource:  "reducer/test-pack",
		TruthLevel:      TruthLevelDerived,
		SourceFactID:    "fact-1",
		RulePack:        "aws-s3-posture",
		RulePackVersion: "1.0.0",
	}

	if err := writer.WriteNodes(context.Background(), spec, []map[string]any{inputRow}, prov); err != nil {
		t.Fatalf("WriteNodes() error = %v", err)
	}

	// Caller row must not be mutated.
	if _, ok := inputRow["attributes"]; !ok {
		t.Fatal("WriteNodes mutated caller inputRow by removing attributes")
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
		"MERGE (n:CloudResource {uid: row.uid})",
		"n.id = row.uid",
		"n.arn = row.arn",
		"n.name = row.name",
		"n.region = row.region",
		"n.tags = row.tags",
		"n.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN n.scope_id ELSE row.scope_id END",
		"n.generation_id = row.generation_id",
		"n.evidence_source = row.evidence_source",
		"n.truth_level = row.truth_level",
		"n.source_fact_id = row.source_fact_id",
		"n.rule_pack = row.rule_pack",
		"n.rule_pack_version = row.rule_pack_version",
		search.Clause("n"),
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}

	rows := stmt.Parameters["rows"].([]map[string]any)
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	got := rows[0]
	if _, hasAttr := got["attributes"]; hasAttr {
		t.Fatal("attributes key leaked into Neo4j row parameters")
	}
	if _, hasExtra := got["extra"]; hasExtra {
		t.Fatal("undeclared key leaked into Neo4j row parameters")
	}
	if got["region"] != "" {
		t.Fatalf("defaulted region = %#v, want empty string", got["region"])
	}
	if val, present := got["tags"]; !present || val != nil {
		t.Fatalf("nested map tags = (%#v, present=%v), want (nil, true)", val, present)
	}
	if got[PropTruthLevel] != "derived" || got[PropRulePack] != "aws-s3-posture" || got[PropRulePackVersion] != "1.0.0" {
		t.Fatalf("provenance mismatch: %+v", got)
	}
	if got[PropSourceFactID] != "fact-1" || got[PropScopeID] != "scope-1" || got[PropGenerationID] != "gen-1" {
		t.Fatalf("scope/gen/fact mismatch: %+v", got)
	}
}

func TestGenericNodeWriterExplicitNilOptionalFieldsAndSearchOff(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 2, search.Off)
	spec := NodeWriteSpec{
		Label:        "CloudResource",
		IdentityKeys: []string{"uid"},
		Properties:   []string{"name", "optional_note"},
	}
	rows := []map[string]any{
		{"uid": "u1", "name": "a"},
		{"uid": "u2", "name": "b", "source_fact_id": "row-fact-2"},
		{"uid": "u3", "name": "c", "optional_note": "present"},
	}
	prov := Provenance{
		EvidenceSource: "reducer/test",
		TruthLevel:     TruthLevelExact,
	}

	if err := writer.WriteNodes(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteNodes() error = %v", err)
	}
	if len(exec.calls) != 2 {
		t.Fatalf("len(calls) = %d, want 2 batches (batchSize=2 for 3 rows)", len(exec.calls))
	}
	if strings.Contains(exec.calls[0].Cypher, "infra_search_key") {
		t.Fatalf("search.Off must not append infra search key clause:\n%s", exec.calls[0].Cypher)
	}

	batch0 := exec.calls[0].Parameters["rows"].([]map[string]any)
	for _, key := range []string{"optional_note", PropScopeID, PropGenerationID, PropSourceFactID, PropRulePack, PropRulePackVersion} {
		val, present := batch0[0][key]
		if !present || val != nil {
			t.Errorf("row[0][%q] = (%#v, present=%v), want explicit (nil, true)", key, val, present)
		}
	}
	if batch0[1][PropSourceFactID] != "row-fact-2" {
		t.Errorf("row[1][source_fact_id] = %#v, want row-fact-2", batch0[1][PropSourceFactID])
	}
}

func TestGenericNodeWriterCompositeIdentityKeysAndNonUIDLabels(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGenericNodeWriter(exec, 500)

	// Non-UID composite-keyed label: Parameter
	spec := NodeWriteSpec{
		Label:        "Parameter",
		IdentityKeys: []string{"name", "path", "function_line_number"},
		Properties:   []string{"type_name"},
	}
	rows := []map[string]any{
		{"name": "ctx", "path": "a/b.go", "function_line_number": 10, "type_name": "context.Context"},
	}
	prov := Provenance{
		ScopeID:        "scope-repo",
		GenerationID:   "gen-1",
		EvidenceSource: "reducer/parser",
		TruthLevel:     TruthLevelExact,
	}
	if err := writer.WriteNodes(context.Background(), spec, rows, prov); err != nil {
		t.Fatalf("WriteNodes(Parameter) error = %v", err)
	}
	if !strings.Contains(exec.calls[0].Cypher, "MERGE (n:Parameter {name: row.name, path: row.path, function_line_number: row.function_line_number})") {
		t.Fatalf("unexpected composite MERGE cypher:\n%s", exec.calls[0].Cypher)
	}
	// Parameter is not an infra search label, so search.On leaves it clean.
	if strings.Contains(exec.calls[0].Cypher, "infra_search_key") {
		t.Fatalf("non-infra label Parameter should not carry infra_search_key:\n%s", exec.calls[0].Cypher)
	}

	// Complete uniqueness groups on multi-group labels are accepted (including
	// order-insensitive composite keys): Function{uid}, Function{name, path, line_number},
	// Function{line_number, name, path}, Repository{id}, and Repository{path}.
	acceptCases := []struct {
		name string
		spec NodeWriteSpec
		row  map[string]any
	}{
		{
			name: "Function uid",
			spec: NodeWriteSpec{Label: "Function", IdentityKeys: []string{"uid"}},
			row:  map[string]any{"uid": "fn-1"},
		},
		{
			name: "Function composite key",
			spec: NodeWriteSpec{Label: "Function", IdentityKeys: []string{"name", "path", "line_number"}},
			row:  map[string]any{"name": "run", "path": "a/b.go", "line_number": 42},
		},
		{
			name: "Function composite key reordered",
			spec: NodeWriteSpec{Label: "Function", IdentityKeys: []string{"line_number", "name", "path"}},
			row:  map[string]any{"name": "run", "path": "a/b.go", "line_number": 42},
		},
		{
			name: "Repository id",
			spec: NodeWriteSpec{Label: "Repository", IdentityKeys: []string{"id"}},
			row:  map[string]any{"id": "repo-1"},
		},
		{
			name: "Repository path",
			spec: NodeWriteSpec{Label: "Repository", IdentityKeys: []string{"path"}},
			row:  map[string]any{"path": "/repos/eshu"},
		},
	}
	for _, tc := range acceptCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			e := &recordingExecutor{}
			w := NewGenericNodeWriter(e, 100)
			if err := w.WriteNodes(context.Background(), tc.spec, []map[string]any{tc.row}, prov); err != nil {
				t.Fatalf("WriteNodes(%s) error = %v", tc.name, err)
			}
			if len(e.calls) != 1 {
				t.Fatalf("WriteNodes(%s) calls = %d, want 1", tc.name, len(e.calls))
			}
		})
	}
}

func TestGenericNodeWriterValidationFailsClosed(t *testing.T) {
	t.Parallel()

	validProv := Provenance{EvidenceSource: "reducer/test", TruthLevel: TruthLevelHeuristic}
	validRows := []map[string]any{{"uid": "u1"}}

	cases := []struct {
		name     string
		executor sourcecypher.Executor
		spec     NodeWriteSpec
		rows     []map[string]any
		prov     Provenance
	}{
		{
			name:     "nil executor",
			executor: nil,
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "unregistered label",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "NotARegisteredLabel", IdentityKeys: []string{"uid"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "injection label",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource`) DETACH DELETE n //", IdentityKeys: []string{"uid"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "unregistered identity key for label",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"id"}},
			rows:     []map[string]any{{"id": "1"}},
			prov:     validProv,
		},
		{
			name:     "empty identity keys",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource"},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "duplicate identity keys",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid", "uid"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "partial composite identity key subset rejected (Function name only)",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "Function", IdentityKeys: []string{"name"}},
			rows:     []map[string]any{{"name": "fn"}},
			prov:     validProv,
		},
		{
			name:     "cross-group identity keys rejected (Repository id and path)",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "Repository", IdentityKeys: []string{"id", "path"}},
			rows:     []map[string]any{{"id": "repo-1", "path": "/repo"}},
			prov:     validProv,
		},
		{
			name:     "invalid property name",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"bad-prop"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "reserved attributes property",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"attributes"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "property duplicates identity key",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"uid"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "property duplicates provenance key",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"truth_level"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "duplicate property",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"name", "name"}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "undeclared property default",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, PropertyDefaults: map[string]any{"ghost": ""}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "nested map default value",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"meta"}, PropertyDefaults: map[string]any{"meta": map[string]any{"a": 1}}},
			rows:     validRows,
			prov:     validProv,
		},
		{
			name:     "missing evidence source",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
			rows:     validRows,
			prov:     Provenance{TruthLevel: TruthLevelExact},
		},
		{
			name:     "invalid truth level",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
			rows:     validRows,
			prov:     Provenance{EvidenceSource: "reducer/test", TruthLevel: "guessed"},
		},
		{
			name:     "missing row identity value",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
			rows:     []map[string]any{{"name": "no-uid"}},
			prov:     validProv,
		},
		{
			name:     "blank row identity value",
			executor: &recordingExecutor{},
			spec:     NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
			rows:     []map[string]any{{"uid": "   "}},
			prov:     validProv,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := NewGenericNodeWriter(tc.executor, 100)
			if err := w.WriteNodes(context.Background(), tc.spec, tc.rows, tc.prov); err == nil {
				t.Fatalf("WriteNodes(%s) = nil, want error", tc.name)
			}
			if rec, ok := tc.executor.(*recordingExecutor); ok && len(rec.calls) != 0 {
				t.Fatalf("WriteNodes(%s) executed %d calls on validation failure, want 0", tc.name, len(rec.calls))
			}
		})
	}
}

func TestGenericNodeWriterInvalidDialectPanics(t *testing.T) {
	t.Parallel()

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("NewGenericNodeWriterWithDialect(0) did not panic, want panic")
		}
	}()
	_ = NewGenericNodeWriterWithDialect(&recordingExecutor{}, 100, 0)
}

func TestGenericNodeWriterRetractUsesSequentialExecuteAndScopeFencing(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriter(exec, 2)

	// Identity-keyed retract with scope + evidence + rule_pack fencing.
	spec := NodeRetractSpec{
		Label:          "ExternalPrincipal",
		IdentityKeys:   []string{"uid"},
		ScopeIDs:       []string{"scope-1"},
		EvidenceSource: "reducer/s3-grant",
		RulePack:       "aws-s3-external-grant",
	}
	ids := []map[string]any{{"uid": "p1"}, {"uid": "p2"}, {"uid": "p3"}}
	if err := writer.RetractNodes(context.Background(), spec, ids); err != nil {
		t.Fatalf("RetractNodes() error = %v", err)
	}
	if len(exec.groupCalls) != 0 {
		t.Fatalf("ExecuteGroup calls = %d, want 0 (retracts must use sequential Execute)", len(exec.groupCalls))
	}
	if len(exec.executeCalls) != 2 {
		t.Fatalf("Execute calls = %d, want 2 batches", len(exec.executeCalls))
	}
	stmt := exec.executeCalls[0]
	if stmt.Operation != sourcecypher.OperationCanonicalRetract {
		t.Fatalf("Operation = %q, want %q", stmt.Operation, sourcecypher.OperationCanonicalRetract)
	}
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (n:ExternalPrincipal {uid: row.uid})",
		"n.scope_id IN $scope_ids",
		"n.evidence_source = $evidence_source",
		"coalesce(n.rule_pack, $rule_pack) = $rule_pack",
		"DETACH DELETE n",
	} {
		if !strings.Contains(stmt.Cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, stmt.Cypher)
		}
	}

	// Scope-fenced node retract.
	exec2 := &recordingGroupExecutor{}
	writer2 := NewGenericNodeWriter(exec2, 500)
	if err := writer2.RetractNodesByScope(context.Background(), spec); err != nil {
		t.Fatalf("RetractNodesByScope() error = %v", err)
	}
	if len(exec2.groupCalls) != 0 || len(exec2.executeCalls) != 1 {
		t.Fatalf("scope retract execute=%d group=%d, want 1/0", len(exec2.executeCalls), len(exec2.groupCalls))
	}
	for _, want := range []string{
		"MATCH (n:ExternalPrincipal)",
		"WHERE n.scope_id IN $scope_ids",
		"AND n.evidence_source = $evidence_source",
		"coalesce(n.rule_pack, $rule_pack) = $rule_pack",
		"DETACH DELETE n",
	} {
		if !strings.Contains(exec2.executeCalls[0].Cypher, want) {
			t.Fatalf("scope retract cypher missing %q:\n%s", want, exec2.executeCalls[0].Cypher)
		}
	}

	// Scope retract fails closed without evidence_source.
	if err := writer2.RetractNodesByScope(context.Background(), NodeRetractSpec{
		Label:    "ExternalPrincipal",
		ScopeIDs: []string{"scope-1"},
	}); err == nil {
		t.Fatal("RetractNodesByScope without evidence_source = nil, want error")
	}
}

func TestGenericNodeWriterEmptyInputsAreNoOpsAndWrapsRetryableErrors(t *testing.T) {
	t.Parallel()

	exec := &recordingExecutor{}
	writer := NewGenericNodeWriter(exec, 0)
	if err := writer.WriteNodes(context.Background(), NodeWriteSpec{}, nil, Provenance{}); err != nil {
		t.Fatalf("WriteNodes(empty) error = %v", err)
	}
	if err := writer.RetractNodes(context.Background(), NodeRetractSpec{}, nil); err != nil {
		t.Fatalf("RetractNodes(empty) error = %v", err)
	}
	if err := writer.RetractNodesByScope(context.Background(), NodeRetractSpec{}); err != nil {
		t.Fatalf("RetractNodesByScope(empty) error = %v", err)
	}
	if len(exec.calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0", len(exec.calls))
	}

	deadlockErr := &neo4jdriver.Neo4jError{Code: "Neo.TransientError.Transaction.DeadlockDetected", Msg: "lock conflict"}
	failing := &recordingGroupExecutor{groupErr: deadlockErr, executeErr: deadlockErr}
	fw := NewGenericNodeWriter(failing, 100)
	err := fw.WriteNodes(context.Background(), NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}},
		[]map[string]any{{"uid": "u1"}},
		Provenance{EvidenceSource: "reducer/test", TruthLevel: TruthLevelExact},
	)
	var retryable interface{ Retryable() bool }
	if !errors.As(err, &retryable) || !retryable.Retryable() {
		t.Fatalf("WriteNodes transient error = %T (%v), want Retryable() == true", err, err)
	}
	retractErr := fw.RetractNodes(context.Background(), NodeRetractSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}}, []map[string]any{{"uid": "u1"}})
	if !errors.As(retractErr, &retryable) || !retryable.Retryable() {
		t.Fatalf("RetractNodes transient error = %T (%v), want Retryable() == true", retractErr, retractErr)
	}
}

func TestGenericNodeWriterPreserveForeignOwnerGuardsMatchedNodes(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	spec := NodeWriteSpec{
		Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"name"},
		PreserveForeignOwner: true,
	}
	prov := Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/rule-pack/p",
		TruthLevel: TruthLevelDerived, RulePack: "p", RulePackVersion: "1.0.0",
	}
	if err := writer.WriteNodes(context.Background(), spec, []map[string]any{{"uid": "u1", "name": "n"}}, prov); err != nil {
		t.Fatalf("WriteNodes() error = %v", err)
	}
	if len(exec.groupCalls) != 1 || len(exec.groupCalls[0]) != 1 {
		t.Fatalf("want one grouped statement, got %d group calls", len(exec.groupCalls))
	}
	cypher := exec.groupCalls[0][0].Cypher

	createAt := strings.Index(cypher, "ON CREATE SET")
	matchAt := strings.Index(cypher, "ON MATCH SET")
	if createAt < 0 || matchAt < createAt {
		t.Fatalf("want ON CREATE SET before ON MATCH SET, got:\n%s", cypher)
	}
	onCreate, onMatch := cypher[createAt:matchAt], cypher[matchAt:]
	for _, want := range []string{"n.name = row.name", "n.evidence_source = row.evidence_source", "n.rule_pack = row.rule_pack", "n.scope_id = row.scope_id"} {
		if !strings.Contains(onCreate, want) {
			t.Errorf("ON CREATE SET missing %q:\n%s", want, onCreate)
		}
	}
	// A matched node is only rewritten when its owner equals the row's; the
	// owner keys themselves are never reassigned on a match.
	for _, want := range []string{
		"n.name = CASE WHEN n.evidence_source = row.evidence_source AND coalesce(n.rule_pack, row.rule_pack) = row.rule_pack THEN row.name ELSE n.name END",
		"n.scope_id = CASE WHEN n.evidence_source = row.evidence_source",
		"n.generation_id = CASE WHEN",
		"n.truth_level = CASE WHEN",
	} {
		if !strings.Contains(onMatch, want) {
			t.Errorf("ON MATCH SET missing %q:\n%s", want, onMatch)
		}
	}
	for _, banned := range []string{"SET n.evidence_source =", "\n    n.evidence_source ="} {
		if strings.Contains(onMatch, banned) {
			t.Errorf("ON MATCH SET must not reassign evidence_source (%q):\n%s", banned, onMatch)
		}
	}
	if !strings.Contains(onMatch, "n.rule_pack = CASE WHEN n.evidence_source = row.evidence_source AND coalesce(n.rule_pack, row.rule_pack) = row.rule_pack THEN row.rule_pack ELSE n.rule_pack END") {
		t.Errorf("ON MATCH SET must stamp rule_pack when adopting a legacy node:\n%s", onMatch)
	}
	if refs, _ := graph.UnanalyzedIndexWrites(cypher); len(refs) != 0 {
		t.Fatalf("UnanalyzedIndexWrites() = %+v, want the guarded shape analyzed", refs)
	}

	// The retract fence matches only this writer's own evidence_source, so a
	// foreign node whose provenance the guard preserved is never deleted.
	if err := writer.RetractNodesByScope(context.Background(), NodeRetractSpec{
		Label: "CloudResource", ScopeIDs: []string{"scope-1"}, EvidenceSource: prov.EvidenceSource, RulePack: "p",
	}); err != nil {
		t.Fatalf("RetractNodesByScope() error = %v", err)
	}
	retract := exec.executeCalls[len(exec.executeCalls)-1].Cypher
	if !strings.Contains(retract, "n.evidence_source = $evidence_source") || !strings.Contains(retract, "coalesce(n.rule_pack, $rule_pack) = $rule_pack") {
		t.Fatalf("retract must fence on evidence_source and rule_pack:\n%s", retract)
	}
}

func TestGenericNodeWriterDefaultUpsertKeepsUnconditionalSet(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	spec := NodeWriteSpec{Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"name"}}
	prov := Provenance{EvidenceSource: "reducer/x", TruthLevel: TruthLevelDerived}
	if err := writer.WriteNodes(context.Background(), spec, []map[string]any{{"uid": "u1"}}, prov); err != nil {
		t.Fatalf("WriteNodes() error = %v", err)
	}
	cypher := exec.groupCalls[0][0].Cypher
	if strings.Contains(cypher, "ON MATCH") || strings.Contains(cypher, "ON CREATE") || !strings.Contains(cypher, "\nSET n.name = row.name") {
		t.Fatalf("default spec must keep the unconditional SET form:\n%s", cypher)
	}
}

func TestGenericNodeWriterOrphanOnlyRetractEmitsDeleteWithoutDetach(t *testing.T) {
	t.Parallel()

	spec := NodeRetractSpec{
		Label:          "ExternalPrincipal",
		IdentityKeys:   []string{"uid"},
		ScopeIDs:       []string{"scope-a"},
		EvidenceSource: "reducer/s3-external-principal-grant",
		RulePack:       "s3_external_principal_grant",
		OrphanOnly:     true,
	}

	execScope := &recordingGroupExecutor{}
	writerScope := NewGenericNodeWriter(execScope, 500)
	if err := writerScope.RetractNodesByScope(context.Background(), spec); err != nil {
		t.Fatalf("RetractNodesByScope(OrphanOnly) error = %v", err)
	}
	if len(execScope.executeCalls) != 1 {
		t.Fatalf("executeCalls = %d, want 1", len(execScope.executeCalls))
	}
	scopeCypher := execScope.executeCalls[0].Cypher
	if strings.Contains(scopeCypher, "DETACH DELETE") {
		t.Fatalf("OrphanOnly scope retract must not emit DETACH DELETE:\n%s", scopeCypher)
	}
	for _, want := range []string{
		"MATCH (n:ExternalPrincipal)",
		"n.scope_id IN $scope_ids",
		"n.evidence_source = $evidence_source",
		"coalesce(n.rule_pack, $rule_pack) = $rule_pack",
		"AND NOT EXISTS { (n)--() }",
		"\nDELETE n",
	} {
		if !strings.Contains(scopeCypher, want) {
			t.Fatalf("OrphanOnly scope retract missing %q:\n%s", want, scopeCypher)
		}
	}

	execID := &recordingGroupExecutor{}
	writerID := NewGenericNodeWriter(execID, 500)
	if err := writerID.RetractNodes(context.Background(), spec, []map[string]any{{"uid": "p-public"}}); err != nil {
		t.Fatalf("RetractNodes(OrphanOnly) error = %v", err)
	}
	if len(execID.executeCalls) != 1 {
		t.Fatalf("executeCalls = %d, want 1", len(execID.executeCalls))
	}
	idCypher := execID.executeCalls[0].Cypher
	if strings.Contains(idCypher, "DETACH DELETE") {
		t.Fatalf("OrphanOnly identity retract must not emit DETACH DELETE:\n%s", idCypher)
	}
	for _, want := range []string{
		"MATCH (n:ExternalPrincipal {uid: row.uid})",
		"NOT EXISTS { (n)--() }",
		"\nDELETE n",
	} {
		if !strings.Contains(idCypher, want) {
			t.Fatalf("OrphanOnly identity retract missing %q:\n%s", want, idCypher)
		}
	}
}
