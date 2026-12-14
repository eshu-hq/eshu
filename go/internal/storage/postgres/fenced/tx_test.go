// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fenced_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced/fake"
)

type plainDB struct{}

func (plainDB) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	return nil, errors.New("unexpected query")
}

func (plainDB) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	return nil, errors.New("unexpected exec")
}

func TestScopeTxRequiresTransactionalDatabase(t *testing.T) {
	t.Parallel()
	_, err := fenced.ScopeTx(context.Background(), plainDB{}, "s", "k", "scope", "gen", func(context.Context, db.ExecQueryer) error {
		t.Fatal("body ran without a transaction")
		return nil
	})
	if !errors.Is(err, fenced.ErrTransactionRequired) {
		t.Fatalf("err = %v, want ErrTransactionRequired", err)
	}
}

func TestScopeTxSkipsSupersededGeneration(t *testing.T) {
	t.Parallel()
	database := &fake.DB{ActiveGeneration: "gen-new"}
	superseded, err := fenced.ScopeTx(context.Background(), database, "s", "k", "scope", "gen-old", func(context.Context, db.ExecQueryer) error {
		t.Fatal("body ran for a superseded generation")
		return nil
	})
	if err != nil || !superseded {
		t.Fatalf("superseded=%v err=%v, want true nil", superseded, err)
	}
	if database.Commits != 0 || database.Rollbacks != 1 {
		t.Fatalf("commits=%d rollbacks=%d, want 0 1", database.Commits, database.Rollbacks)
	}
}

func TestScopeTxRunsActiveGenerationAndCommits(t *testing.T) {
	t.Parallel()
	for _, active := range []string{"gen", ""} {
		database := &fake.DB{ActiveGeneration: active}
		ran := false
		superseded, err := fenced.ScopeTx(context.Background(), database, "s", "lock-key", "scope", "gen", func(context.Context, db.ExecQueryer) error {
			ran = true
			return nil
		})
		if err != nil || superseded || !ran {
			t.Fatalf("active=%q superseded=%v err=%v ran=%v", active, superseded, err, ran)
		}
		locks := database.Executed("pg_advisory_xact_lock")
		if len(locks) != 1 || fmt.Sprint(locks[0].Args) != "[lock-key scope]" {
			t.Fatalf("lock statements = %+v", locks)
		}
		if database.Commits != 1 {
			t.Fatalf("commits = %d, want 1", database.Commits)
		}
	}
}

func TestScopeTxRollsBackOnBodyError(t *testing.T) {
	t.Parallel()
	database := &fake.DB{}
	boom := errors.New("boom")
	_, err := fenced.ScopeTx(context.Background(), database, "s", "k", "scope", "gen", func(context.Context, db.ExecQueryer) error {
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want wrapped boom", err)
	}
	if database.Commits != 0 || database.Rollbacks != 1 {
		t.Fatalf("commits=%d rollbacks=%d, want 0 1", database.Commits, database.Rollbacks)
	}
}

func TestExecUpsertsBatches(t *testing.T) {
	t.Parallel()
	table := fenced.Table{
		Name: "demo", Keys: []string{"scope_id", "k"},
		Columns:          []fenced.Column{{Name: "scope_id"}, {Name: "k"}, {Name: "generation_id"}, {Name: "fencing_token", Type: fenced.Bigint}, {Name: "observed_at", Type: fenced.Timestamp}},
		RowUpdatedColumn: "updated_at",
	}
	rows := make([][]string, 2*fenced.BatchSize+3)
	for i := range rows {
		rows[i] = []string{"s", fmt.Sprint(i), "g", "1", "2026-12-01T00:00:00Z"}
	}
	database := &fake.DB{}
	n, err := fenced.ExecUpserts(context.Background(), database, table, rows)
	if err != nil || n != int64(len(rows)) {
		t.Fatalf("upserted=%d err=%v", n, err)
	}
	if got := len(database.Executed("INSERT INTO demo")); got != 3 {
		t.Fatalf("statements = %d, want 3", got)
	}
	deleted, err := fenced.ExecDeletes(context.Background(), database, table, "s", [][]string{{"k1", "g", "1", "2026-12-01T00:00:00Z"}})
	if err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
}
