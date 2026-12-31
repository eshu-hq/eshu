// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	supplyimpact "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/impact"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	advisorygroup "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory/group"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func openAdvisoryDeferSweepProofDB(t *testing.T) (context.Context, *sql.DB) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the advisory-group full-sweep deferral live proof")
	}
	optIn := reducerFairnessProofOptIn(t, dsn)
	adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget advisory-group deferral proof DSN: %v", err)
	}
	template := postgresproof.OpenBootstrapTemplate(t, adminDSN, optIn, 5*time.Minute,
		postgresproof.FlavourPublicBootstrap,
		func(ctx context.Context, database *sql.DB) error {
			return ApplyBootstrap(ctx, SQLDB{DB: database})
		})
	return postgresproof.OpenBootstrapTemplateClone(t, adminDSN, optIn, 5*time.Minute, template)
}

// TestAdvisoryGroupWinnersFullSweepStateLive proves the
// deferral-path-only read-only PK lookup against live PostgreSQL (#12030):
// empty table (never inserts a row), running sweep, finished sweep, aborted
// sweep, and EXPLAIN (ANALYZE, BUFFERS) using the singleton primary key.
func TestAdvisoryGroupWinnersFullSweepStateLive(t *testing.T) {
	ctx, db := openAdvisoryDeferSweepProofDB(t)
	store := supplyimpact.NewWinnersReader(SQLDB{DB: db})

	// 1. Empty table: zero-value state and MUST NOT insert a row.
	got, err := store.AdvisoryGroupWinnersFullSweepState(ctx)
	if err != nil {
		t.Fatalf("empty table AdvisoryGroupWinnersFullSweepState() error = %v", err)
	}
	if got != (advisorygroup.WinnersFullSweepState{}) {
		t.Fatalf("empty table state = %+v, want zero value", got)
	}
	var count int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM supply_chain_impact_winners_full_sweep`).Scan(&count); err != nil {
		t.Fatalf("count full_sweep rows: %v", err)
	}
	if count != 0 {
		t.Fatalf("full_sweep row count after read = %d, want 0 (read-only lookup must not insert)", count)
	}

	// 2. Running sweep: s_start set, batches_done and updated_at populated, last_full_completed_at NULL.
	base := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	runningUpdated := base.Add(15 * time.Minute)
	mustExecProofRow(t, ctx, db, `
INSERT INTO supply_chain_impact_winners_full_sweep
    (singleton, full_id, target_contract_version, s_start, supports_ready, batches_done, started_at, updated_at)
VALUES (1, 7, 9, $1, TRUE, 12, $1, $2)`, base, runningUpdated)

	got, err = store.AdvisoryGroupWinnersFullSweepState(ctx)
	if err != nil {
		t.Fatalf("running sweep AdvisoryGroupWinnersFullSweepState() error = %v", err)
	}
	if !got.Running || got.FullID != 7 || got.BatchesDone != 12 ||
		!got.UpdatedAt.Equal(runningUpdated) || !got.LastFullCompletedAt.IsZero() {
		t.Fatalf("running sweep state = %+v, want running full_id=7 batches=12 updated=%v last_completed=zero", got, runningUpdated)
	}

	// Capture EXPLAIN (ANALYZE, BUFFERS) on the exact production SQL constant.
	planRows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+selectSupplyChainImpactWinnersFullSweepStateSQL)
	if err != nil {
		t.Fatalf("EXPLAIN full sweep state query: %v", err)
	}
	defer func() { _ = planRows.Close() }()
	var planLines []string
	for planRows.Next() {
		var line string
		if err := planRows.Scan(&line); err != nil {
			t.Fatalf("scan EXPLAIN line: %v", err)
		}
		planLines = append(planLines, line)
	}
	if err := planRows.Err(); err != nil {
		t.Fatalf("EXPLAIN rows err: %v", err)
	}
	planText := strings.Join(planLines, "\n")
	t.Logf("EXPLAIN (ANALYZE, BUFFERS) selectSupplyChainImpactWinnersFullSweepStateSQL:\n%s", planText)
	if !strings.Contains(planText, "supply_chain_impact_winners_full_sweep_pkey") {
		t.Fatalf("expected PK lookup on supply_chain_impact_winners_full_sweep_pkey, got plan:\n%s", planText)
	}

	// 3. Finished sweep: s_start cleared, last_full_completed_at populated.
	finishedAt := base.Add(81 * time.Minute)
	mustExecProofRow(t, ctx, db, `
UPDATE supply_chain_impact_winners_full_sweep SET
    target_contract_version = NULL, s_start = NULL, supports_ready = NULL,
    ranges_done = FALSE, last_full_completed_at = $1, updated_at = $1
WHERE singleton = 1`, finishedAt)

	got, err = store.AdvisoryGroupWinnersFullSweepState(ctx)
	if err != nil {
		t.Fatalf("finished sweep AdvisoryGroupWinnersFullSweepState() error = %v", err)
	}
	if got.Running || got.FullID != 7 || got.BatchesDone != 12 ||
		!got.UpdatedAt.Equal(finishedAt) || !got.LastFullCompletedAt.Equal(finishedAt) {
		t.Fatalf("finished sweep state = %+v, want running=false full_id=7 batches=12 last_completed=%v", got, finishedAt)
	}

	// 4. Aborted sweep: new sweep starts (full_id=8) then aborts via abortWinnersFullSweepSQL,
	// clearing s_start without overwriting last_full_completed_at.
	abortedStart := finishedAt.Add(30 * time.Minute)
	mustExecProofRow(t, ctx, db, `
UPDATE supply_chain_impact_winners_full_sweep SET
    full_id = 8, target_contract_version = 9, s_start = $1, supports_ready = TRUE,
    batches_done = 2, started_at = $1, updated_at = $1
WHERE singleton = 1`, abortedStart)
	if _, err := db.ExecContext(ctx, abortWinnersFullSweepSQL, int64(8)); err != nil {
		t.Fatalf("abortWinnersFullSweepSQL: %v", err)
	}

	got, err = store.AdvisoryGroupWinnersFullSweepState(ctx)
	if err != nil {
		t.Fatalf("aborted sweep AdvisoryGroupWinnersFullSweepState() error = %v", err)
	}
	if got.Running || got.FullID != 8 || got.BatchesDone != 2 || !got.LastFullCompletedAt.Equal(finishedAt) {
		t.Fatalf("aborted sweep state = %+v, want running=false full_id=8 batches=2 last_completed=%v", got, finishedAt)
	}
}

// TestAdvisoryGroupWinnersFullSweepQueueDeferLive proves
// end-to-end queue behavior during a healthy 81-minute bounded full sweep
// (#12030): across multiple claims spanning >30 minutes past first deferral,
// the row stays retrying at attempt_count=1 with its original first-deferred-at
// preserved, and drains to succeeded once the sweep finishes and the watermark
// advances.
func TestAdvisoryGroupWinnersFullSweepQueueDeferLive(t *testing.T) {
	ctx, db := openAdvisoryDeferSweepProofDB(t)

	const scopeID, generationID = "sweep-defer-12030", "gen-1"
	seedFailureEvidenceScope(t, ctx, db, scopeID, generationID)

	queueClock := time.Now().UTC().Truncate(time.Second)
	firstDeferral := queueClock
	// Seed a behind winners watermark and an active bounded full sweep.
	mustExecProofRow(t, ctx, db, `
INSERT INTO supply_chain_impact_winners_materialization (singleton, shard_id, materialized_at)
VALUES (1, 0, $1)
ON CONFLICT (singleton, shard_id) DO UPDATE SET materialized_at = EXCLUDED.materialized_at`, firstDeferral.Add(-time.Hour))
	mustExecProofRow(t, ctx, db, `
INSERT INTO supply_chain_impact_winners_full_sweep
    (singleton, full_id, target_contract_version, s_start, supports_ready, batches_done, started_at, updated_at)
VALUES (1, 1, 9, $1, TRUE, 1, $1, $2)`, firstDeferral.Add(-5*time.Minute), firstDeferral.Add(-time.Minute))

	queue := reducerqueue.NewReducerQueue(SQLDB{DB: db}, "sweep-defer-12030-reducer", time.Minute)
	queue.RetryDelay = time.Millisecond
	queue.MaxAttempts = 3
	queue.ClaimDomains = []reducercontract.Domain{reducercontract.DomainAdvisoryGroupProjection}
	queue.Now = func() time.Time { return queueClock }
	if _, err := queue.Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducercontract.DomainAdvisoryGroupProjection,
		EntityKey:    "advisory_group:CVE-2026-12030-live",
		Reason:       "supply_chain_impact_winners_touch",
		FactID:       "fact-12030",
		SourceSystem: "vulnerability_intelligence",
	}}); err != nil {
		t.Fatalf("Enqueue() error = %v", err)
	}

	handlerClock := firstDeferral
	handler := advisorygroup.Handler{
		Winners: supplyimpact.NewWinnersReader(SQLDB{DB: db}),
		Writer:  failureEvidenceProofWriter{},
		Now:     func() time.Time { return handlerClock },
	}

	var firstMarker string
	var workItemID string
	// Drive 4 claims spanning 0m, 15m, 35m, 55m past first deferral while the
	// sweep advances its updated_at every step (healthy 81m sweep shape).
	for step, offset := range []time.Duration{0, 15 * time.Minute, 35 * time.Minute, 55 * time.Minute} {
		queueClock = firstDeferral.Add(offset)
		handlerClock = queueClock
		if step > 0 {
			mustExecProofRow(t, ctx, db, `
UPDATE supply_chain_impact_winners_full_sweep
SET batches_done = $1, updated_at = $2
WHERE singleton = 1`, int64(step+1), handlerClock.Add(-2*time.Minute))
		}

		intent, claimed, err := queue.Claim(ctx)
		if err != nil {
			t.Fatalf("step %d Claim() error = %v", step, err)
		}
		if !claimed {
			t.Fatalf("step %d Claim() claimed = false", step)
		}
		workItemID = intent.IntentID
		if intent.AttemptCount != 1 {
			t.Fatalf("step %d AttemptCount = %d, want 1 (frozen during healthy full sweep)", step, intent.AttemptCount)
		}
		if step > 0 {
			if intent.Failure == nil || !strings.Contains(intent.Failure.Details, firstMarker) {
				t.Fatalf("step %d Failure = %+v, want preserved marker %q", step, intent.Failure, firstMarker)
			}
		}

		_, handleErr := handler.Handle(ctx, intent)
		if handleErr == nil {
			t.Fatalf("step %d Handle() error = nil, want deferral", step)
		}
		if !reducercontract.IsExpectedWait(handleErr) {
			t.Fatalf("step %d (offset=%v) IsExpectedWait = false, want true during healthy full sweep: %v", step, offset, handleErr)
		}
		var classified interface{ FailureClass() string }
		if !errors.As(handleErr, &classified) || classified.FailureClass() != advisorygroup.WinnersWatermarkNotReadyFailureClass {
			t.Fatalf("step %d FailureClass = %v, want %q", step, handleErr, advisorygroup.WinnersWatermarkNotReadyFailureClass)
		}
		if step == 0 {
			var detailed interface{ FailureDetails() string }
			if !errors.As(handleErr, &detailed) {
				t.Fatalf("step 0 error missing FailureDetails()")
			}
			idx := strings.Index(detailed.FailureDetails(), "winners-watermark-deferral: first-deferred-at=")
			if idx < 0 {
				t.Fatalf("step 0 details missing deferral marker: %q", detailed.FailureDetails())
			}
			firstMarker = detailed.FailureDetails()[idx:]
		}
		if err := queue.Fail(ctx, intent, handleErr); err != nil {
			t.Fatalf("step %d Fail() error = %v", step, err)
		}

		var status string
		var attemptCount int
		if err := db.QueryRowContext(ctx,
			`SELECT status, attempt_count FROM fact_work_items WHERE work_item_id = $1`, workItemID,
		).Scan(&status, &attemptCount); err != nil {
			t.Fatalf("step %d inspect row: %v", step, err)
		}
		if status != "retrying" || attemptCount != 1 {
			t.Fatalf("step %d row = (status=%q, attempt_count=%d), want (retrying, 1)", step, status, attemptCount)
		}
	}

	// Sweep finishes and watermark advances past the bound: next claim succeeds.
	doneAt := firstDeferral.Add(81 * time.Minute)
	mustExecProofRow(t, ctx, db, `
UPDATE supply_chain_impact_winners_full_sweep SET
    target_contract_version = NULL, s_start = NULL, supports_ready = NULL,
    ranges_done = FALSE, last_full_completed_at = $1, updated_at = $1
WHERE singleton = 1`, doneAt)
	mustExecProofRow(t, ctx, db, `
UPDATE supply_chain_impact_winners_materialization SET materialized_at = $1 WHERE singleton = 1`, doneAt)

	queueClock = doneAt.Add(time.Second)
	handlerClock = queueClock
	intent, claimed, err := queue.Claim(ctx)
	if err != nil || !claimed {
		t.Fatalf("post-sweep Claim() = (%v, %v), want claimed", claimed, err)
	}
	res, err := handler.Handle(ctx, intent)
	if err != nil {
		t.Fatalf("post-sweep Handle() error = %v", err)
	}
	if res.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("post-sweep Status = %q, want succeeded", res.Status)
	}
	if err := queue.Ack(ctx, intent, res); err != nil {
		t.Fatalf("post-sweep Ack() error = %v", err)
	}
}

func mustExecProofRow(t *testing.T, ctx context.Context, admin *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := admin.ExecContext(ctx, query, args...); err != nil {
		t.Fatal(err)
	}
}
