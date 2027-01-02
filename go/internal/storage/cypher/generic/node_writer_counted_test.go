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

// countingGroupExecutor reports scripted matched counts, one per statement.
type countingGroupExecutor struct {
	recordingGroupExecutor
	counts     []int64
	countedErr error
	groups     [][]sourcecypher.Statement
}

func (c *countingGroupExecutor) ExecuteCountedWriteGroup(_ context.Context, stmts []sourcecypher.Statement) ([]int64, error) {
	c.groups = append(c.groups, append([]sourcecypher.Statement(nil), stmts...))
	return c.counts, c.countedErr
}

// countingSingleExecutor supports only the single-statement counted write.
type countingSingleExecutor struct {
	recordingExecutor
	counts []int64
	stmts  []sourcecypher.Statement
}

func (c *countingSingleExecutor) ExecuteCountedWrite(_ context.Context, stmt sourcecypher.Statement) (int64, error) {
	c.stmts = append(c.stmts, stmt)
	n := c.counts[0]
	c.counts = c.counts[1:]
	return n, nil
}

func countedSpec() NodeWriteSpec {
	return NodeWriteSpec{
		Label: "CloudResource", IdentityKeys: []string{"uid"}, Properties: []string{"name"},
		PreserveForeignOwner: true,
	}
}

func countedProv() Provenance {
	return Provenance{
		ScopeID: "scope-1", GenerationID: "gen-1", EvidenceSource: "reducer/rule-pack/p",
		TruthLevel: TruthLevelDerived, RulePack: "p", RulePackVersion: "1.0.0",
	}
}

func countedRows(n int) []map[string]any {
	rows := make([]map[string]any, 0, n)
	for i := 0; i < n; i++ {
		rows = append(rows, map[string]any{"uid": "u" + string(rune('a'+i)), "name": "n"})
	}
	return rows
}

func TestWriteNodesCountedReportsOwnedRowsThroughSearchClause(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{2, 1, 0}}
	writer := NewGenericNodeWriterWithDialect(exec, 2, search.On)
	written, err := writer.WriteNodesCounted(context.Background(), countedSpec(), countedRows(5), countedProv())
	if err != nil {
		t.Fatalf("WriteNodesCounted() error = %v", err)
	}
	if written != 3 {
		t.Fatalf("written = %d, want 3 (sum of per-statement owned counts)", written)
	}
	if len(exec.groups) != 1 || len(exec.groups[0]) != 3 {
		t.Fatalf("want one counted group of 3 statements, got %d groups", len(exec.groups))
	}
	if len(exec.groupCalls) != 0 || len(exec.executeCalls) != 0 {
		t.Fatal("the counted path must not also run the plain write")
	}
	stmt := exec.groups[0][0]
	if !strings.Contains(stmt.Cypher, "infra_search_key") {
		t.Fatalf("CloudResource under search.On must keep the search-key clause:\n%s", stmt.Cypher)
	}
	wantReturn := "RETURN count(CASE WHEN n.evidence_source = $owner_evidence_source AND coalesce(n.rule_pack, '') = $owner_rule_pack THEN 1 END) AS " + sourcecypher.MatchedCountColumn
	if !strings.HasSuffix(strings.TrimSpace(stmt.Cypher), wantReturn) {
		t.Fatalf("counted statement must end with the owned-row count:\n%s", stmt.Cypher)
	}
	if got := stmt.Parameters["owner_evidence_source"]; got != "reducer/rule-pack/p" {
		t.Fatalf("owner_evidence_source = %v", got)
	}
	if got := stmt.Parameters["owner_rule_pack"]; got != "p" {
		t.Fatalf("owner_rule_pack = %v", got)
	}
	if refs, _ := graph.UnanalyzedIndexWrites(stmt.Cypher); len(refs) != 0 {
		t.Fatalf("UnanalyzedIndexWrites() = %+v, want the counted shape analyzed", refs)
	}
	if stmt.Operation != sourcecypher.OperationCanonicalUpsert {
		t.Fatalf("Operation = %v, want canonical upsert", stmt.Operation)
	}
}

func TestWriteNodesCountedUsesSingleCountedWriteWithoutGroupSupport(t *testing.T) {
	t.Parallel()

	exec := &countingSingleExecutor{counts: []int64{2, 2}}
	writer := NewGenericNodeWriterWithDialect(exec, 3, search.Off)
	written, err := writer.WriteNodesCounted(context.Background(), countedSpec(), countedRows(4), countedProv())
	if err != nil {
		t.Fatalf("WriteNodesCounted() error = %v", err)
	}
	if written != 4 || len(exec.stmts) != 2 {
		t.Fatalf("written = %d over %d statements, want 4 over 2", written, len(exec.stmts))
	}
	if strings.Contains(exec.stmts[0].Cypher, "infra_search_key") {
		t.Fatal("search.Off must not add the search-key clause")
	}
}

