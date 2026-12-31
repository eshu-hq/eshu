// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgresproof

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"
)

const (
	// visibilityDiagnosticsTimeout bounds the report's queries, which run on
	// failure paths where the test context may already be done.
	visibilityDiagnosticsTimeout = 5 * time.Second
	// visibilityReportMaxRows caps each holder list in the report.
	visibilityReportMaxRows = 20
	// horizonBackendsQuery lists same-database backends that hold a snapshot or
	// transaction ID, plus any attached autovacuum worker even while its
	// backend_xmin is briefly NULL between tables so WaitClearXmin timeouts
	// always name the worker they waited on.
	horizonBackendsQuery = `SELECT pid, COALESCE(backend_type, ''), COALESCE(state, ''),
       COALESCE(backend_xmin::text, ''), COALESCE(backend_xid::text, ''), xact_start, state_change,
       COALESCE(wait_event_type || ':' || wait_event, ''), left(COALESCE(query, ''), 120)
FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()
  AND (backend_xmin IS NOT NULL OR backend_xid IS NOT NULL OR backend_type = 'autovacuum worker')
ORDER BY GREATEST(age(backend_xmin), age(backend_xid)) DESC NULLS LAST, pid
LIMIT $1`
)

// backendHolder is a same-database backend with a snapshot or a transaction ID,
// either of which can hold back the xmin horizon VACUUM uses.
type backendHolder struct {
	pid                                                           int
	backendType, state, backendXmin, backendXid, waitEvent, query string
	xactStart, stateChange                                        sql.NullTime
}

// preparedXact is a prepared transaction of the current database.
type preparedXact struct {
	gid         string
	prepared    time.Time
	transaction string
}

// slotHolder is a replication slot that pins xmin or catalog_xmin.
type slotHolder struct {
	name, slotType, database, xmin, catalogXmin string
	active                                      bool
}

// horizonHolders is what could be read about possible horizon holders.
// failures names each list that could not be read.
type horizonHolders struct {
	backends []backendHolder
	prepared []preparedXact
	slots    []slotHolder
	failures []string
}

// VisibilityDiagnostics returns the pg_class visibility coverage of table and
// the possible horizon holders: same-database backends with a snapshot or
// transaction ID, prepared transactions of this database, and replication
// slots with an xmin or catalog_xmin. It is for a failing assertion to log
// next to the plan. It never fails t: a query that cannot run is reported in
// the returned text. Its queries have their own short deadline, so it still
// works after ctx is done. A physical walsender relaying hot_standby_feedback
// without a slot is not listed.
func VisibilityDiagnostics(ctx context.Context, t testing.TB, db *sql.DB, table string) string {
	t.Helper()
	if err := validateVisibilityTable(table); err != nil {
		return fmt.Sprintf("visibility diagnostics unavailable: %v", err)
	}
	ctx, cancel := diagnosticsContext(ctx)
	defer cancel()
	stats, statsErr := readVisibilityStats(ctx, db, table)
	return formatVisibilityReport(table, stats, statsErr, readHorizonHolders(ctx, db))
}

func diagnosticsContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), visibilityDiagnosticsTimeout)
}

