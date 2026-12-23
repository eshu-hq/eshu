// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

type liveStoreFixture struct {
	ctx   context.Context
	db    *sql.DB
	store retirement.Store
}

func openLiveStore(t *testing.T) *liveStoreFixture {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the retirement claim store live proofs")
	}
	if disposable := os.Getenv("ESHU_POSTGRES_DISPOSABLE"); disposable != "" {
		adminDSN, err := postgresproof.WithDatabase(dsn, "postgres")
		if err != nil {
			t.Fatalf("derive postgres admin DSN: %v", err)
		}
		ctx, database := postgresproof.OpenDisposableBootstrapDatabase(
			t, adminDSN, disposable, 5*time.Minute,
			func(ctx context.Context, db *sql.DB) error {
				return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
			},
		)
		database.SetMaxOpenConns(16)
		return &liveStoreFixture{ctx: ctx, db: database, store: retirement.NewStore(postgres.SQLDB{DB: database})}
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("parse ESHU_POSTGRES_DSN: %v", err)
	}
	if cfg.Database == "" || cfg.Database == "postgres" {
		t.Fatalf("ESHU_POSTGRES_DSN database %q requires ESHU_POSTGRES_DISPOSABLE=1", cfg.Database)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	t.Cleanup(cancel)
	database, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	database.SetMaxOpenConns(16)
	if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
		t.Fatalf("ApplyBootstrap: %v", err)
	}
	// Clear every table the claim and S2 barrier proofs seed so scheduled
	// runs stay isolated in the shared group database.
	for _, table := range []string{
		"repository_retirements", "shared_projection_intents",
		"shared_projection_unroutable_intents", "shared_projection_partition_leases",
		"fact_work_items", "scope_generations", "ingestion_scopes",
	} {
		if _, err := database.ExecContext(ctx, `DELETE FROM `+table); err != nil {
			t.Fatalf("clear %s: %v", table, err)
		}
	}
	return &liveStoreFixture{ctx: ctx, db: database, store: retirement.NewStore(postgres.SQLDB{DB: database})}
}

func (f *liveStoreFixture) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := f.db.ExecContext(f.ctx, query, args...); err != nil {
		t.Fatalf("exec %.80q: %v", query, err)
	}
}

// seedTombstone inserts one repository_retirements row in the given state,
// due one minute ago; fenced controls fenced_at.
func (f *liveStoreFixture) seedTombstone(t *testing.T, id, state string, fenced bool) {
	t.Helper()
	fencedExpr := "NULL"
	if fenced {
		fencedExpr = "NOW()"
	}
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, idempotency_key_hash, scope_id_hash, generation_ids_hash,
		 fenced_at, graph_repo_root, graph_scope_ids, next_attempt_at, requested_at, updated_at)
		VALUES ($1, $2, $3, $4, 'fenced', 'operator_retired', 'rh', 'operator', 'key-`+id+`', '', '',
		 `+fencedExpr+`, '/repo/`+id+`', '["scope-`+id+`"]'::jsonb, NOW() - interval '1 minute', NOW() - interval '1 hour', NOW())`,
		id, "repo-"+id, "scope-"+id, state)
}

func (f *liveStoreFixture) rowState(t *testing.T, id string) (state, owner string, epoch int64) {
	t.Helper()
	var o sql.NullString
	if err := f.db.QueryRowContext(f.ctx,
		`SELECT state, lease_owner, lease_epoch FROM repository_retirements WHERE retirement_id = $1`, id).
		Scan(&state, &o, &epoch); err != nil {
		t.Fatalf("read row %s: %v", id, err)
	}
	return state, o.String, epoch
}

func TestClaimNextConcurrentDisjointLive(t *testing.T) {
	f := openLiveStore(t)
	const n = 6
	for i := range n {
		f.seedTombstone(t, fmt.Sprintf("rr_conc%d", i), "pending", true)
	}
	var wg sync.WaitGroup
	claimed := make(chan string, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rec, err := f.store.ClaimNext(f.ctx, fmt.Sprintf("owner-%d", i), time.Minute)
			if err != nil {
				t.Errorf("ClaimNext: %v", err)
				return
			}
			if rec == nil {
				t.Errorf("ClaimNext returned nil with %d rows seeded", n)
				return
			}
			claimed <- rec.RetirementID
		}()
	}
	wg.Wait()
	close(claimed)
	seen := map[string]bool{}
	for id := range claimed {
		if seen[id] {
			t.Fatalf("double claim of %s", id)
		}
		seen[id] = true
	}
	if len(seen) != n {
		t.Fatalf("claimed %d distinct rows, want %d", len(seen), n)
	}
	if rec, err := f.store.ClaimNext(f.ctx, "owner-extra", time.Minute); err != nil || rec != nil {
		t.Fatalf("claim past the seeded set = %v, %v; want nil, nil", rec, err)
	}
}

func TestClaimTakeoverRejectsStaleOwnerLive(t *testing.T) {
	f := openLiveStore(t)
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, idempotency_key_hash, scope_id_hash, generation_ids_hash,
		 fenced_at, lease_owner, lease_epoch, claim_until, attempt_count,
		 next_attempt_at, requested_at, updated_at)
		VALUES ('rr_take', 'repo-take', 'scope-take', 'running', 'fenced', 'operator_retired', 'rh',
		 'operator', 'key-take', '', '', NOW(), 'owner-old', 7, NOW() - interval '1 minute', 3,
		 NOW() - interval '1 minute', NOW() - interval '1 hour', NOW())`)

	rec, err := f.store.ClaimNext(f.ctx, "owner-new", time.Minute)
	if err != nil {
		t.Fatalf("ClaimNext takeover: %v", err)
	}
	if rec == nil || !rec.TookOver || rec.LeaseEpoch != 8 || rec.AttemptCount != 4 || rec.TakeoverAt.IsZero() {
		t.Fatalf("takeover record = %+v, want TookOver epoch 8 attempt 4 takeover stamped", rec)
	}

	stale := map[string]func() error{
		"heartbeat": func() error {
			_, err := f.store.Heartbeat(f.ctx, "rr_take", "owner-old", 7, time.Minute)
			return err
		},
		"plan hash cas": func() error {
			return f.store.CompareAndSetPlanHash(f.ctx, "rr_take", "owner-old", 7, "", "plan-x")
		},
		"park": func() error {
			return f.store.Park(f.ctx, "rr_take", "owner-old", 7, "", time.Now())
		},
		"fail": func() error {
			return f.store.Fail(f.ctx, "rr_take", "owner-old", 7, "stale", nil)
		},
	}
	for name, mutate := range stale {
		if err := mutate(); !errors.Is(err, retirement.ErrLeaseLost) {
			t.Fatalf("stale %s err = %v, want ErrLeaseLost", name, err)
		}
	}
	state, owner, epoch := f.rowState(t, "rr_take")
	if state != "running" || owner != "owner-new" || epoch != 8 {
		t.Fatalf("row after stale mutations = %s/%s/%d, want running/owner-new/8", state, owner, epoch)
	}
	// The new owner's heartbeat still holds.
	if _, err := f.store.Heartbeat(f.ctx, "rr_take", "owner-new", 8, time.Minute); err != nil {
		t.Fatalf("new owner heartbeat: %v", err)
	}
}

