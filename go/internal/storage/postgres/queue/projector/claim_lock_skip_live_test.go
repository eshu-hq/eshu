// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
)

// TestProjectorClaimDoesNotWaitOnLockedMaintenanceRows proves the claim never
// blocks behind another transaction's row lock on a row one of its
// maintenance branches would update (#7108). The shipped statement waited
// here, which is the wait edge that closed the deadlock cycle. Each locked row
// must be left alone, not claimed, and handled by the first claim after the
// lock is released:
//   - scope-l gen-old: stale generation the supersede branch would retire
//   - scope-d gen-d1: expired duplicate beside a live lease
//   - scope-f gen-f2: expired sibling of the scope this claim takes
//   - scope-g gen-g-old: stale generation whose generation row is locked
func TestProjectorClaimDoesNotWaitOnLockedMaintenanceRows(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	seedClaimMaintenanceScopes(t, database, "scope-l", "scope-d", "scope-f", "scope-g")
	seedClaimMaintenanceWork(t, database, "scope-g", "gen-g-old", "pending", "pending", 3*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-g", "gen-g-new", "pending", "pending", 2*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-l", "gen-old", "pending", "pending", 3*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-l", "gen-new", "pending", "pending", 2*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-d", "gen-d1", "pending", "claimed", 3*time.Hour, durationPtr(-time.Minute))
	seedClaimMaintenanceWork(t, database, "scope-d", "gen-d2", "active", "running", 4*time.Hour, durationPtr(time.Minute))
	seedClaimMaintenanceWork(t, database, "scope-f", "gen-f1", "pending", "claimed", 5*time.Hour, durationPtr(-2*time.Minute))
	seedClaimMaintenanceWork(t, database, "scope-f", "gen-f2", "pending", "claimed", time.Hour, durationPtr(-time.Minute))

	holder, err := database.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.Exec(`
SELECT work_item_id FROM fact_work_items WHERE work_item_id = ANY($1) FOR NO KEY UPDATE
`, []string{
		ProjectorWorkItemID("scope-l", "gen-old"),
		ProjectorWorkItemID("scope-d", "gen-d1"),
		ProjectorWorkItemID("scope-f", "gen-f2"),
	}); err != nil {
		t.Fatalf("hold maintenance row locks: %v", err)
	}
	if _, err := holder.Exec(`
SELECT generation_id FROM scope_generations WHERE generation_id = 'gen-g-old' FOR NO KEY UPDATE
`); err != nil {
		t.Fatalf("hold stale generation lock: %v", err)
	}

	queue := NewProjectorQueue(pgshared.SQLDB{DB: database}, "claimer", time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	started := time.Now()
	work, ok, err := queue.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim() error = %v after %s, want no wait on locked maintenance rows", err, time.Since(started))
	}
	t.Logf("claim with maintenance rows locked took %s", time.Since(started))
	if !ok || work.Generation.GenerationID != "gen-f1" {
		t.Fatalf("Claim() = (%q, %v), want the expired lease gen-f1", work.Generation.GenerationID, ok)
	}
	for _, row := range [][3]string{
		{"scope-l", "gen-old", "pending"},
		{"scope-l", "gen-new", "pending"},
		{"scope-g", "gen-g-old", "pending"},
		{"scope-g", "gen-g-new", "pending"},
		{"scope-d", "gen-d1", "claimed"},
		{"scope-f", "gen-f2", "claimed"},
	} {
		if status, _, _ := workState(t, database, row[0], row[1]); status != row[2] {
			t.Fatalf("%s status = %q while locked, want %s", row[1], status, row[2])
		}
	}

	// A second claim while the locks are held must not take gen-g-old, whose
	// work row is free but stale, nor jump ahead to a newer generation.
	if work, ok, err := queue.Claim(ctx); err != nil || ok {
		t.Fatalf("second Claim() while locked = (%q, %v, %v), want no claim", work.Generation.GenerationID, ok, err)
	}

	if err := holder.Rollback(); err != nil {
		t.Fatalf("release holder: %v", err)
	}
	released := time.Now()
	claimed := map[string]bool{}
	for range 4 {
		work, ok, err := queue.Claim(context.Background())
		if err != nil {
			t.Fatalf("Claim() after release error = %v", err)
		}
		if !ok {
			break
		}
		claimed[work.Generation.GenerationID] = true
	}
	t.Logf("claims after release took %s", time.Since(released))
	if !claimed["gen-new"] || !claimed["gen-g-new"] || len(claimed) != 2 {
		t.Fatalf("claims after release = %v, want exactly gen-new and gen-g-new", claimed)
	}
	for _, row := range [][3]string{
		{"scope-l", "gen-old", "superseded"},
		{"scope-g", "gen-g-old", "superseded"},
		{"scope-d", "gen-d1", "retrying"},
		{"scope-f", "gen-f2", "retrying"},
	} {
		if status, _, _ := workState(t, database, row[0], row[1]); status != row[2] {
			t.Fatalf("%s status after release = %q, want %s", row[1], status, row[2])
		}
	}

	t.Run("oldest_ready_collapse_differential", func(t *testing.T) {
		verifyProjectorClaimOldestReadyCollapseDifferential(t, dsn)
	})
}

