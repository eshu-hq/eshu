// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package recovery

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12919 PostgreSQL 18 row-lock + per-scope advisory fence concurrency and scale proofs: 16 concurrent projector and reducer workers continue claiming unrelated scopes B..Q with zero 40P01 while scope A is fenced by either the retirement or refinalize fence and zero rows of scope A are claimed during the hold window; an expired-lease projector heartbeat on scope A blocks on the row lock and returns projectorqueue.ErrProjectorClaimRejected after the retirement fence commits its supersede; per-scope advisory locks block concurrent reducerqueue.ReducerQueue.Enqueue on target scope A (verified via pg_blocking_pids) for both retirement and refinalize while unrelated scope B enqueues and claims freely; rolling-upgrade raw-INSERT phantom rows (pending and live-leased) are caught before commit by both assertRetirementFenced (restart+converge) and AssertRetirementFenced (InflightReducersError even when retired > 0); EXPLAIN (ANALYZE, BUFFERS) verifies both lock-select queries at 20,000 non-terminal reducer rows and 5,000 generations over a 60,000-row table with Index Scan/Bitmap + LockRows; isolated schema per test; enrolled in live-postgres-readiness
//eshu:readiness:env ESHU_POSTGRES_DISPOSABLE ESHU_POSTGRES_DSN

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgshared "github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
)

// Pinned copies of fence statements that moved to the retirement store
// subpackage (retirement/store/fence_sql.go); keep in sync with the store
// SQL until the store export is repointed here.
const fenceLockWorkItemsQuery = `SELECT count(*) FROM (
		SELECT 1 FROM fact_work_items
		WHERE scope_id = ANY($1)
			AND status NOT IN ('succeeded', 'superseded')
		ORDER BY work_item_id COLLATE "C"
		FOR NO KEY UPDATE
	) AS locked`

const fenceReducerRowCountQuery = `SELECT count(*) FROM fact_work_items
		WHERE scope_id = ANY($1) AND stage = 'reducer'
			AND (status IN ('pending', 'retrying', 'failed', 'dead_letter')
				OR (status IN ('claimed', 'running') AND claim_until <= clock_timestamp()))`

