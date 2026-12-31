// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package store_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	statuspkg "github.com/eshu-hq/eshu/go/internal/status"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

// status_active_proof_helpers_test.go holds copies of root postgres
// test-harness helpers the relocated status_active proofs share; the
// originals stay in the root package for its remaining tests.

func statusSemanticsRows(ctx context.Context, t *testing.T, conn *sql.Conn, query string, args ...any) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("query: %v\n%s", err, query)
	}
	defer func() { _ = rows.Close() }()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns: %v", err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatalf("scan: %v", err)
		}
		fields := make([]string, len(values))
		for i, value := range values {
			switch typed := value.(type) {
			case float64:
				fields[i] = fmt.Sprintf("%.0f", typed)
			case string:
				// pgx renders numeric EXTRACT(EPOCH ...) results as text.
				fields[i] = typed
				if parsed, parseErr := strconv.ParseFloat(typed, 64); parseErr == nil && strings.Contains(typed, ".") {
					fields[i] = fmt.Sprintf("%.0f", parsed)
				}
			case time.Time:
				fields[i] = typed.UTC().Format(time.RFC3339)
			default:
				fields[i] = fmt.Sprint(typed)
			}
		}
		out = append(out, strings.Join(fields, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

func statusSemanticsWorkItemIDs(rows []string) []string {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		for _, field := range strings.Split(row, "|") {
			if strings.HasPrefix(field, "w-") {
				ids = append(ids, field)
				break
			}
		}
	}
	return ids
}

func runReopenedBacklogAgeProof(ctx context.Context, t *testing.T, conn *sql.Conn) {
	t.Helper()
	source := seedReopenedBacklogAgeFixture(ctx, t, conn)
	queryer := sqlConnQueryer{conn: conn}

	summary, err := store.ReadActiveWorkSummary(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("store.ReadActiveWorkSummary() error = %v", err)
	}
	standalone, err := listDomainBacklogs(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("standalone domain backlog: %v", err)
	}
	assertBacklogAges(t, "summary backlog", summary.DomainBacklogs)
	assertBacklogAges(t, "standalone backlog", standalone)

	const wantQueueAge = 10 * 3600 // the never-reopened "mixed" row
	if got := summary.Queue.OldestOutstandingAge.Seconds(); got != wantQueueAge {
		t.Errorf("summary queue oldest outstanding age = %vs, want %vs", got, float64(wantQueueAge))
	}
	snapshot, err := readQueueSnapshot(ctx, queryer, statusSemanticsAsOf)
	if err != nil {
		t.Fatalf("standalone queue snapshot: %v", err)
	}
	if got := snapshot.OldestOutstandingAge.Seconds(); got != wantQueueAge {
		t.Errorf("standalone queue oldest outstanding age = %vs, want %vs", got, float64(wantQueueAge))
	}

	queueObserver := observer.NewQueueObserverStore(queryer)
	queueObserver.Now = func() time.Time { return statusSemanticsAsOf }
	stageAges, err := queueObserver.QueueOldestAge(ctx)
	if err != nil {
		t.Fatalf("QueueOldestAge() error = %v", err)
	}
	if got := stageAges["reducer"]; got != wantQueueAge {
		t.Errorf("observer reducer oldest age = %vs, want %vs", got, float64(wantQueueAge))
	}
	sourceAges, err := queueObserver.SourceQueueOldestAge(ctx)
	if err != nil {
		t.Fatalf("SourceQueueOldestAge() error = %v", err)
	}
	if got := sourceAges["reducer"][source]; got != wantQueueAge {
		t.Errorf("observer reducer/%s oldest age = %vs, want %vs", source, got, float64(wantQueueAge))
	}
}

const activeWorkSummaryModeUnion = "UNION ALL\nSELECT '" + store.ActiveWorkSectionMode + "', ordinal, section_json::text FROM active_work_mode\n"

func replaceOnce(query, old, replacement string) (string, error) {
	if n := strings.Count(query, old); n != 1 {
		return "", fmt.Errorf("anchor matched %d times, want 1: %q", n, old)
	}
	return strings.Replace(query, old, replacement, 1), nil
}

func activeWorkSummaryForcedGate(query, threshold string) (string, error) {
	return replaceOnce(query, " < "+store.ActiveWorkGroupedThreshold+" AS grouped", " < "+threshold+" AS grouped")
}

func activeWorkGateMutants() []activeWorkGateMutant {
	history := "  WHERE status_group.status NOT IN " + store.ActiveWorkDetailStatuses + "\n  GROUP BY status_group.stage, status_group.status"
	return []activeWorkGateMutant{
		{
			name:        "(b) drop the history NOT IN (six) predicate",
			old:         history,
			replacement: "  GROUP BY status_group.stage, status_group.status",
			shimSHA:     shimA2vMutDropHistorySHA,
		},
		{
			name:        "(c) gate stats subquery returns NULL",
			old:         store.ActiveWorkLiveFractionEstimate + " < " + store.ActiveWorkGroupedThreshold + " AS grouped",
			replacement: "COALESCE((SELECT NULL::real), 0) < " + store.ActiveWorkGroupedThreshold + " AS grouped",
			wantEqual:   true,
			shimSHA:     shimA2vMutGateNullSHA,
		},
		{
			name:        "(c2) the grouped flag itself is NULL",
			old:         "), 0) < " + store.ActiveWorkGroupedThreshold + " AS grouped",
			replacement: "), 0) < " + store.ActiveWorkGroupedThreshold + " AND NULL AS grouped",
			shimSHA:     shimA2vMutGroupedNullSHA,
		},
	}
}

type activeWorkGateMutant struct {
	name             string
	old, replacement string
	wantEqual        bool
	shimSHA          string
}

const (
	activeWorkForceGrouped = "2"
	activeWorkForceDetail  = "-1"
)

func assertBacklogAges(t *testing.T, label string, backlogs []statuspkg.DomainBacklog) {
	t.Helper()
	got := map[string]float64{}
	for _, backlog := range backlogs {
		got[backlog.Domain] = backlog.OldestAge.Seconds()
	}
	for domain, want := range reopenedBacklogAgeWant {
		if age, ok := got[domain]; !ok || age != want {
			t.Errorf("%s domain %q oldest age = %vs (present=%v), want %vs", label, domain, age, ok, want)
		}
	}
	if _, ok := got["done"]; ok {
		t.Errorf("%s reports domain %q, which has only a succeeded row", label, "done")
	}
}

func seedReopenedBacklogAgeFixture(ctx context.Context, t *testing.T, conn *sql.Conn) string {
	t.Helper()
	at := func(offset time.Duration) time.Time { return statusSemanticsAsOf.Add(offset) }
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("seed reopened age fixture: %v\n%s", err, query)
		}
	}
	exec(`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
  collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ('s-reopen', 'repository', 'git', 's-reopen', 'git', 's-reopen', $1, $1, 'active', 'g-reopen', '{}'::jsonb)`, at(-300*time.Hour))
	exec(`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
VALUES ('g-reopen', 's-reopen', 'snapshot', $1, $1, 'active', '{}'::jsonb)`, at(-300*time.Hour))
	minutes := func(n int) *time.Duration { d := -time.Duration(n) * time.Minute; return &d }
	rows := []reopenedAgeFixtureRow{
		// Reopened five minutes ago; first created 115 hours ago.
		{id: "w-reopened", domain: "reopened", status: "pending", created: -115 * time.Hour, reopened: minutes(5)},
		// Never reopened: the age is still measured from creation.
		{id: "w-fresh", domain: "fresh", status: "pending", created: -2 * time.Hour},
		// One never-reopened row older (10 h) than a reopened one (1 h since
		// the reopen): the oldest outstanding row is the never-reopened one.
		{id: "w-mixed-old", domain: "mixed", status: "pending", created: -10 * time.Hour},
		{id: "w-mixed-reopened", domain: "mixed", status: "claimed", created: -100 * time.Hour, reopened: minutes(60)},
		// A reopened row that failed an attempt and now retries keeps its
		// reopen as the start of the cycle.
		{id: "w-retrying", domain: "retrying", status: "retrying", created: -50 * time.Hour, reopened: minutes(20)},
		// A reopened row that already finished is not outstanding.
		{id: "w-done", domain: "done", status: "succeeded", created: -200 * time.Hour, reopened: minutes(180)},
	}
	for _, r := range rows {
		var reopened any
		if r.reopened != nil {
			reopened = at(*r.reopened)
		}
		var claimUntil any
		if r.status == "claimed" {
			claimUntil = at(10 * time.Minute)
		}
		exec(`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
  status, attempt_count, claim_until, payload, created_at, updated_at, reopened_at)
VALUES ($1, 's-reopen', 'g-reopen', 'reducer', $2, $3, 0, $4, '{}'::jsonb, $5, $5, $6)`,
			r.id, r.domain, r.status, claimUntil, at(r.created), reopened)
	}
	return "git"
}

