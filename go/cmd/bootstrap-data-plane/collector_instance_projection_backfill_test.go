// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"testing"

	workflowcontrol "github.com/eshu-hq/eshu/go/internal/storage/postgres/workflow/control"
)

const projectionListQueryMarker = "FROM collector_instances\nWHERE NOT projection_current"

func projectionBackfillRun(
	t *testing.T,
	db *fakeBootstrapDB,
	applyPg applyPostgresFn,
	opts ...runOption,
) (*bool, error) {
	t.Helper()
	neo4jOpened := false
	err := run(
		context.Background(),
		func(string) string { return "" },
		testLogger(t),
		func(context.Context, func(string) string) (bootstrapDB, error) { return db, nil },
		applyPg,
		func(ctx context.Context, getenv func(string) string) (neo4jDeps, error) {
			neo4jOpened = true
			return noopNeo4j(ctx, getenv)
		},
		noopApplyNeo4j,
		opts...,
	)
	return &neo4jOpened, err
}

// TestRunBackfillsCollectorInstanceProjectionsRightAfterPostgresSchema pins the
// #11755 wiring: the production options run the owner-role backfill over the
// same connection immediately after the schema apply and before any graph
// work, and a rerun over current rows is a one-read no-op.
func TestRunBackfillsCollectorInstanceProjectionsRightAfterPostgresSchema(t *testing.T) {
	t.Parallel()

	db := &fakeBootstrapDB{}
	order := []string{}
	_, err := projectionBackfillRun(t, db, func(context.Context, bootstrapExecutor) error {
		order = append(order, "schema")
		if len(db.queries) != 0 {
			t.Fatalf("backfill read %d times before the schema applied", len(db.queries))
		}
		return nil
	}, productionRunOptions()...)
	if err != nil {
		t.Fatalf("run() error = %v", err)
	}
	if len(order) != 1 || len(db.queries) == 0 || !strings.Contains(db.queries[0].query, projectionListQueryMarker) {
		t.Fatalf("order = %v, first query = %v, want the not-current sweep read straight after the schema", order, db.queries)
	}
	for _, call := range db.execs {
		if strings.Contains(call.query, "UPDATE collector_instances") {
			t.Fatalf("backfill over current rows wrote %q, want a no-op", call.query)
		}
	}
}

// TestRunSkipsBackfillWhenPostgresSchemaFails pins that a refused schema apply
// stops before the backfill touches any row.
func TestRunSkipsBackfillWhenPostgresSchemaFails(t *testing.T) {
	t.Parallel()

	db := &fakeBootstrapDB{}
	boom := errors.New("schema refused")
	_, err := projectionBackfillRun(t, db, func(context.Context, bootstrapExecutor) error { return boom }, productionRunOptions()...)
	if !errors.Is(err, boom) || len(db.queries) != 0 {
		t.Fatalf("run() error = %v after %d reads, want the schema error and no backfill read", err, len(db.queries))
	}
}

// TestRunFailsClosedWhenBackfillSuppressedRowsRemain pins the non-owner exit:
// a row the migration 254 fence still drops makes run return the typed error
// before any graph step, so bootstrap-data-plane exits non-zero.
func TestRunFailsClosedWhenBackfillSuppressedRowsRemain(t *testing.T) {
	t.Parallel()

	db := &fakeBootstrapDB{queryRows: []fakeBootstrapRows{
		{rows: [][]any{{"owned", `{}`, sql.NullString{}}}},
		{rows: [][]any{{true}}},
		{rows: [][]any{{int64(1)}}},
		{},
	}}
	neo4jOpened, err := projectionBackfillRun(t, db, func(context.Context, bootstrapExecutor) error { return nil }, productionRunOptions()...)
	if !errors.Is(err, workflowcontrol.ErrCollectorInstanceProjectionBackfillSuppressed) {
		t.Fatalf("run() error = %v, want ErrCollectorInstanceProjectionBackfillSuppressed", err)
	}
	var typed *workflowcontrol.CollectorInstanceProjectionBackfillSuppressedError
	if !errors.As(err, &typed) || typed.Suppressed != 1 {
		t.Fatalf("run() error = %v, want the typed error with suppressed=1", err)
	}
	if *neo4jOpened || !db.closed {
		t.Fatalf("neo4j opened = %t, database closed = %t; want no graph work and a closed database", *neo4jOpened, db.closed)
	}
}

// TestRunWithoutBackfillOptionKeepsExistingBehavior pins the default: run
// with no options reads nothing beyond the graph marker, so existing fakes keep
// their query order.
func TestRunWithoutBackfillOptionKeepsExistingBehavior(t *testing.T) {
	t.Parallel()

	db := &fakeBootstrapDB{}
	if _, err := projectionBackfillRun(t, db, func(context.Context, bootstrapExecutor) error { return nil }); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	for _, call := range db.queries {
		if strings.Contains(call.query, projectionListQueryMarker) {
			t.Fatalf("run() without the option read the projection sweep: %q", call.query)
		}
	}
}

// TestBackfillCollectorInstanceProjectionsLogsStructuredCounts pins the
// operator log of the production backfill.
func TestBackfillCollectorInstanceProjectionsLogsStructuredCounts(t *testing.T) {
	t.Parallel()

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	if err := backfillCollectorInstanceProjections(context.Background(), &fakeBootstrapDB{}, logger); err != nil {
		t.Fatalf("backfillCollectorInstanceProjections() error = %v", err)
	}
	for _, want := range []string{"repaired_rows=0", "raced_rows=0", "suppressed_rows=0", "not_current_rows=0", "acked_disabled_not_current_rows=0"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs = %q, want %q", logs.String(), want)
		}
	}
}
