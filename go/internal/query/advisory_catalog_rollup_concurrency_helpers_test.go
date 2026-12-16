// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/advisory"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/advisory/rollup"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
)

func explainPreparedPlan(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	name, planMode, querySQL string,
	args ...any,
) string {
	t.Helper()
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open explain conn (%s): %v", name, err)
	}
	defer func() { _ = conn.Close() }()

	tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin explain tx (%s): %v", name, err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = "+planMode); err != nil {
		t.Fatalf("set plan_cache_mode=%s (%s): %v", planMode, name, err)
	}
	prepSQL := "PREPARE rollup_explain_stmt AS " + querySQL
	if _, err := tx.ExecContext(ctx, prepSQL); err != nil {
		t.Fatalf("PREPARE (%s): %v\nSQL:\n%s", name, err, querySQL)
	}
	defer func() { _, _ = tx.ExecContext(ctx, "DEALLOCATE rollup_explain_stmt") }()

	execStmt := "EXPLAIN (ANALYZE, BUFFERS) EXECUTE rollup_explain_stmt"
	if len(args) > 0 {
		lits := make([]string, len(args))
		for i, a := range args {
			lits[i] = sqlLiteralForExecute(t, a)
		}
		execStmt += "(" + strings.Join(lits, ", ") + ")"
	}
	rows, err := tx.QueryContext(ctx, execStmt)
	if err != nil {
		t.Fatalf("EXPLAIN EXECUTE (%s): %v\nstmt: %s", name, err, execStmt)
	}
	defer rows.Close()

	var lines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN (%s): %v", name, err)
		}
		lines = append(lines, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN (%s): %v", name, err)
	}
	plan := strings.Join(lines, "\n")
	t.Logf("EXPLAIN (%s):\n%s", name, plan)
	return plan
}

func sqlLiteralForExecute(t *testing.T, v any) string {
	t.Helper()
	switch x := v.(type) {
	case string:
		return "'" + strings.ReplaceAll(x, "'", "''") + "'::text"
	case int:
		return fmt.Sprintf("%d", x)
	case int64:
		return fmt.Sprintf("%d", x)
	case float64:
		return fmt.Sprintf("%g::numeric", x)
	case bool:
		if x {
			return "TRUE"
		}
		return "FALSE"
	case array.StringArray:
		elems := make([]string, len(x))
		for i, s := range x {
			elems[i] = "'" + strings.ReplaceAll(s, "'", "''") + "'"
		}
		return "ARRAY[" + strings.Join(elems, ",") + "]::text[]"
	default:
		t.Fatalf("unsupported EXPLAIN EXECUTE arg type %T", v)
		return ""
	}
}

type explainStats struct {
	execMS      float64
	sharedHits  int64
	sharedReads int64
}

func (s explainStats) totalSharedBuffers() int64 {
	return s.sharedHits + s.sharedReads
}

func parseExplainStats(t *testing.T, label, plan string) explainStats {
	t.Helper()
	var stats explainStats
	inRoot := true
	seenExec := false
	for _, line := range strings.Split(plan, "\n") {
		if inRoot && (strings.Contains(line, "->") || strings.HasPrefix(line, "Planning")) {
			inRoot = false
		}
		if inRoot && strings.HasPrefix(line, "  Buffers:") {
			if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Buffers:"); ok {
				if shared, _, _ := strings.Cut(rest, ","); strings.Contains(shared, "shared") {
					for _, tok := range strings.Fields(shared) {
						if v, ok := strings.CutPrefix(tok, "hit="); ok {
							n, err := strconv.ParseInt(v, 10, 64)
							if err != nil {
								t.Fatalf("parse shared hit in %s (%q): %v", label, line, err)
							}
							stats.sharedHits = n
						} else if v, ok := strings.CutPrefix(tok, "read="); ok {
							n, err := strconv.ParseInt(v, 10, 64)
							if err != nil {
								t.Fatalf("parse shared read in %s (%q): %v", label, line, err)
							}
							stats.sharedReads = n
						}
					}
				}
			}
		}
		if rest, ok := strings.CutPrefix(strings.TrimSpace(line), "Execution Time:"); ok {
			fields := strings.Fields(rest)
			if len(fields) >= 2 && fields[1] == "ms" {
				ms, err := strconv.ParseFloat(fields[0], 64)
				if err != nil {
					t.Fatalf("parse Execution Time in %s (%q): %v", label, line, err)
				}
				stats.execMS = ms
				seenExec = true
			}
		}
	}
	if !seenExec {
		t.Fatalf("EXPLAIN (%s) missing Execution Time line:\n%s", label, plan)
	}
	return stats
}