const (
	shimA2vThresholdSHA256     = "f2944e8375104e814d7bafcbb5b2c5bb4277306a5808c1a9493ed25f2896c2bf" // s5_a2v_T.sql, T=0.4 (#11233)
	shimA2vForcedGroupedSHA256 = "8b8df1dda3057db0014426bba56009e09966479eb904d5a8fa7fa94f1b4e340a" // s5_a2v_g.sql (#11233)
	shimA2vForcedDetailSHA256  = "2f77b45e25ff59849545edb190461c65c32c4240c85d0b58d4d2e33f4f18ac22" // s5_a2v_d.sql (#11233)
	shimA2vMutDropHistorySHA   = "aa20911ed6eb6502841322ec79613e5d3fc3171fa702b7d087776354a2c21b05" // s5_mut_a2v_b_drop_hist_notin.sql (#11233)
	shimA2vMutGateNullSHA      = "f2eb3a69d861ba93622810d7578f3782f11bace3b2040e5909b723b3eb6500b5" // s5_mut_a2v_c_gate_null.sql (#11233)
	shimA2vMutGroupedNullSHA   = "202a56fa3b3edfc1c80d3a18875064103039c68d36ce275cd6511f88e5bd497a" // s5_mut_a2v_c2_grouped_null.sql (#11233)
)

