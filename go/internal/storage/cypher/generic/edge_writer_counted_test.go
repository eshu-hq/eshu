// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

func countedEdgeSpec() EdgeWriteSpec {
	return EdgeWriteSpec{
		SourceLabel:              "Repository",
		TargetLabel:              "CodeownerTeam",
		SourceIdentityKeys:       []string{"id"},
		TargetIdentityKeys:       []string{"ref"},
		EdgeType:                 string(edgetype.DeclaresCodeowner),
		RelationshipIdentityKeys: []string{"pattern", "source_path"},
		Properties:               []string{"pattern", "source_path", "order_index"},
	}
}

func countedEdgeRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{
			"source_id":   "repo-1",
			"target_ref":  "@org/team-" + string(rune('a'+i)),
			"pattern":     "*.go",
			"source_path": "CODEOWNERS",
			"order_index": int64(i),
		})
	}
	return rows
}

func TestWriteEdgesCountedReportsMatchedRows(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{2, 0}}
	writer := NewGenericEdgeWriter(exec, 2)
	written, err := writer.WriteEdgesCounted(context.Background(), countedEdgeSpec(), countedEdgeRows(3), countedProv())
	if err != nil {
		t.Fatalf("WriteEdgesCounted() error = %v", err)
	}
	if written != 2 {
		t.Fatalf("written = %d, want 2 (sum of per-statement matched counts)", written)
	}
	if len(exec.groups) != 1 || len(exec.groups[0]) != 2 {
		t.Fatalf("want one counted group of 2 statements, got %d groups", len(exec.groups))
	}
	if len(exec.groupCalls) != 0 || len(exec.executeCalls) != 0 {
		t.Fatal("the counted path must not also run the plain write")
	}
	stmt := exec.groups[0][0]
	wantReturn := "RETURN count(rel) AS " + sourcecypher.MatchedCountColumn
	if !strings.HasSuffix(strings.TrimSpace(stmt.Cypher), wantReturn) {
		t.Fatalf("counted edge statement must end with matched edge count:\n%s", stmt.Cypher)
	}
	if refs, _ := graph.UnanalyzedIndexWrites(stmt.Cypher); len(refs) != 0 {
		t.Fatalf("UnanalyzedIndexWrites() = %+v, want empty", refs)
	}
	if stmt.Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("Operation = %v, want canonical upsert", stmt.Operation)
	}
}

func TestWriteEdgesCountedUsesSingleCountedWriteWithoutGroupSupport(t *testing.T) {
	t.Parallel()

	exec := &countingSingleExecutor{counts: []int64{2, 1}}
	writer := NewGenericEdgeWriter(exec, 2)
	written, err := writer.WriteEdgesCounted(context.Background(), countedEdgeSpec(), countedEdgeRows(3), countedProv())
	if err != nil {
		t.Fatalf("WriteEdgesCounted() error = %v", err)
	}
	if written != 3 || len(exec.stmts) != 2 {
		t.Fatalf("written = %d over %d statements, want 3 over 2", written, len(exec.stmts))
	}
}

func TestWriteEdgesCountedFailsClosedWithoutCountedExecutor(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericEdgeWriter(exec, 500)
	_, err := writer.WriteEdgesCounted(context.Background(), countedEdgeSpec(), countedEdgeRows(1), countedProv())
	if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
		t.Fatalf("error = %v, want ErrCountedWriteUnsupported", err)
	}
	if len(exec.groupCalls)+len(exec.executeCalls) != 0 {
		t.Fatal("an unverifiable edge write must not run as an uncounted write")
	}
}

func TestWriteEdgesCountedRejectsShortCounts(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{1}}
	writer := NewGenericEdgeWriter(exec, 1)
	if _, err := writer.WriteEdgesCounted(context.Background(), countedEdgeSpec(), countedEdgeRows(2), countedProv()); err == nil {
		t.Fatal("want an error for a short count slice, got nil")
	}
}

func TestWriteEdgesCountedKeepsExecutorErrorCause(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{countedErr: context.DeadlineExceeded}
	writer := NewGenericEdgeWriter(exec, 500)
	_, err := writer.WriteEdgesCounted(context.Background(), countedEdgeSpec(), countedEdgeRows(1), countedProv())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the executor cause preserved", err)
	}
}

func TestWriteEdgesCountedEmptyRowsWriteNothing(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{}
	written, err := NewGenericEdgeWriter(exec, 10).WriteEdgesCounted(context.Background(), countedEdgeSpec(), nil, countedProv())
	if err != nil || written != 0 || len(exec.groups) != 0 {
		t.Fatalf("got (%d, %v) with %d groups, want (0, nil) and no write", written, err, len(exec.groups))
	}
}
