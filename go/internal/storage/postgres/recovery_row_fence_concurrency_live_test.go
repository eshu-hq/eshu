// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

//eshu:readiness live-postgres-readiness
//eshu:readiness:reason #12919 PostgreSQL 18 row-lock fence concurrency and scale proofs: 16 concurrent projector and reducer workers continue claiming unrelated scopes B..Q with zero 40P01 while scope A is fenced by either the retirement or refinalize FOR NO KEY UPDATE row-lock query and zero rows of scope A are claimed during the hold window; an expired-lease projector heartbeat on scope A blocks on the row lock and returns ErrProjectorClaimRejected after the retirement fence commits its supersede; a phantom ReducerQueue.Enqueue mid-fence triggers restart=true and converges cleanly with all rows superseded; EXPLAIN (ANALYZE, BUFFERS) verifies both lock-select queries at 20,000 non-terminal reducer rows and 5,000 generations over a 60,000-row table; isolated schema per test; enrolled in live-postgres-readiness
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

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/rebuild/reset"
)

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
				locked, err := scanSingleCount(ctx, SQLTx{Tx: fenceTx}, fenceLockWorkItemsQuery, []string{targetScope})
				if err != nil {
					t.Fatalf("retirement row-lock fence query: %v", err)
				}
				if locked != 5 {
					t.Fatalf("retirement locked row count = %d, want 5 (1 projector + 4 reducer)", locked)
				}
			} else {
				var gens reset.Generations
				gens.Append(targetScope, targetGen)
				if err := reset.AcquireReducerClaimFence(ctx, resetQueryer{Transaction: SQLTx{Tx: fenceTx}}, gens); err != nil {
					t.Fatalf("AcquireReducerClaimFence: %v", err)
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
					q := NewReducerQueue(SQLDB{DB: database}, fmt.Sprintf("row-fence-red-%d", idx), time.Minute)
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
					q := NewProjectorQueue(SQLDB{DB: database}, fmt.Sprintf("row-fence-proj-%d", idx), time.Minute)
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
			postReducer := NewReducerQueue(SQLDB{DB: database}, "post-fence-red", time.Minute)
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

	projQueue := NewProjectorQueue(SQLDB{DB: database}, "hb-projector-worker", time.Minute)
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
	fencer := NewRetirementFencer(SQLDB{DB: database}, fenceDB)
	fenceDone := make(chan error, 1)
	go func() {
		_, fenceErr := fencer.FenceRepository(ctx, FenceRequest{
			Retirements: []FenceRetirement{
				{RetirementID: "rr_hb01", RepoID: partition, ScopeID: scopeID},
			},
			ReasonCode:         RetirementReasonOperatorRetired,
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
	hbQueue := NewProjectorQueue(claimFenceConn{Conn: hbConn}, "hb-projector-worker", time.Minute)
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
		if !errors.Is(hbErr, ErrProjectorClaimRejected) {
			t.Fatalf("Heartbeat() after fence supersede error = %v, want %v", hbErr, ErrProjectorClaimRejected)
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
			rq := NewReducerQueue(SQLDB{DB: database}, "phantom-enqueuer", time.Minute)
			_, injectErr = rq.Enqueue(ctx, []runtime.ReducerIntent{{
				ScopeID:      scopeID,
				GenerationID: genID,
				Domain:       reducer.DomainCodeCallMaterialization,
				EntityKey:    "phantom-mid-fence",
				Reason:       "phantom enqueue mid-fence",
				FactID:       "fact-phantom",
				SourceSystem: "git",
			}})
		})
	}

	wrappedDB := &phantomAfterReducerMarkDB{
		SQLDB:         SQLDB{DB: database},
		beginAttempts: &beginAttempts,
		onReducerMark: injectPhantom,
	}
	fencer := NewRetirementFencer(SQLDB{DB: database}, wrappedDB)
	fencer.Options.Sleep = func(time.Duration) {}

	result, err := fencer.FenceRepository(ctx, FenceRequest{
		Retirements: []FenceRetirement{
			{RetirementID: "rr_phantom01", RepoID: partition, ScopeID: scopeID},
		},
		ReasonCode:         RetirementReasonOperatorRetired,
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
	beginAttempts *atomic.Int32
	onReducerMark func()
}

func (d *phantomAfterReducerMarkDB) Begin(ctx context.Context) (db.Transaction, error) {
	attempt := d.beginAttempts.Add(1)
	tx, err := d.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &phantomAfterReducerMarkTx{
		Transaction:   tx,
		attempt:       attempt,
		onReducerMark: d.onReducerMark,
	}, nil
}

type phantomAfterReducerMarkTx struct {
	db.Transaction
	attempt       int32
	onReducerMark func()
}

func (t *phantomAfterReducerMarkTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	rows, err := t.Transaction.QueryContext(ctx, query, args...)
	if err == nil && t.attempt == 1 && strings.Contains(query, "SET status = 'superseded'") && strings.Contains(query, "stage = 'reducer'") {
		t.onReducerMark()
	}
	return rows, err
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

	const refinalizeLockQuery = `SELECT count(*) FROM (
		SELECT 1 FROM fact_work_items AS w
		WHERE w.stage = 'reducer'
			AND w.status NOT IN ('succeeded', 'superseded')
			AND (w.scope_id, w.generation_id) IN (
				SELECT * FROM unnest($1::text[], $2::text[]) AS affected(scope_id, generation_id)
			)
		ORDER BY w.work_item_id COLLATE "C"
		FOR NO KEY UPDATE
	) AS locked`
	refinalizePlan := runExplain("refinalize_row_fence_5000gens_20000rows", refinalizeLockQuery, pairScopes, pairGens)
	if !strings.Contains(refinalizePlan, "LockRows") {
		t.Fatalf("refinalize plan missing LockRows node:\n%s", refinalizePlan)
	}
}
