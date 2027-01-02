// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	sharedmodel "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"
	pgrel "github.com/eshu-hq/eshu/go/internal/storage/postgres/relationship"
)

func seedEpochTestScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, genID, genStatus, unitID, runID string,
	ts time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO ingestion_scopes
	      (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
	       observed_at, ingested_at, status, active_generation_id, payload)
	      VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)
	      ON CONFLICT (scope_id) DO NOTHING`,
		scopeID, ts, genID); err != nil {
		t.Fatalf("seed ingestion_scope %s: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations
	      (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
	      VALUES ($1, $2, 'manual', $3, $3, $4, $3)
	      ON CONFLICT (generation_id) DO NOTHING`,
		genID, scopeID, ts, genStatus); err != nil {
		t.Fatalf("seed scope_generation %s: %v", genID, err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO shared_projection_acceptance
	      (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
	      VALUES ($1, $2, $3, $4, $5, $5)
	      ON CONFLICT DO NOTHING`,
		scopeID, unitID, runID, genID, ts); err != nil {
		t.Fatalf("seed shared_projection_acceptance %s/%s: %v", scopeID, unitID, err)
	}
}

func insertEpochTestIntent(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	id, domain, scopeID, unitID, runID, genID, payload string,
	createdAt time.Time,
	completedAt *time.Time,
	epoch int,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO shared_projection_intents (
		intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
		repository_id, source_run_id, generation_id, payload, created_at, completed_at, projection_epoch
	) VALUES ($1, $2, $3, $4, $5, $5, $6, $7, $8::jsonb, $9, $10, $11)`,
		id, domain, unitID, scopeID, unitID, runID, genID, payload, createdAt, completedAt, epoch); err != nil {
		t.Fatalf("insert shared_projection_intents %s: %v", id, err)
	}
}

// TestRepoDependencyStaleEpochReopenAndExplainLive proves on live PostgreSQL 18:
//  1. Active accepted repo_dependency rows at projection_epoch=0 are reopened
//     (at most one intent per acceptance_unit_id, stamping reopened_at).
//  2. Inactive/superseded repo_dependency rows at projection_epoch=0 advance
//     their projection_epoch in place without reopening completed_at.
//  3. Active acceptance runs that already have a pending intent are skipped.
//  4. Other projection domains (code_calls) are untouched.
//  5. MarkIntentsCompletedWithEpoch advances projection_epoch monotonically
//     (GREATEST) and converges ReopenStaleEpochIntents to (0, 0) (anti-loop).
//  6. At 500-repo scale, ListStaleEpochRepoDepCandidatesSQL uses partial index
//     shared_projection_intents_repo_dep_epoch_idx with 0 actual rows and
//     never executes nested pending/acceptance probes once converged to epoch 1.
func TestRepoDependencyStaleEpochReopenAndExplainLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	store := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	now := time.Date(2027, time.January, 1, 21, 15, 0, 0, time.UTC)
	older := now.Add(-time.Hour)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13670-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13670:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13670:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13670:%'`)
	})

	seedEpochTestScope(t, ctx, db, "epoch13670:scope:active", "epoch13670:gen:active", "active", "repository:epoch13670-active", "run:active", older)
	seedEpochTestScope(t, ctx, db, "epoch13670:scope:pending", "epoch13670:gen:pending", "active", "repository:epoch13670-pending", "run:pending", older)
	seedEpochTestScope(t, ctx, db, "epoch13670:scope:retired", "epoch13670:gen:retired", "superseded", "repository:epoch13670-retired", "run:retired", older)
	seedEpochTestScope(t, ctx, db, "epoch13670:scope:codecalls", "epoch13670:gen:codecalls", "active", "repository:epoch13670-codecalls", "run:codecalls", older)

	insertEpochTestIntent(t, ctx, db, "epoch13670-active-1", "repo_dependency", "epoch13670:scope:active", "repository:epoch13670-active", "run:active", "epoch13670:gen:active", "{}", older, &older, 0)
	insertEpochTestIntent(t, ctx, db, "epoch13670-active-2", "repo_dependency", "epoch13670:scope:active", "repository:epoch13670-active", "run:active", "epoch13670:gen:active", "{}", older, &older, 0)
	insertEpochTestIntent(t, ctx, db, "epoch13670-pending-done", "repo_dependency", "epoch13670:scope:pending", "repository:epoch13670-pending", "run:pending", "epoch13670:gen:pending", "{}", older, &older, 0)
	insertEpochTestIntent(t, ctx, db, "epoch13670-pending-open", "repo_dependency", "epoch13670:scope:pending", "repository:epoch13670-pending", "run:pending", "epoch13670:gen:pending", "{}", older, nil, 0)
	insertEpochTestIntent(t, ctx, db, "epoch13670-retired-1", "repo_dependency", "epoch13670:scope:retired", "repository:epoch13670-retired", "run:retired", "epoch13670:gen:retired", "{}", older, &older, 0)
	insertEpochTestIntent(t, ctx, db, "epoch13670-codecalls-1", "code_calls", "epoch13670:scope:codecalls", "repository:epoch13670-codecalls", "run:codecalls", "epoch13670:gen:codecalls", "{}", older, &older, 0)

	reopened, stampedInactive, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now)
	if err != nil {
		t.Fatalf("ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 1 {
		t.Fatalf("reopened = %d, want 1 (one intent for active-repo)", reopened)
	}
	if stampedInactive != 1 {
		t.Fatalf("stampedInactive = %d, want 1 (retired-repo superseded row)", stampedInactive)
	}

	var activePendingCount, activeReopenedAtCount int
	if err := db.QueryRowContext(ctx, `
		SELECT count(*) FILTER (WHERE completed_at IS NULL),
		       count(*) FILTER (WHERE reopened_at = $1)
		FROM shared_projection_intents
		WHERE intent_id IN ('epoch13670-active-1', 'epoch13670-active-2')
	`, now).Scan(&activePendingCount, &activeReopenedAtCount); err != nil {
		t.Fatalf("query active-repo state: %v", err)
	}
	if activePendingCount != 1 || activeReopenedAtCount != 1 {
		t.Fatalf("active-repo pending=%d reopened_at_stamped=%d, want 1 and 1", activePendingCount, activeReopenedAtCount)
	}

	var retiredCompleted sql.NullTime
	var retiredEpoch int
	if err := db.QueryRowContext(ctx, `SELECT completed_at, projection_epoch FROM shared_projection_intents WHERE intent_id = 'epoch13670-retired-1'`).Scan(&retiredCompleted, &retiredEpoch); err != nil {
		t.Fatalf("query retired-repo state: %v", err)
	}
	if !retiredCompleted.Valid || retiredEpoch != 1 {
		t.Fatalf("retired-repo completed=%v epoch=%d, want completed and epoch 1", retiredCompleted.Valid, retiredEpoch)
	}

	var pendingDoneCompleted, codeCallsCompleted sql.NullTime
	var codeCallsEpoch int
	if err := db.QueryRowContext(ctx, `SELECT completed_at FROM shared_projection_intents WHERE intent_id = 'epoch13670-pending-done'`).Scan(&pendingDoneCompleted); err != nil {
		t.Fatalf("query pending-repo sibling: %v", err)
	}
	if !pendingDoneCompleted.Valid {
		t.Fatal("pending-repo completed sibling was unexpectedly reopened while another intent is pending")
	}
	if err := db.QueryRowContext(ctx, `SELECT completed_at, projection_epoch FROM shared_projection_intents WHERE intent_id = 'epoch13670-codecalls-1'`).Scan(&codeCallsCompleted, &codeCallsEpoch); err != nil {
		t.Fatalf("query code_calls row: %v", err)
	}
	if !codeCallsCompleted.Valid || codeCallsEpoch != 0 {
		t.Fatalf("code_calls row changed: completed=%v epoch=%d, want completed and epoch 0", codeCallsCompleted.Valid, codeCallsEpoch)
	}

	affected, err := store.MarkIntentsCompletedWithEpoch(ctx, []string{
		"epoch13670-active-1", "epoch13670-active-2",
		"epoch13670-pending-done", "epoch13670-pending-open",
	}, now.Add(time.Minute), 1)
	if err != nil {
		t.Fatalf("MarkIntentsCompletedWithEpoch(1) error = %v", err)
	}
	if affected != 4 {
		t.Fatalf("MarkIntentsCompletedWithEpoch(1) affected = %d, want 4", affected)
	}

	if _, err := store.MarkIntentsCompletedWithEpoch(ctx, []string{"epoch13670-active-1"}, now.Add(2*time.Minute), 2); err != nil {
		t.Fatalf("MarkIntentsCompletedWithEpoch(2) error = %v", err)
	}
	if _, err := store.MarkIntentsCompletedWithEpoch(ctx, []string{"epoch13670-active-1"}, now.Add(3*time.Minute), 1); err != nil {
		t.Fatalf("MarkIntentsCompletedWithEpoch(1 downgrade) error = %v", err)
	}
	var gotEpoch int
	if err := db.QueryRowContext(ctx, `SELECT projection_epoch FROM shared_projection_intents WHERE intent_id = 'epoch13670-active-1'`).Scan(&gotEpoch); err != nil {
		t.Fatalf("query monotonic epoch: %v", err)
	}
	if gotEpoch != 2 {
		t.Fatalf("monotonic projection_epoch = %d, want 2", gotEpoch)
	}

	reopened2, stamped2, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("second ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened2 != 0 || stamped2 != 0 {
		t.Fatalf("anti-loop failed: reopened=%d stamped=%d, want 0 and 0", reopened2, stamped2)
	}

	// Scale EXPLAIN (ANALYZE, BUFFERS) proof: seed 500 converged epoch-1 repo_dependency rows
	// and assert the steady-state probe uses shared_projection_intents_repo_dep_epoch_idx,
	// returns 0 actual rows, never scans the table sequentially, and never executes nested probes.
	if _, err := db.ExecContext(ctx, `INSERT INTO shared_projection_intents (
		intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
		repository_id, source_run_id, generation_id, payload, created_at, completed_at, projection_epoch
	)
	SELECT 'epoch13670-scale-' || g, 'repo_dependency', 'repository:scale-' || g,
	       'epoch13670:scope:active', 'repository:scale-' || g, 'repository:scale-' || g,
	       'run:scale-' || g, 'epoch13670:gen:active', '{}'::jsonb, $1, $1, 1
	FROM generate_series(1, 500) AS g`, older); err != nil {
		t.Fatalf("seed 500 scale rows: %v", err)
	}
	if _, err := db.ExecContext(ctx, `ANALYZE shared_projection_intents`); err != nil {
		t.Fatalf("ANALYZE shared_projection_intents: %v", err)
	}

	cutoff := now.Add(4*time.Minute - intentsstore.StaleEpochReopenCooldown)
	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+intentsstore.ListStaleEpochRepoDepCandidatesSQL, 1, cutoff, 128)
	if err != nil {
		t.Fatalf("EXPLAIN steady-state stale-epoch probe: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if scanErr := rows.Scan(&line); scanErr != nil {
			t.Fatalf("scan EXPLAIN line: %v", scanErr)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate EXPLAIN lines: %v", err)
	}
	planText := plan.String()
	t.Logf("Steady-state EXPLAIN (500 converged repos):\n%s", planText)
	if !strings.Contains(planText, "shared_projection_intents_repo_dep_epoch_idx") {
		t.Fatalf("steady-state plan did not use shared_projection_intents_repo_dep_epoch_idx:\n%s", planText)
	}
	if strings.Contains(planText, "Seq Scan on shared_projection_intents") {
		t.Fatalf("steady-state plan unexpectedly used Seq Scan on shared_projection_intents:\n%s", planText)
	}
	firstLine := strings.SplitN(strings.TrimSpace(planText), "\n", 2)[0]
	if !strings.HasPrefix(firstLine, "Limit") || (!strings.Contains(firstLine, "rows=0.00") && !strings.Contains(firstLine, "rows=0 ")) {
		t.Fatalf("steady-state Limit node did not prove 0 actual rows returned (firstLine=%q):\n%s", firstLine, planText)
	}
	if !strings.Contains(planText, "(never executed)") {
		t.Fatalf("steady-state plan executed nested probes despite 0 stale index entries:\n%s", planText)
	}
}

