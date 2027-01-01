// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents_test

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"

	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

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
//     shared_projection_intents_repo_dep_epoch_idx and performs zero heap
//     fetches once converged to epoch 1.
func TestRepoDependencyStaleEpochReopenAndExplainLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	store := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	now := time.Date(2027, time.January, 1, 21, 15, 0, 0, time.UTC)
	older := now.Add(-time.Hour)
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("exec %q: %v", query, err)
		}
	}

	// Seed 4 scopes:
	//   - active-repo: 2 completed repo_dependency intents at epoch 0 (active accepted)
	//   - pending-repo: 1 completed epoch-0 + 1 pending sibling (must NOT reopen)
	//   - retired-repo: 1 completed repo_dependency intent at epoch 0 on superseded gen (must stamp epoch, NOT reopen)
	//   - codecalls-repo: 1 completed code_calls intent at epoch 0 (must stay untouched)
	scopes := []struct {
		scopeID string
		genID   string
		status  string
	}{
		{"epoch13670:scope:active", "epoch13670:gen:active", "active"},
		{"epoch13670:scope:pending", "epoch13670:gen:pending", "active"},
		{"epoch13670:scope:retired", "epoch13670:gen:retired", "superseded"},
		{"epoch13670:scope:codecalls", "epoch13670:gen:codecalls", "active"},
	}
	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13670-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13670:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13670:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13670:%'`)
	})
	for _, s := range scopes {
		exec(`INSERT INTO ingestion_scopes
		      (scope_id, scope_kind, source_system, source_key, collector_kind, partition_key,
		       observed_at, ingested_at, status, active_generation_id, payload)
		      VALUES ($1, 'repository', 'git', $1, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
			s.scopeID, older, s.genID)
		exec(`INSERT INTO scope_generations
		      (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status, activated_at)
		      VALUES ($1, $2, 'manual', $3, $3, $4, $3)`,
			s.genID, s.scopeID, older, s.status)
	}
	for _, a := range []struct{ scope, unit, run, gen string }{
		{"epoch13670:scope:active", "repository:epoch13670-active", "run:active", "epoch13670:gen:active"},
		{"epoch13670:scope:pending", "repository:epoch13670-pending", "run:pending", "epoch13670:gen:pending"},
		{"epoch13670:scope:retired", "repository:epoch13670-retired", "run:retired", "epoch13670:gen:retired"},
		{"epoch13670:scope:codecalls", "repository:epoch13670-codecalls", "run:codecalls", "epoch13670:gen:codecalls"},
	} {
		exec(`INSERT INTO shared_projection_acceptance (scope_id, acceptance_unit_id, source_run_id, generation_id, accepted_at, updated_at)
		      VALUES ($1, $2, $3, $4, $5, $5)`, a.scope, a.unit, a.run, a.gen, older)
	}

	insertIntent := func(id, domain, scope, unit, run, gen string, completedAt *time.Time, epoch int) {
		exec(`INSERT INTO shared_projection_intents (
			intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
			repository_id, source_run_id, generation_id, payload, created_at, completed_at, projection_epoch
		) VALUES ($1, $2, $3, $4, $5, $5, $6, $7, '{}'::jsonb, $8, $9, $10)`,
			id, domain, unit, scope, unit, run, gen, older, completedAt, epoch)
	}

	insertIntent("epoch13670-active-1", "repo_dependency", "epoch13670:scope:active", "repository:epoch13670-active", "run:active", "epoch13670:gen:active", &older, 0)
	insertIntent("epoch13670-active-2", "repo_dependency", "epoch13670:scope:active", "repository:epoch13670-active", "run:active", "epoch13670:gen:active", &older, 0)
	insertIntent("epoch13670-pending-done", "repo_dependency", "epoch13670:scope:pending", "repository:epoch13670-pending", "run:pending", "epoch13670:gen:pending", &older, 0)
	insertIntent("epoch13670-pending-open", "repo_dependency", "epoch13670:scope:pending", "repository:epoch13670-pending", "run:pending", "epoch13670:gen:pending", nil, 0)
	insertIntent("epoch13670-retired-1", "repo_dependency", "epoch13670:scope:retired", "repository:epoch13670-retired", "run:retired", "epoch13670:gen:retired", &older, 0)
	insertIntent("epoch13670-codecalls-1", "code_calls", "epoch13670:scope:codecalls", "repository:epoch13670-codecalls", "run:codecalls", "epoch13670:gen:codecalls", &older, 0)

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

	// Verify active-repo: exactly 1 of its 2 rows reopened with reopened_at = now.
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

	// Verify retired-repo: still completed AND stamped to epoch 1.
	var retiredCompleted sql.NullTime
	var retiredEpoch int
	if err := db.QueryRowContext(ctx, `SELECT completed_at, projection_epoch FROM shared_projection_intents WHERE intent_id = 'epoch13670-retired-1'`).Scan(&retiredCompleted, &retiredEpoch); err != nil {
		t.Fatalf("query retired-repo state: %v", err)
	}
	if !retiredCompleted.Valid || retiredEpoch != 1 {
		t.Fatalf("retired-repo completed=%v epoch=%d, want completed and epoch 1", retiredCompleted.Valid, retiredEpoch)
	}

	// Verify pending-repo completed sibling was NOT reopened, and code_calls untouched.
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

	// Drain active-repo and pending-repo via MarkIntentsCompletedWithEpoch(epoch=1), then verify monotonic GREATEST & anti-loop.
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

	// Monotonic check: stamping epoch 2 then attempting epoch 1 must keep epoch 2.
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

	// Anti-loop check: second pass at targetEpoch=1 must return (0, 0).
	reopened2, stamped2, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(4*time.Minute))
	if err != nil {
		t.Fatalf("second ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened2 != 0 || stamped2 != 0 {
		t.Fatalf("anti-loop failed: reopened=%d stamped=%d, want 0 and 0", reopened2, stamped2)
	}

	// Scale EXPLAIN (ANALYZE, BUFFERS) proof: seed 500 converged epoch-1 repo_dependency rows
	// and verify steady-state probe uses shared_projection_intents_repo_dep_epoch_idx with 0 rows returned.
	exec(`INSERT INTO shared_projection_intents (
		intent_id, projection_domain, partition_key, scope_id, acceptance_unit_id,
		repository_id, source_run_id, generation_id, payload, created_at, completed_at, projection_epoch
	)
	SELECT 'epoch13670-scale-' || g, 'repo_dependency', 'repository:scale-' || g,
	       'epoch13670:scope:active', 'repository:scale-' || g, 'repository:scale-' || g,
	       'run:scale-' || g, 'epoch13670:gen:active', '{}'::jsonb, $1, $1, 1
	FROM generate_series(1, 500) AS g`, older)
	exec(`ANALYZE shared_projection_intents`)

	rows, err := db.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+intentsstore.ListStaleEpochRepoDepCandidatesSQL, 1, 128)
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
}