func readHorizonHolders(ctx context.Context, db *sql.DB) horizonHolders {
	var (
		holders horizonHolders
		err     error
	)
	// One row past the cap tells the report that rows were omitted.
	const limit = visibilityReportMaxRows + 1

	holders.backends, err = queryHolders(ctx, db, horizonBackendsQuery, limit, func(rows *sql.Rows, h *backendHolder) error {
		return rows.Scan(&h.pid, &h.backendType, &h.state, &h.backendXmin, &h.backendXid,
			&h.xactStart, &h.stateChange, &h.waitEvent, &h.query)
	})
	if err != nil {
		holders.failures = append(holders.failures, fmt.Sprintf("pg_stat_activity read failed: %v", err))
	}

	holders.prepared, err = queryHolders(ctx, db, `SELECT gid, prepared, transaction::text
FROM pg_prepared_xacts
WHERE database = current_database()
ORDER BY prepared
LIMIT $1`, limit, func(rows *sql.Rows, p *preparedXact) error {
		return rows.Scan(&p.gid, &p.prepared, &p.transaction)
	})
	if err != nil {
		holders.failures = append(holders.failures, fmt.Sprintf("pg_prepared_xacts read failed: %v", err))
	}

	holders.slots, err = queryHolders(ctx, db, `SELECT slot_name, slot_type, COALESCE(database, ''), active,
       COALESCE(xmin::text, ''), COALESCE(catalog_xmin::text, '')
FROM pg_replication_slots
WHERE xmin IS NOT NULL OR catalog_xmin IS NOT NULL
ORDER BY slot_name
LIMIT $1`, limit, func(rows *sql.Rows, s *slotHolder) error {
		return rows.Scan(&s.name, &s.slotType, &s.database, &s.active, &s.xmin, &s.catalogXmin)
	})
	if err != nil {
		holders.failures = append(holders.failures, fmt.Sprintf("pg_replication_slots read failed: %v", err))
	}
	return holders
}

func queryHolders[T any](ctx context.Context, db *sql.DB, query string, limit int, scan func(*sql.Rows, *T) error) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, limit)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		var row T
		if err := scan(rows, &row); err != nil {
			return out, fmt.Errorf("scan: %w", err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("iterate: %w", err)
	}
	return out, nil
}

func formatVisibilityReport(table string, stats visibilityStats, statsErr error, holders horizonHolders) string {
	var b strings.Builder
	if statsErr != nil {
		fmt.Fprintf(&b, "pg_class %s: read failed: %v", table, statsErr)
	} else {
		fmt.Fprintf(&b, "pg_class %s: relpages=%d relallvisible=%d reltuples=%.0f",
			table, stats.RelPages, stats.RelAllVisible, stats.RelTuples)
	}
	b.WriteByte('\n')
	appendHorizonHolders(&b, holders)
	return b.String()
}

func formatHorizonHoldersReport(holders horizonHolders) string {
	var b strings.Builder
	appendHorizonHolders(&b, holders)
	return b.String()
}

func appendHorizonHolders(b *strings.Builder, holders horizonHolders) {
	found := len(holders.backends) + len(holders.prepared) + len(holders.slots)
	if found == 0 && len(holders.failures) == 0 {
		b.WriteString("no same-database snapshot, prepared transaction or slot found; cause not established")
		return
	}
	b.WriteString("possible horizon holders:")
	writeHolderRows(b, "backend", holders.backends, func(h backendHolder) string {
		return fmt.Sprintf("pid=%d backend_type=%s state=%s backend_xmin=%s backend_xid=%s xact_start=%s state_change=%s wait_event=%s query=%q",
			h.pid, h.backendType, h.state, h.backendXmin, h.backendXid,
			formatReportTime(h.xactStart), formatReportTime(h.stateChange), h.waitEvent, h.query)
	})
	writeHolderRows(b, "prepared transaction", holders.prepared, func(p preparedXact) string {
		return fmt.Sprintf("gid=%q transaction=%s prepared=%s",
			p.gid, p.transaction, p.prepared.UTC().Format(time.RFC3339))
	})
	writeHolderRows(b, "replication slot", holders.slots, func(s slotHolder) string {
		return fmt.Sprintf("name=%s slot_type=%s database=%s active=%t xmin=%s catalog_xmin=%s",
			s.name, s.slotType, s.database, s.active, s.xmin, s.catalogXmin)
	})
	for _, failure := range holders.failures {
		b.WriteString("\n  " + failure)
	}
}

func writeHolderRows[T any](b *strings.Builder, kind string, rows []T, format func(T) string) {
	for i, row := range rows {
		if i == visibilityReportMaxRows {
			fmt.Fprintf(b, "\n  more %s rows omitted", kind)
			return
		}
		fmt.Fprintf(b, "\n  %s %s", kind, format(row))
	}
}

func formatReportTime(at sql.NullTime) string {
	if !at.Valid {
		return "NULL"
	}
	return at.Time.UTC().Format(time.RFC3339)
}