type reopenedAgeFixtureRow struct {
	id, domain, status string
	created            time.Duration // offset from statusSemanticsAsOf
	reopened           *time.Duration
}

var reopenedBacklogAgeWant = map[string]float64{
	"reopened": 300,
	"fresh":    7200,
	"mixed":    36000,
	"retrying": 1200,
}

// historyBusyLiveShare is the busy shape's live-row predicate: 20% of rows
// (n % 10 IN (0, 1)) take one of the six detail statuses.
const historyBusyLiveShare = "CASE WHEN n % 10 IN (0, 1)\n"

// historyLiveShareSQL is historyBusyWorkSQL with perMille of every 1,000 work
// rows in a detail status instead of 20%; it ends with ANALYZE, so the gate
// reads statistics of this state.
func historyLiveShareSQL(t *testing.T, perMille int) string {
	t.Helper()
	seed, err := replaceOnce(historyBusyWorkSQL, historyBusyLiveShare, "CASE WHEN n % 1000 < "+strconv.Itoa(perMille)+"\n")
	if err != nil {
		t.Fatalf("live share seed: %v", err)
	}
	return seed
}

// historyStaleVMSQL turns 80% of an all-history busy state into failed,
// retrying, pending, and dead-letter rows after the ANALYZE, with
// autovacuum off on the fixture table: the gate keeps the pre-update
// statistics (near 0% live) while 80% of rows are live, the S5 C80s
// stats-window state in which the gate takes the wrong branch.
const historyStaleVMSQL = `ALTER TABLE fact_work_items SET (autovacuum_enabled = false);
UPDATE fact_work_items
SET status = (ARRAY['pending', 'retrying', 'failed', 'dead_letter'])[1 + (substr(work_item_id, 4)::int / 10) % 4]
WHERE substr(work_item_id, 4)::int % 10 < 8`

// historyLiveShareCases are the S5 cell states the Go fixture can build: low,
// half, high, and full live share, each analyzed, and the stale-statistics
// 80% state. Every case runs the shipped gate and both forced branches.
func historyLiveShareCases() []historyCase {
	share := func(name string, perMille int, mode string) historyCase {
		return historyCase{
			name: name,
			asOf: historyEdgeAsOf,
			seed: func(ctx context.Context, t *testing.T, conn *sql.Conn) {
				historyExec(ctx, t, conn, historyLiveShareSQL(t, perMille))
			},
			expect:   []historyExpectation{{"queue", 1, "total_count", "3000"}},
			wantMode: mode,
			analyzed: true,
		}
	}
	return []historyCase{
		share("live_0_1pct", 1, store.ActiveWorkModeGrouped),
		share("live_50pct", 500, store.ActiveWorkModeDetail),
		share("live_80pct", 800, store.ActiveWorkModeDetail),
		share("live_100pct", 1000, store.ActiveWorkModeDetail),
		{
			name: "stale_stats_80pct_live",
			asOf: historyEdgeAsOf,
			seed: func(ctx context.Context, t *testing.T, conn *sql.Conn) {
				historyExec(ctx, t, conn, historyLiveShareSQL(t, 0))
				historyExec(ctx, t, conn, historyStaleVMSQL)
			},
			expect:   []historyExpectation{{"queue", 1, "total_count", "3000"}},
			wantMode: store.ActiveWorkModeGrouped,
		},
	}
}

