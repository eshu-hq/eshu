// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

// openRepoReopenPendingLiveDB opens an isolated PostgreSQL 18 schema with the
// full production bootstrap applied, so migration 535's pending-marker table
// is proved end to end on the exact schema production boots.
func openRepoReopenPendingLiveDB(t *testing.T, prefix string) (context.Context, *sql.DB) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN to run the #12248 pending repo reopen live proofs")
	}
	database := postgresproof.OpenIsolatedSchema(t, dsn, prefix, func(ctx context.Context, db *sql.DB) error {
		return applyLiveBootstrap(ctx, db)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	return ctx, database
}

// repoReopenPendingLiveFailingTrigger fails every repository reopen attempt
// so the failure-injection proof can plant a pending marker through the real
// post-Ack hook path.
type repoReopenPendingLiveFailingTrigger struct {
	err error
}

func (s repoReopenPendingLiveFailingTrigger) TriggerConfigStateDrift(context.Context, string, string) error {
	return nil
}

func (s repoReopenPendingLiveFailingTrigger) TriggerConfigStateDriftForRepository(context.Context, string, string) error {
	return s.err
}

// repoReopenPendingLiveCountingTrigger counts repository reopen attempts for
// proofs that must observe whether the trigger ran.
type repoReopenPendingLiveCountingTrigger struct {
	mu    sync.Mutex
	calls [][2]string
	err   error
}

func (s *repoReopenPendingLiveCountingTrigger) TriggerConfigStateDriftForRepository(_ context.Context, scopeID, generationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, [2]string{scopeID, generationID})
	return s.err
}

func (s *repoReopenPendingLiveCountingTrigger) callCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

// pendingMarkerCountLive returns the number of pending-marker rows for scope.
func pendingMarkerCountLive(t *testing.T, ctx context.Context, database *sql.DB, scopeID string) int {
	t.Helper()
	var count int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM config_state_drift_repo_reopen_pending WHERE scope_id = $1`, scopeID).Scan(&count); err != nil {
		t.Fatalf("count pending markers for %s: %v", scopeID, err)
	}
	return count
}

// TestDriftRepoReopenPendingConcurrentClaimDisjointLive proves two concurrent
// claim transactions over due rows claim disjoint sets without blocking or
// double-processing: every due row is claimed exactly once across both
// claimers (FOR UPDATE SKIP LOCKED contention, #12248 Wave 2A).
func TestDriftRepoReopenPendingConcurrentClaimDisjointLive(t *testing.T) {
	ctx, database := openRepoReopenPendingLiveDB(t, "drift_reopen_pending_claim")

	const rowCount = 20
	for i := 0; i < rowCount; i++ {
		scopeID := fmt.Sprintf("repo:github.com/example/claim-%02d", i)
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ($1, 'repository', 'git', $1, 'git', $1, NOW(), NOW(), 'active', $2)`,
			scopeID, fmt.Sprintf("gen-%02d", i)); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
		if err := tfstate.RecordPendingRepoReopen(ctx, liveSQLDB{DB: database}, scopeID, fmt.Sprintf("gen-%02d", i), "seed"); err != nil {
			t.Fatalf("seed pending marker %s: %v", scopeID, err)
		}
	}

	sqlDB := liveSQLDB{DB: database}
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([][]tfstate.PendingRepoReopen, 2)
	errs := make([]error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			claimed, err := tfstate.ClaimDuePendingRepoReopens(ctx, sqlDB, rowCount)
			results[idx] = claimed
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	for i := 0; i < 2; i++ {
		if errs[i] != nil {
			t.Fatalf("claimer %d error = %v", i, errs[i])
		}
	}

	seen := make(map[string]int, rowCount)
	for i := 0; i < 2; i++ {
		for _, pending := range results[i] {
			seen[pending.ScopeID]++
		}
	}
	if len(seen) != rowCount {
		t.Fatalf("distinct claimed scopes = %d, want %d", len(seen), rowCount)
	}
	for scopeID, n := range seen {
		if n != 1 {
			t.Fatalf("scope %s claimed %d times, want exactly once", scopeID, n)
		}
	}

	var once int
	if err := database.QueryRowContext(ctx,
		`SELECT count(*) FROM config_state_drift_repo_reopen_pending WHERE attempt_count = 1 AND next_retry_at > NOW()`).Scan(&once); err != nil {
		t.Fatalf("count restamped rows: %v", err)
	}
	if once != rowCount {
		t.Fatalf("rows with attempt_count = 1 and backed-off retry = %d, want %d", once, rowCount)
	}
}

