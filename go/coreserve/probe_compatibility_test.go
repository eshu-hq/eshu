// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

// TestApplyFloorCompatibility verifies minimum-version compatibility and
// explicit incompatible_floor enforcement across older, exact, newer-additive,
// and breaking-floor database states.
func TestApplyFloorCompatibility(t *testing.T) {
	const (
		embeddedPath = "go/internal/storage/postgres/migrations/550_drop_fact_work_items_reducer_conflict_claim_idx.sql"
		additivePath = "go/internal/storage/postgres/migrations/998_future_additive.sql"
		breakingPath = "go/internal/storage/postgres/migrations/999_breaking_drop.sql"
	)
	embedded := map[string]bool{embeddedPath: true}

	t.Run("older DB missing required migration stays incompatible", func(t *testing.T) {
		in := AdminMutationSchemaReport{
			LedgerRead:         true,
			MigrationsExpected: 1,
			MigrationsMissing:  1,
			Findings: []AdminMutationSchemaFinding{
				{Kind: AdminMutationFindingMigrationMissing, Migration: embeddedPath},
			},
		}
		got := applyFloorCompatibility(in, nil, embedded)
		if got.Verdict() != AdminMutationSchemaIncompatible {
			t.Fatalf("verdict = %q, want incompatible", got.Verdict())
		}
		if !reflect.DeepEqual(got.Findings, in.Findings) {
			t.Fatalf("findings = %+v, want %+v", got.Findings, in.Findings)
		}
	})

	t.Run("exact DB passes", func(t *testing.T) {
		in := AdminMutationSchemaReport{LedgerRead: true, MigrationsExpected: 1}
		got := applyFloorCompatibility(in, nil, embedded)
		if got.Verdict() != AdminMutationSchemaCompatible || len(got.Findings) != 0 {
			t.Fatalf("got %+v, want compatible with no findings", got)
		}
	})

	t.Run("newer additive DB passes and preserves observational count", func(t *testing.T) {
		in := AdminMutationSchemaReport{
			LedgerRead:             true,
			MigrationsExpected:     1,
			MigrationsUnrecognized: 1,
			Findings: []AdminMutationSchemaFinding{
				{Kind: AdminMutationFindingMigrationUnrecognized, Migration: additivePath},
			},
		}
		got := applyFloorCompatibility(in, nil, embedded)
		if got.Verdict() != AdminMutationSchemaCompatible || got.Findings != nil {
			t.Fatalf("got %+v, want compatible with nil findings", got)
		}
		if got.MigrationsUnrecognized != 1 {
			t.Fatalf("MigrationsUnrecognized = %d, want 1", got.MigrationsUnrecognized)
		}
	})

	t.Run("breaking floor above ceiling fails closed", func(t *testing.T) {
		in := AdminMutationSchemaReport{
			LedgerRead:             true,
			MigrationsExpected:     1,
			MigrationsUnrecognized: 1,
			Findings: []AdminMutationSchemaFinding{
				{Kind: AdminMutationFindingMigrationUnrecognized, Migration: breakingPath},
			},
		}
		rows := []ledgerVariantRow{{path: breakingPath, hasApplied: false, hasFloor: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		want := []AdminMutationSchemaFinding{
			{Kind: AdminMutationFindingIncompatibleFloor, Migration: breakingPath},
		}
		if got.Verdict() != AdminMutationSchemaIncompatible || !reflect.DeepEqual(got.Findings, want) {
			t.Fatalf("got verdict=%q findings=%+v, want incompatible %+v", got.Verdict(), got.Findings, want)
		}
		if got.MigrationsUnrecognized != 0 {
			t.Fatalf("MigrationsUnrecognized = %d, want 0 for marker-only floor row", got.MigrationsUnrecognized)
		}
	})

	t.Run("breaking floor satisfied by embedded migration passes", func(t *testing.T) {
		in := AdminMutationSchemaReport{LedgerRead: true, MigrationsExpected: 1}
		rows := []ledgerVariantRow{{path: embeddedPath, hasApplied: true, hasFloor: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		if got.Verdict() != AdminMutationSchemaCompatible || got.Findings != nil {
			t.Fatalf("got %+v, want compatible with nil findings", got)
		}
	})

	t.Run("embedded floor marker without applied receipt fails closed as missing", func(t *testing.T) {
		in := AdminMutationSchemaReport{LedgerRead: true, MigrationsExpected: 1}
		rows := []ledgerVariantRow{{path: embeddedPath, hasApplied: false, hasFloor: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		want := []AdminMutationSchemaFinding{
			{Kind: AdminMutationFindingMigrationMissing, Migration: embeddedPath},
		}
		if got.Verdict() != AdminMutationSchemaIncompatible || !reflect.DeepEqual(got.Findings, want) {
			t.Fatalf("got verdict=%q findings=%+v, want incompatible %+v", got.Verdict(), got.Findings, want)
		}
		if got.MigrationsMissing != 1 {
			t.Fatalf("MigrationsMissing = %d, want 1", got.MigrationsMissing)
		}
	})

	t.Run("idempotent when parent already emitted incompatible_floor", func(t *testing.T) {
		in := AdminMutationSchemaReport{
			LedgerRead:         true,
			MigrationsExpected: 1,
			Findings: []AdminMutationSchemaFinding{
				{Kind: AdminMutationFindingIncompatibleFloor, Migration: breakingPath},
			},
		}
		rows := []ledgerVariantRow{{path: breakingPath, hasApplied: false, hasFloor: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		if got.Verdict() != AdminMutationSchemaIncompatible || !reflect.DeepEqual(got.Findings, in.Findings) {
			t.Fatalf("got %+v, want idempotent %+v", got.Findings, in.Findings)
		}
	})

	t.Run("unknown variant on unembedded path is never dropped and fails closed", func(t *testing.T) {
		in := AdminMutationSchemaReport{
			LedgerRead:             true,
			MigrationsExpected:     1,
			MigrationsUnrecognized: 2,
			Findings: []AdminMutationSchemaFinding{
				{Kind: AdminMutationFindingMigrationUnrecognized, Migration: additivePath},
				{Kind: AdminMutationFindingMigrationUnrecognized, Migration: breakingPath},
			},
		}
		rows := []ledgerVariantRow{{path: breakingPath, hasApplied: false, hasUnknownVariant: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		want := []AdminMutationSchemaFinding{
			{Kind: AdminMutationFindingMigrationUnrecognized, Migration: breakingPath},
		}
		if got.Verdict() != AdminMutationSchemaUnknown || !reflect.DeepEqual(got.Findings, want) {
			t.Fatalf("got verdict=%q findings=%+v, want unknown %+v", got.Verdict(), got.Findings, want)
		}
		if got.MigrationsUnrecognized != 2 {
			t.Fatalf("MigrationsUnrecognized = %d, want 2", got.MigrationsUnrecognized)
		}
	})

	t.Run("unknown variant on embedded path without applied receipt fails closed as missing and unrecognized", func(t *testing.T) {
		// Pre-re-pin parent treated unknown variant as applied, emitting no findings.
		in := AdminMutationSchemaReport{LedgerRead: true, MigrationsExpected: 1}
		rows := []ledgerVariantRow{{path: embeddedPath, hasApplied: false, hasUnknownVariant: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		want := []AdminMutationSchemaFinding{
			{Kind: AdminMutationFindingMigrationMissing, Migration: embeddedPath},
			{Kind: AdminMutationFindingMigrationUnrecognized, Migration: embeddedPath},
		}
		if got.Verdict() != AdminMutationSchemaIncompatible || !reflect.DeepEqual(got.Findings, want) {
			t.Fatalf("got verdict=%q findings=%+v, want incompatible %+v", got.Verdict(), got.Findings, want)
		}
		if got.MigrationsMissing != 1 || got.MigrationsUnrecognized != 1 {
			t.Fatalf("totals missing=%d unrecognized=%d, want 1 each", got.MigrationsMissing, got.MigrationsUnrecognized)
		}

		// Idempotent when post-re-pin parent already emitted both findings.
		again := applyFloorCompatibility(got, rows, embedded)
		if !reflect.DeepEqual(again, got) {
			t.Fatalf("post-re-pin reconciliation differed:\n got  %+v\n want %+v", again, got)
		}
	})

	t.Run("unknown variant alongside embedded applied receipt still fails closed", func(t *testing.T) {
		in := AdminMutationSchemaReport{LedgerRead: true, MigrationsExpected: 1}
		rows := []ledgerVariantRow{{path: embeddedPath, hasApplied: true, hasUnknownVariant: true}}
		got := applyFloorCompatibility(in, rows, embedded)
		want := []AdminMutationSchemaFinding{
			{Kind: AdminMutationFindingMigrationUnrecognized, Migration: embeddedPath},
		}
		if got.Verdict() != AdminMutationSchemaUnknown || !reflect.DeepEqual(got.Findings, want) {
			t.Fatalf("got verdict=%q findings=%+v, want unknown %+v", got.Verdict(), got.Findings, want)
		}
		if got.MigrationsMissing != 0 || got.MigrationsUnrecognized != 1 {
			t.Fatalf("totals missing=%d unrecognized=%d, want 0 and 1", got.MigrationsMissing, got.MigrationsUnrecognized)
		}
	})
}

type floorStubConnector struct {
	rows   []ledgerVariantRow
	txErr  error
	gotOpt driver.TxOptions
}

func (c *floorStubConnector) Connect(context.Context) (driver.Conn, error) {
	return &floorStubConn{c: c}, nil
}
func (c *floorStubConnector) Driver() driver.Driver { return nil }

type floorStubConn struct{ c *floorStubConnector }

func (s *floorStubConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (s *floorStubConn) Close() error                        { return nil }
func (s *floorStubConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }
func (s *floorStubConn) BeginTx(_ context.Context, opts driver.TxOptions) (driver.Tx, error) {
	s.c.gotOpt = opts
	if s.c.txErr != nil {
		return nil, s.c.txErr
	}
	return floorStubTx{}, nil
}

func (s *floorStubConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if !strings.Contains(query, "public.eshu_schema_migrations") ||
		!strings.Contains(query, "variant NOT IN ($1, $2, $3)") ||
		len(args) != 3 ||
		args[0].Value != probeFullVariant ||
		args[1].Value != probeDeferredVariant ||
		args[2].Value != AdminMutationIncompatibleFloorVariant {
		return nil, errors.New("unexpected floor query or args")
	}
	return &floorStubRows{rows: s.c.rows}, nil
}

type floorStubTx struct{}

func (floorStubTx) Commit() error   { return nil }
func (floorStubTx) Rollback() error { return nil }

type floorStubRows struct {
	rows []ledgerVariantRow
	idx  int
}

func (r *floorStubRows) Columns() []string {
	return []string{"path", "has_applied", "has_floor", "has_unknown_variant"}
}
func (r *floorStubRows) Close() error { return nil }
func (r *floorStubRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	dest[0] = r.rows[r.idx].path
	dest[1] = r.rows[r.idx].hasApplied
	dest[2] = r.rows[r.idx].hasFloor
	dest[3] = r.rows[r.idx].hasUnknownVariant
	r.idx++
	return nil
}

// TestReadNonAppliedLedgerRowsUsesReadOnlyRepeatableReadTx verifies the ledger
// variant query opens a read-only repeatable-read transaction, reads rows
// cleanly, and wraps driver errors with bounded fixed text.
func TestReadNonAppliedLedgerRowsUsesReadOnlyRepeatableReadTx(t *testing.T) {
	conn := &floorStubConnector{
		rows: []ledgerVariantRow{
			{path: "999_breaking.sql", hasApplied: true, hasFloor: true},
			{path: "999_unknown.sql", hasApplied: false, hasUnknownVariant: true},
		},
	}
	db := sql.OpenDB(conn)
	t.Cleanup(func() { _ = db.Close() })

	got, err := readNonAppliedLedgerRows(context.Background(), db)
	if err != nil {
		t.Fatalf("readNonAppliedLedgerRows: %v", err)
	}
	if !conn.gotOpt.ReadOnly || conn.gotOpt.Isolation != driver.IsolationLevel(sql.LevelRepeatableRead) {
		t.Fatalf("tx opts = %+v, want ReadOnly repeatable read", conn.gotOpt)
	}
	if !reflect.DeepEqual(got, conn.rows) {
		t.Fatalf("rows = %+v, want %+v", got, conn.rows)
	}

	sentinel := errors.New("boom secret 127.0.0.1")
	failConn := &floorStubConnector{txErr: sentinel}
	failDB := sql.OpenDB(failConn)
	t.Cleanup(func() { _ = failDB.Close() })
	_, err = readNonAppliedLedgerRows(context.Background(), failDB)
	if !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped sentinel", err)
	}
	if !strings.HasPrefix(err.Error(), "schema probe: ") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("err text %q is not bounded fixed text", err.Error())
	}
}
