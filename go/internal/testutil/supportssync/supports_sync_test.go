// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supportssync

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/factwrite"
	storagepostgres "github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

// The fakes below stand in for the database at the db.* seams the sync
// already uses, so the chunking, the tombstone delete and the caller-owned
// transaction wrapper are pinned without a live Postgres. The live proofs
// keep proving the SQL itself.

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeResult) RowsAffected() (int64, error) { return 0, nil }

type fakeFactRows struct {
	facts []factwrite.VersionedRow
	at    int
}

func (r *fakeFactRows) Next() bool   { r.at++; return r.at <= len(r.facts) }
func (r *fakeFactRows) Err() error   { return nil }
func (r *fakeFactRows) Close() error { return nil }

func (r *fakeFactRows) Scan(dest ...any) error {
	row := r.facts[r.at-1]
	values := []any{
		row.FactID, row.ScopeID, row.GenerationID, row.FactKind, row.StableFactKey,
		row.SchemaVersion, row.CollectorKind, row.SourceConfidence, row.SourceSystem,
		row.SourceFactKey, row.SourceURI, row.SourceRecordID, row.ObservedAt,
		row.IngestedAt, row.FencingToken, row.Payload,
	}
	if len(dest) != len(values) {
		return fmt.Errorf("scan destinations = %d, want %d", len(dest), len(values))
	}
	for i, value := range values {
		switch target := dest[i].(type) {
		case *string:
			*target = value.(string)
		case **string:
			*target = value.(*string)
		case *time.Time:
			*target = value.(time.Time)
		case *int64:
			*target = value.(int64)
		default:
			return fmt.Errorf("scan destination %d has type %T", i, dest[i])
		}
	}
	return nil
}

type fakeSyncQueryer struct {
	facts   []factwrite.VersionedRow
	queries []string
	execs   []string
}

func (q *fakeSyncQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.queries = append(q.queries, query)
	return &fakeFactRows{facts: q.facts}, nil
}

func (q *fakeSyncQueryer) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	q.execs = append(q.execs, query)
	return fakeResult{}, nil
}

type fakeFlagRows struct {
	remaining int
}

func (r *fakeFlagRows) Next() bool {
	if r.remaining == 0 {
		return false
	}
	r.remaining--
	return true
}

func (r *fakeFlagRows) Scan(dest ...any) error {
	*dest[0].(*bool) = true
	return nil
}

func (*fakeFlagRows) Err() error   { return nil }
func (*fakeFlagRows) Close() error { return nil }

type fakeSyncTx struct {
	execs       []string
	upsertSizes []int
	commits     int
	rollbacks   int
}

func (tx *fakeSyncTx) ExecContext(_ context.Context, query string, _ ...any) (sql.Result, error) {
	tx.execs = append(tx.execs, query)
	return fakeResult{}, nil
}

func (tx *fakeSyncTx) QueryContext(_ context.Context, _ string, args ...any) (db.Rows, error) {
	ids, ok := args[0].(*array.StringArray)
	if !ok {
		return nil, fmt.Errorf("first upsert argument = %T, want *array.StringArray", args[0])
	}
	tx.upsertSizes = append(tx.upsertSizes, len(*ids))
	return &fakeFlagRows{remaining: len(*ids)}, nil
}

func (tx *fakeSyncTx) Commit() error   { tx.commits++; return nil }
func (tx *fakeSyncTx) Rollback() error { tx.rollbacks++; return nil }

type fakeSyncBeginner struct {
	tx     *fakeSyncTx
	begins int
}

func (b *fakeSyncBeginner) Begin(context.Context) (db.Transaction, error) {
	b.begins++
	return b.tx, nil
}

func seededFinding(i int) factwrite.VersionedRow {
	return factwrite.VersionedRow{
		FactID: fmt.Sprintf("fact-%04d", i), ScopeID: "scope-a", GenerationID: "gen-a",
		FactKind:      facts.ReducerSupplyChainImpactFindingFactKind,
		StableFactKey: fmt.Sprintf("key-%04d", i), SourceConfidence: "exact",
		Payload: `{"repository_id":"repository:r1"}`,
	}
}

