// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"

	"github.com/eshu-hq/eshu/go/internal/relationships"
)

// TestUpsertEvidenceFactsBatchesInserts is the #3704 write-throughput gate. The
// pre-#3704 path issued ONE INSERT round-trip per evidence fact; at corpus scale
// that per-row round-trip is the serial client-side cost that made the backfill
// the long pole. UpsertEvidenceFacts must now group facts into multi-row INSERT
// statements (evidenceInsertBatchRows per statement), so the number of
// ExecContext calls is ceil(N/batchRows), not N.
func TestUpsertEvidenceFactsBatchesInserts(t *testing.T) {
	t.Parallel()

	const factCount = pgshared.EvidenceInsertBatchRows + 7 // forces two batches
	facts := make([]relationships.EvidenceFact, 0, factCount)
	for i := 0; i < factCount; i++ {
		facts = append(facts, relationships.EvidenceFact{
			EvidenceKind:     relationships.EvidenceKind("terraform_module"),
			RelationshipType: relationships.RelationshipType("depends_on"),
			SourceRepoID:     "repo-source",
			TargetRepoID:     "repo-target-" + string(rune('a'+i%26)) + itoa(i),
			Confidence:       0.9,
			Rationale:        "module reference",
		})
	}

	fake := &fakeExecQueryer{}
	store := NewRelationshipStore(fake)
	if err := store.UpsertEvidenceFacts(context.Background(), "gen-1", facts); err != nil {
		t.Fatalf("UpsertEvidenceFacts() error = %v, want nil", err)
	}

	wantBatches := (factCount + pgshared.EvidenceInsertBatchRows - 1) / pgshared.EvidenceInsertBatchRows
	if len(fake.execs) != wantBatches {
		t.Fatalf("UpsertEvidenceFacts issued %d ExecContext calls, want %d batched calls for %d facts (batch rows = %d)",
			len(fake.execs), wantBatches, factCount, pgshared.EvidenceInsertBatchRows)
	}

	// Correctness: every batch statement is an ON CONFLICT DO NOTHING insert into
	// relationship_evidence_facts, and the total bound parameters equal
	// factCount * evidenceInsertColumns (no row dropped).
	totalArgs := 0
	for _, call := range fake.execs {
		if !strings.Contains(call.query, "INSERT INTO relationship_evidence_facts") {
			t.Fatalf("batched statement is not an evidence insert:\n%s", call.query)
		}
		if !strings.Contains(call.query, "ON CONFLICT (evidence_id) DO NOTHING") {
			t.Fatalf("batched evidence insert lost ON CONFLICT idempotency:\n%s", call.query)
		}
		totalArgs += len(call.args)
	}
	if totalArgs != factCount*pgshared.EvidenceInsertColumns {
		t.Fatalf("batched inserts bound %d args, want %d (%d facts x %d columns)",
			totalArgs, factCount*pgshared.EvidenceInsertColumns, factCount, pgshared.EvidenceInsertColumns)
	}
}

// TestUpsertEvidenceFactsCountedSumsBatchInsertCounts pins the #7636
// counting contract: the counted upsert sums RowsAffected across its chunked
// INSERT statements, so a batch that inserted nothing (every row skipped by
// ON CONFLICT DO NOTHING) contributes 0 and a re-upsert of identical
// evidence reports 0 overall. The deferred maintenance pass relies on that
// zero to keep quiet memo-hit partitions skipped.
func TestUpsertEvidenceFactsCountedSumsBatchInsertCounts(t *testing.T) {
	t.Parallel()

	facts := []relationships.EvidenceFact{
		{
			EvidenceKind:     relationships.EvidenceKind("terraform_module"),
			RelationshipType: relationships.RelationshipType("depends_on"),
			SourceRepoID:     "repo-source",
			TargetRepoID:     "repo-target",
			Confidence:       0.9,
			Rationale:        "module reference",
		},
	}

	fake := &fakeExecQueryer{execResults: []sql.Result{rowsAffectedResult{rowsAffected: 1}}}
	store := NewRelationshipStore(fake)
	inserted, err := store.UpsertEvidenceFactsCounted(context.Background(), "gen-1", facts)
	if err != nil {
		t.Fatalf("UpsertEvidenceFactsCounted() error = %v, want nil", err)
	}
	if inserted != 1 {
		t.Fatalf("UpsertEvidenceFactsCounted() inserted = %d, want 1", inserted)
	}

	// Multi-batch case: facts spanning two chunk statements sum RowsAffected
	// across chunks (the "Sums" in this test's name). The first chunk
	// inserts a full batch, the second a single row.
	many := make([]relationships.EvidenceFact, 0, pgshared.EvidenceInsertBatchRows+1)
	for i := 0; i < pgshared.EvidenceInsertBatchRows+1; i++ {
		many = append(many, relationships.EvidenceFact{
			EvidenceKind:     relationships.EvidenceKind("terraform_module"),
			RelationshipType: relationships.RelationshipType("depends_on"),
			SourceRepoID:     "repo-source",
			TargetRepoID:     "repo-target-" + string(rune('a'+i%26)) + itoa(i),
			Confidence:       0.9,
			Rationale:        "module reference",
		})
	}
	fake.execResults = []sql.Result{
		rowsAffectedResult{rowsAffected: int64(pgshared.EvidenceInsertBatchRows)},
		rowsAffectedResult{rowsAffected: 1},
	}
	inserted, err = store.UpsertEvidenceFactsCounted(context.Background(), "gen-1", many)
	if err != nil {
		t.Fatalf("UpsertEvidenceFactsCounted() multi-batch error = %v, want nil", err)
	}
	if inserted != int64(pgshared.EvidenceInsertBatchRows+1) {
		t.Fatalf("UpsertEvidenceFactsCounted() multi-batch inserted = %d, want %d",
			inserted, pgshared.EvidenceInsertBatchRows+1)
	}

	// A re-upsert whose statement inserts nothing reports 0, not an error.
	fake.execResults = []sql.Result{rowsAffectedResult{rowsAffected: 0}}
	inserted, err = store.UpsertEvidenceFactsCounted(context.Background(), "gen-1", facts)
	if err != nil {
		t.Fatalf("UpsertEvidenceFactsCounted() re-upsert error = %v, want nil", err)
	}
	if inserted != 0 {
		t.Fatalf("UpsertEvidenceFactsCounted() re-upsert inserted = %d, want 0", inserted)
	}

	// Empty input short-circuits with no statement at all.
	execsBefore := len(fake.execs)
	inserted, err = store.UpsertEvidenceFactsCounted(context.Background(), "gen-1", nil)
	if err != nil || inserted != 0 {
		t.Fatalf("UpsertEvidenceFactsCounted(nil) = (%d, %v), want (0, nil)", inserted, err)
	}
	if len(fake.execs) != execsBefore {
		t.Fatalf("UpsertEvidenceFactsCounted(nil) issued %d statements, want 0", len(fake.execs)-execsBefore)
	}
}

// itoa is a tiny dependency-free int-to-string for test fixture uniqueness.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