// TestRepoDependencyStaleEpochRollingUpgradeCooldownLive proves mixed-fleet
// rolling-upgrade safety: if an old reducer completes a reopened row via legacy
// MarkIntentsCompleted (leaving projection_epoch=0), StaleEpochReopenCooldown
// suppresses immediate re-reopening so the fleet does not flap during rollout,
// and once the cooldown elapses (old pods exited) the new reducer reopens once
// and converges permanently at epoch 1.
func TestRepoDependencyStaleEpochRollingUpgradeCooldownLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	store := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	now := time.Date(2027, time.January, 1, 21, 20, 0, 0, time.UTC)
	older := now.Add(-time.Hour)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13670-roll-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13670-roll:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13670-roll:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13670-roll:%'`)
	})

	seedEpochTestScope(t, ctx, db, "epoch13670-roll:scope", "epoch13670-roll:gen", "active", "repository:epoch13670-roll", "run:roll", older)
	insertEpochTestIntent(t, ctx, db, "epoch13670-roll-1", "repo_dependency", "epoch13670-roll:scope", "repository:epoch13670-roll", "run:roll", "epoch13670-roll:gen", "{}", older, &older, 0)

	// 1. New pod reopens the epoch-0 row at now.
	reopened, _, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now)
	if err != nil {
		t.Fatalf("initial ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 1 {
		t.Fatalf("initial reopened = %d, want 1", reopened)
	}

	// 2. Terminating old pod drains via legacy MarkIntentsCompleted (leaves projection_epoch=0).
	if _, err := store.MarkIntentsCompleted(ctx, []string{"epoch13670-roll-1"}, now.Add(2*time.Second)); err != nil {
		t.Fatalf("legacy MarkIntentsCompleted() error = %v", err)
	}

	// 3. Within cooldown, new pod MUST NOT flap/re-reopen the same row.
	reopenedWithin, _, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(30*time.Second))
	if err != nil {
		t.Fatalf("within-cooldown ReopenStaleEpochIntents() error = %v", err)
	}
	if reopenedWithin != 0 {
		t.Fatalf("within-cooldown reopened = %d, want 0 (rolling-upgrade cooldown must prevent flapping)", reopenedWithin)
	}

	// 4. After cooldown (old pods gone), new pod reopens once and stamps epoch 1.
	afterCooldown := now.Add(intentsstore.StaleEpochReopenCooldown + time.Minute)
	reopenedAfter, _, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, afterCooldown)
	if err != nil {
		t.Fatalf("post-cooldown ReopenStaleEpochIntents() error = %v", err)
	}
	if reopenedAfter != 1 {
		t.Fatalf("post-cooldown reopened = %d, want 1", reopenedAfter)
	}
	if _, err := store.MarkIntentsCompletedWithEpoch(ctx, []string{"epoch13670-roll-1"}, afterCooldown.Add(time.Second), 1); err != nil {
		t.Fatalf("MarkIntentsCompletedWithEpoch(1) error = %v", err)
	}

	// 5. Converged: subsequent probes return 0 even well after cooldown.
	reopenedFinal, _, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, afterCooldown.Add(time.Hour))
	if err != nil {
		t.Fatalf("post-convergence ReopenStaleEpochIntents() error = %v", err)
	}
	if reopenedFinal != 0 {
		t.Fatalf("post-convergence reopened = %d, want 0", reopenedFinal)
	}
}

