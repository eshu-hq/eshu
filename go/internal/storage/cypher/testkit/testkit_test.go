// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testkit

import (
	"context"
	"errors"
	"testing"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func TestRecordingExecutorAndGroupExecutors(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	stmt := sourcecypher.Statement{
		Cypher:     "UNWIND $rows AS row RETURN row",
		Parameters: map[string]any{"rows": []map[string]any{{"id": "1"}, {"id": "2"}}},
	}

	rec := &RecordingExecutor{
		ReadCandidates: []string{"cand-a"},
		ReadConnected:  map[string]bool{"k1": true, "k2": false},
	}
	if err := rec.Execute(ctx, stmt); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	count, err := rec.ExecuteCountedWrite(ctx, stmt)
	if err != nil {
		t.Fatalf("ExecuteCountedWrite() error = %v", err)
	}
	if count != 2 || len(rec.Calls) != 2 {
		t.Fatalf("count=%d calls=%d, want 2 and 2", count, len(rec.Calls))
	}

	rows, err := rec.Run(ctx, "MATCH (n) RETURN n", map[string]any{"keys": []string{"k1", "k2"}})
	if err != nil || len(rows) != 1 || rows[0]["key"] != "k1" {
		t.Fatalf("Run(keys) = (%v, %v), want single k1 row", rows, err)
	}
	candRows, err := rec.Run(ctx, "MATCH (n) RETURN n", nil)
	if err != nil || len(candRows) != 1 || candRows[0]["key"] != "cand-a" {
		t.Fatalf("Run(candidates) = (%v, %v), want single cand-a row", candRows, err)
	}

	boom := errors.New("boom")
	rec.ErrAtCall = boom
	if !errors.Is(rec.Execute(ctx, stmt), boom) {
		t.Fatalf("Execute() did not propagate ErrAtCall")
	}
	if _, err := rec.ExecuteCountedWrite(ctx, stmt); !errors.Is(err, boom) {
		t.Fatalf("ExecuteCountedWrite() did not propagate ErrAtCall")
	}

	groupRec := &RecordingGroupExecutor{}
	if err := groupRec.Execute(ctx, stmt); err != nil {
		t.Fatalf("RecordingGroupExecutor.Execute() error = %v", err)
	}
	batch := []sourcecypher.Statement{stmt}
	if err := groupRec.ExecuteGroup(ctx, batch); err != nil {
		t.Fatalf("RecordingGroupExecutor.ExecuteGroup() error = %v", err)
	}
	batch[0] = sourcecypher.Statement{Cypher: "mutated"}
	if len(groupRec.GroupCalls) != 1 || groupRec.GroupCalls[0][0].Cypher != stmt.Cypher {
		t.Fatalf("RecordingGroupExecutor did not clone group slice")
	}

	noop := NoopGroupExecutor{}
	if err := noop.Execute(ctx, stmt); err != nil {
		t.Fatalf("NoopGroupExecutor.Execute() error = %v", err)
	}
	if err := noop.ExecuteGroup(ctx, []sourcecypher.Statement{stmt}); err != nil {
		t.Fatalf("NoopGroupExecutor.ExecuteGroup() error = %v", err)
	}
	counts, err := noop.ExecuteCountedWriteGroup(ctx, []sourcecypher.Statement{stmt})
	if err != nil || len(counts) != 1 || counts[0] != 2 {
		t.Fatalf("ExecuteCountedWriteGroup() = (%v, %v), want [2]", counts, err)
	}
}

func TestBoltHelpersGuardNilDriverAndWrapSourceStatement(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	stmt := SourceStatement("RETURN 1")
	if stmt.Cypher != "RETURN 1" || stmt.Parameters == nil {
		t.Fatalf("SourceStatement() = %+v, want non-nil Parameters", stmt)
	}

	runner := &BoltRetractRunner{}
	if err := runner.RunCypherGroup(ctx, stmt); err == nil {
		t.Fatal("RunCypherGroup(nil driver) succeeded, want error")
	}
	if err := runner.RunCypherSingle(ctx, stmt); err == nil {
		t.Fatal("RunCypherSingle(nil driver) succeeded, want error")
	}
	if _, err := runner.RunCypher(ctx, stmt.Cypher, stmt.Parameters); err == nil {
		t.Fatal("RunCypher(nil driver) succeeded, want error")
	}
	if err := (&BoltExecutor{Runner: runner}).Execute(ctx, stmt); err == nil {
		t.Fatal("BoltExecutor.Execute(nil driver) succeeded, want error")
	}
	if _, err := (&BoltProbeExecutor{Runner: runner}).ExecuteProbe(ctx, stmt); err == nil {
		t.Fatal("BoltProbeExecutor.ExecuteProbe(nil driver) succeeded, want error")
	}
}
