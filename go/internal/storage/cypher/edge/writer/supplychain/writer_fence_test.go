// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supplychain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/graphmodel"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// countedExecutor records every statement and answers counted writes with
// perCall rejections, or err.
type countedExecutor struct {
	recordingExecutor
	counted []sourcecypher.Statement
	perCall int64
	err     error
}

func (e *countedExecutor) ExecuteCountedWrite(_ context.Context, stmt sourcecypher.Statement) (int64, error) {
	if e.err != nil {
		return 0, e.err
	}
	e.counted = append(e.counted, stmt)
	return e.perCall, nil
}

func stmtSteps(stmts []sourcecypher.Statement) []string {
	out := make([]string, 0, len(stmts))
	for _, s := range stmts {
		summary := s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string)
		out = append(out, summary[strings.LastIndex(summary, " ")+1:])
	}
	return out
}

func TestWriterCountsFenceRejectedNodeUpdatesAndDeletes(t *testing.T) {
	exec := &countedExecutor{perCall: 2}
	got, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite())
	if err != nil {
		t.Fatal(err)
	}
	if steps := stmtSteps(exec.counted); strings.Join(steps, ",") != "node_update,node_delete" {
		t.Fatalf("counted steps = %v, want node_update then node_delete", steps)
	}
	if got.FenceRejected != 4 {
		t.Fatalf("FenceRejected = %d, want 4 (2 per counted statement)", got.FenceRejected)
	}
	for _, s := range append(append([]sourcecypher.Statement{}, exec.stmts...), exec.counted...) {
		if _, leaked := s.Parameters[fenceCountedKey]; leaked {
			t.Fatalf("writer-internal marker reached the executor: %s", s.Cypher)
		}
	}
	for _, s := range exec.stmts {
		if strings.Contains(s.Cypher, "AS "+sourcecypher.MatchedCountColumn) {
			t.Fatalf("a counted statement ran through Execute: %s", s.Cypher)
		}
	}
}

func TestWriterFallsBackToExecuteWhenCountingUnsupported(t *testing.T) {
	exec := &countedExecutor{err: fmt.Errorf("wrapped: %w", sourcecypher.ErrCountedWriteUnsupported)}
	got, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite())
	if err != nil {
		t.Fatal(err)
	}
	plain := &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(plain, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite()); err != nil {
		t.Fatal(err)
	}
	if got.FenceRejected != 0 || len(exec.counted) != 0 {
		t.Fatalf("FenceRejected = %d counted = %d, want 0 and 0", got.FenceRejected, len(exec.counted))
	}
	if strings.Join(summaries(exec.stmts), "|") != strings.Join(summaries(plain.stmts), "|") {
		t.Fatalf("fallback ran %v, want every statement once, as a plain executor: %v", summaries(exec.stmts), summaries(plain.stmts))
	}
}

func TestWriterReturnsCountedWriteError(t *testing.T) {
	sentinel := errors.New("boom")
	exec := &countedExecutor{err: sentinel}
	if _, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), sbomWrite()); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want the counted write error", err)
	}
	for _, s := range exec.stmts {
		if strings.Contains(s.Cypher, "AS "+sourcecypher.MatchedCountColumn) {
			t.Fatalf("a failed counted write was retried through Execute: %s", s.Cypher)
		}
	}
}

// TestWriterBindsFenceGenerationOnEveryRow proves every fenced statement row
// carries the fence's generation, defaulting to the write's (#12769).
func TestWriterBindsFenceGenerationOnEveryRow(t *testing.T) {
	write := sbomWrite()
	write.GenerationID = "gen-write"
	write.Deletions[0].Fence.GenerationID = "gen-own"
	exec := &recordingExecutor{}
	if _, err := NewEvidenceGraphWriter(exec, 0).WriteSBOMAttestationGraph(context.Background(), write); err != nil {
		t.Fatal(err)
	}
	for _, s := range exec.stmts {
		for _, row := range s.Parameters["rows"].([]map[string]any) {
			want := "gen-write"
			if strings.Contains(s.Parameters[sourcecypher.StatementMetadataSummaryKey].(string), "delete") {
				want = "gen-own"
			}
			if row["generation_id"] != want {
				t.Fatalf("%s row generation_id = %v, want %q", s.Parameters[sourcecypher.StatementMetadataSummaryKey], row["generation_id"], want)
			}
		}
	}
}

func TestFenceCypherIsGenerationAware(t *testing.T) {
	for _, want := range []string{
		"coalesce(n.generation_id, '') = row.generation_id AND (row.fencing_token > n.fencing_token",
		"coalesce(n.generation_id, '') <> row.generation_id AND (row.observed_at_ns > n.observed_at_ns OR (row.observed_at_ns = n.observed_at_ns AND (row.fencing_token > n.fencing_token OR (row.fencing_token = n.fencing_token AND row.generation_id > coalesce(n.generation_id, '')))))",
	} {
		if !strings.Contains(fenceNewerOrEqual, want) {
			t.Errorf("fenceNewerOrEqual lacks %q", want)
		}
	}
	if !strings.HasPrefix(fenceIsWinner, "coalesce(n.generation_id, '') = row.generation_id AND ") {
		t.Errorf("fenceIsWinner does not pin the generation: %s", fenceIsWinner)
	}
	for _, tmpl := range []string{NodeUpdateCypherTemplate, NodeDeleteCypherTemplate} {
		if !strings.HasSuffix(tmpl, "AS "+sourcecypher.MatchedCountColumn) {
			t.Errorf("template does not report the fence-rejected count:\n%s", tmpl)
		}
	}
}

var _ graphmodel.Writer = (*Writer)(nil)
