// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"context"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/cypher/testkit"
)

func codeInterprocEvidenceRow() map[string]any {
	return map[string]any{
		"uid":                  "interproc-1",
		"source_function_uid":  "func-source",
		"sink_function_uid":    "func-sink",
		"source_function_name": "readRequest",
		"sink_function_name":   "execQuery",
		"relative_path":        "src/handler.go",
		"language":             "go",
		"sink_kind":            "sql",
		"source_kind":          "http_request",
		"confidence":           0.7,
		"cloud":                true,
		"why_trail_json":       `[{"role":"source","function_uid":"func-source"},{"role":"sink","function_uid":"func-sink"}]`,
		"why_trail_truncated":  true,
	}
}

func TestCodeInterprocEvidenceWriterEmptyRowsIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.WriteCodeInterprocEvidence(context.Background(), nil, "scope-1", "gen-1", "reducer/code-interproc"); err != nil {
		t.Fatalf("WriteCodeInterprocEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty rows", len(executor.Calls))
	}
}

// TestCodeInterprocEvidenceWriterMatchesFunctionsAndMergesEdge proves the writer
// MATCHes both Functions (never creates them) and MERGEs the TAINT_FLOWS_TO edge
// keyed on the evidence uid with its kinds and provenance.
func TestCodeInterprocEvidenceWriterMatchesFunctionsAndMergesEdge(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.WriteCodeInterprocEvidence(
		context.Background(),
		[]map[string]any{codeInterprocEvidenceRow()},
		"scope-1", "gen-1", "reducer/code-interproc",
	); err != nil {
		t.Fatalf("WriteCodeInterprocEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"UNWIND $rows AS row",
		"MATCH (s:Function {uid: row.source_function_uid})",
		"MATCH (t:Function {uid: row.sink_function_uid})",
		"MERGE (s)-[rel:TAINT_FLOWS_TO {evidence_uid: row.uid}]->(t)",
		"rel.sink_kind = row.sink_kind",
		"rel.source_kind = row.source_kind",
		"rel.confidence = row.confidence",
		"rel.cloud = row.cloud",
		"rel.why_trail_json = row.why_trail_json",
		"rel.why_trail_truncated = row.why_trail_truncated",
		"rel.evidence_source = row.evidence_source",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("cypher missing %q:\n%s", want, cypher)
		}
	}
	// Both Functions must be MATCHed, not MERGEd (interproc evidence must not
	// invent a code node).
	if strings.Contains(cypher, "MERGE (s:Function") || strings.Contains(cypher, "MERGE (t:Function") {
		t.Fatalf("cypher must MATCH both Functions, not MERGE them:\n%s", cypher)
	}
	// Scope/generation/evidence-source are stamped onto the rows, not the caller's.
	rows, ok := executor.Calls[0].Parameters["rows"].([]map[string]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("rows parameter missing or wrong shape: %#v", executor.Calls[0].Parameters["rows"])
	}
	if rows[0]["scope_id"] != "scope-1" || rows[0]["generation_id"] != "gen-1" || rows[0]["evidence_source"] != "reducer/code-interproc" {
		t.Fatalf("row not stamped with scope/generation/evidence source: %+v", rows[0])
	}
}

// TestCodeInterprocEvidenceWriterRetract proves retraction targets only the
// reducer-owned edges for the given scopes and evidence source.
func TestCodeInterprocEvidenceWriterRetract(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidence(context.Background(), []string{"scope-1"}, "gen-1", "reducer/code-interproc"); err != nil {
		t.Fatalf("RetractCodeInterprocEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"MATCH (:Function)-[rel:TAINT_FLOWS_TO]->(:Function)",
		"rel.scope_id IN $scope_ids",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("retract cypher missing %q:\n%s", want, cypher)
		}
	}
	if got := executor.Calls[0].Parameters["evidence_source"]; got != "reducer/code-interproc" {
		t.Fatalf("evidence_source param = %v, want reducer/code-interproc", got)
	}
}

