// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/serviceevidence"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestReducerQueue10879UpdateCensusByCause splits fact_work_items updates by
// cause on the #10862 replay mix (#10879 acceptance criterion 1) and reports
// the in-place (HOT) share per cause (criterion 2, before side). Every phase
// drives the real reducerqueue.ReducerQueue methods; per-phase pg_stat_user_tables deltas
// attribute each heap update to exactly one cause with no schema change.
//
// Expected lifecycle budget per item: 1 claim + H heartbeats + 1 terminal
// (ack / retry / dead-letter) + R reopens. The arbiter ruling on #10879
// proceeds with the lease split only if lease-only (heartbeat) writes are
// >= 30% of updates, and kills the theory below 10%.
func TestReducerQueue10879UpdateCensusByCause(t *testing.T) {
	dsn := reducerClaimBenchmarkDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_CLAIM_BENCH_DSN or ESHU_POSTGRES_DSN to run the 10879 census")
	}
	ctx := context.Background()
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer func() { _ = database.Close() }()
	sqlConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open dedicated postgres connection: %v", err)
	}
	defer func() { _ = sqlConn.Close() }()
	conn := reducerClaimBenchmarkConn{conn: sqlConn}

	schemaName := fmt.Sprintf("reducer_queue_10879_%d", time.Now().UnixNano())
	defer func() {
		_, _ = conn.ExecContext(context.Background(), "DROP SCHEMA "+schemaName+" CASCADE")
	}()
	if err := createReducerClaimBenchmarkSchema(ctx, conn, schemaName); err != nil {
		t.Fatalf("create census schema: %v", err)
	}
	if err := execBaselineForTest(ctx, conn); err != nil {
		t.Fatalf("create census fact_records: %v", err)
	}
	if err := execBaselineForTest(ctx, conn); err != nil {
		t.Fatalf("create completion events table: %v", err)
	}
	// The post-ACK producer-terminal wake (#10876) reads this table on
	// every Ack; with no parked waits it matches zero rows and writes
	// nothing, so the finish phase stays exactly one heap update per Ack.
	if err := execBaselineForTest(ctx, conn); err != nil {
		t.Fatalf("create waiting items table: %v", err)
	}
	now := time.Now().UTC()
	seeded := seedReducerQueue10862Replay(t, ctx, conn, schemaName, now)
	if seeded < 8000 {
		t.Fatalf("census seed = %d, want >= 8000 (issue acceptance)", seeded)
	}
	if err := analyzeReducerClaimBenchmarkTables(ctx, conn); err != nil {
		t.Fatalf("analyze census tables: %v", err)
	}
	if _, err := conn.ExecContext(ctx, "SET search_path TO "+schemaName); err != nil {
		t.Fatalf("set census search_path: %v", err)
	}

	queue := reducerqueue.NewReducerQueue(conn, "census-10879", time.Minute)
	queue.ClaimDomains = []reducercontract.Domain{reducercontract.DomainSupplyChainImpact}
	queue.MaxAttempts = 3

	const (
		nClaim  = 40
		nBeat   = 2
		nAck    = 15
		nRetry  = 15
		nFail   = 10
		nReopen = nAck
	)
	statements := nClaim + nClaim*nBeat + nAck + nRetry + nFail + nReopen

	snap := func() (upd, hot uint64) {
		upd, hot, err := snapshotFactWorkItemsStats(ctx, conn)
		if err != nil {
			t.Fatalf("snapshot queue stats: %v", err)
		}
		return upd, hot
	}
	delta := func(beforeUpd, beforeHot uint64) (upd, hot uint64) {
		afterUpd, afterHot := snap()
		return afterUpd - beforeUpd, afterHot - beforeHot
	}

	bu, bh := snap()
	intents := make([]reducercontract.Intent, 0, nClaim)
	for i := 0; i < nClaim; i++ {
		intent, claimed, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("census claim %d: %v", i, err)
		}
		if !claimed {
			t.Fatalf("census claim %d: no work left, want %d supply_chain rows", i, nClaim)
		}
		intents = append(intents, intent)
	}
	claimUpd, claimHot := delta(bu, bh)

	bu, bh = snap()
	for r := 0; r < nBeat; r++ {
		for _, intent := range intents {
			if err := queue.Heartbeat(ctx, intent); err != nil {
				t.Fatalf("census heartbeat %s: %v", intent.IntentID, err)
			}
		}
	}
	beatUpd, beatHot := delta(bu, bh)

	bu, bh = snap()
	for _, intent := range intents[:nAck] {
		if err := queue.Ack(ctx, intent, reducercontract.Result{}); err != nil {
			t.Fatalf("census ack %s: %v", intent.IntentID, err)
		}
	}
	ackUpd, ackHot := delta(bu, bh)

	bu, bh = snap()
	for _, intent := range intents[nAck : nAck+nRetry] {
		if err := queue.Fail(ctx, intent, retryableReducerTestError{message: "census transient"}); err != nil {
			t.Fatalf("census retry %s: %v", intent.IntentID, err)
		}
	}
	retryUpd, retryHot := delta(bu, bh)

	bu, bh = snap()
	for _, intent := range intents[nAck+nRetry : nAck+nRetry+nFail] {
		if err := queue.Fail(ctx, intent, errors.New("census terminal")); err != nil {
			t.Fatalf("census dead-letter %s: %v", intent.IntentID, err)
		}
	}
	failUpd, failHot := delta(bu, bh)

	bu, bh = snap()
	for _, intent := range intents[:nReopen] {
		ok, err := queue.ReopenSucceeded(ctx, intent.IntentID, telemetry.RequeueReasonMaintenanceReopen)
		if err != nil {
			t.Fatalf("census reopen %s: %v", intent.IntentID, err)
		}
		if !ok {
			t.Fatalf("census reopen %s: no succeeded row transitioned", intent.IntentID)
		}
	}
	reopenUpd, reopenHot := delta(bu, bh)

	totalUpd := claimUpd + beatUpd + ackUpd + retryUpd + failUpd + reopenUpd
	totalHot := claimHot + beatHot + ackHot + retryHot + failHot + reopenHot
	t.Logf("10879 census: statements=%d heap_updates=%d heap_hot=%d", statements, totalUpd, totalHot)
	t.Logf("cause      updates  hot")
	t.Logf("claim      %d  %d", claimUpd, claimHot)
	t.Logf("renew      %d  %d", beatUpd, beatHot)
	t.Logf("finish     %d  %d", ackUpd, ackHot)
	t.Logf("retry      %d  %d", retryUpd, retryHot)
	t.Logf("deadletter %d  %d", failUpd, failHot)
	t.Logf("reopen     %d  %d", reopenUpd, reopenHot)

	// Trigger attribution (#10879 cause "triggers"): every DB trigger on
	// fact_work_items either rewrites NEW in a BEFORE ROW trigger (no extra
	// heap update) or writes another table (completion events). If any
	// trigger issued an extra UPDATE on this table, the heap delta would
	// exceed the statements the harness issued.
	if totalUpd != uint64(statements) {
		t.Fatalf("heap updates = %d, want %d issued statements (excess = trigger-driven rewrites)", totalUpd, statements)
	}
	// In-place share per cause: every cause writes updated_at, which the
	// fairness/order key indexes, so no cause can be HOT today. A nonzero
	// HOT delta anywhere below means the theory's premise changed.
	if totalHot != 0 {
		t.Fatalf("HOT updates = %d, want 0 (every cause writes indexed updated_at)", totalHot)
	}

	indexed := listFactWorkItemsIndexedColumns(ctx, conn, t)
	t.Logf("indexed fact_work_items columns: %v", indexed)
	seen := map[string]bool{}
	for _, col := range indexed {
		seen[col] = true
	}
	for _, key := range []string{"updated_at", "status"} {
		if !seen[key] {
			t.Fatalf("column %s not indexed, want indexed (HOT-blocker premise)", key)
		}
	}

	// Verdict math against the arbiter thresholds: per lifecycle of 1 claim
	// + H heartbeats + 1 terminal (+ R reopens), the heartbeat share is
	// H/(2+H+R). The split proceeds at >= 30% (H >= 1 with R = 0) and is
	// dead below 10%.
	for _, h := range []int{1, 2, 5} {
		share := float64(h) / float64(2+h)
		t.Logf("modeled lifecycle H=%d: heartbeat share=%.1f%%", h, 100*share)
	}
}