func TestClaimSkipsUnfencedAndReadmittedLive(t *testing.T) {
	f := openLiveStore(t)
	f.seedTombstone(t, "rr_unfenced", "pending", false)
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, idempotency_key_hash, scope_id_hash, generation_ids_hash,
		 fenced_at, readmitted_at, lease_owner, lease_epoch,
		 next_attempt_at, requested_at, updated_at)
		VALUES ('rr_readmit', 'repo-readmit', 'scope-readmit', 'running', 'fenced', 'operator_retired', 'rh',
		 'operator', 'key-readmit', '', '', NOW(), NOW(), 'owner-x', 2,
		 NOW() - interval '1 minute', NOW() - interval '1 hour', NOW())`)

	if rec, err := f.store.ClaimNext(f.ctx, "owner-a", time.Minute); err != nil || rec != nil {
		t.Fatalf("claim over unfenced+readmitted = %v, %v; want nil, nil", rec, err)
	}
	if _, err := f.store.Heartbeat(f.ctx, "rr_readmit", "owner-x", 2, time.Minute); !errors.Is(err, retirement.ErrLeaseLost) {
		t.Fatalf("readmitted heartbeat err = %v, want ErrLeaseLost", err)
	}
}

func TestPlanHashCASAndParkFailLive(t *testing.T) {
	f := openLiveStore(t)
	f.seedTombstone(t, "rr_plan", "pending", true)
	rec, err := f.store.ClaimNext(f.ctx, "owner-a", time.Minute)
	if err != nil || rec == nil {
		t.Fatalf("claim = %v, %v", rec, err)
	}
	if rec.PlanHash != "" || rec.GraphRepoRoot != "/repo/rr_plan" {
		t.Fatalf("claimed plan/root = %q/%q", rec.PlanHash, rec.GraphRepoRoot)
	}
	if err := f.store.CompareAndSetPlanHash(f.ctx, "rr_plan", "owner-a", rec.LeaseEpoch, "", "plan-a"); err != nil {
		t.Fatalf("cas empty->plan-a: %v", err)
	}
	if err := f.store.CompareAndSetPlanHash(f.ctx, "rr_plan", "owner-a", rec.LeaseEpoch, "", "plan-b"); !errors.Is(err, retirement.ErrPlanHashMismatch) {
		t.Fatalf("cas drift err = %v, want ErrPlanHashMismatch", err)
	}
	if err := f.store.CompareAndSetPlanHash(f.ctx, "rr_plan", "owner-a", rec.LeaseEpoch, "plan-a", "plan-b"); err != nil {
		t.Fatalf("cas plan-a->plan-b: %v", err)
	}
	// Park blocked releases the lease; the row is not due until its time.
	if err := f.store.Park(f.ctx, "rr_plan", "owner-a", rec.LeaseEpoch, "graph_unavailable", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("park blocked: %v", err)
	}
	if state, owner, _ := f.rowState(t, "rr_plan"); state != "blocked" || owner != "" {
		t.Fatalf("parked row = %s/%q, want blocked with no owner", state, owner)
	}
	if rec2, err := f.store.ClaimNext(f.ctx, "owner-b", time.Minute); err != nil || rec2 != nil {
		t.Fatalf("claim before parked due time = %v, %v; want nil, nil", rec2, err)
	}
	f.exec(t, `UPDATE repository_retirements SET next_attempt_at = NOW() - interval '1 second' WHERE retirement_id = 'rr_plan'`)
	rec3, err := f.store.ClaimNext(f.ctx, "owner-b", time.Minute)
	if err != nil || rec3 == nil || rec3.PlanHash != "plan-b" {
		t.Fatalf("reclaim after park = %+v, %v", rec3, err)
	}
	if err := f.store.Fail(f.ctx, "rr_plan", "owner-b", rec3.LeaseEpoch, "plan_hash_mismatch", []byte(`{"want":"plan-c"}`)); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if state, owner, _ := f.rowState(t, "rr_plan"); state != "failed" || owner != "" {
		t.Fatalf("failed row = %s/%q, want failed with no owner", state, owner)
	}
}

// TestClaimNextScaledBacklogLatencyLive proves ClaimNext stays index-backed
// and bounded on a 1,000-row repository_retirements table (900 historical
// complete tombstones + 100 due fenced pending rows) (#10822 S1).
func TestClaimNextScaledBacklogLatencyLive(t *testing.T) {
	f := openLiveStore(t)
	// Seed 900 historical complete tombstones with readmitted_at IS NULL (retired
	// repositories never re-ingested) plus 100 due fenced pending rows so only
	// repository_retirements_runnable_idx skips the complete history.
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
		 generation_ids_hash, fenced_at, next_attempt_at, requested_at, retired_at)
		SELECT
			'rr_hist_' || g, 'repo-hist-' || g, 'scope-hist-' || g, 'complete', 'done',
			'operator_retired', 'rh', 'operator', '', 'kh-' || g, '', '',
			NOW() - interval '2 days', NOW() - interval '2 days', NOW() - interval '2 days',
			NOW() - interval '1 day'
		FROM generate_series(1, 900) AS g`)
	f.exec(t, `INSERT INTO repository_retirements
		(retirement_id, repo_id, scope_id, state, phase, reason_code, reason_hash,
		 actor_class, actor_id_hash, idempotency_key_hash, scope_id_hash,
		 generation_ids_hash, fenced_at, next_attempt_at, requested_at)
		SELECT
			'rr_due_' || lpad(g::text, 3, '0'), 'repo-due-' || g, 'scope-due-' || g, 'pending', 'fenced',
			'operator_retired', 'rh', 'operator', '', 'kd-' || g, '', '',
			NOW() - interval '1 hour', NOW() - make_interval(secs => 200 - g), NOW() - interval '1 hour'
		FROM generate_series(1, 100) AS g`)
	f.exec(t, `ANALYZE repository_retirements`)

	rows, err := f.db.QueryContext(f.ctx, `EXPLAIN (ANALYZE, BUFFERS)
		SELECT retirement_id, state
		FROM repository_retirements
		WHERE readmitted_at IS NULL AND fenced_at IS NOT NULL
		  AND state IN ('pending', 'running', 'blocked', 'repairing_graph')
		  AND ((state IN ('pending', 'blocked', 'repairing_graph') AND next_attempt_at <= NOW())
		    OR (state = 'running' AND (claim_until IS NULL OR claim_until <= NOW())))
		ORDER BY next_attempt_at ASC, requested_at ASC, retirement_id ASC
		FOR UPDATE SKIP LOCKED
		LIMIT 1`)
	if err != nil {
		t.Fatalf("explain due selection: %v", err)
	}
	var planLines []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			_ = rows.Close()
			t.Fatalf("scan explain: %v", err)
		}
		planLines = append(planLines, line)
	}
	_ = rows.Close()
	plan := strings.Join(planLines, "\n")
	if !strings.Contains(plan, "repository_retirements_runnable_idx") {
		t.Fatalf("expected index scan on repository_retirements_runnable_idx:\n%s", plan)
	}

	const samples = 50
	durations := make([]time.Duration, 0, samples)
	for i := range samples {
		start := time.Now()
		rec, err := f.store.ClaimNext(f.ctx, fmt.Sprintf("owner-scale-%d", i), 5*time.Minute)
		durations = append(durations, time.Since(start))
		if err != nil || rec == nil {
			t.Fatalf("ClaimNext sample %d = %+v, %v; want claimed row", i, rec, err)
		}
	}
	slices.Sort(durations)
	p50 := durations[samples/2]
	p95 := durations[(samples*95)/100]
	t.Logf("ClaimNext scaled proof (1000 rows: 900 complete + 100 due, %d samples): p50=%s p95=%s max=%s",
		samples, p50, p95, durations[samples-1])
	if p95 > 25*time.Millisecond {
		t.Fatalf("ClaimNext p95 = %s exceeded 25ms budget (p50=%s max=%s)", p95, p50, durations[samples-1])
	}
}