// readSummaryMode runs a summary rendering and returns its mode row.
func readSummaryMode(ctx context.Context, t *testing.T, conn *sql.Conn, query string, asOf time.Time) (string, float64) {
	t.Helper()
	var raw string
	if err := conn.QueryRowContext(ctx, `SELECT section_json FROM (`+query+`) AS summary WHERE section = $2`,
		asOf, store.ActiveWorkSectionMode).Scan(&raw); err != nil {
		t.Fatalf("read mode row: %v", err)
	}
	var row struct {
		Mode     string  `json:"mode"`
		Estimate float64 `json:"estimate"`
	}
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		t.Fatalf("decode mode row %s: %v", raw, err)
	}
	return row.Mode, row.Estimate
}

// trueLiveFraction is the share of fact_work_items rows in a detail status.
func trueLiveFraction(ctx context.Context, t *testing.T, conn *sql.Conn) float64 {
	t.Helper()
	var fraction float64
	if err := conn.QueryRowContext(ctx, `SELECT COALESCE(COUNT(*) FILTER (WHERE status IN `+store.ActiveWorkDetailStatuses+`)::float8
  / NULLIF(COUNT(*), 0), 0) FROM fact_work_items`).Scan(&fraction); err != nil {
		t.Fatalf("true live fraction: %v", err)
	}
	return fraction
}

// checkGateBranches requires the shipped gate and both forced branches to
// return the oracle's section rows on the seeded state (S5 mutation a: the
// wrong branch is still correct), each forced render to report its branch,
// the shipped render to report the branch its estimate selects, and, on an
// analyzed state, that estimate to track the true live fraction.
func checkGateBranches(ctx context.Context, t *testing.T, conn *sql.Conn, tc historyCase) {
	t.Helper()
	threshold, err := strconv.ParseFloat(store.ActiveWorkGroupedThreshold, 64)
	if err != nil {
		t.Fatalf("threshold: %v", err)
	}
	for _, render := range []struct{ name, force, want string }{
		{"gate", "", tc.wantMode},
		{"forced grouped", activeWorkForceGrouped, store.ActiveWorkModeGrouped},
		{"forced detail", activeWorkForceDetail, store.ActiveWorkModeDetail},
	} {
		query := store.ActiveWorkSummaryQuery
		if render.force != "" {
			if query, err = activeWorkSummaryForcedGate(query, render.force); err != nil {
				t.Fatalf("%s: %v", render.name, err)
			}
		}
		diff := diffAgainstOracle(ctx, t, conn, query, tc.asOf)
		if !diff.equal() || diff.oracleRows == 0 {
			t.Fatalf("%s render differs from the pre-change oracle: %+v", render.name, diff)
		}
		mode, estimate := readSummaryMode(ctx, t, conn, query, tc.asOf)
		if mode != store.ActiveWorkModeGrouped && mode != store.ActiveWorkModeDetail {
			t.Fatalf("%s render mode = %q, want grouped or detail", render.name, mode)
		}
		if render.force == "" {
			if (mode == store.ActiveWorkModeGrouped) != (estimate < threshold) {
				t.Fatalf("gate mode %s disagrees with its estimate %v at threshold %v", mode, estimate, threshold)
			}
			if tc.analyzed {
				if live := trueLiveFraction(ctx, t, conn); math.Abs(live-estimate) > 0.02 {
					t.Fatalf("gate estimate %v, true live fraction %v: off by more than 0.02", estimate, live)
				}
			}
		}
		if render.want != "" && mode != render.want {
			t.Fatalf("%s render mode = %s (estimate %v), want %s", render.name, mode, estimate, render.want)
		}
		t.Logf("%s: %d equal section rows, mode %s, estimate %v", render.name, diff.oracleRows, mode, estimate)
	}
}

// gateRegclassControl replaces the regclass schema lookup with
// current_schema(), the S4 gate the S5 ruling rejected (D2.4).
func gateRegclassControl(t *testing.T) string {
	t.Helper()
	at := strings.Index(store.ActiveWorkLiveFractionEstimate, "s.schemaname = (")
	end := strings.Index(store.ActiveWorkLiveFractionEstimate, "::regclass)")
	if at < 0 || end < at {
		t.Fatalf("gate estimate has no regclass schema lookup:\n%s", store.ActiveWorkLiveFractionEstimate)
	}
	return store.ActiveWorkLiveFractionEstimate[:at] + "s.schemaname = current_schema()" + store.ActiveWorkLiveFractionEstimate[end+len("::regclass)"):]
}