// TestDriftRepoReopenPendingDueIndexPlanLive proves EXPLAIN (ANALYZE,
// BUFFERS) serves the due-claim from
// config_state_drift_repo_reopen_pending_due_idx under both custom and
// generic plans, with non-due decoy rows forcing the planner to choose (#12248
// Wave 2A).
func TestDriftRepoReopenPendingDueIndexPlanLive(t *testing.T) {
	ctx, database := openRepoReopenPendingLiveDB(t, "drift_reopen_pending_plan")

	// 50k non-due decoys: at a 2k-row corpus the planner correctly serves
	// the outer semi-join from a seq scan plus hash join (cheaper than 50
	// PK probes at that scale), so the "no Seq Scan" shape only becomes
	// the honest plan once the corpus is large enough for the indexed
	// nested loop to win on both the due selection and the PK probes.
	const (
		decoyCount  = 50000
		dueCount    = 50
		expectedIdx = "config_state_drift_repo_reopen_pending_due_idx"
	)
	for _, stmt := range []string{
		fmt.Sprintf(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
)
SELECT 'repo:github.com/example/plan-' || lpad(i::text, 5, '0'),
    'repository', 'git', 'plan-' || i, 'git', 'plan-' || i,
    NOW(), NOW(), 'active', 'gen-' || i
FROM generate_series(1, %d) AS i`, decoyCount+dueCount),
		fmt.Sprintf(`
INSERT INTO config_state_drift_repo_reopen_pending (scope_id, generation_id, next_retry_at, last_error)
SELECT 'repo:github.com/example/plan-' || lpad(i::text, 5, '0'),
    'gen-' || i, NOW() + INTERVAL '1 hour', 'seeded decoy'
FROM generate_series(1, %d) AS i`, decoyCount),
		fmt.Sprintf(`
INSERT INTO config_state_drift_repo_reopen_pending (scope_id, generation_id, next_retry_at, last_error)
SELECT 'repo:github.com/example/plan-' || lpad(i::text, 5, '0'),
    'gen-' || i, NOW() - INTERVAL '1 minute', 'seeded due'
FROM generate_series(%d, %d) AS i`, decoyCount+1, decoyCount+dueCount),
		`ANALYZE config_state_drift_repo_reopen_pending`,
	} {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("seed pending plan corpus: %v", err)
		}
	}

	for _, mode := range []string{"force_custom_plan", "force_generic_plan"} {
		t.Run(mode, func(t *testing.T) {
			// Read-write tx plus rollback: EXPLAIN ANALYZE executes the
			// claim UPDATE, so the proof must not commit it.
			tx, err := database.BeginTx(ctx, nil)
			if err != nil {
				t.Fatalf("begin tx: %v", err)
			}
			defer func() { _ = tx.Rollback() }()
			if _, err := tx.ExecContext(ctx, "SET LOCAL plan_cache_mode = '"+mode+"'"); err != nil {
				t.Fatalf("set plan_cache_mode=%s: %v", mode, err)
			}
			stmtName := "pending_reopen_plan_" + mode
			if _, err := tx.ExecContext(ctx, "PREPARE "+stmtName+"(int) AS "+tfstate.ClaimDuePendingRepoReopensQuery); err != nil {
				t.Fatalf("prepare %s: %v", stmtName, err)
			}
			rows, err := tx.QueryContext(ctx, fmt.Sprintf("EXPLAIN (ANALYZE, BUFFERS) EXECUTE %s(%d)", stmtName, dueCount))
			if err != nil {
				t.Fatalf("explain execute: %v", err)
			}
			var plan strings.Builder
			for rows.Next() {
				var line string
				if err := rows.Scan(&line); err != nil {
					t.Fatalf("scan explain: %v", err)
				}
				plan.WriteString(line + "\n")
			}
			if err := rows.Err(); err != nil {
				t.Fatalf("explain rows: %v", err)
			}
			_ = rows.Close()
			planText := plan.String()
			t.Logf("EXPLAIN (ANALYZE, BUFFERS) [%s]:\n%s", mode, planText)
			if !strings.Contains(planText, expectedIdx) {
				t.Fatalf("plan did not use %s:\n%s", expectedIdx, planText)
			}
			if strings.Contains(planText, "Seq Scan") {
				t.Fatalf("plan fell back to Seq Scan:\n%s", planText)
			}
		})
	}
}

// TestDriftRepoReopenPendingGenerationGuardLive proves the generation fence:
// clearing (scope_id, gen-1) leaves (scope_id, gen-2) intact, a
// same-generation re-record keeps the claim's backoff, and draining a
// superseded row clears it without triggering a stale reopen (#12248 Wave 2A).
func TestDriftRepoReopenPendingGenerationGuardLive(t *testing.T) {
	ctx, database := openRepoReopenPendingLiveDB(t, "drift_reopen_pending_gen")
	sqlDB := liveSQLDB{DB: database}

	seedScope := func(scopeID, activeGen string) {
		t.Helper()
		if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ($1, 'repository', 'git', $1, 'git', $1, NOW(), NOW(), 'active', $2)`, scopeID, activeGen); err != nil {
			t.Fatalf("seed scope %s: %v", scopeID, err)
		}
	}
	readMarker := func(scopeID string) (gen string, attempts int, lastErr string, due bool) {
		t.Helper()
		if err := database.QueryRowContext(ctx,
			`SELECT generation_id, attempt_count, last_error, next_retry_at <= NOW()
			 FROM config_state_drift_repo_reopen_pending WHERE scope_id = $1`, scopeID).Scan(&gen, &attempts, &lastErr, &due); err != nil {
			t.Fatalf("read marker %s: %v", scopeID, err)
		}
		return gen, attempts, lastErr, due
	}

	// 1. A newer active generation's record replaces the older row and resets
	// the backoff clock; a late stale generation record is a fenced no-op that
	// cannot overwrite the active generation's marker; clearing the older
	// generation is also a fenced no-op.
	const replacedScope = "repo:github.com/example/replaced"
	seedScope(replacedScope, "gen-r1")
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, replacedScope, "gen-r1", "first"); err != nil {
		t.Fatalf("record gen-r1: %v", err)
	}
	if _, err := tfstate.ClaimDuePendingRepoReopens(ctx, sqlDB, 10); err != nil {
		t.Fatalf("claim gen-r1: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'gen-r2' WHERE scope_id = $1`, replacedScope); err != nil {
		t.Fatalf("advance replacedScope active generation: %v", err)
	}
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, replacedScope, "gen-r2", "second"); err != nil {
		t.Fatalf("record gen-r2: %v", err)
	}
	if gen, attempts, lastErr, due := readMarker(replacedScope); gen != "gen-r2" || attempts != 0 || lastErr != "second" || !due {
		t.Fatalf("replaced marker = (%q, attempts=%d, last_error=%q, due=%v), want (gen-r2, 0, second, true)", gen, attempts, lastErr, due)
	}
	// Late stale failure from gen-r1 must NOT overwrite active gen-r2.
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, replacedScope, "gen-r1", "late-stale"); err != nil {
		t.Fatalf("late record gen-r1: %v", err)
	}
	if gen, attempts, lastErr, due := readMarker(replacedScope); gen != "gen-r2" || attempts != 0 || lastErr != "second" || !due {
		t.Fatalf("marker after stale record = (%q, attempts=%d, last_error=%q, due=%v), want (gen-r2, 0, second, true)", gen, attempts, lastErr, due)
	}
	if err := tfstate.ClearPendingRepoReopen(ctx, sqlDB, replacedScope, "gen-r1"); err != nil {
		t.Fatalf("clear gen-r1: %v", err)
	}
	if got := pendingMarkerCountLive(t, ctx, database, replacedScope); got != 1 {
		t.Fatalf("marker count after guarded clear = %d, want 1 (gen-r2 intact)", got)
	}
	if gen, _, _, _ := readMarker(replacedScope); gen != "gen-r2" {
		t.Fatalf("marker generation after guarded clear = %q, want gen-r2", gen)
	}

	// 2. Draining a superseded row (recorded while gen-s1 was active, then
	// superseded by gen-s2) clears it without triggering a stale reopen;
	// draining the still-active row retries and clears it. Also proves a stale
	// record cannot plant a new row on a scope with no existing marker.
	const staleScope = "repo:github.com/example/stale"
	seedScope(staleScope, "gen-s1")
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, staleScope, "gen-s1", "stale"); err != nil {
		t.Fatalf("record stale gen-s1: %v", err)
	}
	if _, err := database.ExecContext(ctx, `UPDATE ingestion_scopes SET active_generation_id = 'gen-s2' WHERE scope_id = $1`, staleScope); err != nil {
		t.Fatalf("advance staleScope active generation: %v", err)
	}
	const unfencedScope = "repo:github.com/example/already-advanced"
	seedScope(unfencedScope, "gen-u2")
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, unfencedScope, "gen-u1", "late-insert"); err != nil {
		t.Fatalf("late insert gen-u1: %v", err)
	}
	if got := pendingMarkerCountLive(t, ctx, database, unfencedScope); got != 0 {
		t.Fatalf("stale insert planted %d markers, want 0", got)
	}
	trigger := &repoReopenPendingLiveCountingTrigger{}
	drainer := pgingestion.RepoReopenPendingDrainer{Database: sqlDB, Trigger: trigger}
	counts, err := drainer.DrainPendingRepoReopens(ctx, 10)
	if err != nil {
		t.Fatalf("DrainPendingRepoReopens() error = %v", err)
	}
	// Due rows at this point: replaced/gen-r2 (active: retried) and
	// stale/gen-s1 (superseded: cleared).
	if counts.Claimed != 2 || counts.Recovered != 1 || counts.Superseded != 1 || counts.Failed != 0 {
		t.Fatalf("drain counts = %+v, want {Claimed:2 Recovered:1 Superseded:1 Failed:0}", counts)
	}
	if got := trigger.callCount(); got != 1 {
		t.Fatalf("trigger calls = %d, want 1 (only the active row retries)", got)
	}
	if got := pendingMarkerCountLive(t, ctx, database, staleScope); got != 0 {
		t.Fatalf("stale marker count after drain = %d, want 0", got)
	}
	if got := pendingMarkerCountLive(t, ctx, database, replacedScope); got != 0 {
		t.Fatalf("replaced marker count after drain = %d, want 0 (recovered)", got)
	}

	// 3. A same-generation re-record keeps the claim's backoff and only
	// refreshes last_error.
	const keptScope = "repo:github.com/example/kept"
	seedScope(keptScope, "gen-k1")
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, keptScope, "gen-k1", "first"); err != nil {
		t.Fatalf("record gen-k1: %v", err)
	}
	if _, err := tfstate.ClaimDuePendingRepoReopens(ctx, sqlDB, 10); err != nil {
		t.Fatalf("claim gen-k1: %v", err)
	}
	if err := tfstate.RecordPendingRepoReopen(ctx, sqlDB, keptScope, "gen-k1", "again"); err != nil {
		t.Fatalf("re-record gen-k1: %v", err)
	}
	if gen, attempts, lastErr, due := readMarker(keptScope); gen != "gen-k1" || attempts != 1 || lastErr != "again" || due {
		t.Fatalf("re-recorded marker = (%q, attempts=%d, last_error=%q, due=%v), want (gen-k1, 1, again, false)", gen, attempts, lastErr, due)
	}
}