// TestProjectorClaimLockRechecksRowsChangedAfterSnapshot is the EvalPlanQual
// proof for the lock-first rewrite. A test-only trigger pauses the claim
// inside its first UPDATE, after the statement snapshot. Meanwhile another
// session claims the row the candidate would pick and renews the lease the
// duplicate reclaim would take. Both locks must re-check the row-self
// predicates on the committed row and drop it.
func TestProjectorClaimLockRechecksRowsChangedAfterSnapshot(t *testing.T) {
	dsn := claimMaintenanceProofDSN(t)
	database := openClaimDeadlockProofDB(t, dsn, 4)
	seedClaimMaintenanceScopes(t, database, "scope-a", "scope-b", "scope-c")
	seedClaimMaintenanceWork(t, database, "scope-a", "gen-a1", "pending", "pending", 3*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-a", "gen-a2", "pending", "pending", 2*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-b", "gen-b", "pending", "pending", 5*time.Hour, nil)
	seedClaimMaintenanceWork(t, database, "scope-c", "gen-c1", "pending", "claimed", 4*time.Hour, durationPtr(-time.Minute))
	seedClaimMaintenanceWork(t, database, "scope-c", "gen-c2", "active", "running", 4*time.Hour, durationPtr(time.Minute))
	paused := openPausedClaimPool(t, database, dsn)

	type claimResult struct {
		generation string
		ok         bool
		err        error
	}
	done := make(chan claimResult, 1)
	go func() {
		queue := NewProjectorQueue(pgshared.SQLDB{DB: paused}, "paused-claimer", time.Minute)
		work, ok, err := queue.Claim(context.Background())
		done <- claimResult{generation: work.Generation.GenerationID, ok: ok, err: err}
	}()
	// Race the claimer only once it is provably inside the trigger's pg_sleep,
	// after its statement snapshot. A fixed sleep could let the UPDATEs commit
	// before the snapshot, so the assertions would pass without EvalPlanQual.
	waitForPausedClaimer(t, dsn)
	if _, err := database.Exec(`
UPDATE fact_work_items
SET status = 'claimed', lease_owner = 'racing-worker', claim_until = now() + interval '1 minute'
WHERE work_item_id = $1
`, ProjectorWorkItemID("scope-b", "gen-b")); err != nil {
		t.Fatalf("racing claim: %v", err)
	}
	if _, err := database.Exec(`
UPDATE fact_work_items SET claim_until = now() + interval '1 minute' WHERE work_item_id = $1
`, ProjectorWorkItemID("scope-c", "gen-c1")); err != nil {
		t.Fatalf("racing heartbeat: %v", err)
	}

	result := <-done
	if result.err != nil {
		t.Fatalf("paused Claim() error = %v", result.err)
	}
	if !result.ok || result.generation != "gen-a2" {
		t.Fatalf("paused Claim() = (%q, %v), want gen-a2 after dropping the raced gen-b", result.generation, result.ok)
	}
	if status, _, owner := workState(t, database, "scope-b", "gen-b"); status != "claimed" || owner != "racing-worker" {
		t.Fatalf("raced gen-b = (%s, %q), want kept by racing-worker", status, owner)
	}
	if status, class, owner := workState(t, database, "scope-c", "gen-c1"); status != "claimed" || owner != "other-worker" {
		t.Fatalf("renewed gen-c1 = (%s, %s, %q), want its renewed lease kept", status, class, owner)
	}
}