// snapshotFactWorkItemsStats reads the heap-update counters for the
// search_path-visible fact_work_items table. It forces a stats flush first
// so per-phase deltas are exact, not collector-lagged. Read-only.
func snapshotFactWorkItemsStats(ctx context.Context, conn reducerClaimBenchmarkConn) (upd, hot uint64, err error) {
	if _, err := conn.ExecContext(ctx, "SELECT pg_stat_force_next_flush()"); err != nil {
		return 0, 0, fmt.Errorf("flush stats collector: %w", err)
	}
	rows, err := conn.QueryContext(ctx, `
SELECT n_tup_upd, n_tup_hot_upd
FROM pg_stat_user_tables
WHERE schemaname = current_schema()
  AND relname = 'fact_work_items'`)
	if err != nil {
		return 0, 0, fmt.Errorf("read queue table stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, 0, fmt.Errorf("no pg_stat row for fact_work_items in schema %s", currentSchemaName(ctx, conn))
	}
	if err := rows.Scan(&upd, &hot); err != nil {
		return 0, 0, fmt.Errorf("scan queue table stats: %w", err)
	}
	return upd, hot, rows.Err()
}

func currentSchemaName(ctx context.Context, conn reducerClaimBenchmarkConn) string {
	rows, err := conn.QueryContext(ctx, "SELECT current_schema()")
	if err != nil {
		return "unknown: " + err.Error()
	}
	defer func() { _ = rows.Close() }()
	var name string
	if rows.Next() {
		if err := rows.Scan(&name); err != nil {
			return "unknown: " + err.Error()
		}
	}
	return name
}

// errECSBindingCensusCause is the injected driver cause every ECS binding
// census error-chain test below must observe through errors.Is/As: a %v
// downgrade anywhere in ListECSBindingDeclarations breaks the chain and
// fails the test.
var errECSBindingCensusCause = errors.New("ecs binding census boom")

// ecsBindingCensusFailRows is a db.Rows script for the ECS binding census
// error paths: it serves one data row when the test stages a scan failure,
// then fails Scan, Err, or Close with the staged cause so each error
// return in ListECSBindingDeclarations is pinned to wrap (not merely
// mention) its cause.
type ecsBindingCensusFailRows struct {
	serveData bool
	served    bool
	scanErr   error
	iterErr   error
	closeErr  error
}

func (r *ecsBindingCensusFailRows) Next() bool {
	if !r.serveData || r.served {
		return false
	}
	r.served = true
	return true
}

func (r *ecsBindingCensusFailRows) Scan(...any) error { return r.scanErr }

func (r *ecsBindingCensusFailRows) Err() error { return r.iterErr }

func (r *ecsBindingCensusFailRows) Close() error { return r.closeErr }

// ecsBindingCensusFailQueryer answers the census SQL with scripted rows or a
// scripted query failure.
type ecsBindingCensusFailQueryer struct {
	rows db.Rows
	err  error
}

func (q ecsBindingCensusFailQueryer) QueryContext(context.Context, string, ...any) (db.Rows, error) {
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

// TestECSBindingCensusEmptyResultIsComplete proves a clean read reports a
// complete census with no declarations: the Complete flag must start true,
// not flip to false.
func TestECSBindingCensusEmptyResultIsComplete(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{}}}},
		100,
	)
	result, err := store.ListECSBindingDeclarations(context.Background())
	if err != nil {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want nil", err)
	}
	if !result.Complete {
		t.Fatal("ListECSBindingDeclarations() Complete = false, want true on a clean read")
	}
	if len(result.Declarations) != 0 {
		t.Fatalf("len(Declarations) = %d, want 0", len(result.Declarations))
	}
}