func proveSweepFlightLockAndMidSweepConvergence(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now time.Time,
	store *rollup.Store,
) {
	t.Helper()

	// 3a. Exclusive sweep-flight lock blocks overlapping RunFullSweep AND DrainDirtyScopes.
	holderConn, err := db.Conn(ctx)
	if err != nil {
		t.Fatalf("open holder conn: %v", err)
	}
	var held bool
	if err := holderConn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, rollup.RollupSweepFlightLockKey).Scan(&held); err != nil || !held {
		_ = holderConn.Close()
		t.Fatalf("acquire holder sweep-flight lock: held=%v err=%v", held, err)
	}
	rivalSweep, err := store.RunFullSweep(ctx)
	if err != nil || !rivalSweep.SkippedLockBusy {
		_ = holderConn.Close()
		t.Fatalf("overlapping RunFullSweep = (%+v, %v), want SkippedLockBusy=true", rivalSweep, err)
	}
	rivalDrain, err := store.DrainDirtyScopes(ctx)
	if err != nil || !rivalDrain.SkippedLockBusy {
		_ = holderConn.Close()
		t.Fatalf("DrainDirtyScopes during sweep = (%+v, %v), want SkippedLockBusy=true", rivalDrain, err)
	}
	if _, err := holderConn.ExecContext(ctx, `SELECT pg_advisory_unlock(hashtext($1))`, rollup.RollupSweepFlightLockKey); err != nil {
		_ = holderConn.Close()
		t.Fatalf("unlock holder sweep-flight lock: %v", err)
	}
	_ = holderConn.Close()

	// 3b. Monotonic sweep_id fence rejects stale cursor advance and stale completion.
	st, err := store.ReadState(ctx)
	if err != nil || st.SweepID < 1 {
		t.Fatalf("ReadState() = (%+v, %v), want SweepID >= 1", st, err)
	}
	staleRes, err := db.ExecContext(ctx, rollup.StateAdvanceSweepCursorSQL, rollup.ContractVersion, st.SweepID-1, "CVE-2026-00001")
	if err != nil {
		t.Fatalf("stale StateAdvanceSweepCursorSQL: %v", err)
	}
	if n, _ := staleRes.RowsAffected(); n != 0 {
		t.Fatalf("stale StateAdvanceSweepCursorSQL affected %d rows, want 0", n)
	}
	staleComplete, err := db.ExecContext(ctx, rollup.StateCompleteFullSweepSQL, rollup.ContractVersion, st.SweepID-1)
	if err != nil {
		t.Fatalf("stale StateCompleteFullSweepSQL: %v", err)
	}
	if n, _ := staleComplete.RowsAffected(); n != 0 {
		t.Fatalf("stale StateCompleteFullSweepSQL affected %d rows, want 0", n)
	}

	// 3c. Mid-sweep activation: insert advisories BEFORE and AFTER the active
	// sweep_cursor while RunFullSweep is in flight, verify rival sweep refuses,
	// and verify both advisories are present immediately when backfill_complete
	// flips to TRUE (never deleted by stale T0 snapshot).
	if _, err := db.ExecContext(ctx, `UPDATE advisory_catalog_rollup_state SET backfill_complete = FALSE, sweep_cursor = '' WHERE singleton = 1`); err != nil {
		t.Fatalf("reset backfill_complete for mid-sweep test: %v", err)
	}
	sweepStore := rollup.NewStore(db)
	sweepStore.BatchSize = 150

	var (
		sweepRes rollup.SweepResult
		sweepErr error
		wg       sync.WaitGroup
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		sweepRes, sweepErr = sweepStore.RunFullSweep(ctx)
	}()

	midObserved := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		curState, readErr := store.ReadState(ctx)
		if readErr == nil && curState.SweepCursor != "" {
			midObserved = true
			rival, rErr := store.RunFullSweep(ctx)
			if rErr != nil {
				t.Errorf("mid-sweep rival RunFullSweep err = %v", rErr)
			} else if !rival.SkippedLockBusy {
				t.Errorf("mid-sweep rival RunFullSweep SkippedLockBusy = false, want true")
			}
			break
		}
		if readErr == nil && curState.BackfillComplete {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	actTx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin midsweep activation tx: %v", err)
	}
	if _, err := actTx.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
		VALUES ('vuln-intel://proof/midsweep-live', 'vulnerability_intelligence', 'vulnerability_intelligence', 'vuln-intel://proof/midsweep-live', 'vulnerability_intelligence', 'vuln-intel://proof/midsweep-live', $1, $1, 'active', NULL)`, now); err != nil {
		_ = actTx.Rollback()
		t.Fatalf("insert midsweep scope: %v", err)
	}
	if _, err := actTx.ExecContext(ctx, `INSERT INTO scope_generations
		(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
		VALUES ('vuln-intel://proof/midsweep-live', 'generation:midsweep-1', 'schedule', $1, $1, 'pending')`, now); err != nil {
		_ = actTx.Rollback()
		t.Fatalf("insert midsweep gen: %v", err)
	}
	for _, item := range []struct{ id, cve string }{
		{"midsweep-early", "CVE-2026-00000"},
		{"midsweep-late", "CVE-2026-99999"},
	} {
		if _, err := actTx.ExecContext(ctx, `INSERT INTO fact_records
			(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
			 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
			VALUES ($1, 'vuln-intel://proof/midsweep-live', 'generation:midsweep-1', 'vulnerability.cve', $1, 'vulnerability_intelligence', $1, $2, $2, FALSE,
			        jsonb_build_object('cve_id', $3::text, 'source', 'nvd', 'severity_label', 'CRITICAL', 'cvss_score', 9.9), fact_domain_family('vulnerability.cve'))`,
			item.id, now, item.cve); err != nil {
			_ = actTx.Rollback()
			t.Fatalf("insert midsweep fact %s: %v", item.id, err)
		}
	}
	if _, err := actTx.ExecContext(ctx, `UPDATE scope_generations SET status = 'active' WHERE generation_id = 'generation:midsweep-1'`); err != nil {
		_ = actTx.Rollback()
		t.Fatalf("activate midsweep gen: %v", err)
	}
	if _, err := actTx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'generation:midsweep-1' WHERE scope_id = 'vuln-intel://proof/midsweep-live'`); err != nil {
		_ = actTx.Rollback()
		t.Fatalf("flip midsweep scope pointer: %v", err)
	}
	if err := actTx.Commit(); err != nil {
		t.Fatalf("commit midsweep activation tx: %v", err)
	}

	wg.Wait()
	if sweepErr != nil || !sweepRes.Completed {
		t.Fatalf("mid-sweep RunFullSweep = (%+v, %v), want Completed=true", sweepRes, sweepErr)
	}
	if !midObserved {
		if _, err := store.DrainDirtyScopes(ctx); err != nil {
			t.Fatalf("post-fast-sweep DrainDirtyScopes: %v", err)
		}
	}
	for _, key := range []string{"CVE-2026-00000", "CVE-2026-99999"} {
		var exists bool
		if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM advisory_catalog_rollup WHERE advisory_key = $1)`, key).Scan(&exists); err != nil || !exists {
			t.Fatalf("mid-sweep advisory %s missing from rollup (midObserved=%v, sweepRes=%+v, err=%v)", key, midObserved, sweepRes, err)
		}
	}
}

func proveConcurrentDirtyTriggersAndDrain(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	now time.Time,
	store *rollup.Store,
) {
	t.Helper()

	var wg sync.WaitGroup
	errCh := make(chan error, 16)
	for i := 0; i < 4; i++ {
		workerID := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				scopeID := fmt.Sprintf("vuln-intel://proof/conc-%d", workerID)
				genID := fmt.Sprintf("generation:conc-%d-%d", workerID, j)
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					errCh <- fmt.Errorf("begin conc tx: %w", err)
					return
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO ingestion_scopes
					(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
					VALUES ($1, 'vulnerability_intelligence', 'vulnerability_intelligence', $1, 'vulnerability_intelligence', $1, $2, $2, 'active', NULL)
					ON CONFLICT (scope_id) DO NOTHING`, scopeID, now); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("ensure conc scope %s: %w", scopeID, err)
					return
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO scope_generations
					(scope_id, generation_id, trigger_kind, observed_at, ingested_at, status)
					VALUES ($1, $2, 'schedule', $3, $3, 'pending')`, scopeID, genID, now); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("insert conc gen %s: %w", genID, err)
					return
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO fact_records
					(fact_id, scope_id, generation_id, fact_kind, stable_fact_key, source_system,
					 source_fact_key, observed_at, ingested_at, is_tombstone, payload, domain_family)
					VALUES ($1, $2, $3, 'vulnerability.cve', $1, 'vulnerability_intelligence', $1, $4, $4, FALSE,
					        jsonb_build_object('cve_id', $5::text, 'source', 'nvd', 'severity_label', 'HIGH', 'cvss_score', 8.1), fact_domain_family('vulnerability.cve'))`,
					fmt.Sprintf("conc-fact-%d-%d", workerID, j), scopeID, genID, now,
					fmt.Sprintf("CVE-2026-98%02d%d", workerID, j)); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("insert conc fact: %w", err)
					return
				}
				if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE scope_id = $1 AND status = 'active'`, scopeID); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("supersede conc gen: %w", err)
					return
				}
				if _, err := tx.ExecContext(ctx, `UPDATE scope_generations SET status = 'active' WHERE generation_id = $1`, genID); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("activate conc gen: %w", err)
					return
				}
				if _, err := tx.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = $2 WHERE scope_id = $1`, scopeID, genID); err != nil {
					_ = tx.Rollback()
					errCh <- fmt.Errorf("flip conc scope pointer: %w", err)
					return
				}
				if err := tx.Commit(); err != nil {
					errCh <- fmt.Errorf("commit conc tx: %w", err)
					return
				}
			}
		}()
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 6; j++ {
				if _, err := store.DrainDirtyScopes(ctx); err != nil {
					errCh <- fmt.Errorf("concurrent DrainDirtyScopes: %w", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrency error: %v", err)
	}
	if _, err := store.DrainDirtyScopes(ctx); err != nil {
		t.Fatalf("final DrainDirtyScopes: %v", err)
	}
	liveConc := walkCatalogQueryText(t, ctx, db, advisory.ListCatalogQuery, "", "", "CVE-2026-98", false)
	rollConc := walkRollupFilterQuery(t, ctx, db, "", "", "CVE-2026-98", false)
	if len(liveConc) != 4 || !slices.Equal(liveConc, rollConc) {
		t.Fatalf("concurrent convergence mismatch: live=%v rollup=%v", liveConc, rollConc)
	}
}