// TestCodeInterprocEvidenceWriterEmptyRetractIsNoOp proves retracting no scopes
// does nothing.
func TestCodeInterprocEvidenceWriterEmptyRetractIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidence(context.Background(), nil, "gen-1", "reducer/code-interproc"); err != nil {
		t.Fatalf("RetractCodeInterprocEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty scopes", len(executor.Calls))
	}
}

// TestCodeInterprocEvidenceWriterRetractEvidenceSource proves global fixpoint
// retraction deletes by evidence source without depending on the last writer's
// stamped scope_id.
func TestCodeInterprocEvidenceWriterRetractEvidenceSource(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidenceSource(context.Background(), "reducer/code-interproc-fixpoint"); err != nil {
		t.Fatalf("RetractCodeInterprocEvidenceSource returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"MATCH (:Function)-[rel:TAINT_FLOWS_TO]->(:Function)",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("source retract cypher missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "scope_id") {
		t.Fatalf("source retract must not filter by scope_id:\n%s", cypher)
	}
	if got := executor.Calls[0].Parameters["evidence_source"]; got != "reducer/code-interproc-fixpoint" {
		t.Fatalf("evidence_source param = %v, want fixpoint source", got)
	}
}

// TestCodeInterprocEvidenceWriterRetractStaleGeneration proves side cleanup
// deletes only stale generations for one scope/source pair and keeps the
// mutation bounded so a runner can call it repeatedly until no stale edges
// remain.
func TestCodeInterprocEvidenceWriterRetractStaleGeneration(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractStaleCodeInterprocEvidence(context.Background(), "scope-1", "gen-current", "reducer/code-interproc", 123); err != nil {
		t.Fatalf("RetractStaleCodeInterprocEvidence returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"MATCH (:Function)-[rel:TAINT_FLOWS_TO]->(:Function)",
		"rel.scope_id = $scope_id",
		"rel.evidence_source = $evidence_source",
		"rel.generation_id <> $generation_id",
		"WITH rel LIMIT $limit",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("stale retract cypher missing %q:\n%s", want, cypher)
		}
	}
	for _, forbidden := range []string{"rel.scope_id IN $scope_ids", "DETACH DELETE"} {
		if strings.Contains(cypher, forbidden) {
			t.Fatalf("stale retract cypher contains unsafe pattern %q:\n%s", forbidden, cypher)
		}
	}
	if got := executor.Calls[0].Parameters["scope_id"]; got != "scope-1" {
		t.Fatalf("scope_id param = %v, want scope-1", got)
	}
	if got := executor.Calls[0].Parameters["generation_id"]; got != "gen-current" {
		t.Fatalf("generation_id param = %v, want gen-current", got)
	}
	if got := executor.Calls[0].Parameters["evidence_source"]; got != "reducer/code-interproc" {
		t.Fatalf("evidence_source param = %v, want reducer/code-interproc", got)
	}
	if got := executor.Calls[0].Parameters["limit"]; got != 123 {
		t.Fatalf("limit param = %v, want 123", got)
	}
}

// TestCodeInterprocEvidenceWriterRetractStaleGenerationRejectsBlankInputs
// proves the side-cleanup primitive fails closed instead of broadening the
// deletion predicate when the runner lacks the current scope, generation, or
// source.
func TestCodeInterprocEvidenceWriterRetractStaleGenerationRejectsBlankInputs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		scopeID        string
		generationID   string
		evidenceSource string
		wantErr        string
	}{
		{name: "scope", scopeID: "", generationID: "gen-current", evidenceSource: "reducer/code-interproc", wantErr: "scope_id must not be blank"},
		{name: "generation", scopeID: "scope-1", generationID: "", evidenceSource: "reducer/code-interproc", wantErr: "generation_id must not be blank"},
		{name: "source", scopeID: "scope-1", generationID: "gen-current", evidenceSource: "", wantErr: "evidence_source must not be blank"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			executor := &testkit.RecordingExecutor{}
			writer := NewCodeInterprocEvidenceWriter(executor, 0)
			err := writer.RetractStaleCodeInterprocEvidence(context.Background(), tt.scopeID, tt.generationID, tt.evidenceSource, 123)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
			if len(executor.Calls) != 0 {
				t.Fatalf("len(calls) = %d, want 0 after validation failure", len(executor.Calls))
			}
		})
	}
}