// TestECSBindingCensusQueryErrorPreservesErrorChain proves a census read
// failure wraps its driver cause.
func TestECSBindingCensusQueryErrorPreservesErrorChain(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		ecsBindingCensusFailQueryer{err: errECSBindingCensusCause},
		100,
	)
	_, err := store.ListECSBindingDeclarations(context.Background())
	if !errors.Is(err, errECSBindingCensusCause) {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want it to wrap the query cause", err)
	}
}

// TestECSBindingCensusScanErrorPreservesErrorChain proves a census row scan
// failure wraps its driver cause.
func TestECSBindingCensusScanErrorPreservesErrorChain(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		ecsBindingCensusFailQueryer{rows: &ecsBindingCensusFailRows{serveData: true, scanErr: errECSBindingCensusCause}},
		100,
	)
	_, err := store.ListECSBindingDeclarations(context.Background())
	if !errors.Is(err, errECSBindingCensusCause) {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want it to wrap the scan cause", err)
	}
}

// TestECSBindingCensusDecodeErrorWrapsJSONCause proves an undecodable
// declaration metadata payload fails the read with the JSON syntax cause
// attached, so operators see which row was malformed.
func TestECSBindingCensusDecodeErrorWrapsJSONCause(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		&fakeExecQueryer{queryResponses: []queueFakeRows{{rows: [][]any{
			{
				sql.NullString{String: "repo-app", Valid: true},
				sql.NullString{String: "main.tf", Valid: true},
				sql.NullString{String: "TerraformResource", Valid: true},
				sql.NullString{String: "aws_ecs_service.api", Valid: true},
				[]byte("{bad json"),
			},
		}}}},
		100,
	)
	_, err := store.ListECSBindingDeclarations(context.Background())
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want it to wrap the JSON syntax cause", err)
	}
	if !strings.Contains(err.Error(), "decode ECS binding declaration metadata") {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want the decode context", err)
	}
}

