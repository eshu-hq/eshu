// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// replay10862Row is one waiting reducer row in the #10862 replay seed:
// the QA waiting-queue mix measured 2026-11-18 (read-only), per domain
// and status. Counts below are the measured per-domain pending/retrying
// split (total 8,713 waiting across the two samples; live drift vs the
// 8,671 total measured minutes earlier is recorded in the evidence note).
type replay10862Row struct {
	domain   reducercontract.Domain
	status   string
	attempts int
}

// replay10862Mix is the measured QA waiting mix. The advisory rows are the
// vulnerability burst the issue requires (advisory_group_projection =
// vulnerability-advisory projection; 982 of its 1,707 rows retrying).
func replay10862Mix() []replay10862Row {
	mix := []struct {
		domain   reducercontract.Domain
		pending  int
		retrying int
	}{
		{reducercontract.DomainSupplyChainImpact, 5845, 46},
		{reducercontract.DomainAdvisoryGroupProjection, 725, 982},
		{reducercontract.DomainWorkloadMaterialization, 248, 54},
		{reducercontract.DomainDeploymentMapping, 216, 0},
		{reducercontract.DomainDeployableUnitCorrelation, 1, 156},
		{reducercontract.DomainContainerImageIdentity, 150, 0},
		{reducercontract.DomainPlatformInfraMaterialization, 125, 0},
		{reducercontract.DomainEshuSearchDocument, 81, 0},
		{reducercontract.DomainCodeImportRepoEdge, 51, 0},
		{reducercontract.DomainAWSCloudRuntimeDrift, 9, 0},
		{reducercontract.DomainRationaleMaterialization, 6, 0},
		{reducercontract.DomainRuntimeDeclarationProjection, 6, 0},
		{reducercontract.DomainSubmodulePin, 6, 0},
		{reducercontract.DomainCodeownersOwnership, 5, 0},
		{reducercontract.DomainSecurityAlertReconciliation, 1, 0},
	}
	var rows []replay10862Row
	for _, m := range mix {
		for i := 0; i < m.pending; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "pending"})
		}
		for i := 0; i < m.retrying; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "retrying", attempts: 1})
		}
	}
	return rows
}

// TestReplay10862MixShape is the hermetic guard for the baseline shape
// pins: it runs without a database so static CI legs fail if the seed mix
// drifts from the measured counts the evidence note records.
func TestReplay10862MixShape(t *testing.T) {
	rows := replay10862Mix()
	if len(rows) != 8713 {
		t.Fatalf("mix rows = %d, want 8713", len(rows))
	}
	want := map[reducercontract.Domain][2]int{ // pending, retrying per domain
		reducercontract.DomainSupplyChainImpact:            {5845, 46},
		reducercontract.DomainAdvisoryGroupProjection:      {725, 982},
		reducercontract.DomainWorkloadMaterialization:      {248, 54},
		reducercontract.DomainDeploymentMapping:            {216, 0},
		reducercontract.DomainDeployableUnitCorrelation:    {1, 156},
		reducercontract.DomainContainerImageIdentity:       {150, 0},
		reducercontract.DomainPlatformInfraMaterialization: {125, 0},
		reducercontract.DomainEshuSearchDocument:           {81, 0},
		reducercontract.DomainCodeImportRepoEdge:           {51, 0},
		reducercontract.DomainAWSCloudRuntimeDrift:         {9, 0},
		reducercontract.DomainRationaleMaterialization:     {6, 0},
		reducercontract.DomainRuntimeDeclarationProjection: {6, 0},
		reducercontract.DomainSubmodulePin:                 {6, 0},
		reducercontract.DomainCodeownersOwnership:          {5, 0},
		reducercontract.DomainSecurityAlertReconciliation:  {1, 0},
	}
	got := map[reducercontract.Domain][2]int{}
	retrying := 0
	for _, r := range rows {
		c := got[r.domain]
		if r.status == "retrying" {
			c[1]++
			retrying++
		} else {
			c[0]++
		}
		got[r.domain] = c
	}
	if retrying != 1238 {
		t.Fatalf("mix retrying = %d, want 1238", retrying)
	}
	for domain, w := range want {
		if got[domain] != w {
			t.Fatalf("mix %s = pending %d retrying %d, want pending %d retrying %d",
				domain, got[domain][0], got[domain][1], w[0], w[1])
		}
	}
	if len(got) != len(want) {
		t.Fatalf("mix domains = %d, want %d", len(got), len(want))
	}
}