// TestRepoDependencyStaleEpochConcurrentReopenDrainAndUpsertLive proves zero
// deadlocks, a per-pass bound of one reopened row per acceptance unit, and
// monotonic epoch convergence under concurrent ReopenStaleEpochIntents,
// MarkIntentsCompletedWithEpoch, and UpsertIntents execution on live
// PostgreSQL 18.
func TestRepoDependencyStaleEpochConcurrentReopenDrainAndUpsertLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	store := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	now := time.Date(2027, time.January, 1, 21, 25, 0, 0, time.UTC)
	older := now.Add(-time.Hour)
	const repoCount = 24

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13670-conc-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13670-conc:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13670-conc:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13670-conc:%'`)
	})

	allIntentIDs := make([]string, 0, repoCount*2)
	upsertRows := make([]sharedmodel.Row, 0, repoCount)
	for i := range repoCount {
		scopeID := fmt.Sprintf("epoch13670-conc:scope:%02d", i)
		genID := fmt.Sprintf("epoch13670-conc:gen:%02d", i)
		unitID := fmt.Sprintf("repository:epoch13670-conc-%02d", i)
		runID := fmt.Sprintf("run:conc:%02d", i)
		seedEpochTestScope(t, ctx, db, scopeID, genID, "active", unitID, runID, older)
		for j := range 2 {
			id := fmt.Sprintf("epoch13670-conc-%02d-%d", i, j)
			insertEpochTestIntent(t, ctx, db, id, "repo_dependency", scopeID, unitID, runID, genID, `{"action":"upsert"}`, older, &older, 0)
			allIntentIDs = append(allIntentIDs, id)
		}
		upsertRows = append(upsertRows, sharedmodel.Row{
			IntentID:         fmt.Sprintf("epoch13670-conc-%02d-0", i),
			ProjectionDomain: reducercontract.DomainRepoDependency,
			PartitionKey:     unitID,
			ScopeID:          scopeID,
			AcceptanceUnitID: unitID,
			RepositoryID:     unitID,
			SourceRunID:      runID,
			GenerationID:     genID,
			Payload:          map[string]any{"action": "upsert"},
			CreatedAt:        now,
		})
	}

	start := make(chan struct{})
	errCh := make(chan error, 4)
	var wg sync.WaitGroup
	var reopenedByPasses [2]int

	passNows := [2]time.Time{
		now.Add(1 * time.Millisecond),
		now.Add(2 * time.Millisecond),
	}

	// Two concurrent stale-epoch reopeners with distinct reopened_at stamps so
	// the post-run query distinguishes each pass's per-unit count directly.
	for pass := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			reopened, _, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, passNows[pass])
			if err != nil {
				errCh <- fmt.Errorf("concurrent reopen: %w", err)
				return
			}
			reopenedByPasses[pass] = reopened
		}()
	}
	// Concurrent producer UpsertIntents on overlapping intent IDs.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		if err := store.UpsertIntents(ctx, upsertRows); err != nil {
			errCh <- fmt.Errorf("concurrent upsert: %w", err)
		}
	}()
	// Concurrent drainer marking half the batch completed at epoch 1.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-start
		if _, err := store.MarkIntentsCompletedWithEpoch(ctx, allIntentIDs[:repoCount], now.Add(time.Second), 1); err != nil {
			errCh <- fmt.Errorf("concurrent mark completed: %w", err)
		}
	}()

	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	// One reopen pass selects at most one row per acceptance unit and at most
	// limit units; that bound is per transaction, not across transactions. Two
	// overlapping passes can each pick a different row of the same unit (the
	// concurrent UpsertIntents bumps created_at, which reorders the candidate
	// ORDER BY, and neither pass sees the other's uncommitted reopen), so a
	// unit may briefly hold two pending rows. That is harmless: producers add
	// pending rows to a unit at any time, the runner drains every pending row
	// of a unit in one acceptance-unit cycle, and production calls
	// ReopenStaleEpochIntents only from the partition-0 lease holder. So this
	// proof asserts the per-pass bound, not a cross-pass max-pending invariant.
	for pass, reopened := range reopenedByPasses {
		if reopened > 16 {
			t.Fatalf("pass %d reopened = %d, want <= limit 16", pass, reopened)
		}
		var passRows, maxPerUnitInPass int
		if err := db.QueryRowContext(ctx, `
			SELECT COALESCE(sum(cnt), 0), COALESCE(max(cnt), 0)
			FROM (
				SELECT acceptance_unit_id, count(*) AS cnt
				FROM shared_projection_intents
				WHERE intent_id LIKE 'epoch13670-conc-%'
				  AND reopened_at = $1
				GROUP BY acceptance_unit_id, reopened_at
			) AS per_unit
		`, passNows[pass]).Scan(&passRows, &maxPerUnitInPass); err != nil {
			t.Fatalf("query pass %d reopened rows per unit: %v", pass, err)
		}
		if passRows != reopened {
			t.Fatalf("pass %d rows stamped reopened_at = %d, want %d", pass, passRows, reopened)
		}
		if maxPerUnitInPass > 1 {
			t.Fatalf("pass %d maxPerUnitInPass = %d, want <= 1 (at most one row per unit per pass)", pass, maxPerUnitInPass)
		}
	}

	// Finish draining all rows at epoch 1 and verify full convergence to (0, 0).
	if _, err := store.MarkIntentsCompletedWithEpoch(ctx, allIntentIDs, now.Add(2*time.Second), 1); err != nil {
		t.Fatalf("final MarkIntentsCompletedWithEpoch: %v", err)
	}
	reopened, stamped, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(time.Hour))
	if err != nil {
		t.Fatalf("post-contention ReopenStaleEpochIntents: %v", err)
	}
	if reopened != 0 || stamped != 0 {
		t.Fatalf("post-contention reopened=%d stamped=%d, want 0 and 0", reopened, stamped)
	}
}

