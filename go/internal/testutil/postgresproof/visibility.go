// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
)

// visibilityPollInterval is the pause between VACUUM attempts in
// WaitAllVisible. The proof tables are small, so a VACUUM is cheap and a
// short pause keeps a transient snapshot holder from costing a whole second.
const visibilityPollInterval = 250 * time.Millisecond

var visibilityTablePattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?$`)

// VisibilityStats is the visibility-map coverage pg_class reports for one
// heap after a VACUUM.
type VisibilityStats struct {
	RelPages      int
	RelAllVisible int
	RelTuples     float64
}

// Covered reports whether the heap has pages and every page is all-visible,
// the precondition for an index-only scan that skips the heap.
func (s VisibilityStats) Covered() bool {
	return s.RelPages > 0 && s.RelAllVisible >= s.RelPages
}

// snapshotHolder is one backend whose snapshot can hold back the xmin horizon
// VACUUM uses to decide that a page is all-visible.
type snapshotHolder struct {
	PID         int
	Database    string
	BackendType string
	State       string
	BackendXmin string
	Query       string
}

// WaitAllVisible runs VACUUM ANALYZE on table until pg_class reports every
// heap page all-visible, so an index-only scan can skip the heap, or until
// timeout. VACUUM cannot mark a page all-visible while another backend in the
// same database holds a snapshot older than the page's rows (an autovacuum
// worker, a leaked transaction, a parallel proof), so one VACUUM is not a
// guarantee. On timeout it fails t with the pg_class coverage and every other
// backend holding a snapshot, rather than letting the planner choose a Seq
// Scan and surface the cause as a misleading plan mismatch. table is a
// lower-case identifier, optionally schema-qualified.
func WaitAllVisible(ctx context.Context, t testing.TB, db *sql.DB, table string, timeout time.Duration) {
	t.Helper()
	if err := validateVisibilityTable(table); err != nil {
		t.Fatalf("WaitAllVisible: %v", err)
	}
	deadline := time.Now().Add(timeout)
	for {
		if _, err := db.ExecContext(ctx, "VACUUM ANALYZE "+table); err != nil {
			t.Fatalf("vacuum analyze %s: %v", table, err)
		}
		stats, err := readVisibilityStats(ctx, db, table)
		if err != nil {
			t.Fatalf("read visibility coverage of %s: %v", table, err)
		}
		if stats.Covered() {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("visibility map of %s not fully covered after %s; an older snapshot blocks VACUUM:\n%s",
				table, timeout, VisibilityDiagnostics(ctx, t, db, table))
		}
		select {
		case <-ctx.Done():
			t.Fatalf("visibility wait on %s cancelled: %v\n%s", table, ctx.Err(), VisibilityDiagnostics(context.Background(), t, db, table))
		case <-time.After(visibilityPollInterval):
		}
	}
}

// VisibilityDiagnostics returns the pg_class visibility coverage of table and
// every other backend that holds a snapshot, for a failing plan assertion to
// log next to the plan. It never fails t: a diagnostics query that cannot run
// is reported inside the returned text.
func VisibilityDiagnostics(ctx context.Context, t testing.TB, db *sql.DB, table string) string {
	t.Helper()
	if err := validateVisibilityTable(table); err != nil {
		return fmt.Sprintf("visibility diagnostics unavailable: %v", err)
	}
	stats, statsErr := readVisibilityStats(ctx, db, table)
	holders, holdersErr := readSnapshotHolders(ctx, db)
	report := formatVisibilityReport(table, stats, holders)
	if statsErr != nil {
		report += fmt.Sprintf("\npg_class read failed: %v", statsErr)
	}
	if holdersErr != nil {
		report += fmt.Sprintf("\npg_stat_activity read failed: %v", holdersErr)
	}
	return report
}

func validateVisibilityTable(table string) error {
	if !visibilityTablePattern.MatchString(table) {
		return fmt.Errorf("table %q is not a lower-case [schema.]identifier", table)
	}
	return nil
}

func readVisibilityStats(ctx context.Context, db *sql.DB, table string) (VisibilityStats, error) {
	var stats VisibilityStats
	err := db.QueryRowContext(ctx, `SELECT relpages, relallvisible, reltuples::float8
FROM pg_class WHERE oid = $1::regclass AND relkind IN ('r', 'p')`, table).
		Scan(&stats.RelPages, &stats.RelAllVisible, &stats.RelTuples)
	return stats, err
}

func readSnapshotHolders(ctx context.Context, db *sql.DB) ([]snapshotHolder, error) {
	rows, err := db.QueryContext(ctx, `SELECT pid, COALESCE(datname, ''), COALESCE(backend_type, ''),
       COALESCE(state, ''), backend_xmin::text, left(COALESCE(query, ''), 120)
FROM pg_stat_activity
WHERE backend_xmin IS NOT NULL AND pid <> pg_backend_pid()
ORDER BY age(backend_xmin) DESC NULLS LAST`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var holders []snapshotHolder
	for rows.Next() {
		var h snapshotHolder
		if err := rows.Scan(&h.PID, &h.Database, &h.BackendType, &h.State, &h.BackendXmin, &h.Query); err != nil {
			return holders, err
		}
		holders = append(holders, h)
	}
	return holders, rows.Err()
}

func formatVisibilityReport(table string, stats VisibilityStats, holders []snapshotHolder) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pg_class %s: relpages=%d relallvisible=%d reltuples=%.0f",
		table, stats.RelPages, stats.RelAllVisible, stats.RelTuples)
	if len(holders) == 0 {
		b.WriteString("\nno other backend holds a snapshot (backend_xmin IS NULL for every other pg_stat_activity row)")
		return b.String()
	}
	b.WriteString("\nbackends holding a snapshot (oldest first):")
	for _, h := range holders {
		fmt.Fprintf(&b, "\n  pid=%d datname=%s backend_type=%s state=%s backend_xmin=%s query=%q",
			h.PID, h.Database, h.BackendType, h.State, h.BackendXmin, h.Query)
	}
	return b.String()
}