// TestCodeInterprocEvidenceWriterRetractByUIDsAnchoredDelete proves the anchored
// retract uses UNWIND $source_uids + indexed Function.uid anchor instead of a
// whole-graph (:Function) scan.
func TestCodeInterprocEvidenceWriterRetractByUIDsAnchoredDelete(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidenceByUIDs(
		context.Background(),
		[]string{"uid-a", "uid-b"},
		[]string{"scope-1"},
		"reducer/code-interproc",
	); err != nil {
		t.Fatalf("RetractCodeInterprocEvidenceByUIDs returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"UNWIND $source_uids AS suid",
		"MATCH (s:Function {uid: suid})",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("retract by uids cypher missing %q:\n%s", want, cypher)
		}
	}
	if !strings.Contains(cypher, "rel.scope_id IN $scope_ids") {
		t.Fatalf("retract by uids cypher missing scope filter:\n%s", cypher)
	}
	if got := executor.Calls[0].Parameters["source_uids"]; got == nil {
		t.Fatalf("source_uids param missing")
	}
	if got := executor.Calls[0].Parameters["scope_ids"]; got == nil {
		t.Fatalf("scope_ids param missing")
	}
}

// TestCodeInterprocEvidenceWriterRetractByUIDsEmptyIsNoOp proves empty uids
// is a clean no-op.
func TestCodeInterprocEvidenceWriterRetractByUIDsEmptyIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidenceByUIDs(
		context.Background(),
		nil,
		[]string{"scope-1"},
		"reducer/code-interproc",
	); err != nil {
		t.Fatalf("RetractCodeInterprocEvidenceByUIDs returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty uids", len(executor.Calls))
	}
}

// TestCodeInterprocEvidenceWriterRetractByUIDsBatchesUids proves when uids
// exceed the batch size, they are split into multiple statements.
func TestCodeInterprocEvidenceWriterRetractByUIDsBatchesUids(t *testing.T) {
	t.Parallel()

	uids := make([]string, 1200)
	for i := range uids {
		uids[i] = "uid-" + string(rune('a'+i%26)) + string(rune('0'+i/26))
	}

	executor := &testkit.RecordingExecutor{}
	const batchSize = 500
	writer := NewCodeInterprocEvidenceWriter(executor, batchSize)
	if err := writer.RetractCodeInterprocEvidenceByUIDs(
		context.Background(),
		uids,
		[]string{"scope-1"},
		"reducer/code-interproc",
	); err != nil {
		t.Fatalf("RetractCodeInterprocEvidenceByUIDs returned error: %v", err)
	}
	// 1200 uids at 500 batch = ceil(1200/500) = 3 batches
	if len(executor.Calls) != 3 {
		t.Fatalf("len(calls) = %d, want 3 batches", len(executor.Calls))
	}
}

// TestCodeInterprocEvidenceWriterRetractEvidenceSourceByUIDs proves the source
// scoped retract uses anchored uid lookup without scope filter.
func TestCodeInterprocEvidenceWriterRetractEvidenceSourceByUIDs(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractCodeInterprocEvidenceSourceByUIDs(
		context.Background(),
		[]string{"uid-a"},
		"reducer/code-interproc-fixpoint",
	); err != nil {
		t.Fatalf("RetractCodeInterprocEvidenceSourceByUIDs returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"UNWIND $source_uids AS suid",
		"MATCH (s:Function {uid: suid})",
		"rel.evidence_source = $evidence_source",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("source retract by uids cypher missing %q:\n%s", want, cypher)
		}
	}
	if strings.Contains(cypher, "scope_id") {
		t.Fatalf("source retract must not filter by scope_id:\n%s", cypher)
	}
}