func TestRowFenceConcurrencyAllowsUnrelatedScopesAndFencesTargetLive(t *testing.T) {
	for _, form := range []string{"retirement", "refinalize"} {
		t.Run(form, func(t *testing.T) {
			database, ctx := openIsolatedLiveDB(t, "row_fence_"+form,
				"set ESHU_POSTGRES_DSN to run the #12919 row-fence concurrency proofs")

			targetScope, targetGen := seedRowFenceScope(t, ctx, database, "scope-a", "PARTITION:repo-a", 4)
			unrelatedScopes := make([]string, 0, 16)
			for i := 0; i < 16; i++ {
				letter := string(rune('b' + i))
				sID, _ := seedRowFenceScope(t, ctx, database, "scope-"+letter, "PARTITION:repo-"+letter, 4)
				unrelatedScopes = append(unrelatedScopes, sID)
			}

			fenceConn, err := database.Conn(ctx)
			if err != nil {
				t.Fatalf("open fence connection: %v", err)
			}
			defer func() { _ = fenceConn.Close() }()
			fenceTx, err := fenceConn.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin fence transaction: %v", err)
			}
			defer func() { _ = fenceTx.Rollback() }()

			if form == "retirement" {
				if _, err := pgshared.ScanSingleCount(ctx, SQLTx{Tx: fenceTx}, fenceLockWorkItemsQuery, []string{targetScope}); err != nil {
					t.Fatalf("retirement row-lock fence pass 1: %v", err)
				}
				if err := lockstore.AcquireReducerWorkItemScopeFenceExclusiveLocks(ctx, SQLTx{Tx: fenceTx}, []string{targetScope}); err != nil {
					t.Fatalf("retirement scope advisory lock: %v", err)
				}
				locked, err := pgshared.ScanSingleCount(ctx, SQLTx{Tx: fenceTx}, fenceLockWorkItemsQuery, []string{targetScope})
				if err != nil {
					t.Fatalf("retirement row-lock fence pass 2: %v", err)
				}
				if locked != 5 {
					t.Fatalf("retirement locked row count = %d, want 5 (1 projector + 4 reducer)", locked)
				}
			} else {
				var gens reset.Generations
				gens.Append(targetScope, targetGen)
				locked, err := reset.AcquireReducerClaimFence(ctx, resetQueryer{Transaction: SQLTx{Tx: fenceTx}}, gens)
				if err != nil {
					t.Fatalf("AcquireReducerClaimFence: %v", err)
				}
				if locked != 4 {
					t.Fatalf("refinalize locked row count = %d, want 4", locked)
				}
			}

			var (
				targetReducerClaimed   atomic.Int64
				targetProjectorClaimed atomic.Int64
				unrelatedReducerClaims atomic.Int64
				unrelatedProjClaims    atomic.Int64
				deadlockEscapes        atomic.Int64
				unexpectedErrMu        sync.Mutex
				unexpectedErrs         []error
			)
			recordErr := func(err error) {
				if err == nil {
					return
				}
				var pgErr *pgconn.PgError
				if errors.As(err, &pgErr) && pgErr.Code == "40P01" {
					deadlockEscapes.Add(1)
				}
				unexpectedErrMu.Lock()
				unexpectedErrs = append(unexpectedErrs, err)
				unexpectedErrMu.Unlock()
			}

			holdCtx, cancelHold := context.WithTimeout(ctx, 10*time.Second)
			defer cancelHold()

			var wg sync.WaitGroup
			for worker := 0; worker < 8; worker++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					q := reducerqueue.NewReducerQueue(SQLDB{DB: database}, fmt.Sprintf("row-fence-red-%d", idx), time.Minute)
					q.ClaimDomain = reducer.DomainCodeCallMaterialization
					for holdCtx.Err() == nil {
						if unrelatedReducerClaims.Load() >= 16 && unrelatedProjClaims.Load() >= 8 {
							return
						}
						if idx%2 == 0 {
							intents, claimErr := q.ClaimBatch(holdCtx, 2)
							if claimErr != nil {
								if holdCtx.Err() != nil {
									return
								}
								recordErr(claimErr)
								return
							}
							if len(intents) == 0 {
								return
							}
							for _, it := range intents {
								if it.ScopeID == targetScope {
									targetReducerClaimed.Add(1)
								} else {
									unrelatedReducerClaims.Add(1)
								}
							}
						} else {
							it, ok, claimErr := q.Claim(holdCtx)
							if claimErr != nil {
								if holdCtx.Err() != nil {
									return
								}
								recordErr(claimErr)
								return
							}
							if !ok {
								return
							}
							if it.ScopeID == targetScope {
								targetReducerClaimed.Add(1)
							} else {
								unrelatedReducerClaims.Add(1)
							}
						}
					}
				}(worker)
			}

			for worker := 0; worker < 8; worker++ {
				wg.Add(1)
				go func(idx int) {
					defer wg.Done()
					q := projectorqueue.NewProjectorQueue(SQLDB{DB: database}, fmt.Sprintf("row-fence-proj-%d", idx), time.Minute)
					for holdCtx.Err() == nil {
						if unrelatedReducerClaims.Load() >= 16 && unrelatedProjClaims.Load() >= 8 {
							return
						}
						work, ok, claimErr := q.Claim(holdCtx)
						if claimErr != nil {
							if holdCtx.Err() != nil {
								return
							}
							recordErr(claimErr)
							return
						}
						if !ok {
							return
						}
						if work.Scope.ScopeID == targetScope {
							targetProjectorClaimed.Add(1)
						} else {
							unrelatedProjClaims.Add(1)
						}
					}
				}(worker)
			}

			wg.Wait()
			cancelHold()

			if got := deadlockEscapes.Load(); got != 0 {
				t.Fatalf("unretried 40P01 escapes = %d, want 0 (errs=%v)", got, unexpectedErrs)
			}
			if len(unexpectedErrs) > 0 {
				t.Fatalf("unexpected worker errors during fence hold: %v", unexpectedErrs)
			}
			if got := targetReducerClaimed.Load(); got != 0 {
				t.Fatalf("target scope A reducer rows claimed during %s fence = %d, want 0", form, got)
			}
			if form == "retirement" {
				if got := targetProjectorClaimed.Load(); got != 0 {
					t.Fatalf("target scope A projector rows claimed during retirement fence = %d, want 0", got)
				}
			}
			if unrelatedReducerClaims.Load() == 0 {
				t.Fatalf("unrelated scopes B..Q reducer claims during %s fence = 0, want > 0 (scopes=%d)", form, len(unrelatedScopes))
			}
			if unrelatedProjClaims.Load() == 0 {
				t.Fatalf("unrelated scopes B..Q projector claims during %s fence = 0, want > 0", form)
			}
			t.Logf("%s fence hold: target_red=%d target_proj=%d unrelated_red=%d unrelated_proj=%d",
				form, targetReducerClaimed.Load(), targetProjectorClaimed.Load(),
				unrelatedReducerClaims.Load(), unrelatedProjClaims.Load())

			if err := fenceTx.Commit(); err != nil {
				t.Fatalf("commit fence tx: %v", err)
			}

			// After releasing the fence, target scope A's reducer work becomes claimable.
			postReducer := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "post-fence-red", time.Minute)
			postReducer.ClaimDomain = reducer.DomainCodeCallMaterialization
			var claimedTargetAfter int
			for i := 0; i < 64; i++ {
				intents, err := postReducer.ClaimBatch(ctx, 4)
				if err != nil {
					t.Fatalf("post-fence ClaimBatch: %v", err)
				}
				if len(intents) == 0 {
					break
				}
				for _, it := range intents {
					if it.ScopeID == targetScope {
						claimedTargetAfter++
					}
				}
			}
			if claimedTargetAfter != 4 {
				t.Fatalf("target scope A reducer rows claimed after fence release = %d, want 4", claimedTargetAfter)
			}
		})
	}
}

