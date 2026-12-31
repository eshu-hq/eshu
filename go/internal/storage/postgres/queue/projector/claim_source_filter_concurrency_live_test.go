// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/observer"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
)

func seedSourceFilterConcurrencyBacklog(t *testing.T, database *sql.DB, at time.Time) (eligibleScopes map[string]string, supersedableWorkIDs []string, staleDupWorkIDs []string, historicalSucceeded int) {
	t.Helper()
	eligibleScopes = map[string]string{}
	past := func(d time.Duration) *time.Time { v := at.Add(-d); return &v }
	future := func(d time.Duration) *time.Time { v := at.Add(d); return &v }

	insertWork := func(scopeID, genID, genStatus, workStatus string, isDelta bool, ingestedAt, updatedAt time.Time, claimUntil *time.Time) string {
		if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, is_delta
) VALUES ($1, $2, 'push', $3, $3, $4, $5)`,
			genID, scopeID, ingestedAt, genStatus, isDelta); err != nil {
			t.Fatalf("insert generation %s: %v", genID, err)
		}
		var owner any
		if claimUntil != nil {
			owner = "prior-worker"
		}
		workID := projectorqueue.ProjectorWorkItemID(scopeID, genID)
		if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7, '{}'::jsonb, $7, $7, $7)`,
			workID, scopeID, genID, workStatus, owner, claimUntil, updatedAt); err != nil {
			t.Fatalf("insert work %s: %v", genID, err)
		}
		return workID
	}

	// 36 eligible scopes (18 git, 18 aws): mix of pending, retrying, and
	// supersedable older generations alongside newer eligible ones.
	for i := 0; i < 36; i++ {
		source := "git"
		if i%2 == 1 {
			source = "aws"
		}
		scopeID := fmt.Sprintf("conc-%s-%02d", source, i)
		seedSortedLockScope(t, database, scopeID, source)
		eligibleScopes[scopeID] = source

		status := "pending"
		if i%3 == 0 {
			status = "retrying"
		}
		if i%4 == 0 {
			// Branch 1 supersedable older generation.
			oldID := insertWork(scopeID, fmt.Sprintf("gen-%02d-old", i), "pending", "pending", true, at.Add(-4*time.Hour), at.Add(-4*time.Hour), nil)
			supersedableWorkIDs = append(supersedableWorkIDs, oldID)
		}
		if i%6 == 0 {
			// Branch 2 superseded generation with pending row.
			supID := insertWork(scopeID, fmt.Sprintf("gen-%02d-sup", i), "superseded", "pending", false, at.Add(-5*time.Hour), at.Add(-5*time.Hour), nil)
			supersedableWorkIDs = append(supersedableWorkIDs, supID)
		}
		insertWork(scopeID, fmt.Sprintf("gen-%02d-cur", i), "pending", status, false, at.Add(-time.Hour), at.Add(-time.Duration(40-i)*time.Minute), nil)
	}

	// 6 scopes with a live lease and an expired stale duplicate (3 git, 3 aws).
	for i := 0; i < 6; i++ {
		source := "git"
		if i%2 == 1 {
			source = "aws"
		}
		scopeID := fmt.Sprintf("conc-dup-%s-%02d", source, i)
		seedSortedLockScope(t, database, scopeID, source)
		// Seed the expired duplicate newer than the live lease so reclaim sets
		// it to retrying and subsequent sweeps do not supersede it as older.
		insertWork(scopeID, fmt.Sprintf("gen-dup-live-%02d", i), "pending", "running", false, at.Add(-2*time.Hour), at.Add(-2*time.Hour), future(time.Hour))
		dupID := insertWork(scopeID, fmt.Sprintf("gen-dup-exp-%02d", i), "pending", "claimed", false, at.Add(-time.Hour), at.Add(-time.Hour), past(10*time.Minute))
		staleDupWorkIDs = append(staleDupWorkIDs, dupID)
	}

	// Seed >=3,000 historical succeeded projector rows across all scopes in the
	// disposable database (75 per scope) and analyze tables so the 12-worker
	// concurrent drain runs against realistic high-cardinality succeeded backlog
	// planner statistics.
	const histPerScope = 75
	histBase := at.Add(-10 * 24 * time.Hour)
	if _, err := database.Exec(`
INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
SELECT 'hist-'||s.scope_id||'-'||g, s.scope_id, 'push',
       $1::timestamptz + (g || ' minutes')::interval,
       $1::timestamptz + (g || ' minutes')::interval,
       'superseded'
FROM ingestion_scopes s, generate_series(1, $2::int) g`, histBase, histPerScope); err != nil {
		t.Fatalf("seed historical generations: %v", err)
	}
	res, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, visible_at, payload, created_at, updated_at, last_attempt_at
)
SELECT 'projector_'||s.scope_id||'_hist_'||g, s.scope_id, 'hist-'||s.scope_id||'-'||g,
       'projector', 'source_local', 'succeeded',
       1, $1::timestamptz, '{}'::jsonb,
       $1::timestamptz, $1::timestamptz, $1::timestamptz