// TestDriftRepoReopenPendingFailureRecoveryOnIdleRepositoryLive proves the
// #12248 Wave 2A end-to-end recovery: a TriggerConfigStateDriftForRepository
// failure inside the post-Ack hook records a durable pending marker; the
// repository then stays idle (no new commit, no state serial bump) with its
// already-succeeded config_state_drift row untouched; and the next
// ConfigStateDriftCatchUpSweeper tick claims the marker, retries the reopen
// through the real trigger, and clears the marker.
func TestDriftRepoReopenPendingFailureRecoveryOnIdleRepositoryLive(t *testing.T) {
	ctx, database := openRepoReopenPendingLiveDB(t, "drift_reopen_pending_e2e")
	sqlDB := liveSQLDB{DB: database}

	const (
		repoScope = "repo:github.com/example/pending-e2e"
		repoID    = "pending-e2e"
	)
	_, workID := seedLiveStateScope(t, ctx, database, "pending-bucket", "pending.tfstate", "pending-sg-1")
	backend := `{"backend_kind":"s3","bucket":"pending-bucket","bucket_is_literal":true,"key":"pending.tfstate","key_is_literal":true,"region":"us-east-1","region_is_literal":true}`
	seedLiveRepoScope(t, ctx, database, repoScope, repoID, "repo-pend-1", "sha-pend-1", "/repo-pend", []driftOverlayFile{{
		factID: "f-pend-main-1", stableKey: "file:pending-e2e:main.tf", relativePath: "main.tf",
		payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.app","resource_type":"aws_s3_bucket","resource_name":"app"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, backend),
	}})

	inst, _ := newEnqueueInstruments(t)
	trigger := ConfigStateDriftRuntimeTrigger{
		Queue:       reducerqueue.NewReducerQueue(sqlDB, "", 0),
		DB:          sqlDB,
		Instruments: inst,
	}
	if err := trigger.TriggerConfigStateDriftForRepository(ctx, repoScope, "repo-pend-1"); err != nil {
		t.Fatalf("Trigger(repo-pend-1) error = %v", err)
	}
	if status, _, _ := readWorkItemStateLive(t, ctx, database, workID); status != "pending" {
		t.Fatalf("work item status after first trigger = %q, want pending", status)
	}

	// Simulate an evaluated drift row, then land a config change whose
	// reopen fails inside the post-Ack hook.
	if _, err := database.ExecContext(ctx, `UPDATE fact_work_items SET status = 'succeeded', lease_owner = NULL, claim_until = NULL WHERE work_item_id = $1`, workID); err != nil {
		t.Fatalf("mark work item succeeded: %v", err)
	}
	seedLiveRepoScope(t, ctx, database, repoScope, repoID, "repo-pend-2", "sha-pend-2", "/repo-pend", []driftOverlayFile{{
		factID: "f-pend-main-2", stableKey: "file:pending-e2e:main.tf", relativePath: "main.tf",
		payload: fmt.Sprintf(`{"repo_id":%q,"relative_path":"main.tf","parsed_file_data":{"terraform_backends":[%s],"terraform_resources":[{"address":"aws_s3_bucket.app2","resource_type":"aws_s3_bucket","resource_name":"app2"}],"terraform_variables":[],"terraform_locals":[]}}`, repoID, backend),
	}})

	hookQueue := projectorqueue.NewProjectorQueue(sqlDB, "live-pending-test", 0)
	hookQueue.ConfigStateDriftTrigger = repoReopenPendingLiveFailingTrigger{err: errors.New("injected live reopen failure")}
	hookQueue.Instruments = inst
	hookQueue.RunConfigStateDriftTriggerHook(ctx, projector.ScopeGenerationWork{
		WorkItemID: "work-pend-hook",
		Scope:      scope.IngestionScope{ScopeID: repoScope, ScopeKind: scope.KindRepository},
		Generation: scope.ScopeGeneration{GenerationID: "repo-pend-2"},
	})

	// The failure is durable now: one marker row carrying the cause.
	if got := pendingMarkerCountLive(t, ctx, database, repoScope); got != 1 {
		t.Fatalf("pending marker count after hook failure = %d, want 1", got)
	}
	var lastErr string
	if err := database.QueryRowContext(ctx,
		`SELECT last_error FROM config_state_drift_repo_reopen_pending WHERE scope_id = $1`, repoScope).Scan(&lastErr); err != nil {
		t.Fatalf("read marker last_error: %v", err)
	}
	if !strings.Contains(lastErr, "injected live reopen failure") {
		t.Fatalf("marker last_error = %q, want the injected failure", lastErr)
	}

	// The repository stays idle from here: no new commit lands and no state
	// serial bumps. The failed reopen left the succeeded row untouched.
	if status, _, _ := readWorkItemStateLive(t, ctx, database, workID); status != "succeeded" {
		t.Fatalf("work item status while idle = %q, want succeeded (failed reopen wrote nothing)", status)
	}

	// The next sweeper tick recovers: it claims the marker, retries the
	// reopen through the real trigger, and clears the marker.
	intents := reducerqueue.NewReducerQueue(sqlDB, "live-pending-sweeper", time.Minute)
	sweeper := &projector.ConfigStateDriftCatchUpSweeper{
		Active:  pgingestion.NewIngestionStore(sqlDB),
		Intents: intents,
		PendingRepoReopens: pgingestion.RepoReopenPendingDrainer{
			Database:    sqlDB,
			Trigger:     trigger,
			Instruments: inst,
		},
		Instruments: inst,
	}
	if _, err := sweeper.RunOnce(ctx); err != nil {
		t.Fatalf("sweeper RunOnce() error = %v", err)
	}
	status, _, reason := readWorkItemStateLive(t, ctx, database, workID)
	if status != "pending" || !reason.Valid || reason.String != string(telemetry.RequeueReasonCrossScopeReplay) {
		t.Fatalf("work item after recovery = (%q, %v), want (pending, cross_scope_replay)", status, reason)
	}
	if got := pendingMarkerCountLive(t, ctx, database, repoScope); got != 0 {
		t.Fatalf("pending marker count after recovery = %d, want 0", got)
	}

	// A second tick is a quiet no-op: nothing due, nothing re-triggered.
	if _, err := sweeper.RunOnce(ctx); err != nil {
		t.Fatalf("second RunOnce() error = %v", err)
	}
	if status, _, _ := readWorkItemStateLive(t, ctx, database, workID); status != "pending" {
		t.Fatalf("work item status after second tick = %q, want pending", status)
	}
	if got := pendingMarkerCountLive(t, ctx, database, repoScope); got != 0 {
		t.Fatalf("pending marker count after second tick = %d, want 0", got)
	}
}