func TestRowFenceExpiredProjectorHeartbeatRejectsAfterSupersedeLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "row_fence_proj_hb",
		"set ESHU_POSTGRES_DSN to run the #12919 expired projector heartbeat proof")

	partition := "PARTITION:row-fence-hb"
	scopeID, _ := seedRowFenceScope(t, ctx, database, "scope-hb-a", partition, 1)

	projQueue := projectorqueue.NewProjectorQueue(SQLDB{DB: database}, "hb-projector-worker", time.Minute)
	claimed, ok, err := projQueue.Claim(ctx)
	if err != nil || !ok {
		t.Fatalf("seed Claim() ok=%v err=%v, want claimed work item", ok, err)
	}
	if claimed.Scope.ScopeID != scopeID {
		t.Fatalf("claimed scope = %q, want %q", claimed.Scope.ScopeID, scopeID)
	}
	// Expire the lease so the retirement drain sees no live lease and proceeds
	// to acquire FOR NO KEY UPDATE on the row.
	if _, err := database.ExecContext(ctx,
		`UPDATE fact_work_items SET claim_until = clock_timestamp() - interval '2 minutes' WHERE work_item_id = $1`,
		claimed.WorkItemID,
	); err != nil {
		t.Fatalf("expire projector lease: %v", err)
	}

	fenceConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open fence connection: %v", err)
	}
	defer func() { _ = fenceConn.Close() }()
	var fencePID int
	if err := fenceConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&fencePID); err != nil {
		t.Fatalf("read fence backend pid: %v", err)
	}

	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFence := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFence)

	fenceDB := &refinalizeRowLockPauseDB{
		beginner: claimFenceConn{Conn: fenceConn},
		locked:   locked,
		release:  release,
	}
	fencer := retirementstore.NewRetirementFencer(SQLDB{DB: database}, fenceDB)
	fenceDone := make(chan error, 1)
	go func() {
		_, fenceErr := fencer.FenceRepository(ctx, retirementstore.FenceRequest{
			Retirements: []retirementstore.FenceRetirement{
				{RetirementID: "rr_hb01", RepoID: partition, ScopeID: scopeID},
			},
			ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
			ReasonHash:         "h",
			ActorClass:         "operator",
			IdempotencyKeyHash: "hb-key-1",
		})
		fenceDone <- fenceErr
	}()

	select {
	case <-locked:
	case fenceErr := <-fenceDone:
		t.Fatalf("FenceRepository finished before row-lock pause: %v", fenceErr)
	case <-time.After(10 * time.Second):
		t.Fatal("FenceRepository did not reach row-lock pause")
	}

	hbConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open heartbeat connection: %v", err)
	}
	defer func() { _ = hbConn.Close() }()
	var hbPID int
	if err := hbConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&hbPID); err != nil {
		t.Fatalf("read heartbeat backend pid: %v", err)
	}
	hbQueue := projectorqueue.NewProjectorQueue(claimFenceConn{Conn: hbConn}, "hb-projector-worker", time.Minute)
	hbDone := make(chan error, 1)
	go func() {
		hbDone <- hbQueue.Heartbeat(ctx, claimed)
	}()

	assertBackendBlockedByPID(t, ctx, database, hbPID, fencePID)

	releaseFence()
	select {
	case fenceErr := <-fenceDone:
		if fenceErr != nil {
			t.Fatalf("FenceRepository() error = %v", fenceErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("FenceRepository did not finish after release")
	}
	select {
	case hbErr := <-hbDone:
		if !errors.Is(hbErr, projectorqueue.ErrProjectorClaimRejected) {
			t.Fatalf("Heartbeat() after fence supersede error = %v, want %v", hbErr, projectorqueue.ErrProjectorClaimRejected)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Heartbeat did not return after fence commit")
	}
}

func TestRowFencePhantomReducerEnqueueRestartsAndConvergesLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "row_fence_phantom",
		"set ESHU_POSTGRES_DSN to run the #12919 phantom enqueue restart proof")

	partition := "PARTITION:row-fence-phantom"
	scopeID, genID := seedRowFenceScope(t, ctx, database, "scope-phantom-a", partition, 1)

	var (
		beginAttempts atomic.Int32
		injectedOnce  sync.Once
		injectErr     error
	)
	injectPhantom := func() {
		injectedOnce.Do(func() {
			// Simulate an old-binary rolling-upgrade writer inserting a pending
			// reducer row directly without taking the shared scope advisory lock.
			now := time.Now().UTC()
			_, injectErr = database.ExecContext(ctx, `INSERT INTO fact_work_items
				(work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
				 status, visible_at, payload, created_at, updated_at)
				VALUES ($1, $2, $3, 'reducer', $4, $5, $6, 'pending', $7, '{}'::jsonb, $7, $7)`,
				"red-phantom-mid-fence-"+scopeID,
				scopeID,
				genID,
				reducer.DomainCodeCallMaterialization,
				"scope-"+scopeID+"-phantom",
				"key-phantom-"+scopeID,
				now,
			)
		})
	}

	wrappedDB := &phantomAfterReducerMarkDB{
		SQLDB:         SQLDB{DB: database},
		beginAttempts: &beginAttempts,
		onReducerMark: injectPhantom,
	}
	fencer := retirementstore.NewRetirementFencer(SQLDB{DB: database}, wrappedDB)
	fencer.Options.Sleep = func(time.Duration) {}

	result, err := fencer.FenceRepository(ctx, retirementstore.FenceRequest{
		Retirements: []retirementstore.FenceRetirement{
			{RetirementID: "rr_phantom01", RepoID: partition, ScopeID: scopeID},
		},
		ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
		ReasonHash:         "h",
		ActorClass:         "operator",
		IdempotencyKeyHash: "phantom-key-1",
	})
	if err != nil {
		t.Fatalf("FenceRepository() after phantom enqueue = %v, want convergence", err)
	}
	if injectErr != nil {
		t.Fatalf("phantom Enqueue() error = %v", injectErr)
	}
	if got := beginAttempts.Load(); got != 2 {
		t.Fatalf("fence transaction attempts = %d, want 2 (restart after phantom row)", got)
	}
	if result.ReducerRowsMarked != 2 {
		t.Fatalf("ReducerRowsMarked = %d, want 2 (original + phantom)", result.ReducerRowsMarked)
	}

	var remainingMarkable int
	if err := database.QueryRowContext(ctx, fenceReducerRowCountQuery, []string{scopeID}).Scan(&remainingMarkable); err != nil {
		t.Fatalf("count remaining markable reducer rows: %v", err)
	}
	if remainingMarkable != 0 {
		t.Fatalf("remaining markable reducer rows = %d, want 0", remainingMarkable)
	}
	var supersededCount int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_work_items WHERE scope_id = $1 AND stage = 'reducer' AND status = 'superseded' AND failure_class = 'repository_retired'`,
		scopeID,
	).Scan(&supersededCount); err != nil {
		t.Fatalf("count superseded reducer rows: %v", err)
	}
	if supersededCount != 2 {
		t.Fatalf("superseded reducer rows = %d, want 2", supersededCount)
	}
}

func seedRowFenceScope(
	t *testing.T,
	ctx context.Context,
	database *sql.DB,
	scopeID, partition string,
	reducerItems int,
) (string, string) {
	t.Helper()
	genID := scopeID + "-gen-1"
	now := time.Now().UTC()
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes
		(scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		 observed_at, ingested_at, status, active_generation_id, payload)
		VALUES ($1, 'repository', 'git', $2, 'git_collector', $3, $4, $4, 'active', $5, '{}'::jsonb)`,
		scopeID, "key-"+scopeID, partition, now, genID,
	); err != nil {
		t.Fatalf("seed scope %s: %v", scopeID, err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations
		(generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at, payload)
		VALUES ($1, $2, 'push', $3, $3, 'active', $3, '{}'::jsonb)`,
		genID, scopeID, now,
	); err != nil {
		t.Fatalf("seed generation %s: %v", genID, err)
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
		(work_item_id, scope_id, generation_id, stage, domain, status, visible_at, payload, created_at, updated_at)
		VALUES ($1, $2, $3, 'projector', 'source_local', 'pending', $4, '{}'::jsonb, $4, $4)`,
		"proj-"+scopeID, scopeID, genID, now,
	); err != nil {
		t.Fatalf("seed projector work %s: %v", scopeID, err)
	}
	for i := 0; i < reducerItems; i++ {
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
			(work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
			 status, visible_at, payload, created_at, updated_at)
			VALUES ($1, $2, $3, 'reducer', $4, $5, $6, 'pending', $7, '{}'::jsonb, $7, $7)`,
			fmt.Sprintf("red-%s-%02d", scopeID, i),
			scopeID,
			genID,
			reducer.DomainCodeCallMaterialization,
			fmt.Sprintf("scope-%s-lane-%02d", scopeID, i),
			fmt.Sprintf("key-%s-%02d", scopeID, i),
			now,
		); err != nil {
			t.Fatalf("seed reducer work %s/%d: %v", scopeID, i, err)
		}
	}
	return scopeID, genID
}

type phantomAfterReducerMarkDB struct {
	SQLDB
	beginAttempts   *atomic.Int32
	onReducerMark   func()
	onFirstRollback func()
}

func (d *phantomAfterReducerMarkDB) Begin(ctx context.Context) (db.Transaction, error) {
	attempt := d.beginAttempts.Add(1)
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &phantomAfterReducerMarkTx{
		Transaction:     tx,
		attempt:         attempt,
		onReducerMark:   d.onReducerMark,
		onFirstRollback: d.onFirstRollback,
	}, nil
}

type phantomAfterReducerMarkTx struct {
	db.Transaction
	attempt         int32
	onReducerMark   func()
	onFirstRollback func()
}

func (t *phantomAfterReducerMarkTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := t.Transaction.QueryContext(ctx, query, args...)
	if err == nil && t.attempt == 1 && strings.Contains(query, "SET status = 'superseded'") && strings.Contains(query, "stage = 'reducer'") {
		t.onReducerMark()
	}
	return rows, err
}

func (t *phantomAfterReducerMarkTx) Rollback() error {
	err := t.Transaction.Rollback()
	if t.attempt == 1 && t.onFirstRollback != nil {
		t.onFirstRollback()
	}
	return err
}

func TestRowFenceExplainAtScaleLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "row_fence_explain",
		"set ESHU_POSTGRES_DSN to run the #12919 row-fence EXPLAIN scale proof")

	// Seed 25 target scopes (5,000 generations, 20,000 pending reducer rows +
	// 25 pending projector rows) plus 100 background scopes (500 generations,
	// 40,000 rows: 30,000 succeeded + 10,000 pending).
	seedStmts := []string{
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, payload)
		SELECT 'retire-scope-'||lpad(i::text, 2, '0'), 'repository', 'git', 'k-ret-'||i, 'git_collector',
			'PARTITION:retire-'||i, NOW(), NOW(), 'active', '{}'::jsonb
		FROM generate_series(1, 25) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'retire-gen-'||lpad(s::text, 2, '0')||'-'||lpad(g::text, 3, '0'),
			'retire-scope-'||lpad(s::text, 2, '0'), 'push', NOW(), NOW(), 'failed', '{}'::jsonb
		FROM generate_series(1, 25) AS s CROSS JOIN generate_series(1, 200) AS g`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
		SELECT 'retire-red-'||lpad(s::text, 2, '0')||'-'||lpad(g::text, 3, '0')||'-'||r,
			'retire-scope-'||lpad(s::text, 2, '0'),
			'retire-gen-'||lpad(s::text, 2, '0')||'-'||lpad(g::text, 3, '0'),
			'reducer', 'code_call_materialization', 'pending', '{}'::jsonb, NOW(), NOW()
		FROM generate_series(1, 25) AS s
		CROSS JOIN generate_series(1, 200) AS g
		CROSS JOIN generate_series(1, 4) AS r`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
		SELECT 'retire-proj-'||lpad(s::text, 2, '0'),
			'retire-scope-'||lpad(s::text, 2, '0'),
			'retire-gen-'||lpad(s::text, 2, '0')||'-001',
			'projector', 'source_local', 'pending', '{}'::jsonb, NOW(), NOW()
		FROM generate_series(1, 25) AS s`,
		`INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
			observed_at, ingested_at, status, payload)
		SELECT 'bg-scope-'||lpad(i::text, 3, '0'), 'repository', 'git', 'k-bg-'||i, 'git_collector',
			'PARTITION:bg-'||i, NOW(), NOW(), 'active', '{}'::jsonb
		FROM generate_series(1, 100) AS i`,
		`INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, payload)
		SELECT 'bg-gen-'||lpad(s::text, 3, '0')||'-'||lpad(g::text, 2, '0'),
			'bg-scope-'||lpad(s::text, 3, '0'), 'push', NOW(), NOW(), 'superseded', '{}'::jsonb
		FROM generate_series(1, 100) AS s CROSS JOIN generate_series(1, 5) AS g`,
		`INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status, payload, created_at, updated_at)
		SELECT 'bg-work-'||lpad(s::text, 3, '0')||'-'||lpad(g::text, 2, '0')||'-'||lpad(r::text, 2, '0'),
			'bg-scope-'||lpad(s::text, 3, '0'),
			'bg-gen-'||lpad(s::text, 3, '0')||'-'||lpad(g::text, 2, '0'),
			'reducer', 'code_call_materialization',
			CASE WHEN r <= 60 THEN 'succeeded' ELSE 'pending' END,
			'{}'::jsonb, NOW(), NOW()
		FROM generate_series(1, 100) AS s
		CROSS JOIN generate_series(1, 5) AS g
		CROSS JOIN generate_series(1, 80) AS r`,
		`VACUUM ANALYZE fact_work_items`,
	}
	for _, stmt := range seedStmts {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed EXPLAIN corpus: %v\n%s", err, stmt)
		}
	}

	targetScopes := make([]string, 0, 25)
	pairScopes := make([]string, 0, 5000)
	pairGens := make([]string, 0, 5000)
	for s := 1; s <= 25; s++ {
		sID := fmt.Sprintf("retire-scope-%02d", s)
		targetScopes = append(targetScopes, sID)
		for g := 1; g <= 200; g++ {
			pairScopes = append(pairScopes, sID)
			pairGens = append(pairGens, fmt.Sprintf("retire-gen-%02d-%03d", s, g))
		}
	}

	runExplain := func(name, query string, args ...any) string {
		t.Helper()
		tx, err := database.BeginTx(ctx, nil)
		if err != nil {
			t.Fatalf("begin %s explain tx: %v", name, err)
		}
		defer func() { _ = tx.Rollback() }()
		rows, err := tx.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
		if err != nil {
			t.Fatalf("EXPLAIN %s: %v", name, err)
		}
		defer func() { _ = rows.Close() }()
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan %s plan: %v", name, err)
			}
			lines = append(lines, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("iterate %s plan: %v", name, err)
		}
		plan := strings.Join(lines, "\n")
		t.Logf("%s EXPLAIN (ANALYZE, BUFFERS):\n%s", name, plan)
		return plan
	}

	retirePlan := runExplain("retirement_row_fence_25scopes_20025rows", fenceLockWorkItemsQuery, targetScopes)
	if !strings.Contains(retirePlan, "LockRows") {
		t.Fatalf("retirement plan missing LockRows node:\n%s", retirePlan)
	}
	if !strings.Contains(retirePlan, "Index Scan") && !strings.Contains(retirePlan, "Bitmap") {
		t.Fatalf("retirement plan missing Index Scan or Bitmap access path:\n%s", retirePlan)
	}

	refinalizePlan := runExplain("refinalize_row_fence_5000gens_20000rows", reset.RefinalizeReducerClaimFenceQuery, pairScopes, pairGens)
	if !strings.Contains(refinalizePlan, "LockRows") {
		t.Fatalf("refinalize plan missing LockRows node:\n%s", refinalizePlan)
	}
	if !strings.Contains(refinalizePlan, "Index Scan") && !strings.Contains(refinalizePlan, "Bitmap") {
		t.Fatalf("refinalize plan missing Index Scan or Bitmap access path:\n%s", refinalizePlan)
	}
}

func TestRowFenceRetirementAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "row_fence_adv_ret",
		"set ESHU_POSTGRES_DSN to run the #12919 retirement per-scope advisory fence proof")

	partA := "PARTITION:row-fence-adv-ret-a"
	partB := "PARTITION:row-fence-adv-ret-b"
	scopeA, genA := seedRowFenceScope(t, ctx, database, "scope-adv-ret-a", partA, 1)
	scopeB, genB := seedRowFenceScope(t, ctx, database, "scope-adv-ret-b", partB, 1)

	fenceConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open fence connection: %v", err)
	}
	defer func() { _ = fenceConn.Close() }()
	var fencePID int
	if err := fenceConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&fencePID); err != nil {
		t.Fatalf("read fence backend pid: %v", err)
	}

	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseFence := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseFence)

	fencer := retirementstore.NewRetirementFencer(SQLDB{DB: database}, &fenceAfterPass2PauseDB{
		beginner: claimFenceConn{Conn: fenceConn},
		locked:   locked,
		release:  release,
	})
	type fenceOutcome struct {
		result retirementstore.FenceResult
		err    error
	}
	fenceDone := make(chan fenceOutcome, 1)
	go func() {
		res, fenceErr := fencer.FenceRepository(ctx, retirementstore.FenceRequest{
			Retirements:        []retirementstore.FenceRetirement{{RetirementID: "rr_adv01", RepoID: partA, ScopeID: scopeA}},
			ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
			ReasonHash:         "h",
			ActorClass:         "operator",
			IdempotencyKeyHash: "adv-ret-key-1",
		})
		fenceDone <- fenceOutcome{result: res, err: fenceErr}
	}()

	select {
	case <-locked:
	case out := <-fenceDone:
		t.Fatalf("FenceRepository finished before pass-2 fence pause: err=%v", out.err)
	case <-time.After(10 * time.Second):
		t.Fatal("FenceRepository did not reach pass-2 fence pause")
	}

	enqueueAConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open target enqueue connection: %v", err)
	}
	defer func() { _ = enqueueAConn.Close() }()
	var enqueueAPID int
	if err := enqueueAConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&enqueueAPID); err != nil {
		t.Fatalf("read target enqueue pid: %v", err)
	}
	enqueueADone := make(chan error, 1)
	go func() {
		rq := reducerqueue.NewReducerQueue(claimFenceConn{Conn: enqueueAConn}, "adv-ret-enq-a", time.Minute)
		_, enqErr := rq.Enqueue(ctx, []runtime.ReducerIntent{{
			ScopeID:      scopeA,
			GenerationID: genA,
			Domain:       reducer.DomainCodeCallMaterialization,
			EntityKey:    "blocked-target-entity",
			Reason:       "target enqueue during retirement fence",
			FactID:       "fact-target-adv",
			SourceSystem: "git",
		}})
		enqueueADone <- enqErr
	}()
	assertBackendBlockedByPID(t, ctx, database, enqueueAPID, fencePID)

	// Unrelated scope B enqueues and claims freely while scope A is fenced.
	enqueueBConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open unrelated enqueue connection: %v", err)
	}
	defer func() { _ = enqueueBConn.Close() }()
	rqB := reducerqueue.NewReducerQueue(claimFenceConn{Conn: enqueueBConn}, "adv-ret-enq-b", time.Minute)
	resB, err := rqB.Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID:      scopeB,
		GenerationID: genB,
		Domain:       reducer.DomainCodeCallMaterialization,
		EntityKey:    "unrelated-scope-b-entity",
		Reason:       "unrelated enqueue during retirement fence",
		FactID:       "fact-unrelated-adv",
		SourceSystem: "git",
	}})
	if err != nil || resB.Count != 1 {
		t.Fatalf("unrelated scope B Enqueue() = (%+v, %v), want count=1 err=nil", resB, err)
	}
	claimQ := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "adv-ret-claimer", time.Minute)
	claimQ.ClaimDomain = reducer.DomainCodeCallMaterialization
	claimed, err := claimQ.ClaimBatch(ctx, 4)
	if err != nil {
		t.Fatalf("ClaimBatch during retirement fence: %v", err)
	}
	if len(claimed) == 0 {
		t.Fatal("ClaimBatch returned 0 items, want unrelated scope B work")
	}
	for _, it := range claimed {
		if it.ScopeID == scopeA {
			t.Fatalf("claimed fenced scope A item %q during retirement hold", it.IntentID)
		}
	}

	releaseFence()
	select {
	case out := <-fenceDone:
		if out.err != nil {
			t.Fatalf("FenceRepository() error = %v", out.err)
		}
		if out.result.ReducerRowsMarked != 1 {
			t.Fatalf("ReducerRowsMarked = %d, want 1", out.result.ReducerRowsMarked)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("FenceRepository did not finish after release")
	}
	select {
	case enqErr := <-enqueueADone:
		if enqErr != nil {
			t.Fatalf("target scope A Enqueue() after fence release error = %v", enqErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("target scope A Enqueue did not unblock after fence release")
	}
	var liveLeasesA int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM fact_work_items WHERE scope_id = $1 AND status IN ('claimed', 'running') AND claim_until > clock_timestamp()`,
		scopeA,
	).Scan(&liveLeasesA); err != nil {
		t.Fatalf("count live leases on scope A: %v", err)
	}
	if liveLeasesA != 0 {
		t.Fatalf("live leases on scope A = %d, want 0", liveLeasesA)
	}
}

func TestRowFenceRefinalizeAdvisoryBlocksTargetEnqueueAllowsUnrelatedLive(t *testing.T) {
	database, ctx := openIsolatedLiveDB(t, "row_fence_adv_refin",
		"set ESHU_POSTGRES_DSN to run the #12919 refinalize per-scope advisory fence proof")

	scopeA, genA := seedRowFenceScope(t, ctx, database, "scope-adv-refin-a", "PARTITION:adv-refin-a", 1)
	scopeB, genB := seedRowFenceScope(t, ctx, database, "scope-adv-refin-b", "PARTITION:adv-refin-b", 1)
	seedActiveRelationshipGeneration(t, ctx, database, genA, scopeA)

	recoveryConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open recovery connection: %v", err)
	}
	defer func() { _ = recoveryConn.Close() }()
	var recoveryPID int
	if err := recoveryConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&recoveryPID); err != nil {
		t.Fatalf("read recovery backend pid: %v", err)
	}

	locked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseRecovery := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseRecovery)

	recoveryDone := make(chan error, 1)
	go func() {
		_, refErr := NewRecoveryStore(&fenceAfterPass2PauseDB{
			beginner: claimFenceConn{Conn: recoveryConn},
			locked:   locked,
			release:  release,
		}).RefinalizeScopeProjections(ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeA}}, time.Now().UTC())
		recoveryDone <- refErr
	}()

	select {
	case <-locked:
	case refErr := <-recoveryDone:
		t.Fatalf("RefinalizeScopeProjections finished before pass-2 fence pause: %v", refErr)
	case <-time.After(10 * time.Second):
		t.Fatal("RefinalizeScopeProjections did not reach pass-2 fence pause")
	}

	enqueueAConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open target enqueue connection: %v", err)
	}
	defer func() { _ = enqueueAConn.Close() }()
	var enqueueAPID int
	if err := enqueueAConn.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&enqueueAPID); err != nil {
		t.Fatalf("read target enqueue pid: %v", err)
	}
	enqueueADone := make(chan error, 1)
	go func() {
		rq := reducerqueue.NewReducerQueue(claimFenceConn{Conn: enqueueAConn}, "adv-refin-enq-a", time.Minute)
		_, enqErr := rq.Enqueue(ctx, []runtime.ReducerIntent{{
			ScopeID:      scopeA,
			GenerationID: genA,
			Domain:       reducer.DomainCodeCallMaterialization,
			EntityKey:    "blocked-refin-entity",
			Reason:       "target enqueue during refinalize fence",
			FactID:       "fact-target-refin-adv",
			SourceSystem: "git",
		}})
		enqueueADone <- enqErr
	}()
	assertBackendBlockedByPID(t, ctx, database, enqueueAPID, recoveryPID)

	// Unrelated scope B enqueues and claims freely while scope A is fenced.
	enqueueBConn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("open unrelated enqueue connection: %v", err)
	}
	defer func() { _ = enqueueBConn.Close() }()
	rqB := reducerqueue.NewReducerQueue(claimFenceConn{Conn: enqueueBConn}, "adv-refin-enq-b", time.Minute)
	resB, err := rqB.Enqueue(ctx, []runtime.ReducerIntent{{
		ScopeID:      scopeB,
		GenerationID: genB,
		Domain:       reducer.DomainCodeCallMaterialization,
		EntityKey:    "unrelated-refin-b",
		Reason:       "unrelated enqueue during refinalize fence",
		FactID:       "fact-unrelated-refin-adv",
		SourceSystem: "git",
	}})
	if err != nil || resB.Count != 1 {
		t.Fatalf("unrelated scope B Enqueue() = (%+v, %v), want count=1 err=nil", resB, err)
	}
	claimQ := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "adv-refin-claimer", time.Minute)
	claimQ.ClaimDomain = reducer.DomainCodeCallMaterialization
	claimed, err := claimQ.ClaimBatch(ctx, 4)
	if err != nil {
		t.Fatalf("ClaimBatch during refinalize fence: %v", err)
	}
	if len(claimed) == 0 {
		t.Fatal("ClaimBatch returned 0 items, want unrelated scope B work")
	}
	for _, it := range claimed {
		if it.ScopeID == scopeA {
			t.Fatalf("claimed fenced scope A item %q during refinalize hold", it.IntentID)
		}
	}

	releaseRecovery()
	select {
	case refErr := <-recoveryDone:
		if refErr != nil {
			t.Fatalf("RefinalizeScopeProjections() error = %v", refErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("RefinalizeScopeProjections did not finish after release")
	}
	select {
	case enqErr := <-enqueueADone:
		if enqErr != nil {
			t.Fatalf("target scope A Enqueue() after refinalize release error = %v", enqErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("target scope A Enqueue did not unblock after refinalize release")
	}
	if got := relationshipGenerationStatus(t, ctx, database, genA); got != "superseded" {
		t.Fatalf("relationship generation status = %q, want superseded", got)
	}
}

func TestRowFenceRollingUpgradePhantomLiveLeaseCaughtByBothFencesLive(t *testing.T) {
	t.Run("retirement", func(t *testing.T) {
		database, ctx := openIsolatedLiveDB(t, "row_fence_ru_ret",
			"set ESHU_POSTGRES_DSN to run the #12919 rolling-upgrade retirement phantom live-lease proof")

		partition := "PARTITION:row-fence-ru-ret"
		scopeID, genID := seedRowFenceScope(t, ctx, database, "scope-ru-ret", partition, 1)
		phantomID := "red-ru-phantom-" + scopeID

		var (
			beginAttempts atomic.Int32
			injectedOnce  sync.Once
			injectErr     error
		)
		injectLivePhantom := func() {
			injectedOnce.Do(func() {
				now := time.Now().UTC()
				// Raw INSERT bypassing the shared advisory lock (simulating an old binary).
				if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
					(work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
					 status, visible_at, payload, created_at, updated_at)
					VALUES ($1, $2, $3, 'reducer', $4, $5, $6, 'pending', $7, '{}'::jsonb, $7, $7)`,
					phantomID, scopeID, genID, reducer.DomainCodeCallMaterialization,
					"scope-"+scopeID+"-ru-phantom", "key-ru-phantom", now,
				); err != nil {
					injectErr = fmt.Errorf("raw phantom insert: %w", err)
					return
				}
				claimer := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "ru-phantom-worker", time.Minute)
				claimer.ClaimDomain = reducer.DomainCodeCallMaterialization
				intents, err := claimer.ClaimBatch(ctx, 1)
				if err != nil {
					injectErr = fmt.Errorf("claim phantom row: %w", err)
					return
				}
				if len(intents) != 1 || intents[0].IntentID != phantomID {
					injectErr = fmt.Errorf("claimed phantom intents = %#v, want [%s]", intents, phantomID)
				}
			})
		}
		expireLivePhantom := func() {
			_, _ = database.ExecContext(ctx,
				`UPDATE fact_work_items SET claim_until = clock_timestamp() - interval '1 minute' WHERE work_item_id = $1`,
				phantomID,
			)
		}

		wrappedDB := &phantomAfterReducerMarkDB{
			SQLDB:           SQLDB{DB: database},
			beginAttempts:   &beginAttempts,
			onReducerMark:   injectLivePhantom,
			onFirstRollback: expireLivePhantom,
		}
		fencer := retirementstore.NewRetirementFencer(SQLDB{DB: database}, wrappedDB)
		fencer.Options.Sleep = func(time.Duration) {}

		result, err := fencer.FenceRepository(ctx, retirementstore.FenceRequest{
			Retirements:        []retirementstore.FenceRetirement{{RetirementID: "rr_ru01", RepoID: partition, ScopeID: scopeID}},
			ReasonCode:         retirementstore.RetirementReasonOperatorRetired,
			ReasonHash:         "h",
			ActorClass:         "operator",
			IdempotencyKeyHash: "ru-ret-key-1",
		})
		if err != nil {
			t.Fatalf("FenceRepository() after rolling-upgrade phantom live lease = %v, want restart+convergence", err)
		}
		if injectErr != nil {
			t.Fatalf("inject rolling-upgrade phantom live lease: %v", injectErr)
		}
		if got := beginAttempts.Load(); got != 2 {
			t.Fatalf("fence transaction attempts = %d, want 2 (step-8 live-lease check must restart)", got)
		}
		if result.ReducerRowsMarked != 2 {
			t.Fatalf("ReducerRowsMarked = %d, want 2 (original + phantom)", result.ReducerRowsMarked)
		}
	})

	t.Run("refinalize", func(t *testing.T) {
		database, ctx := openIsolatedLiveDB(t, "row_fence_ru_refin",
			"set ESHU_POSTGRES_DSN to run the #12919 rolling-upgrade refinalize phantom live-lease proof")

		scopeID, genID := seedRowFenceScope(t, ctx, database, "scope-ru-refin", "PARTITION:ru-refin", 1)
		seedActiveRelationshipGeneration(t, ctx, database, genID, scopeID)
		phantomID := "red-ru-refin-phantom-" + scopeID

		var injectErr error
		wrappedDB := &phantomAfterRetireGenerationsDB{
			SQLDB: SQLDB{DB: database},
			onRetireGenerations: func() {
				now := time.Now().UTC()
				// Raw INSERT bypassing the shared advisory lock (simulating an old binary),
				// followed immediately by a worker claim producing a live lease AFTER
				// UPDATE relationship_generations already retired 1 row (retired == 1 > 0).
				if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items
					(work_item_id, scope_id, generation_id, stage, domain, conflict_domain, conflict_key,
					 status, visible_at, payload, created_at, updated_at)
					VALUES ($1, $2, $3, 'reducer', $4, $5, $6, 'pending', $7, '{}'::jsonb, $7, $7)`,
					phantomID, scopeID, genID, reducer.DomainCodeCallMaterialization,
					"scope-"+scopeID+"-ru-refin-phantom", "key-ru-refin-phantom", now,
				); err != nil {
					injectErr = fmt.Errorf("raw phantom insert: %w", err)
					return
				}
				claimer := reducerqueue.NewReducerQueue(SQLDB{DB: database}, "ru-refin-phantom-worker", time.Minute)
				claimer.ClaimDomain = reducer.DomainCodeCallMaterialization
				intents, err := claimer.ClaimBatch(ctx, 1)
				if err != nil {
					injectErr = fmt.Errorf("claim phantom row: %w", err)
					return
				}
				if len(intents) != 1 || intents[0].IntentID != phantomID {
					injectErr = fmt.Errorf("claimed phantom intents = %#v, want [%s]", intents, phantomID)
				}
			},
		}

		_, err := NewRecoveryStore(wrappedDB).RefinalizeScopeProjections(
			ctx, recovery.RefinalizeFilter{ScopeIDs: []string{scopeID}}, time.Now().UTC(),
		)
		if injectErr != nil {
			t.Fatalf("inject rolling-upgrade phantom live lease: %v", injectErr)
		}
		var inflightErr *reset.InflightReducersError
		if !errors.As(err, &inflightErr) {
			t.Fatalf("RefinalizeScopeProjections() error = %v, want *reset.InflightReducersError even when retired > 0", err)
		}
		if got := relationshipGenerationStatus(t, ctx, database, genID); got != "active" {
			t.Fatalf("relationship generation status after abort = %q, want active (rolled back)", got)
		}
	})
}

type fenceAfterPass2PauseDB struct {
	beginner db.Beginner
	locked   chan<- struct{}
	release  <-chan struct{}
}

func (d *fenceAfterPass2PauseDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return d.beginner.(db.Queryer).QueryContext(ctx, query, args...)
}

func (d *fenceAfterPass2PauseDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.beginner.(db.ExecQueryer).ExecContext(ctx, query, args...)
}

func (d *fenceAfterPass2PauseDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.beginner.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &fenceAfterPass2PauseTx{Transaction: tx, locked: d.locked, release: d.release}, nil
}

type fenceAfterPass2PauseTx struct {
	db.Transaction
	locked  chan<- struct{}
	release <-chan struct{}
	passes  atomic.Int32
	once    sync.Once
}

func (t *fenceAfterPass2PauseTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := t.Transaction.QueryContext(ctx, query, args...)
	if err == nil && isRowLockFenceQuery(query) && t.passes.Add(1) == 2 {
		return &pauseAfterCloseRows{Rows: rows, ctx: ctx, locked: t.locked, release: t.release, once: &t.once}, nil
	}
	return rows, err
}

type phantomAfterRetireGenerationsDB struct {
	SQLDB
	onRetireGenerations func()
}

func (d *phantomAfterRetireGenerationsDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &phantomAfterRetireGenerationsTx{Transaction: tx, onRetireGenerations: d.onRetireGenerations}, nil
}

type phantomAfterRetireGenerationsTx struct {
	db.Transaction
	onRetireGenerations func()
	once                sync.Once
}

func (t *phantomAfterRetireGenerationsTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	res, err := t.Transaction.ExecContext(ctx, query, args...)
	if err == nil && strings.Contains(query, "UPDATE relationship_generations") {
		t.once.Do(t.onRetireGenerations)
	}
	return res, err
}