// pausedClaimApplicationName tags the session whose claim the proof trigger
// pauses, so the test can find it in pg_stat_activity.
const pausedClaimApplicationName = "eshu_7108_paused_claimer"

// openPausedClaimPool installs a test-only trigger in the proof database that
// sleeps 1.5 s inside a claim's supersede UPDATE, after the statement
// snapshot, and returns a pool whose sessions enable it. Only sessions opened
// through the returned pool pause; the caller's pool races them.
func openPausedClaimPool(t *testing.T, database *sql.DB, dsn string) *sql.DB {
	t.Helper()
	if _, err := database.Exec(`
CREATE FUNCTION proof_pause_on_supersede() RETURNS trigger AS $$
BEGIN
    IF NEW.status = 'superseded' AND OLD.status <> 'superseded'
       AND current_setting('eshu_proof.pause', true) = 'on' THEN
        PERFORM pg_sleep(1.5);
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER proof_pause_on_supersede BEFORE UPDATE ON fact_work_items
FOR EACH ROW EXECUTE FUNCTION proof_pause_on_supersede();
`); err != nil {
		t.Fatalf("install pause trigger: %v", err)
	}
	var searchPath string
	if err := database.QueryRow("SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read search_path: %v", err)
	}
	pausedDSN := withDSNParam(withDSNParam(withDSNParam(
		proofTargetDSN(context.Background(), t, database, dsn),
		"search_path="+strings.TrimSpace(searchPath)),
		"eshu_proof.pause=on"),
		"application_name="+pausedClaimApplicationName)
	paused, err := sql.Open("pgx", pausedDSN)
	if err != nil {
		t.Fatalf("open paused pool: %v", err)
	}
	t.Cleanup(func() { _ = paused.Close() })
	return paused
}

// waitForPausedClaimer polls pg_stat_activity until the tagged session is
// waiting in pg_sleep inside an active statement, with a deadline. It fails the
// test if the paused state is never reached, because the racing UPDATEs would
// then not exercise the lock recheck.
func waitForPausedClaimer(t *testing.T, dsn string) {
	t.Helper()
	observer, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open observer: %v", err)
	}
	defer func() { _ = observer.Close() }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var paused bool
		if err := observer.QueryRow(`
SELECT EXISTS (
    SELECT 1 FROM pg_stat_activity
    WHERE application_name = $1
      AND state = 'active'
      AND wait_event_type = 'Timeout'
      AND wait_event = 'PgSleep'
)`, pausedClaimApplicationName).Scan(&paused); err != nil {
			t.Fatalf("poll pg_stat_activity: %v", err)
		}
		if paused {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("claimer never reached pg_sleep within 10s; the racing UPDATEs would not test the recheck")
}