// replayBootstrapLogWriter routes slog lines to t.Log so isolated-schema
// PublicOnly skip warnings stay visible in test output.
type replayBootstrapLogWriter struct{ t testing.TB }

func (w replayBootstrapLogWriter) Write(p []byte) (int, error) {
	w.t.Helper()
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func newReplayBootstrapLogger(t testing.TB) *slog.Logger {
	return slog.New(slog.NewTextHandler(replayBootstrapLogWriter{t: t}, nil))
}

// applyReducerQueueReplayBootstrap applies the real ordered production
// migrations (deferring content trigram indexes) for the #10862/#10863 replay
// harness. Deriving the replay schema from production bootstrap instead of
// hand-picked MigrationSQL calls prevents silent schema drift as Claim,
// ClaimBatch, Ack, and wake paths add columns or triggers (#12620).
func applyReducerQueueReplayBootstrap(ctx context.Context, exec db.Executor, logger *slog.Logger) error {
	return ApplyBootstrapWithOptions(ctx, exec, BootstrapOptions{
		DeferContentSearchIndexes: true,
		Logger:                    logger,
	})
}

// openReducerQueueReplayConn opens a disposable isolated schema bootstrapped
// from the real production migrations and returns one dedicated connection
// pinned to that schema plus the schema name.
func openReducerQueueReplayConn(
	t *testing.T,
	ctx context.Context,
	dsn string,
	prefix string,
) (*sql.Conn, reducerClaimBenchmarkConn, string) {
	t.Helper()
	logger := newReplayBootstrapLogger(t)
	database := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, database *sql.DB) error {
		return applyReducerQueueReplayBootstrap(ctx, SQLDB{DB: database}, logger)
	})
	sqlConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated postgres connection: %v", err)
	}
	t.Cleanup(func() { _ = sqlConn.Close() })
	var schemaName string
	if err := sqlConn.QueryRowContext(ctx, "SELECT current_schema()").Scan(&schemaName); err != nil {
		t.Fatalf("read replay schema name: %v", err)
	}
	if schemaName == "" || schemaName == "public" {
		t.Fatalf("replay schema = %q, want isolated schema", schemaName)
	}
	return sqlConn, reducerClaimBenchmarkConn{conn: sqlConn}, schemaName
}

type isolatedRecordingExecutor struct {
	recordingExecutor
	schemaDB *sql.DB
}

func (e *isolatedRecordingExecutor) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return e.schemaDB.QueryRowContext(ctx, query, args...)
}

type staticSchemaConn struct{ schema string }

func (c staticSchemaConn) Connect(context.Context) (driver.Conn, error) { return c, nil }
func (staticSchemaConn) Driver() driver.Driver                          { return nil }
func (staticSchemaConn) Prepare(string) (driver.Stmt, error)            { return nil, driver.ErrSkip }
func (staticSchemaConn) Close() error                                   { return nil }
func (staticSchemaConn) Begin() (driver.Tx, error)                      { return nil, driver.ErrSkip }

func (c staticSchemaConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.TrimSpace(query) != "SELECT current_schema()" {
		return nil, fmt.Errorf("unexpected schema probe query %q", query)
	}
	return &singleStringRow{val: c.schema}, nil
}

type singleStringRow struct {
	val  string
	done bool
}

func (*singleStringRow) Columns() []string { return []string{"current_schema"} }
func (*singleStringRow) Close() error      { return nil }

func (r *singleStringRow) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