type recordingLiveRepoEdgeWriter struct {
	mu      sync.Mutex
	written []sharedmodel.Row
}

func (w *recordingLiveRepoEdgeWriter) RetractEdges(_ context.Context, _ string, _ []sharedmodel.Row, _ string) error {
	return nil
}

func (w *recordingLiveRepoEdgeWriter) WriteEdges(_ context.Context, _ string, rows []sharedmodel.Row, _ string) (sharedmodel.WriteReport, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.written = append(w.written, rows...)
	return sharedmodel.WriteReport{}, nil
}

type noopLiveWorkloadMaterializationReplayer struct{}

func (noopLiveWorkloadMaterializationReplayer) ReplayWorkloadMaterialization(
	_ context.Context,
	_, _, _ string,
) (bool, error) {
	return true, nil
}

func (noopLiveWorkloadMaterializationReplayer) ReplayWorkloadMaterializationForFence(
	_ context.Context,
	_, _, _, _, _ string,
) (bool, error) {
	return true, nil
}

func readyLiveWorkloadPrefetch(
	_ context.Context,
	_ []readiness.PhaseKey,
	_ readiness.Phase,
) (readiness.ReadinessLookup, error) {
	return func(readiness.PhaseKey, readiness.Phase) (bool, bool) {
		return true, true
	}, nil
}