// preWave49ACandidatePoolSQL is the exact correlated-SubPlan candidate_pool CTE
// from base commit 906cb58ce7, used solely to prove 100% row-set equivalence
// (EXCEPT ALL = 0/0) with the Wave 49A DISTINCT ON + hoisted hold-floor rewrite.
const preWave49ACandidatePoolSQL = `candidate_pool AS MATERIALIZED (
    SELECT work.work_item_id,
           work.scope_id,
           scoped_fence.fence AS snapshot_fence,
           work.updated_at,
           CASE
             WHEN work.status IN ('claimed', 'running') AND work.claim_until <= $1 THEN 0
             ELSE 1
           END AS reclaim_rank,
           COALESCE(source_inflight.inflight_count, 0) AS projector_source_inflight_count,
           0 AS projector_source_fair_rank
    FROM fact_work_items AS work
    JOIN ingestion_scopes AS candidate_scope
      ON candidate_scope.scope_id = work.scope_id
    JOIN projector_scope_claim_fences AS scoped_fence
      ON scoped_fence.scope_id = work.scope_id
    LEFT JOIN projector_source_inflight AS source_inflight
      ON source_inflight.source_system = candidate_scope.source_system
    WHERE work.stage = 'projector'
      AND work.status IN ('pending', 'retrying', 'claimed', 'running')
      AND (work.visible_at IS NULL OR work.visible_at <= $1)
      AND (work.claim_until IS NULL OR work.claim_until <= $1)
      AND ($4 = '' OR candidate_scope.source_system = $4)
      AND NOT EXISTS (
          SELECT 1
          FROM supersedable_projector_generations AS supersedable
          WHERE supersedable.work_item_id = work.work_item_id
      )
      AND NOT EXISTS (
          SELECT 1
          FROM live_projector_leases AS inflight
          WHERE inflight.scope_id = work.scope_id
            AND inflight.work_item_id <> work.work_item_id
      )
      AND work.work_item_id = (
          SELECT same.work_item_id
          FROM fact_work_items AS same
          WHERE same.stage = 'projector'
            AND same.scope_id = work.scope_id
            AND same.status IN ('pending', 'retrying', 'claimed', 'running')
            AND (same.visible_at IS NULL OR same.visible_at <= $1)
            AND (same.claim_until IS NULL OR same.claim_until <= $1)
            AND NOT EXISTS (
                SELECT 1
                FROM superseded_stale_projector_generations AS superseded_same
                WHERE superseded_same.work_item_id = same.work_item_id
            )
            AND NOT EXISTS (
                SELECT 1
                FROM fact_work_items AS waiting
                JOIN scope_generations AS waiting_generation
                  ON waiting_generation.generation_id = waiting.generation_id
                JOIN scope_generations AS held_generation
                  ON held_generation.generation_id = same.generation_id
                WHERE waiting.stage = 'projector'
                  AND waiting.scope_id = same.scope_id
                  AND waiting.work_item_id <> same.work_item_id
                  AND waiting.status IN ('pending', 'retrying')
                  AND waiting_generation.status IN ('pending', 'failed')
                  AND waiting_generation.projection_write_started_at IS NOT NULL
                  AND (waiting_generation.ingested_at, waiting_generation.generation_id) <
                      (held_generation.ingested_at, held_generation.generation_id)
            )
            AND NOT EXISTS (
                SELECT 1
                FROM locked_stale_scope_generations AS spared
                JOIN scope_generations AS spared_generation
                  ON spared_generation.generation_id = spared.generation_id
                JOIN scope_generations AS held_generation
                  ON held_generation.generation_id = same.generation_id
                WHERE spared.marker_spared
                  AND spared_generation.scope_id = same.scope_id
                  AND (spared_generation.ingested_at, spared_generation.generation_id) <
                      (held_generation.ingested_at, held_generation.generation_id)
            )
            AND NOT EXISTS (
                SELECT 1
                FROM fact_work_items AS waiting
                JOIN scope_generations AS waiting_generation
                  ON waiting_generation.generation_id = waiting.generation_id
                JOIN scope_generations AS held_generation
                  ON held_generation.generation_id = same.generation_id
                WHERE waiting.stage = 'projector'
                  AND waiting.scope_id = same.scope_id
                  AND waiting.work_item_id <> same.work_item_id
                  AND waiting.status IN ('pending', 'retrying')
                  AND waiting_generation.status IN ('pending', 'failed')
                  AND NOT waiting_generation.is_delta
                  AND held_generation.is_delta
                  AND (waiting_generation.ingested_at, waiting_generation.generation_id) <
                      (held_generation.ingested_at, held_generation.generation_id)
            )
          ORDER BY
            CASE
              WHEN same.status IN ('claimed', 'running') AND same.claim_until <= $1 THEN 0
              ELSE 1
            END,
            same.updated_at ASC,
            same.work_item_id ASC
          LIMIT 1
      )
)`