var (
	// Strips -- comments, /* */ comments, and single-quoted string literals so
	// table-reference checks inspect SQL DDL/DML (including $$ bodies) without
	// matching prose or ACL inventory strings (e.g. migration 261).
	sqlCommentsAndLiteralsPattern = regexp.MustCompile(`(?s)--[^\n]*|/\*.*?\*/|'(?:''|[^'])*'`)
	// Tables read or written by reducerqueue.ReducerQueue Claim/ClaimBatch/Ack/wake, plus
	// the two the replay also depends on: ClaimBatch's gate CTE reads
	// vulnerability_nvd_baseline_checkpoints (#11017), and the replay
	// ANALYZEs graph_projection_phase_state.
	replayQueueTableRefPattern = regexp.MustCompile(
		`(?i)\b(?:fact_work_items|cross_scope_completion_events|reducer_waiting_items|domain_readiness_gates|vulnerability_nvd_baseline_checkpoints|graph_projection_phase_state)\b`,
	)
)

// TestReducerQueue10862ReplayBootstrapIncludesAckMigrations is the hermetic
// regression guard for #12620: it drives applyReducerQueueReplayBootstrap with
// an isolated non-public schema so the PublicOnly skip actually runs, verifies
// PublicOnly definitions are skipped and logged, and proves every bootstrap
// definition referencing the Claim/ClaimBatch/Ack/wake queue tables survives
// the post-skip sequence in order.
func TestReducerQueue10862ReplayBootstrapIncludesAckMigrations(t *testing.T) {
	t.Parallel()

	schemaDB := sql.OpenDB(staticSchemaConn{schema: "reducer_claim_10862_test"})
	t.Cleanup(func() { _ = schemaDB.Close() })
	exec := &isolatedRecordingExecutor{schemaDB: schemaDB}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(io.MultiWriter(&logs, replayBootstrapLogWriter{t: t}), nil))
	if err := applyReducerQueueReplayBootstrap(context.Background(), exec, logger); err != nil {
		t.Fatalf("applyReducerQueueReplayBootstrap() error = %v", err)
	}

	posBySQL := make(map[string]int, len(exec.statements))
	for i, stmt := range exec.statements {
		posBySQL[stmt] = i
	}
	publicOnlySkipped, queueDefsExecuted, prev := 0, 0, -1
	for _, def := range BootstrapDefinitionsWithoutContentSearchIndexes() {
		pos, executed := posBySQL[def.SQL]
		if def.PublicOnly {
			if executed {
				t.Fatalf("PublicOnly migration %q (%s) was not skipped for isolated schema", def.Name, def.Path)
			}
			publicOnlySkipped++
		}
		if !replayQueueTableRefPattern.MatchString(sqlCommentsAndLiteralsPattern.ReplaceAllString(def.SQL, " ")) {
			continue
		}
		if !executed {
			t.Fatalf("queue migration %q (%s) was omitted by isolated replay bootstrap (PublicOnly=%v)",
				def.Name, def.Path, def.PublicOnly)
		}
		if pos <= prev {
			t.Fatalf("queue migration %q (%s) executed at %d, want after %d", def.Name, def.Path, pos, prev)
		}
		prev = pos
		queueDefsExecuted++
	}
	if publicOnlySkipped == 0 {
		t.Fatal("expected at least one PublicOnly migration to be skipped for isolated schema")
	}
	if got := strings.Count(logs.String(), "postgres bootstrap skips public-only migration for isolated test schema"); got != publicOnlySkipped {
		t.Fatalf("PublicOnly skip warnings = %d, want one per skipped migration (%d):\n%s", got, publicOnlySkipped, logs.String())
	}
	if queueDefsExecuted == 0 {
		t.Fatal("derived zero queue-table migrations from bootstrap definitions")
	}
}