// TestRepoDependencyRunnerLivePostgresReopenDrainAndEpochConvergence is the
// live producer-consumer proof wiring the real RepoDependencyProjectionRunner,
// real SharedIntentStore, real RepoDependencyAcceptanceUnitGate, and the
// production AcceptedGenerationLookup/Prefetch wrapped in
// accepted.GateOnActive over a seeded active relationship_generations row
// against PostgreSQL 18. It proves a completed
// epoch-0 ArgoCD DEPLOYS_FROM acceptance unit is reopened on idle, drained
// through the gate into EdgeWriter, stamped to RepoDependencyProjectionEpoch,
// and converged to idle zero-work on the next tick.
func TestRepoDependencyRunnerLivePostgresReopenDrainAndEpochConvergence(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	sqlDB := postgres.SQLDB{DB: db}
	store := intentsstore.NewSharedIntentStore(sqlDB)

	older := time.Now().UTC().Add(-time.Hour)
	const (
		scopeID  = "epoch13670-e2e:scope:argocd"
		genID    = "epoch13670-e2e:gen:argocd"
		unitID   = "repository:epoch13670-argocd"
		runID    = "repo_dependency:epoch13670-e2e:scope:argocd"
		intentID = "epoch13670-e2e-argocd-1"
	)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_partition_leases WHERE lease_owner = 'epoch13670-live-runner'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id = $1`, intentID)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id = $1`, scopeID)
		_, _ = db.Exec(`DELETE FROM relationship_generations WHERE generation_id = $1`, genID)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id = $1`, genID)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id = $1`, scopeID)
	})

	seedEpochTestScope(t, ctx, db, scopeID, genID, "active", unitID, runID, older)
	// runID is a cross-repo source run, so production authority also needs the
	// relationship generation active (accepted.GateOnActive).
	seedEpochTestRelationshipGeneration(t, ctx, db, genID, scopeID, "active", older)
	payload := `{"action":"upsert","evidence_source":"resolver/cross-repo","repo_id":"repository:epoch13670-argocd","target_repo_id":"repository:epoch13670-target","relationship_type":"DEPLOYS_FROM","evidence_type":"argocd_applicationset_template_source","rationale":"ArgoCD ApplicationSet template source is the repository its generator reads config from"}`
	insertEpochTestIntent(t, ctx, db, intentID, reducercontract.DomainRepoDependency, scopeID, unitID, runID, genID, payload, older, &older, 0)

	writer := &recordingLiveRepoEdgeWriter{}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Wire authority exactly as newRepoDependencyProjectionRunner does in
	// production: acceptance lookups gated on relationship generation activation.
	relationshipActive := pgrel.NewRelationshipGenerationActiveLookup(pgrel.NewRelationshipStore(sqlDB))
	gatedPrefetch := accepted.GatePrefetchOnActive(
		func(ctx context.Context, intents []sharedmodel.Row) (accepted.Lookup, error) {
			return liveness.NewAcceptedGenerationPrefetch(sqlDB)(ctx, intents)
		},
		relationshipActive,
		nil,
	)

	idleWaits := 0
	runner := &dependency.RepoDependencyProjectionRunner{
		IntentReader:                    store,
		LeaseManager:                    store,
		AcceptanceUnitGate:              freshness.NewRepoDependencyAcceptanceUnitGate(sqlDB),
		EdgeWriter:                      writer,
		WorkloadMaterializationReplayer: noopLiveWorkloadMaterializationReplayer{},
		WorkloadReadinessPrefetch:       readyLiveWorkloadPrefetch,
		AcceptedGen:                     accepted.GateOnActive(liveness.NewAcceptedGenerationLookup(sqlDB), relationshipActive, nil),
		AcceptedGenPrefetch: func(ctx context.Context, intents []sharedmodel.Row) (sharedmodel.AcceptedGenerationLookup, error) {
			return gatedPrefetch(ctx, intents)
		},
		ProjectionEpoch:    dependency.RepoDependencyProjectionEpoch,
		StaleEpochReopener: store,
		Config: dependency.RepoDependencyProjectionRunnerConfig{
			LeaseOwner:     "epoch13670-live-runner",
			PollInterval:   time.Millisecond,
			LeaseTTL:       5 * time.Minute,
			CycleTimeout:   30 * time.Second,
			PartitionID:    0,
			PartitionCount: 1,
		},
		Wait: func(_ context.Context, _ time.Duration) error {
			idleWaits++
			writer.mu.Lock()
			done := len(writer.written) > 0
			writer.mu.Unlock()
			if done || idleWaits >= 4 {
				cancel()
				return context.Canceled
			}
			return nil
		},
	}

	drainStart := time.Now()
	if err := runner.Run(runCtx); err != nil {
		t.Fatalf("RepoDependencyProjectionRunner.Run() error = %v", err)
	}
	t.Logf("Live runner reopen+drain+converge completed in %v (idleWaits=%d)", time.Since(drainStart), idleWaits)

	writer.mu.Lock()
	writtenCount := len(writer.written)
	writer.mu.Unlock()
	if writtenCount != 1 {
		t.Fatalf("EdgeWriter written rows = %d, want 1 (ArgoCD DEPLOYS_FROM row re-projected)", writtenCount)
	}
	writer.mu.Lock()
	gotRelationship := writer.written[0].Payload["relationship_type"]
	writer.mu.Unlock()
	if gotRelationship != "DEPLOYS_FROM" {
		t.Fatalf("re-projected payload relationship_type = %v, want DEPLOYS_FROM (EdgeWriter key)", gotRelationship)
	}

	var completedAt sql.NullTime
	var gotEpoch int
	if err := db.QueryRowContext(ctx, `SELECT completed_at, projection_epoch FROM shared_projection_intents WHERE intent_id = $1`, intentID).Scan(&completedAt, &gotEpoch); err != nil {
		t.Fatalf("query converged intent row: %v", err)
	}
	if !completedAt.Valid {
		t.Fatal("intent completed_at is NULL after live runner drain")
	}
	if gotEpoch != dependency.RepoDependencyProjectionEpoch {
		t.Fatalf("intent projection_epoch = %d, want %d", gotEpoch, dependency.RepoDependencyProjectionEpoch)
	}
	if idleWaits != 2 {
		t.Fatalf("idleWaits = %d, want 2 (one poll wait after reopen, one idle wait after convergence)", idleWaits)
	}
}