// verifyProjectorClaimOldestReadyCollapseDifferential proves EXCEPT ALL = 0/0
// between the Wave 49A hoisted DISTINCT ON candidate_pool and the pre-Wave-49A
// correlated SubPlan candidate_pool across multi-generation scopes, #7469
// marked holds (including equal-ingested_at tiebreaks), #7473 delta-behind-full
// holds, expired duplicate leases, busy SKIP LOCKED supersedable rows (proving
// the newer row is NOT promoted), and both $4=” and $4='git'.
func verifyProjectorClaimOldestReadyCollapseDifferential(t *testing.T, dsn string) {
	t.Helper()
	database := openClaimDeadlockProofDB(t, dsn, 6)
	ctx := context.Background()
	at := time.Date(2026, time.June, 28, 12, 0, 0, 0, time.UTC)

	for _, sc := range [][2]string{
		{"git-multi", "git"},
		{"git-busy-sup", "git"},
		{"git-marked-fut", "git"},
		{"git-marked-rdy", "git"},
		{"git-marked-tie", "git"},
		{"git-full-fut", "git"},
		{"git-full-rdy", "git"},
		{"git-full-sup", "git"},
		{"git-exp-dup", "git"},
		{"git-exp-rec", "git"},
		{"aws-marked-rdy", "aws"},
		{"aws-full-fut", "aws"},
	} {
		seedSortedLockScope(t, database, sc[0], sc[1])
	}
	seed := func(scopeID, genID, genStatus, workStatus string, isDelta, marked bool, ingAt, visAt, updAt time.Time, claimUntil *time.Time) {
		var markAt any
		if marked {
			markAt = ingAt
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, is_delta, projection_write_started_at
) VALUES ($1, $2, 'push', $3, $3, $4, $5, $6)`,
			genID, scopeID, ingAt, genStatus, isDelta, markAt); err != nil {
			t.Fatalf("insert gen %s: %v", genID, err)
		}
		var owner any
		if claimUntil != nil {
			owner = "other-worker"
		}
		if _, err := database.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7, '{}'::jsonb, $8, $8)`,
			ProjectorWorkItemID(scopeID, genID), scopeID, genID, workStatus, owner, claimUntil, visAt, updAt); err != nil {
			t.Fatalf("insert work %s: %v", genID, err)
		}
	}
	past := ptrTime(at.Add(-5 * time.Minute))
	future := ptrTime(at.Add(time.Hour))
	t0, t1, t2 := at.Add(-4*time.Hour), at.Add(-2*time.Hour), at.Add(-time.Hour)

	seed("git-multi", "gm-old", "pending", "pending", true, false, t0, t0, t0, nil)
	seed("git-multi", "gm-new", "pending", "pending", true, false, t1, t1, t1, nil)
	seed("git-busy-sup", "gb-old", "pending", "pending", true, false, t0, t0, t0, nil)
	seed("git-busy-sup", "gb-new", "pending", "pending", true, false, t1, t1, t1, nil)
	seed("git-marked-fut", "gmf-old", "pending", "retrying", false, true, t0, at.Add(time.Hour), t0, nil)
	seed("git-marked-fut", "gmf-new", "pending", "pending", false, false, t1, t1, t1, nil)
	seed("git-marked-rdy", "gmr-old", "pending", "retrying", false, true, t0, t0, t2, nil)
	seed("git-marked-rdy", "gmr-new", "pending", "pending", false, false, t1, t1, t0, nil)
	seed("git-marked-tie", "gmt-a", "pending", "retrying", false, true, t1, at.Add(time.Hour), t1, nil)
	seed("git-marked-tie", "gmt-b", "pending", "pending", false, false, t1, t1, t0, nil)
	seed("git-full-fut", "gff-old", "pending", "retrying", false, false, t0, at.Add(time.Hour), t0, nil)
	seed("git-full-fut", "gff-new", "pending", "pending", true, false, t1, t1, t1, nil)
	seed("git-full-rdy", "gfr-old", "pending", "retrying", false, false, t0, t0, t2, nil)
	seed("git-full-rdy", "gfr-new", "pending", "pending", true, false, t1, t1, t0, nil)
	seed("git-full-sup", "gfs-old", "pending", "pending", false, false, t0, t0, t0, nil)
	seed("git-full-sup", "gfs-new", "pending", "pending", false, false, t1, t1, t1, nil)
	seed("git-exp-dup", "ged-live", "pending", "running", false, false, t1, t1, t1, future)
	seed("git-exp-dup", "ged-exp", "pending", "claimed", false, false, t0, t0, t0, past)
	seed("git-exp-rec", "ger-exp", "pending", "claimed", false, false, t0, t0, t2, past)
	seed("git-exp-rec", "ger-pend", "pending", "pending", false, false, t1, t1, t0, nil)
	seed("aws-marked-rdy", "amr-old", "pending", "retrying", false, true, t0, t0, t2, nil)
	seed("aws-marked-rdy", "amr-new", "pending", "pending", false, false, t1, t1, t0, nil)
	seed("aws-full-fut", "aff-old", "pending", "retrying", false, false, t0, at.Add(time.Hour), t0, nil)
	seed("aws-full-fut", "aff-new", "pending", "pending", true, false, t1, t1, t1, nil)

	// Hold a row lock on gb-old in a second session so SKIP LOCKED skips it
	// during the sweep; neither BEFORE nor AFTER may promote gb-new.
	holder, err := database.BeginTx(ctx, nil)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer func() { _ = holder.Rollback() }()
	if _, err := holder.ExecContext(ctx,
		`SELECT 1 FROM fact_work_items WHERE work_item_id = $1 FOR NO KEY UPDATE`,
		ProjectorWorkItemID("git-busy-sup", "gb-old")); err != nil {
		t.Fatalf("lock gb-old: %v", err)
	}

	_, shippedPool, ok := extractCandidatePoolQuery(ClaimProjectorWorkQuery)
	if !ok {
		t.Fatal("failed to extract shipped candidate_pool")
	}
	beforePool := claimProjectorWorkSweepSQL + preWave49ACandidatePoolSQL + `
SELECT work_item_id, scope_id, snapshot_fence, updated_at, reclaim_rank,
       projector_source_inflight_count, projector_source_fair_rank
FROM candidate_pool
WHERE $2::text IS NOT NULL AND $3::timestamptz IS NOT NULL`

	for _, tc := range []struct {
		src     string
		wantIDs map[string]bool
	}{
		{"", map[string]bool{
			ProjectorWorkItemID("git-multi", "gm-new"):       true,
			ProjectorWorkItemID("git-marked-rdy", "gmr-old"): true,
			ProjectorWorkItemID("git-full-rdy", "gfr-old"):   true,
			ProjectorWorkItemID("git-full-sup", "gfs-new"):   true,
			ProjectorWorkItemID("git-exp-rec", "ger-exp"):    true,
			ProjectorWorkItemID("aws-marked-rdy", "amr-old"): true,
		}},
		{"git", map[string]bool{
			ProjectorWorkItemID("git-multi", "gm-new"):       true,
			ProjectorWorkItemID("git-marked-rdy", "gmr-old"): true,
			ProjectorWorkItemID("git-full-rdy", "gfr-old"):   true,
			ProjectorWorkItemID("git-full-sup", "gfs-new"):   true,
			ProjectorWorkItemID("git-exp-rec", "ger-exp"):    true,
		}},
	} {
		afterRows := runCandidatePoolInRollback(t, ctx, database, shippedPool, at, tc.src)
		beforeRows := runCandidatePoolInRollback(t, ctx, database, beforePool, at, tc.src)
		assertCandidatePoolExceptAllZero(t, ctx, database, "wave49a_candidate_pool("+tc.src+")", afterRows, beforeRows)
		if len(afterRows) != len(tc.wantIDs) {
			t.Fatalf("source=%q rows=%d (%+v), want %d", tc.src, len(afterRows), afterRows, len(tc.wantIDs))
		}
		for _, r := range afterRows {
			if !tc.wantIDs[r.workItemID] {
				t.Fatalf("source=%q unexpected candidate_pool row %q (must never promote gb-new or held rows)", tc.src, r.workItemID)
			}
		}
	}
}