// TestCodeInterprocEvidenceWriterRetractStaleByUIDs proves stale cleanup uses
// the anchored uid lookup with generation_id <> filter.
func TestCodeInterprocEvidenceWriterRetractStaleByUIDs(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractStaleCodeInterprocEvidenceByUIDs(
		context.Background(),
		[]string{"uid-a"},
		"scope-1",
		"gen-current",
		"reducer/code-interproc",
	); err != nil {
		t.Fatalf("RetractStaleCodeInterprocEvidenceByUIDs returned error: %v", err)
	}
	if len(executor.Calls) != 1 {
		t.Fatalf("len(calls) = %d, want 1", len(executor.Calls))
	}
	cypher := executor.Calls[0].Cypher
	for _, want := range []string{
		"UNWIND $source_uids AS suid",
		"MATCH (s:Function {uid: suid})",
		"rel.scope_id = $scope_id",
		"rel.evidence_source = $evidence_source",
		"rel.generation_id <> $generation_id",
		"DELETE rel",
	} {
		if !strings.Contains(cypher, want) {
			t.Fatalf("stale retract by uids cypher missing %q:\n%s", want, cypher)
		}
	}
	if got := executor.Calls[0].Parameters["scope_id"]; got != "scope-1" {
		t.Fatalf("scope_id param = %v, want scope-1", got)
	}
	if got := executor.Calls[0].Parameters["generation_id"]; got != "gen-current" {
		t.Fatalf("generation_id param = %v, want gen-current", got)
	}
}

// TestCodeInterprocEvidenceWriterRetractStaleByUIDsEmptyIsNoOp proves empty
// uids is a no-op for stale cleanup too.
func TestCodeInterprocEvidenceWriterRetractStaleByUIDsEmptyIsNoOp(t *testing.T) {
	t.Parallel()

	executor := &testkit.RecordingExecutor{}
	writer := NewCodeInterprocEvidenceWriter(executor, 0)
	if err := writer.RetractStaleCodeInterprocEvidenceByUIDs(
		context.Background(),
		nil,
		"scope-1",
		"gen-current",
		"reducer/code-interproc",
	); err != nil {
		t.Fatalf("RetractStaleCodeInterprocEvidenceByUIDs returned error: %v", err)
	}
	if len(executor.Calls) != 0 {
		t.Fatalf("len(calls) = %d, want 0 for empty uids", len(executor.Calls))
	}
}

// TestCodeInterprocEvidenceWriterRetractStaleByUIDsRejectsBlankInputs proves
// the anchored stale retract fails closed on blank inputs.
func TestCodeInterprocEvidenceWriterRetractStaleByUIDsRejectsBlankInputs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		scopeID        string
		generationID   string
		evidenceSource string
		wantErr        string
	}{
		{name: "scope", scopeID: "", generationID: "gen-current", evidenceSource: "reducer/code-interproc", wantErr: "scope_id must not be blank"},
		{name: "generation", scopeID: "scope-1", generationID: "", evidenceSource: "reducer/code-interproc", wantErr: "generation_id must not be blank"},
		{name: "source", scopeID: "scope-1", generationID: "gen-current", evidenceSource: "", wantErr: "evidence_source must not be blank"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			executor := &testkit.RecordingExecutor{}
			writer := NewCodeInterprocEvidenceWriter(executor, 0)
			err := writer.RetractStaleCodeInterprocEvidenceByUIDs(
				context.Background(),
				[]string{"uid-a"},
				tt.scopeID,
				tt.generationID,
				tt.evidenceSource,
			)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want containing %q", err, tt.wantErr)
			}
			if len(executor.Calls) != 0 {
				t.Fatalf("len(calls) = %d, want 0 after validation failure", len(executor.Calls))
			}
		})
	}
}