func TestSyncSupportsFromFactsEmptySetStillDeletesTombstones(t *testing.T) {
	t.Parallel()

	queryer := &fakeSyncQueryer{}
	beginner := &fakeSyncBeginner{tx: &fakeSyncTx{}}
	syncSupportsFromFacts(t, context.Background(), queryer,
		storagepostgres.SupplyChainImpactBeginner{Beginner: beginner})

	if beginner.begins != 0 {
		t.Fatalf("begins = %d, want 0 for an empty fact set", beginner.begins)
	}
	if len(queryer.queries) != 1 {
		t.Fatalf("queries = %d, want the one fact listing", len(queryer.queries))
	}
	if len(queryer.execs) != 1 || !strings.Contains(queryer.execs[0], "is_tombstone = TRUE") {
		t.Fatalf("execs = %v, want exactly the tombstone delete", queryer.execs)
	}
}

func TestSyncSupportsFromFactsChunksRowsAndDeletesTombstones(t *testing.T) {
	t.Parallel()

	queryer := &fakeSyncQueryer{}
	for i := 0; i <= supportsSyncChunk; i++ {
		queryer.facts = append(queryer.facts, seededFinding(i))
	}
	tx := &fakeSyncTx{}
	beginner := &fakeSyncBeginner{tx: tx}
	syncSupportsFromFacts(t, context.Background(), queryer,
		storagepostgres.SupplyChainImpactBeginner{Beginner: beginner})

	if beginner.begins != 2 {
		t.Fatalf("begins = %d, want 2 for %d facts at chunk %d", beginner.begins, len(queryer.facts), supportsSyncChunk)
	}
	if len(tx.upsertSizes) != 2 || tx.upsertSizes[0] != supportsSyncChunk || tx.upsertSizes[1] != 1 {
		t.Fatalf("upsert sizes = %v, want [%d 1]", tx.upsertSizes, supportsSyncChunk)
	}
	if tx.commits != 2 {
		t.Fatalf("commits = %d, want one per chunk", tx.commits)
	}
	if len(queryer.execs) != 1 || !strings.Contains(queryer.execs[0], "DELETE FROM supply_chain_impact_finding_supports") {
		t.Fatalf("execs = %v, want the tombstone delete after the chunks", queryer.execs)
	}
}

func TestSyncSupportsChunkSetsWriterGUCAndCommitsEmptyChunk(t *testing.T) {
	t.Parallel()

	tx := &fakeSyncTx{}
	beginner := &fakeSyncBeginner{tx: tx}
	err := syncSupportsChunk(context.Background(),
		storagepostgres.SupplyChainImpactBeginner{Beginner: beginner}, nil)
	if err != nil {
		t.Fatalf("syncSupportsChunk() error = %v", err)
	}
	if beginner.begins != 1 || tx.commits != 1 || len(tx.upsertSizes) != 0 {
		t.Fatalf("begins=%d commits=%d upserts=%v, want 1/1/none", beginner.begins, tx.commits, tx.upsertSizes)
	}
	// The beginner sets the supports-writer GUC transaction-locally; through
	// SyncSupportsFromFactsTx that landing spot is the caller's transaction.
	found := false
	for _, stmt := range tx.execs {
		found = found || strings.Contains(stmt, "set_config('eshu.supply_chain_impact_supports_writer'")
	}
	if !found {
		t.Fatalf("tx execs = %v, want the writer set_config", tx.execs)
	}
}

// TestSupportsSyncOwnTxSharesTheCallerTransaction pins the
// SyncSupportsFromFactsTx wrapper: Begin hands back the caller's own
// transaction and Commit/Rollback are no-ops, so the outer transaction
// stays in charge.
func TestSupportsSyncOwnTxSharesTheCallerTransaction(t *testing.T) {
	t.Parallel()

	own := supportsSyncOwnTx{}
	tx, err := own.Begin(context.Background())
	if err != nil {
		t.Fatalf("Begin() error = %v", err)
	}
	if _, ok := tx.(supportsSyncOwnTx); !ok {
		t.Fatalf("Begin() = %T, want the caller's own supportsSyncOwnTx", tx)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("Commit() error = %v, want the no-op", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("Rollback() error = %v, want the no-op", err)
	}
}
