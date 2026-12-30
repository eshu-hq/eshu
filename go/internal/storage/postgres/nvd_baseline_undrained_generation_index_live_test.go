// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	vulnerabilitystore "github.com/eshu-hq/eshu/go/internal/storage/postgres/vulnerability"
)

type nvdBaselineIndexPlan struct {
	execMS    float64
	buffers   int64
	indexUsed bool
	scanNodes []string
	rawJSON   string
}

func openNVDBaselineIndexLive(ctx context.Context, t *testing.T) (*sql.Conn, func()) {
	t.Helper()
	dsn := reducerClaimBenchmarkDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN (or ESHU_REDUCER_CLAIM_BENCH_DSN) to a disposable Postgres to run the NVD baseline partial index live proof")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	schema := fmt.Sprintf("nvd_baseline_idx_%d", time.Now().UnixNano())
	for _, stmt := range []string{
		"CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public",
		"CREATE SCHEMA " + schema,
	} {
		if _, err := admin.ExecContext(ctx, stmt); err != nil {
			_ = admin.Close()
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	parsed, err := url.Parse(dsn)
	if err != nil {
		_ = admin.Close()
		t.Fatalf("parse DSN: %v", err)
	}
	q := parsed.Query()
	q.Set("search_path", schema+",public")
	parsed.RawQuery = q.Encode()
	db, err := sql.Open("pgx", parsed.String())
	if err != nil {
		_ = admin.Close()
		t.Fatalf("open schema db: %v", err)
	}
	db.SetMaxOpenConns(2)
	if err := ApplyBootstrap(ctx, SQLDB{DB: db}); err != nil {
		_ = db.Close()
		_ = admin.Close()
		t.Fatalf("bootstrap schema %s: %v", schema, err)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		_ = admin.Close()
		t.Fatalf("open dedicated conn: %v", err)
	}
	cleanup := func() {
		_ = conn.Close()
		_ = db.Close()
		dropCtx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if _, err := admin.ExecContext(dropCtx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
		_ = admin.Close()
	}
	return conn, cleanup
}

func explainNVDBaselineQuery(ctx context.Context, t *testing.T, tx *sql.Tx, query string, args ...any) nvdBaselineIndexPlan {
	t.Helper()
	var raw string
	if err := tx.QueryRowContext(ctx, "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
		t.Fatalf("explain query: %v", err)
	}
	var docs []struct {
		ExecutionTime float64        `json:"Execution Time"`
		Plan          map[string]any `json:"Plan"`
	}
	if err := json.Unmarshal([]byte(raw), &docs); err != nil || len(docs) == 0 {
		t.Fatalf("unmarshal explain JSON: %v (raw=%s)", err, raw)
	}
	jsonFloat := func(v any) float64 {
		f, _ := v.(float64)
		return f
	}
	plan := nvdBaselineIndexPlan{
		execMS:  docs[0].ExecutionTime,
		buffers: int64(jsonFloat(docs[0].Plan["Shared Hit Blocks"]) + jsonFloat(docs[0].Plan["Shared Read Blocks"])),
		rawJSON: raw,
	}
	var walk func(node map[string]any)
	walk = func(node map[string]any) {
		nodeType, _ := node["Node Type"].(string)
		idxName, _ := node["Index Name"].(string)
		relName, _ := node["Relation Name"].(string)
		if idxName != "" {
			plan.scanNodes = append(plan.scanNodes, fmt.Sprintf("%s(%s)", nodeType, idxName))
		} else if relName != "" {
			plan.scanNodes = append(plan.scanNodes, fmt.Sprintf("%s(%s)", nodeType, relName))
		}
		if idxName == "fact_work_items_nvd_baseline_live_idx" {
			plan.indexUsed = true
		}
		if subs, ok := node["Plans"].([]any); ok {
			for _, sub := range subs {
				if m, ok := sub.(map[string]any); ok {
					walk(m)
				}
			}
		}
	}
	walk(docs[0].Plan)
	return plan
}

func queryStringRows(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query rows: %v", err)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		raw := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range raw {
			ptrs[i] = &raw[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan row: %v", err)
		}
		parts := make([]string, len(cols))
		for i, v := range raw {
			parts[i] = v.String
		}
		out = append(out, strings.Join(parts, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows err: %v", err)
	}
	return out
}

func seedNVDBaselineIndexFixture(ctx context.Context, t *testing.T, conn *sql.Conn, noiseRows int) {
	t.Helper()
	// Bulk-seed non-baseline active reducer rows (>= 5,000).
	for _, stmt := range []string{
		`INSERT INTO ingestion_scopes (
			scope_id, scope_kind, source_system, source_key, collector_kind,
			partition_key, observed_at, ingested_at, status
		)
		SELECT
			'git://org/noise-' || i::text, 'repository', 'git', 'noise-' || i::text, 'git',
			'p-' || (i % 16)::text, now(), now(), 'active'
		FROM generate_series(1, $1) AS g(i)`,
		`INSERT INTO scope_generations (
			generation_id, scope_id, trigger_kind, is_delta,
			observed_at, ingested_at, status
		)
		SELECT
			'gen-noise-' || i::text, 'git://org/noise-' || i::text, 'poll', FALSE,
			now(), now(), 'active'
		FROM generate_series(1, $1) AS g(i)`,
		`INSERT INTO fact_work_items (
			work_item_id, scope_id, generation_id, stage, domain,
			conflict_domain, conflict_key, status, attempt_count, payload,
			created_at, updated_at, visible_at, claim_until
		)
		SELECT
			'wi-noise-' || i::text,
			'git://org/noise-' || i::text,
			'gen-noise-' || i::text,
			'reducer', 'supply_chain_impact', 'scope', 'noise-' || i::text,
			CASE WHEN i % 10 = 0 THEN 'running' WHEN i % 5 = 0 THEN 'retrying' ELSE 'pending' END,
			0, jsonb_build_object('source_system', 'git', 'pad', repeat('x', 400)),
			now(), now(), now(), NULL
		FROM generate_series(1, $1) AS g(i)`,
	} {
		if _, err := conn.ExecContext(ctx, stmt, noiseRows); err != nil {
			t.Fatalf("seed noise rows: %v", err)
		}
	}

	seedWork := func(id, scope, gen, stage, status string) {
		if _, err := conn.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
	scope_id, scope_kind, source_system, source_key, collector_kind,
	partition_key, observed_at, ingested_at, status
) VALUES ($1, 'vulnerability_intelligence', 'vulnerability_intelligence', $1, 'reducer', $1, now(), now(), 'active')
ON CONFLICT (scope_id) DO NOTHING`, scope); err != nil {
			t.Fatalf("seed scope %s: %v", scope, err)
		}
		if _, err := conn.ExecContext(ctx, `
INSERT INTO scope_generations (
	generation_id, scope_id, trigger_kind, is_delta,
	observed_at, ingested_at, status
) VALUES ($2, $1, 'synthetic', FALSE, now(), now(), 'active')
ON CONFLICT DO NOTHING`, scope, gen); err != nil {
			t.Fatalf("seed generation %s: %v", gen, err)
		}
		if _, err := conn.ExecContext(ctx, `
INSERT INTO fact_work_items (
	work_item_id, scope_id, generation_id, stage, domain,
	conflict_domain, conflict_key, status, attempt_count, payload,
	created_at, updated_at, visible_at, claim_until
) VALUES ($1, $2, $3, $4, 'supply_chain_impact', 'scope', $1, $5, 0, '{}', now(), now(), now(), NULL)`,
			id, scope, gen, stage, status); err != nil {
			t.Fatalf("seed work item %s: %v", id, err)
		}
	}

	seedCheckpoint := func(runID string, year int, complete bool, lastScope, lastGen string) {
		if _, err := conn.ExecContext(ctx, `
INSERT INTO vulnerability_nvd_baseline_checkpoints (
	baseline_run_id, year, resume_unix_micro, year_sha256, year_complete,
	updated_at, resume_cve_id, year_generated_unix_micro,
	last_scope_id, last_generation_id, records_done, records_total
) VALUES ($1, $2, 1, 'sha', $3, now(), '', 0, $4, $5, 0, 0)`,
			runID, year, complete, lastScope, lastGen); err != nil {
			t.Fatalf("seed checkpoint %s/%d: %v", runID, year, err)
		}
	}

	// Incomplete year 2026 with literal '%' and '_' in baseline_run_id.
	const runSpecial = "run_2026%literal"
	const runOther = "run_2025_beta"
	seedCheckpoint(runSpecial, 2026, false, "vuln-intel://nvd/_baseline/"+runSpecial+"/2026/10", "gen-sp-last")
	seedCheckpoint(runOther, 2025, false, "vuln-intel://nvd/_baseline/"+runOther+"/2025/10", "gen-ot-last")
	// Completed year 2024 must never contribute undrained windows.
	seedCheckpoint(runSpecial, 2024, true, "vuln-intel://nvd/_baseline/"+runSpecial+"/2024/10", "gen-c24-last")

	// Live older windows across all 4 live statuses for runSpecial/2026.
	liveStatuses := []string{"pending", "retrying", "claimed", "running"}
	for i := 1; i <= 9; i++ {
		st := liveStatuses[i%len(liveStatuses)]
		seedWork(fmt.Sprintf("wi-sp-old-%d", i),
			fmt.Sprintf("vuln-intel://nvd/_baseline/%s/2026/%02d", runSpecial, i),
			fmt.Sprintf("gen-sp-old-%d", i), "reducer", st)
	}
	// Checkpoint's own last_generation_id row (excluded from older-window join).
	seedWork("wi-sp-last", "vuln-intel://nvd/_baseline/"+runSpecial+"/2026/10", "gen-sp-last", "reducer", "pending")
	// Empty generation_id row (excluded by generation_id <> '').
	seedWork("wi-sp-empty", "vuln-intel://nvd/_baseline/"+runSpecial+"/2026/11", "", "reducer", "pending")
	// Terminal statuses (excluded).
	for i, st := range []string{"succeeded", "failed", "dead_letter", "superseded"} {
		seedWork(fmt.Sprintf("wi-sp-term-%d", i),
			fmt.Sprintf("vuln-intel://nvd/_baseline/%s/2026/term-%d", runSpecial, i),
			fmt.Sprintf("gen-sp-term-%d", i), "reducer", st)
	}
	// Non-reducer stage (excluded).
	seedWork("wi-sp-proj", "vuln-intel://nvd/_baseline/"+runSpecial+"/2026/proj", "gen-sp-proj", "projector", "pending")
	// LIKE-wildcard decoy: matches LIKE 'run_2026%literal' but NOT strpos literal prefix.
	seedWork("wi-sp-decoy", "vuln-intel://nvd/_baseline/runX2026ZZZliteral/2026/01", "gen-sp-decoy", "reducer", "pending")
	// Completed year live row (excluded by NOT c.year_complete).
	seedWork("wi-c24-old", "vuln-intel://nvd/_baseline/"+runSpecial+"/2024/01", "gen-c24-old", "reducer", "pending")
	// Second incomplete run live rows (6 older + 1 last = 17 live baseline reducer rows total).
	for i := 1; i <= 6; i++ {
		seedWork(fmt.Sprintf("wi-ot-old-%d", i),
			fmt.Sprintf("vuln-intel://nvd/_baseline/%s/2025/%02d", runOther, i),
			fmt.Sprintf("gen-ot-old-%d", i), "reducer", "pending")
	}
	seedWork("wi-ot-last", "vuln-intel://nvd/_baseline/"+runOther+"/2025/10", "gen-ot-last", "reducer", "pending")
}

// TestNVDBaselineUndrainedGenerationIndexPlanAndParityLive proves #11941 Wave
// 16A (PR3) on live PostgreSQL:
//  1. Bidirectional parity between pre-change SQL (without the static baseline
//     prefix predicate) and shipped SQL across incomplete/completed years,
//     last_generation_id, empty generation_id, terminal statuses, non-reducer
//     stage, non-baseline noise, and literal '%_' in baseline_run_id.
//  2. Over >= 5,000 active non-baseline fact_work_items, EXPLAIN (ANALYZE,
//     BUFFERS) confirms fact_work_items_nvd_baseline_live_idx is chosen and
//     shared buffers stay tiny (<= 50) vs the unindexed baseline.
func TestNVDBaselineUndrainedGenerationIndexPlanAndParityLive(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()

	conn, cleanup := openNVDBaselineIndexLive(ctx, t)
	defer cleanup()

	const noiseRows = 6000
	seedNVDBaselineIndexFixture(ctx, t, conn, noiseRows)
	if _, err := conn.ExecContext(ctx, "VACUUM ANALYZE fact_work_items, vulnerability_nvd_baseline_checkpoints"); err != nil {
		t.Fatalf("vacuum analyze: %v", err)
	}

	gateBody := cteBody(reducerqueue.ClaimReducerWorkBatchQuery,
		"gate_waited_generations AS MATERIALIZED (", "),\nlocked_search_doc_reserved AS MATERIALIZED (")
	if gateBody == "" {
		t.Fatal("could not slice gate_waited_generations from reducerqueue.ClaimReducerWorkBatchQuery")
	}
	newGateSQL := "WITH " + gateBody + ") SELECT waited_generation_id FROM gate_waited_generations ORDER BY 1"
	const staticPrefix = "AND strpos(work.scope_id, 'vuln-intel://nvd/_baseline/') = 1"
	oldGateSQL := strings.Replace(newGateSQL, staticPrefix, "", 1)
	if oldGateSQL == newGateSQL {
		t.Fatalf("gate query missing %q", staticPrefix)
	}
	newDrainSQL := vulnerabilitystore.NVDBaselineUndrainedGenerationsQuery
	oldDrainSQL := strings.Replace(newDrainSQL, staticPrefix, "", 1)
	if oldDrainSQL == newDrainSQL {
		t.Fatalf("drain query missing %q", staticPrefix)
	}

	// 1. Bidirectional parity for both gate_waited_generations and drain probe.
	gotGateNew := queryStringRows(ctx, t, conn, newGateSQL)
	gotGateOld := queryStringRows(ctx, t, conn, oldGateSQL)
	if !reflect.DeepEqual(gotGateNew, gotGateOld) {
		t.Fatalf("gate_waited_generations parity mismatch:\nnew=%v\nold=%v", gotGateNew, gotGateOld)
	}
	if len(gotGateNew) != 17 {
		t.Fatalf("gate_waited_generations count = %d (%v), want 17 (2 lasts + 9 + 6 older live windows)", len(gotGateNew), gotGateNew)
	}
	for _, runID := range []string{"run_2026%literal", "run_2025_beta"} {
		gotDrainNew := queryStringRows(ctx, t, conn, newDrainSQL, runID)
		gotDrainOld := queryStringRows(ctx, t, conn, oldDrainSQL, runID)
		if !reflect.DeepEqual(gotDrainNew, gotDrainOld) {
			t.Fatalf("NVDBaselineUndrainedGenerationsQuery(%q) parity mismatch:\nnew=%v\nold=%v", runID, gotDrainNew, gotDrainOld)
		}
	}
	gotSpecial := queryStringRows(ctx, t, conn, newDrainSQL, "run_2026%literal")
	if len(gotSpecial) != 9 {
		t.Fatalf("run_2026%%literal undrained count = %d (%v), want 9 (decoy/empty/terminal/completed/last excluded)", len(gotSpecial), gotSpecial)
	}

	// 2. Indexed plan check (Scenario B: 2 incomplete checkpoints + 6,000 noise rows).
	const maxIndexedBuffers = 50
	runExplain := func(dropIdx bool, query string, args ...any) nvdBaselineIndexPlan {
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin tx: %v", err)
		}
		defer func() { _ = tx.Rollback() }()
		if dropIdx {
			if _, err := tx.ExecContext(ctx, "DROP INDEX fact_work_items_nvd_baseline_live_idx"); err != nil {
				t.Fatalf("drop index in rollback tx: %v", err)
			}
		}
		return explainNVDBaselineQuery(ctx, t, tx, query, args...)
	}

	gateAfter := runExplain(false, newGateSQL)
	gateBefore := runExplain(true, oldGateSQL)
	drainAfter := runExplain(false, newDrainSQL, "run_2026%literal")
	drainBefore := runExplain(true, oldDrainSQL, "run_2026%literal")
	t.Logf("Scenario B gate_waited_generations: BEFORE buffers=%d exec_ms=%.3f nodes=%v | AFTER buffers=%d exec_ms=%.3f nodes=%v",
		gateBefore.buffers, gateBefore.execMS, gateBefore.scanNodes,
		gateAfter.buffers, gateAfter.execMS, gateAfter.scanNodes)
	t.Logf("Scenario B NVDBaselineUndrainedGenerationsQuery: BEFORE buffers=%d exec_ms=%.3f nodes=%v | AFTER buffers=%d exec_ms=%.3f nodes=%v",
		drainBefore.buffers, drainBefore.execMS, drainBefore.scanNodes,
		drainAfter.buffers, drainAfter.execMS, drainAfter.scanNodes)

	for name, plan := range map[string]nvdBaselineIndexPlan{
		"gate_waited_generations":              gateAfter,
		"NVDBaselineUndrainedGenerationsQuery": drainAfter,
	} {
		if !plan.indexUsed {
			t.Fatalf("%s did not use fact_work_items_nvd_baseline_live_idx; nodes=%v\n%s", name, plan.scanNodes, plan.rawJSON)
		}
		if plan.buffers > maxIndexedBuffers {
			t.Fatalf("%s shared buffers = %d > %d (nodes=%v)", name, plan.buffers, maxIndexedBuffers, plan.scanNodes)
		}
	}
	if gateBefore.buffers <= gateAfter.buffers*5 {
		t.Fatalf("unindexed gate baseline buffers=%d not meaningfully larger than indexed buffers=%d", gateBefore.buffers, gateAfter.buffers)
	}
	if drainBefore.buffers <= drainAfter.buffers*5 {
		t.Fatalf("unindexed drain baseline buffers=%d not meaningfully larger than indexed buffers=%d", drainBefore.buffers, drainAfter.buffers)
	}

	// 3. Scenario A: 0 incomplete checkpoints + 6,000 noise rows.
	if _, err := conn.ExecContext(ctx, "UPDATE vulnerability_nvd_baseline_checkpoints SET year_complete = TRUE"); err != nil {
		t.Fatalf("mark all checkpoints complete: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "VACUUM ANALYZE vulnerability_nvd_baseline_checkpoints"); err != nil {
		t.Fatalf("vacuum analyze checkpoints: %v", err)
	}
	gateZero := runExplain(false, newGateSQL)
	t.Logf("Scenario A (0 incomplete) gate_waited_generations: AFTER buffers=%d exec_ms=%.3f nodes=%v",
		gateZero.buffers, gateZero.execMS, gateZero.scanNodes)
	if !gateZero.indexUsed {
		t.Fatalf("Scenario A gate_waited_generations did not plan fact_work_items_nvd_baseline_live_idx; nodes=%v\n%s", gateZero.scanNodes, gateZero.rawJSON)
	}
	if gateZero.buffers > maxIndexedBuffers {
		t.Fatalf("Scenario A gate_waited_generations buffers = %d > %d", gateZero.buffers, maxIndexedBuffers)
	}
}