func TestWriteNodesCountedFailsClosedWithoutCountedExecutor(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	_, err := writer.WriteNodesCounted(context.Background(), countedSpec(), countedRows(1), countedProv())
	if !errors.Is(err, sourcecypher.ErrCountedWriteUnsupported) {
		t.Fatalf("error = %v, want ErrCountedWriteUnsupported", err)
	}
	if len(exec.groupCalls)+len(exec.executeCalls) != 0 {
		t.Fatal("an unverifiable write must not run as an uncounted write")
	}
}

func TestWriteNodesCountedRejectsShortCounts(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{1}}
	writer := NewGenericNodeWriterWithDialect(exec, 1, search.On)
	if _, err := writer.WriteNodesCounted(context.Background(), countedSpec(), countedRows(2), countedProv()); err == nil {
		t.Fatal("want an error for a short count slice, got nil")
	}
}

func TestWriteNodesCountedKeepsExecutorErrorCause(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{countedErr: context.DeadlineExceeded}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	_, err := writer.WriteNodesCounted(context.Background(), countedSpec(), countedRows(1), countedProv())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want the executor cause preserved", err)
	}
}

func TestWriteNodesCountedWithoutGuardIsPlainWriteCountingEveryRow(t *testing.T) {
	t.Parallel()

	exec := &recordingGroupExecutor{}
	writer := NewGenericNodeWriterWithDialect(exec, 500, search.On)
	spec := countedSpec()
	spec.PreserveForeignOwner = false
	written, err := writer.WriteNodesCounted(context.Background(), spec, countedRows(3), countedProv())
	if err != nil {
		t.Fatalf("WriteNodesCounted() error = %v", err)
	}
	if written != 3 {
		t.Fatalf("written = %d, want 3: an unguarded upsert suppresses nothing", written)
	}
	if len(exec.groupCalls) != 1 || strings.Contains(exec.groupCalls[0][0].Cypher, "RETURN") {
		t.Fatal("an unguarded spec must take the plain upsert path")
	}
}

func TestWriteNodesCountedEmptyRowsWriteNothing(t *testing.T) {
	t.Parallel()

	written, err := NewGenericNodeWriter(&countingGroupExecutor{}, 10).WriteNodesCounted(context.Background(), countedSpec(), nil, countedProv())
	if err != nil || written != 0 {
		t.Fatalf("got (%d, %v), want (0, nil)", written, err)
	}
}

// TestWriteNodesCountedEmptyRulePackStaysNullSafe pins the ownership guard for a
// writer with no rule_pack. Its rows carry a NULL rule_pack, and in Cypher
// coalesce(NULL, NULL) = NULL is NULL, so a guard with no empty-string fallback would
// stop the writer from updating or counting its own nodes.
func TestWriteNodesCountedEmptyRulePackStaysNullSafe(t *testing.T) {
	t.Parallel()

	exec := &countingGroupExecutor{counts: []int64{1}}
	prov := countedProv()
	prov.RulePack, prov.RulePackVersion = "", ""
	written, err := NewGenericNodeWriterWithDialect(exec, 500, search.Off).
		WriteNodesCounted(context.Background(), countedSpec(), countedRows(1), prov)
	if err != nil || written != 1 {
		t.Fatalf("WriteNodesCounted() = (%d, %v), want (1, nil)", written, err)
	}
	stmt := exec.groups[0][0]
	row := stmt.Parameters["rows"].([]map[string]any)[0]
	if got, present := row[PropRulePack]; !present || got != nil {
		t.Fatalf("row rule_pack = (%v, present=%v), want an explicit NULL", got, present)
	}
	if got := stmt.Parameters["owner_rule_pack"]; got != "" {
		t.Fatalf("owner_rule_pack = %#v, want \"\" so the count never compares with NULL", got)
	}
	for _, guard := range []string{
		"coalesce(n.rule_pack, '') = coalesce(row.rule_pack, '')",
		"coalesce(n.rule_pack, '') = $owner_rule_pack",
	} {
		if !strings.Contains(stmt.Cypher, guard) {
			t.Errorf("statement lacks the NULL-safe guard %q:\n%s", guard, stmt.Cypher)
		}
	}
}