FROM ingestion_scopes s, generate_series(1, $2::int) g`, histBase, histPerScope)
	if err != nil {
		t.Fatalf("seed historical succeeded work rows: %v", err)
	}
	inserted, err := res.RowsAffected()
	if err != nil {
		t.Fatalf("historical succeeded rows affected: %v", err)
	}
	historicalSucceeded = int(inserted)
	for _, stmt := range []string{
		`VACUUM ANALYZE fact_work_items`,
		`ANALYZE scope_generations`,
		`ANALYZE ingestion_scopes`,
		`ANALYZE projector_scope_claim_fences`,
	} {
		if _, err := database.Exec(stmt); err != nil {
			t.Fatalf("analyze concurrency fixture (%s): %v", stmt, err)
		}
	}

	return eligibleScopes, supersedableWorkIDs, staleDupWorkIDs, historicalSucceeded
}

// TestProjectorClaimSourceFilterConcurrencyLive proves contention safety,
// zero double-claims, zero deadlocks/lock timeouts, SKIP LOCKED behavior, and
// EvalPlanQual lease fencing under both unscoped and source-scoped claims.
func TestProjectorClaimSourceFilterConcurrencyLive(t *testing.T) {
	t.Run("concurrent_mixed_unscoped_and_scoped_workers", func(t *testing.T) {
		dsn := claimMaintenanceProofDSN(t)
		database := openClaimDeadlockProofDB(t, dsn, 20)
		at := time.Now().UTC().Truncate(time.Second)
		eligibleScopes, supersedableWorkIDs, staleDupWorkIDs, historicalSucceeded := seedSourceFilterConcurrencyBacklog(t, database, at)

		pool := openBoundedLockPool(t, database, dsn)
		pool.SetMaxOpenConns(20)
		pool.SetMaxIdleConns(20)

		type workerSpec struct {
			owner  string
			source string
		}
		var workers []workerSpec
		for i := 0; i < 6; i++ {
			workers = append(workers, workerSpec{owner: fmt.Sprintf("unscoped-%d", i), source: ""})
		}
		for i := 0; i < 4; i++ {
			workers = append(workers, workerSpec{owner: fmt.Sprintf("git-%d", i), source: "git"})
		}
		for i := 0; i < 2; i++ {
			workers = append(workers, workerSpec{owner: fmt.Sprintf("aws-%d", i), source: "aws"})
		}

		type claimRecord struct {
			worker       string
			workerSource string
			scopeID      string
			generationID string
			rowSource    string
		}
		var (
			mu      sync.Mutex
			claimed []claimRecord
			errs    []error
			wg      sync.WaitGroup
			startCh = make(chan struct{})
		)

		for _, w := range workers {
			w := w
			wg.Add(1)
			go func() {
				defer wg.Done()
				q := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: pool}, w.owner, time.Minute)
				if w.source != "" {
					q = q.WithClaimSourceSystem(w.source)
				}
				q.Now = func() time.Time { return at }
				<-startCh
				for {
					work, ok, err := q.Claim(context.Background())
					if err != nil {
						mu.Lock()
						errs = append(errs, fmt.Errorf("worker %s: %w", w.owner, err))
						mu.Unlock()
						return
					}
					if !ok {
						return
					}
					mu.Lock()
					claimed = append(claimed, claimRecord{
						worker:       w.owner,
						workerSource: w.source,
						scopeID:      work.Scope.ScopeID,
						generationID: work.Generation.GenerationID,
						rowSource:    work.Scope.SourceSystem,
					})
					mu.Unlock()
				}
			}()
		}

		drainStart := time.Now()
		close(startCh)
		wg.Wait()
		elapsed := time.Since(drainStart)

		if len(errs) != 0 {
			t.Fatalf("concurrent Claim() returned %d errors (first: %v)", len(errs), errs[0])
		}
		const maxDrainElapsed = 30 * time.Second
		if elapsed >= maxDrainElapsed {
			t.Fatalf("concurrent drain took %s (>= %s ceiling)", elapsed, maxDrainElapsed)
		}
		seenWork := map[string]string{}
		seenScope := map[string]string{}
		for _, rec := range claimed {
			workID := projectorqueue.ProjectorWorkItemID(rec.scopeID, rec.generationID)
			if prev, dup := seenWork[workID]; dup {
				t.Fatalf("double claim on work %s by %s and %s", workID, prev, rec.worker)
			}
			seenWork[workID] = rec.worker
			if prev, dup := seenScope[rec.scopeID]; dup {
				t.Fatalf("double scope claim on %s by %s and %s", rec.scopeID, prev, rec.worker)
			}
			seenScope[rec.scopeID] = rec.worker
			if rec.workerSource != "" && rec.rowSource != rec.workerSource {
				t.Fatalf("worker %s (source=%q) claimed %s with source=%q", rec.worker, rec.workerSource, workID, rec.rowSource)
			}
		}
		if len(seenScope) != len(eligibleScopes) {
			t.Fatalf("claimed %d distinct eligible scopes, want %d", len(seenScope), len(eligibleScopes))
		}
		observer := observer.NewQueueObserverStore(statusstore.SQLQueryer{DB: database})
		if multi, err := observer.ProjectorScopesWithMultipleLiveLeases(context.Background()); err != nil || multi != 0 {
			t.Fatalf("ProjectorScopesWithMultipleLiveLeases() = (%d, %v), want 0", multi, err)
		}
		for _, supID := range supersedableWorkIDs {
			if owner, claimed := seenWork[supID]; claimed {
				t.Fatalf("supersedable work %s was claimed by %s", supID, owner)
			}
			assertWorkStatus(t, context.Background(), database, supID, "superseded")
		}
		for _, dupID := range staleDupWorkIDs {
			assertWorkStatus(t, context.Background(), database, dupID, "retrying")
		}
		claimsPerSec := float64(len(claimed)) / elapsed.Seconds()
		t.Logf("concurrent drain: workers=%d claimed=%d historical_succeeded=%d superseded=%d reclaimed_dups=%d errors=0 multi_lease_scopes=0 elapsed=%s claims_per_sec=%.1f",
			len(workers), len(claimed), historicalSucceeded, len(supersedableWorkIDs), len(staleDupWorkIDs), elapsed.Round(time.Millisecond), claimsPerSec)
	})

	t.Run("skip_locked_under_unscoped_and_source_scoped_claims", func(t *testing.T) {
		for _, sourceFilter := range []string{"", "git"} {
			t.Run("filter_"+sourceFilter, func(t *testing.T) {
				dsn := claimMaintenanceProofDSN(t)
				database := openClaimDeadlockProofDB(t, dsn, 6)
				at := time.Now().UTC().Truncate(time.Second)
				seedSortedLockScope(t, database, "skip-git-1", "git")
				seedSortedLockScope(t, database, "skip-aws-1", "aws")
				seedSortedLockScope(t, database, "skip-git-2", "git")
				seedFenceProofWork(t, database, fenceProofWork{"skip-git-1", "gen-g1", "pending", "pending", 0, at.Add(-3 * time.Hour), at.Add(-3 * time.Hour), at.Add(-3 * time.Hour)})
				seedFenceProofWork(t, database, fenceProofWork{"skip-aws-1", "gen-a1", "pending", "pending", 0, at.Add(-2 * time.Hour), at.Add(-2 * time.Hour), at.Add(-2 * time.Hour)})
				seedFenceProofWork(t, database, fenceProofWork{"skip-git-2", "gen-g2", "pending", "pending", 0, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour)})

				holder, err := database.BeginTx(context.Background(), nil)
				if err != nil {
					t.Fatalf("begin holder: %v", err)
				}
				defer func() { _ = holder.Rollback() }()
				if _, err := holder.Exec(`SELECT 1 FROM fact_work_items WHERE work_item_id = $1 FOR UPDATE`,
					projectorqueue.ProjectorWorkItemID("skip-git-1", "gen-g1")); err != nil {
					t.Fatalf("lock gen-g1: %v", err)
				}

				claimer, err := database.BeginTx(context.Background(), nil)
				if err != nil {
					t.Fatalf("begin claimer: %v", err)
				}
				defer func() { _ = claimer.Rollback() }()
				if _, err := claimer.Exec(`SET LOCAL lock_timeout = '2s'`); err != nil {
					t.Fatalf("set lock_timeout: %v", err)
				}
				var gotScope, gotSource, gotGen string
				if err := claimer.QueryRow(projectorqueue.ClaimProjectorWorkQuery, at, "skip-claimer", at.Add(time.Minute), sourceFilter).Scan(
					&gotScope, &gotSource, new(string), new(string), new(string), new(bool), new(string), new(string),
					&gotGen, new(int), new(int), new(int), new(int), new(time.Time), new(time.Time), new(string), new(string), new(string), new([]byte), new(string), // payload, work_item_id
				); err != nil {
					t.Fatalf("claim(%q) failed while gen-g1 held: %v", sourceFilter, err)
				}
				wantGen := "gen-a1"
				if sourceFilter == "git" {
					wantGen = "gen-g2"
				}
				if gotGen != wantGen {
					t.Fatalf("claim(%q) = (%s, %s, %s), want %s", sourceFilter, gotScope, gotSource, gotGen, wantGen)
				}
				// Verify ingestion_scopes stays unlocked on both skipped and claimed scopes.
				for _, scopeID := range []string{"skip-git-1", gotScope} {
					if probeRowLocked(t, database, fmt.Sprintf(`SELECT 1 FROM ingestion_scopes WHERE scope_id = '%s' FOR NO KEY UPDATE NOWAIT`, scopeID)) {
						t.Fatalf("ingestion_scopes row %s was locked by claim(%q)", scopeID, sourceFilter)
					}
				}
			})
		}
	})

	t.Run("evalplanqual_recheck_and_lease_fencing_under_source_filter", func(t *testing.T) {
		dsn := claimMaintenanceProofDSN(t)
		database := openClaimDeadlockProofDB(t, dsn, 6)
		at := time.Now().UTC().Truncate(time.Second)

		seedSortedLockScope(t, database, "epq-git-s", "git")
		seedSortedLockScope(t, database, "epq-aws-other", "aws")
		seedSortedLockScope(t, database, "epq-git-z", "git")
		for _, w := range []fenceProofWork{
			// epq-git-s: retry invisible at B's clock, visible at A's (+10s).
			{"epq-git-s", "gen-s1", "active", "retrying", 2, at.Add(-2 * time.Hour), at.Add(5 * time.Second), at.Add(-2 * time.Hour)},
			{"epq-git-s", "gen-s2", "pending", "pending", 0, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-time.Hour)},
			// epq-aws-other: ready aws row that git-scoped worker B must never claim.
			{"epq-aws-other", "gen-a1", "pending", "pending", 0, at.Add(-90 * time.Minute), at.Add(-90 * time.Minute), at.Add(-90 * time.Minute)},
			// epq-git-z: supersedable old gen triggers B's pause; gen-z2 is fallback git work.
			{"epq-git-z", "gen-z1", "pending", "pending", 0, at.Add(-3 * time.Hour), at.Add(-3 * time.Hour), at.Add(-3 * time.Hour)},
			{"epq-git-z", "gen-z2", "pending", "pending", 0, at.Add(-2 * time.Hour), at.Add(-2 * time.Hour), at.Add(-30 * time.Minute)},
		} {
			seedFenceProofWork(t, database, w)
		}

		paused := openPausedClaimPool(t, database, dsn)
		type claimResult struct {
			gen    string
			source string
			ok     bool
			err    error
		}
		done := make(chan claimResult, 1)
		go func() {
			q := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: paused}, "worker-b-git", time.Minute).WithClaimSourceSystem("git")
			q.Now = func() time.Time { return at }
			work, ok, err := q.Claim(context.Background())
			done <- claimResult{gen: work.Generation.GenerationID, source: work.Scope.SourceSystem, ok: ok, err: err}
		}()
		waitForPausedClaimer(t, dsn)

		// Worker A claims gen-s1 and commits while B is paused after taking its snapshot.
		racer := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: database}, "worker-a-git", time.Minute).WithClaimSourceSystem("git")
		racer.Now = func() time.Time { return at.Add(10 * time.Second) }
		workA, okA, errA := racer.Claim(context.Background())
		if errA != nil || !okA || workA.Generation.GenerationID != "gen-s1" {
			t.Fatalf("racer Claim() = (%q, %v, %v), want gen-s1", workA.Generation.GenerationID, okA, errA)
		}

		resB := <-done
		if resB.err != nil {
			t.Fatalf("paused git Claim() error = %v", resB.err)
		}
		if !resB.ok || resB.gen != "gen-z2" || resB.source != "git" {
			t.Fatalf("paused git Claim() = (%q, %q, %v), want (gen-z2, git, true)", resB.gen, resB.source, resB.ok)
		}
		if got := claimedLeaseCount(t, database, "epq-git-s"); got != 1 {
			t.Fatalf("epq-git-s leases = %d, want 1", got)
		}
		assertWorkStatus(t, context.Background(), database, projectorqueue.ProjectorWorkItemID("epq-aws-other", "gen-a1"), "pending")
	})

	t.Run("evalplanqual_drops_same_row_claimed_after_snapshot", func(t *testing.T) {
		dsn := claimMaintenanceProofDSN(t)
		database := openClaimDeadlockProofDB(t, dsn, 6)
		at := time.Now().UTC().Truncate(time.Second)

		seedSortedLockScope(t, database, "epq-row-1", "git")
		seedSortedLockScope(t, database, "epq-row-2", "git")
		for _, w := range []fenceProofWork{
			{"epq-row-1", "gen-r1", "pending", "pending", 0, at.Add(-2 * time.Hour), at.Add(-2 * time.Hour), at.Add(-2 * time.Hour)},
			{"epq-row-2", "gen-r2-old", "pending", "pending", 0, at.Add(-3 * time.Hour), at.Add(-3 * time.Hour), at.Add(-3 * time.Hour)},
			{"epq-row-2", "gen-r2-new", "pending", "pending", 0, at.Add(-time.Hour), at.Add(-time.Hour), at.Add(-30 * time.Minute)},
		} {
			seedFenceProofWork(t, database, w)
		}

		paused := openPausedClaimPool(t, database, dsn)
		type claimResult struct {
			gen string
			ok  bool
			err error
		}
		done := make(chan claimResult, 1)
		go func() {
			q := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: paused}, "worker-b", time.Minute).WithClaimSourceSystem("git")
			q.Now = func() time.Time { return at }
			work, ok, err := q.Claim(context.Background())
			done <- claimResult{gen: work.Generation.GenerationID, ok: ok, err: err}
		}()
		waitForPausedClaimer(t, dsn)

		// Directly claim gen-r1 (without touching fence) to isolate work-row EvalPlanQual recheck.
		if _, err := database.Exec(`
UPDATE fact_work_items
SET status = 'claimed', lease_owner = 'other-worker', claim_until = $2, updated_at = $1
WHERE work_item_id = $3`, at, at.Add(time.Minute), projectorqueue.ProjectorWorkItemID("epq-row-1", "gen-r1")); err != nil {
			t.Fatalf("update gen-r1: %v", err)
		}

		res := <-done
		if res.err != nil {
			t.Fatalf("paused Claim() error = %v", res.err)
		}
		if !res.ok || res.gen != "gen-r2-new" {
			t.Fatalf("paused Claim() = (%q, %v), want gen-r2-new after EvalPlanQual dropped gen-r1", res.gen, res.ok)
		}
		if status, _, owner := workState(t, database, "epq-row-1", "gen-r1"); status != "claimed" || owner != "other-worker" {
			t.Fatalf("gen-r1 = (%s, %q), want claimed by other-worker", status, owner)
		}
	})
}