// TestECSBindingCensusIterateErrorPreservesErrorChain proves a mid-stream
// iteration failure wraps its driver cause.
func TestECSBindingCensusIterateErrorPreservesErrorChain(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		ecsBindingCensusFailQueryer{rows: &ecsBindingCensusFailRows{iterErr: errECSBindingCensusCause}},
		100,
	)
	_, err := store.ListECSBindingDeclarations(context.Background())
	if !errors.Is(err, errECSBindingCensusCause) {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want it to wrap the iteration cause", err)
	}
}

// TestECSBindingCensusCloseErrorPreservesErrorChain proves a cursor close
// failure wraps its driver cause.
func TestECSBindingCensusCloseErrorPreservesErrorChain(t *testing.T) {
	t.Parallel()

	store := serviceevidence.NewECSBindingDeclarationCensusStore(
		ecsBindingCensusFailQueryer{rows: &ecsBindingCensusFailRows{closeErr: errECSBindingCensusCause}},
		100,
	)
	_, err := store.ListECSBindingDeclarations(context.Background())
	if !errors.Is(err, errECSBindingCensusCause) {
		t.Fatalf("ListECSBindingDeclarations() error = %v, want it to wrap the close cause", err)
	}
}

// listFactWorkItemsIndexedColumns returns the distinct indexed column names
// of the search_path-visible fact_work_items table, from the catalog.
// Read-only: it documents which SET columns force a non-HOT update.
func listFactWorkItemsIndexedColumns(ctx context.Context, conn reducerClaimBenchmarkConn, t *testing.T) []string {
	t.Helper()
	rows, err := conn.QueryContext(ctx, `
SELECT DISTINCT a.attname
FROM pg_index i
JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY (i.indkey)
WHERE i.indrelid = to_regclass('fact_work_items')
ORDER BY 1`)
	if err != nil {
		t.Fatalf("read indexed columns: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			t.Fatalf("scan indexed column: %v", err)
		}
		cols = append(cols, col)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate indexed columns: %v", err)
	}
	return cols
}
