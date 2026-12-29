// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownerstore_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/graph/owner"
)

// backfillDB adds db.Beginner to fake.ExecQueryer for
// GraphNodeOwnerBackfillDB, reusing the fake's existing
// BeginReadOnlyRepeatableRead recording (BeginReadOnlyRepeatableReadCalls,
// Execs, Queries) so this test's assertions read the same fields every other
// fake.ExecQueryer-based test in this package tree uses.
type backfillDB struct {
	*fake.ExecQueryer
}

func (d *backfillDB) Begin(ctx context.Context) (db.Transaction, error) {
	return d.BeginReadOnlyRepeatableRead(ctx)
}

func TestGraphNodeOwnerBackfillStateMigrationDeclaresDurableMarker(t *testing.T) {
	t.Parallel()

	ddl := baselineSQLForTest()
	for _, want := range []string{
		"CREATE TABLE IF NOT EXISTS graph_node_owner_backfill_state",
		"backfill_key text NOT NULL",
		"completed_at timestamp with time zone NOT NULL",
	} {
		if !strings.Contains(ddl, want) {
			t.Fatalf("backfill state migration missing %q:\n%s", want, ddl)
		}
	}
}

func TestGraphNodeOwnerBackfillStoreSeedUsesLockedMaxUpsert(t *testing.T) {
	t.Parallel()

	database := &backfillDB{ExecQueryer: &fake.ExecQueryer{}}
	store := ownerstore.NewGraphNodeOwnerBackfillStore(database)
	now := time.Date(2026, time.July, 21, 15, 0, 0, 0, time.UTC)
	entries := []ownerstore.GraphNodeOwnerEntry{{
		UID:            "uid-a",
		SourceOrderKey: "0001-01-01T00:00:00.000000000Z|fact-a",
		WinningRow:     json.RawMessage(`{"uid":"uid-a","source_fact_id":"fact-a"}`),
	}}

	if err := store.SeedExistingGraphNodeOwners(context.Background(), entries, now); err != nil {
		t.Fatalf("SeedExistingGraphNodeOwners() error = %v, want nil", err)
	}
	if got, want := database.BeginReadOnlyRepeatableReadCalls, 1; got != want {
		t.Fatalf("begin calls = %d, want %d", got, want)
	}
	if got, want := len(database.Execs), 2; got != want {
		t.Fatalf("exec calls = %d, want %d (lock + max upsert)", got, want)
	}
	if database.Execs[0].Query != ownerstore.GraphNodeOwnerAcquireLocksSQL {
		t.Fatalf("first statement did not acquire the shared per-uid locks:\n%s", database.Execs[0].Query)
	}
	if !strings.Contains(database.Execs[1].Query, ownerstore.GraphNodeOwnerUpsertSuffix) {
		t.Fatalf("seed did not use the monotonic owner max-upsert:\n%s", database.Execs[1].Query)
	}
}

func TestGraphNodeOwnerBackfillStoreStateQueriesUseStableKey(t *testing.T) {
	t.Parallel()

	database := &backfillDB{ExecQueryer: &fake.ExecQueryer{
		QueryResponses: []fake.Rows{{}},
	}}
	store := ownerstore.NewGraphNodeOwnerBackfillStore(database)
	complete, err := store.IsCloudResourceBackfillComplete(context.Background())
	if err != nil {
		t.Fatalf("IsCloudResourceBackfillComplete() error = %v", err)
	}
	if complete {
		t.Fatal("IsCloudResourceBackfillComplete() = true with no marker")
	}
	if got, want := database.Queries[0].Args[0], ownerstore.CloudResourceOwnerBackfillKey; got != want {
		t.Fatalf("completion key = %v, want %q", got, want)
	}

	now := time.Date(2026, time.July, 21, 15, 5, 0, 0, time.UTC)
	if err := store.MarkCloudResourceBackfillComplete(context.Background(), now); err != nil {
		t.Fatalf("MarkCloudResourceBackfillComplete() error = %v", err)
	}
	mark := database.Execs[len(database.Execs)-1]
	if !strings.Contains(mark.Query, "ON CONFLICT (backfill_key) DO NOTHING") {
		t.Fatalf("completion marker is not idempotent:\n%s", mark.Query)
	}
	if got, want := mark.Args[0], ownerstore.CloudResourceOwnerBackfillKey; got != want {
		t.Fatalf("mark key = %v, want %q", got, want)
	}
}

// baselineSQLForTest returns the joined v1 baseline SQL (001+002+003).
// Wave 2A squash: tests that asserted on a single pre-squash migration
// file now assert on the final baseline shape instead.
func baselineSQLForTest() string {
	var sb strings.Builder
	for _, def := range migrations.BootstrapDefinitions() {
		sb.WriteString(def.SQL)
		sb.WriteByte('\n')
	}
	return sb.String()
}

// baselineStatementsForTest returns the non-PublicOnly baseline
// statements for exec fixtures that used to stitch minimal schemas from
// individual pre-squash migration files.
func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
}

type baselineTestExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
	// Install pg_trgm in public under the shared advisory lock and widen
	// the session search_path to reach it (see the root package helper).
	if q, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var currentSchema string
		if err := q.QueryRowContext(ctx, "SELECT current_schema()").Scan(&currentSchema); err == nil && currentSchema != "" {
			_, _ = exec.ExecContext(ctx, "SET search_path TO "+currentSchema+", public")
		}
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return err
	}
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
