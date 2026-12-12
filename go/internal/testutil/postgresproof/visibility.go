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

// VisibilityWaitTimeout bounds WaitAllVisible, VACUUM attempts included. It is
// meant for one small proof table: about sixty polls leave room for a snapshot
// that lasts a few seconds to end, and it stays well inside a live proof's
// minutes-long context. A heap still not covered after it fails the test with
// the holder report instead of running plan assertions against an unset
// visibility map.
const VisibilityWaitTimeout = 15 * time.Second

// visibilityPollInterval is the pause between VACUUM attempts in
// WaitAllVisible. The proof tables are small, so a VACUUM is cheap and a
// short pause keeps a transient snapshot holder from costing a whole second.
const visibilityPollInterval = 250 * time.Millisecond

var visibilityTablePattern = regexp.MustCompile(`^[a-z_][a-z0-9_]*(\.[a-z_][a-z0-9_]*)?$`)

// visibilityStats is the visibility-map coverage pg_class reports for one
// heap after a VACUUM.
type visibilityStats struct {
	RelPages      int
	RelAllVisible int
	RelTuples     float64
}

// Covered reports whether the heap has pages and every page is all-visible,
// the precondition for an index-only scan that skips the heap.
func (s visibilityStats) Covered() bool {
	return s.RelPages > 0 && s.RelAllVisible >= s.RelPages
}

// visibilityProbe is the database work one visibility wait performs, split out
// so the wait loop is testable without a server.
type visibilityProbe struct {
	check  func(context.Context) error
	vacuum func(context.Context) error
	stats  func(context.Context) (visibilityStats, error)
	report func(context.Context) string
}

// WaitAllVisible runs VACUUM ANALYZE on table until pg_class reports every
// heap page all-visible, so an index-only scan can skip the heap, or until
// VisibilityWaitTimeout. One VACUUM is not a guarantee: for example, it cannot
// mark a page all-visible while another backend in the same database holds a
// snapshot older than the page's rows. On timeout, query failure, or
// cancellation it fails t with the VisibilityDiagnostics report, rather than
// letting the planner choose a Seq Scan and surface the problem as a plan
// mismatch. table is a lower-case identifier, optionally schema-qualified,
// naming an ordinary table or materialized view; any other relation kind fails
// t before the first VACUUM.
func WaitAllVisible(ctx context.Context, t testing.TB, db *sql.DB, table string) {
	t.Helper()
	if err := validateVisibilityTable(table); err != nil {
		t.Fatalf("WaitAllVisible: %v", err)
	}
	probe := visibilityProbe{
		check: func(ctx context.Context) error {
			var relkind string
			if err := db.QueryRowContext(ctx, `SELECT relkind::text FROM pg_class WHERE oid = $1::regclass`, table).
				Scan(&relkind); err != nil {
				return fmt.Errorf("read pg_class relkind: %w", err)
			}
			return checkVisibilityRelkind(table, relkind)
		},
		vacuum: func(ctx context.Context) error {
			if _, err := db.ExecContext(ctx, "VACUUM ANALYZE "+quoteQualifiedName(table)); err != nil {
				return fmt.Errorf("vacuum analyze: %w", err)
			}
			return nil
		},
		stats: func(ctx context.Context) (visibilityStats, error) {
			return readVisibilityStats(ctx, db, table)
		},
		report: func(ctx context.Context) string {
			return VisibilityDiagnostics(ctx, t, db, table)
		},
	}
	if err := waitAllVisible(ctx, probe, table, VisibilityWaitTimeout, visibilityPollInterval); err != nil {
		t.Fatalf("%v", err)
	}
}

// waitAllVisible polls probe until the heap is covered. It checks the
// relation kind before the first VACUUM and starts no VACUUM once the wait's
// context has ended. Every error it returns ends with probe.report.
func waitAllVisible(ctx context.Context, probe visibilityProbe, table string, timeout, interval time.Duration) error {
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// ended builds the error for a wait whose context is done; lastErr is the
	// failure of the attempt the deadline interrupted, if any.
	ended := func(lastErr error) error {
		if cause := ctx.Err(); cause != nil {
			return fmt.Errorf("visibility wait on %s cancelled: %w\n%s", table, cause, probe.report(ctx))
		}
		if lastErr != nil {
			return fmt.Errorf("visibility map of %s not fully covered after %s; last attempt: %w\n%s",
				table, timeout, lastErr, probe.report(ctx))
		}
		return fmt.Errorf("visibility map of %s not fully covered after %s\n%s", table, timeout, probe.report(ctx))
	}
	if waitCtx.Err() != nil {
		return ended(nil)
	}
	if err := probe.check(waitCtx); err != nil {
		if waitCtx.Err() != nil {
			return ended(err)
		}
		return fmt.Errorf("visibility wait on %s: %w\n%s", table, err, probe.report(ctx))
	}
	for waitCtx.Err() == nil {
		err := probe.vacuum(waitCtx)
		var stats visibilityStats
		if err == nil {
			stats, err = probe.stats(waitCtx)
		}
		switch {
		case err == nil && stats.Covered():
			return nil
		case err == nil:
			select {
			case <-waitCtx.Done():
			case <-time.After(interval):
			}
		case waitCtx.Err() == nil:
			return fmt.Errorf("visibility wait on %s: %w\n%s", table, err, probe.report(ctx))
		default:
			return ended(err)
		}
	}
	return ended(nil)
}

// quoteQualifiedName quotes each dot-separated part of a name that
// validateVisibilityTable accepted, so a reserved word such as "user" still
// names the table.
func quoteQualifiedName(name string) string {
	parts := strings.Split(name, ".")
	for i, part := range parts {
		parts[i] = quoteIdentifier(part)
	}
	return strings.Join(parts, ".")
}

func validateVisibilityTable(table string) error {
	if !visibilityTablePattern.MatchString(table) {
		return fmt.Errorf("table %q is not a lower-case [schema.]identifier", table)
	}
	return nil
}

// checkVisibilityRelkind accepts only relations with a heap of their own. A
// partitioned parent ('p') has no pages, so it could never read as covered.
func checkVisibilityRelkind(table, relkind string) error {
	if relkind != "r" && relkind != "m" {
		return fmt.Errorf("%s has relkind %q: visibility coverage applies only to ordinary tables and materialized views",
			table, relkind)
	}
	return nil
}

func readVisibilityStats(ctx context.Context, db *sql.DB, table string) (visibilityStats, error) {
	var (
		relkind string
		stats   visibilityStats
	)
	if err := db.QueryRowContext(ctx, `SELECT relkind::text, relpages, relallvisible, reltuples::float8
FROM pg_class WHERE oid = $1::regclass`, table).
		Scan(&relkind, &stats.RelPages, &stats.RelAllVisible, &stats.RelTuples); err != nil {
		return visibilityStats{}, fmt.Errorf("read pg_class coverage: %w", err)
	}
	if err := checkVisibilityRelkind(table, relkind); err != nil {
		return visibilityStats{}, err
	}
	return stats, nil
}
