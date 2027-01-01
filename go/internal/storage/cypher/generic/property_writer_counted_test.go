// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

func countedPropertySpec(property string) NodePropertyWriteSpec {
	return NodePropertyWriteSpec{
		Label: "CloudResource", IdentityKeys: []string{"uid"},
		Properties: []string{property}, ProvenancePrefix: "rp_",
	}
}

func countedPropertyRows(n int, property string) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{"uid": "u" + string(rune('a'+i)), property: "v"})
	}
	return rows
}

func TestWriteNodePropertiesCountedReportsMatchedRowsThroughSearchClause(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{1, 0}}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 2, search.On)
	// service_kind is a searched infra field, so the statement ends in the
	// search-key clause and the count must still read n.
	written, err := writer.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("service_kind"), countedPropertyRows(3, "service_kind"), countedProv())
	if err != nil {
		t.Fatalf("WriteNodePropertiesCounted() error = %v", err)
	}
	if written != 1 {
		t.Fatalf("written = %d, want 1 (sum of per-statement matched counts, not len(rows)=3)", written)
	}
	if len(exec.groups) != 1 || len(exec.groups[0]) != 2 {
		t.Fatalf("want one counted group of 2 statements, got %d groups", len(exec.groups))
	}
	if len(exec.groupCalls) != 0 || len(exec.executeCalls) != 0 {
		t.Fatal("the counted path must not also run the plain write")
	}
	stmt := exec.groups[0][0]
	if !strings.Contains(stmt.Cypher, search.Clause("n")) {
		t.Fatalf("searched field under search.On must keep the search-key clause:\n%s", stmt.Cypher)
	}
	wantReturn := "RETURN count(n) AS " + sourcecypher.MatchedCountColumn
	if !strings.HasSuffix(strings.TrimSpace(stmt.Cypher), wantReturn) {
		t.Fatalf("counted statement must end with the matched-node count:\n%s", stmt.Cypher)
	}
	if !strings.Contains(stmt.Cypher, "MATCH (n:CloudResource {uid: row.uid})") {
		t.Fatalf("counted statement must still MATCH, never create:\n%s", stmt.Cypher)
	}
	if refs, _ := graph.UnanalyzedIndexWrites(stmt.Cypher); len(refs) != 0 {
		t.Fatalf("UnanalyzedIndexWrites() = %+v, want the counted shape analyzed", refs)
	}
	if stmt.Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("Operation = %v, want canonical upsert", stmt.Operation)
	}
}

func TestWriteNodePropertiesCountedUsesSingleCountedWriteWithoutGroupSupport(t *testing.T) {
	t.Parallel()

	exec := &countingSingleExecutor{counts: []int64{2, 1}}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 3, search.Off)
	written, err := writer.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("note"), countedPropertyRows(4, "note"), countedProv())
	if err != nil {
		t.Fatalf("WriteNodePropertiesCounted() error = %v", err)
	}
	if written != 3 || len(exec.stmts) != 2 {
		t.Fatalf("written = %d over %d statements, want 3 over 2", written, len(exec.stmts))
	}
	if strings.Contains(exec.stmts[0].Cypher, "infra_search_key") {
		t.Fatal("a non-searched property must not add the search-key clause")
	}
}

func TestWriteNodePropertiesCountedFailsClosedWithoutCountedExecutor(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 500, search.On)
	_, err := writer.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("note"), countedPropertyRows(1, "note"), countedProv())
	if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
		t.Fatalf("error = %v, want ErrCountedWriteUnsupported", err)
	}
	if len(exec.groupCalls)+len(exec.executeCalls) != 0 {
		t.Fatal("an unverifiable write must not run as an uncounted write")
	}
}

func TestWriteNodePropertiesCountedExistenceGateExcludesMissingNodes(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{1}}
	reader := &echoingExistenceReader{existing: map[any]bool{"ua": true}}
	writer := NewGenericNodePropertyWriterWithExistenceReader(exec, reader, 500, search.Off)
	written, err := writer.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("note"), countedPropertyRows(2, "note"), countedProv())
	if err != nil {
		t.Fatalf("WriteNodePropertiesCounted() error = %v", err)
	}
	if written != 1 {
		t.Fatalf("written = %d, want 1 (the missing node is filtered, not written)", written)
	}

	none := &countingGroupExecutor{}
	noneWriter := NewGenericNodePropertyWriterWithExistenceReader(none, &echoingExistenceReader{existing: map[any]bool{}}, 500, search.Off)
	written, err = noneWriter.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("note"), countedPropertyRows(2, "note"), countedProv())
	if err != nil || written != 0 || len(none.groups) != 0 {
		t.Fatalf("all-missing = (%d, %v) with %d groups, want (0, nil) and no write", written, err, len(none.groups))
	}
}

func TestWriteNodePropertiesCountedKeepsExecutorErrorCause(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{countedErr: context.DeadlineExceeded}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 1, search.Off)
	_, err := writer.WriteNodePropertiesCounted(
		context.Background(), countedPropertySpec("note"), countedPropertyRows(1, "note"), countedProv())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the wrapped cause", err)
	}
}

func TestWriteNodePropertiesCountedNoRowsWritesNothing(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{}
	writer := NewGenericNodePropertyWriterWithDialect(exec, 1, search.Off)
	written, err := writer.WriteNodePropertiesCounted(context.Background(), countedPropertySpec("note"), nil, countedProv())
	if err != nil || written != 0 || len(exec.groups) != 0 {
		t.Fatalf("no rows = (%d, %v) with %d groups, want (0, nil) and no write", written, err, len(exec.groups))
	}
}