// seedReducerQueue10862Replay plants the #10862 waiting mix on a disposable
// Postgres behind the benchmark schema. createdAt spread reproduces the
// measured queue age (oldest ~30d) deterministically: row i of n lands at
// oldest + i*span/n, so the replay carries both the old tail and fresh rows.
func seedReducerQueue10862Replay(t *testing.T, ctx context.Context, database db.Executor, schema string, now time.Time) int {
	t.Helper()
	rows := replay10862Mix()
	const scopeCount = 600
	oldest := time.Date(2026, time.October, 19, 5, 21, 48, 0, time.UTC)
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set replay search_path: %v", err)
	}
	scopeValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		scopeValue = append(scopeValue, fmt.Sprintf(
			"('scope-replay-%d','repository','git','replay-repo-%d',NULL,'git','replay-repo-%d','active','generation-replay-%d','{}'::jsonb,'%s','%s')",
			i, i, i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes (
scope_id, scope_kind, source_system, source_key, parent_scope_id,
collector_kind, partition_key, status, active_generation_id, payload,
observed_at, ingested_at) VALUES `+strings.Join(scopeValue, ",")); err != nil {
		t.Fatalf("insert replay scopes: %v", err)
	}
	genValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		genValue = append(genValue, fmt.Sprintf(
			"('generation-replay-%d','scope-replay-%d','snapshot','replay','%s','%s','active','%s',NULL,'{}'::jsonb)",
			i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations (
generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
ingested_at, status, activated_at, superseded_at, payload) VALUES `+strings.Join(genValue, ",")); err != nil {
		t.Fatalf("insert replay generations: %v", err)
	}
	span := now.Sub(oldest)
	n := len(rows)
	for start := 0; start < n; start += 500 {
		end := start + 500
		if end > n {
			end = n
		}
		values := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			row := rows[i]
			created := oldest.Add(time.Duration(float64(i) / float64(n) * float64(span)))
			scopeOrdinal := (i % scopeCount) + 1
			visible := "NULL"
			nextAttempt := "NULL"
			failureClass := "NULL"
			if row.status == "retrying" {
				visible = "'" + created.Format(time.RFC3339) + "'"
				nextAttempt = "'" + created.Format(time.RFC3339) + "'"
				failureClass = "'reducer_retryable'"
			}
			ts := created.Format(time.RFC3339)
			values = append(values, fmt.Sprintf(
				"('replay-work-%d','scope-replay-%d','generation-replay-%d','reducer','%s','scope',NULL,'%s',%d,NULL,NULL,%s,NULL,%s,%s,NULL,NULL,"+
					"jsonb_build_object('entity_key','replay-entity','reason','10862-replay','fact_id','replay-fact-%d','source_system','replay'),'%s','%s')",
				i, scopeOrdinal, scopeOrdinal, string(row.domain), row.status, row.attempts,
				visible, nextAttempt, failureClass, i, ts, ts))

		}
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items (
work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
conflict_key, status, attempt_count, lease_owner, claim_until, visible_at,
last_attempt_at, next_attempt_at, failure_class, failure_message,
failure_details, payload, created_at, updated_at) VALUES `+strings.Join(values, ",")); err != nil {
			t.Fatalf("insert replay work items [%d:%d]: %v", start, end, err)
		}
	}
	return n
}

func percentileSorted(samples []float64, p float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	idx := int(p * float64(len(sorted)-1))
	return sorted[idx]
}

// TestReducerQueue10862ReplayShapeAndDrain replays the #10862 QA waiting
// mix on a disposable Postgres and drains it through the shipped single
// Claim/Ack path. It asserts the replay reproduces the baseline shape
// (counts exact, age tail present, burst present) and that hand-out cost
// stays flat as the queue drains: second-half claim p95 within 1.10x of
// first-half p95, the same budget the claim-latency gate sets for
// same-shape comparisons.
//
// Operator-gated like BenchmarkReducerQueueClaimDeepQueue: it needs
// ESHU_REDUCER_CLAIM_BENCH_DSN (or ESHU_POSTGRES_DSN) and never touches QA.
// Batch-claim coverage stays NOT_CHECKED. The drain loop exercises the
// single-claim SQL only: it orders by (updated_at, work_item_id), while
// the production batch path orders by domain priority, in-flight counts,
// and fairness rank before that pair. The two rankings are NOT
// equivalent, so this replay proves hand-out cost stays flat for the
// single-claim path on the baseline shape — it does not prove anything
// about batch hand-out cost or order.
func TestReducerQueue10862ReplayShapeAndDrain(t *testing.T) {
	dsn := reducerClaimBenchmarkDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_CLAIM_BENCH_DSN or ESHU_POSTGRES_DSN to run the 10862 replay")
	}
	ctx := context.Background()
	sqlConn, conn, schemaName := openReducerQueueReplayConn(t, ctx, dsn, "reducer_claim_10862")

	// Real clock: the Ack lease fence compares claim_until against
	// clock_timestamp(), so a fixed Now would expire every lease once the
	// wall clock passes it. The age tail is anchored on the QA-measured
	// oldest row, which stays >= 29 d behind any run in this window.
	now := time.Now().UTC()
	want := seedReducerQueue10862Replay(t, ctx, conn, schemaName, now)
	if err := analyzeReducerClaimBenchmarkTables(ctx, conn); err != nil {
		t.Fatalf("analyze replay tables: %v", err)
	}
	var waiting, retrying, advisory int
	var oldest, newest time.Time
	if err := sqlConn.QueryRowContext(ctx,
		`SELECT count(*) FILTER (WHERE status IN ('pending','retrying')),
count(*) FILTER (WHERE status='retrying'),
count(*) FILTER (WHERE domain='advisory_group_projection'),
min(created_at), max(created_at) FROM fact_work_items WHERE stage='reducer'`,
	).Scan(&waiting, &retrying, &advisory, &oldest, &newest); err != nil {
		t.Fatalf("read replay shape: %v", err)
	}
	if waiting != want {
		t.Fatalf("replay waiting = %d, want %d (baseline mix)", waiting, want)
	}
	if waiting < 8000 {
		t.Fatalf("replay waiting = %d, want >= 8000 (issue acceptance)", waiting)
	}
	if retrying != 1238 {
		t.Fatalf("replay retrying = %d, want 1238 (baseline mix)", retrying)
	}
	if advisory != 1707 {
		t.Fatalf("replay advisory burst = %d, want 1707", advisory)
	}
	if now.Sub(oldest) < 29*24*time.Hour {
		t.Fatalf("replay oldest = %v, want tail >= 29d (baseline 29.8d)", oldest)
	}
	if now.Sub(newest) > 24*time.Hour {
		t.Fatalf("replay newest = %v, want fresh rows within 24h", newest)
	}

	queue := reducerqueue.NewReducerQueue(conn, "replay-10862", time.Minute)
	var latencies []float64
	drained := 0
	start := time.Now()
	for i := 0; i < want+100; i++ {
		claimStart := time.Now()
		intent, claimed, err := queue.Claim(ctx)
		latencies = append(latencies, time.Since(claimStart).Seconds())
		if err != nil {
			t.Fatalf("replay claim %d: %v", i, err)
		}
		if !claimed {
			break
		}
		if err := queue.Ack(ctx, intent, reducercontract.Result{}); err != nil {
			t.Fatalf("replay ack %s: %v", intent.IntentID, err)
		}
		drained++
	}
	wall := time.Since(start).Seconds()
	if drained != want {
		t.Fatalf("replay drained = %d, want %d (claims stalled with work left)", drained, want)
	}
	half := len(latencies) / 2
	p95First := percentileSorted(latencies[:half], 0.95)
	p95Second := percentileSorted(latencies[half:], 0.95)
	t.Logf("10862 replay: depth=%d drained=%d wall=%.1fs items_per_sec=%.1f claim_p50=%.3fs claim_p95=%.3fs claim_max=%.3fs flatness_p95_second_over_first=%.3f",
		want, drained, wall, float64(drained)/wall,
		percentileSorted(latencies, 0.50), percentileSorted(latencies, 0.95),
		percentileSorted(latencies, 1.0), p95Second/p95First)
	if p95First > 0 && p95Second > 1.10*p95First {
		t.Fatalf("hand-out not flat: second-half p95 %.3fs > 1.10x first-half p95 %.3fs",
			p95Second, p95First)
	}
}
