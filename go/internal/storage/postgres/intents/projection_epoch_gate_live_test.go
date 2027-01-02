// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intents_test

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
)

func seedEpochTestRelationshipGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	genID, scopeID, status string,
	ts time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `INSERT INTO relationship_generations
	      (generation_id, scope, run_id, status, created_at, activated_at)
	      VALUES ($1, $2, $1, $3, $4, CASE WHEN $3 = 'active' THEN $4::timestamptz END)
	      ON CONFLICT (generation_id) DO UPDATE SET status = EXCLUDED.status`,
		genID, scopeID, status, ts); err != nil {
		t.Fatalf("seed relationship_generation %s: %v", genID, err)
	}
}

type epochTestIntentState struct {
	completed  bool
	epoch      int
	reopenedAt sql.NullTime
}

func readEpochTestIntentState(t *testing.T, ctx context.Context, db *sql.DB, intentID string) epochTestIntentState {
	t.Helper()
	var (
		completedAt sql.NullTime
		state       epochTestIntentState
	)
	if err := db.QueryRowContext(ctx,
		`SELECT completed_at, projection_epoch, reopened_at FROM shared_projection_intents WHERE intent_id = $1`,
		intentID,
	).Scan(&completedAt, &state.epoch, &state.reopenedAt); err != nil {
		t.Fatalf("query intent %s state: %v", intentID, err)
	}
	state.completed = completedAt.Valid
	return state
}

func requireEpochTestIntentUntouched(t *testing.T, ctx context.Context, db *sql.DB, intentID string) {
	t.Helper()
	got := readEpochTestIntentState(t, ctx, db, intentID)
	if !got.completed || got.epoch != 0 || got.reopenedAt.Valid {
		t.Fatalf("intent %s = completed:%v epoch:%d reopened_at:%v, want completed, epoch 0, never reopened",
			intentID, got.completed, got.epoch, got.reopenedAt.Valid)
	}
}

// TestRepoDependencyStaleEpochActivationGateLive proves the stale-epoch scan
// agrees with the runner's production acceptance gate (accepted.GateOnActive)
// on live PostgreSQL 18:
//  1. A cross-repo source run ("repo_dependency:<scope>") whose relationship
//     generation is pending, or has no relationship_generations row, is NOT
//     reopened: the runner would deny it authority and log absent-acceptance
//     torn writes on every poll. It is also not stamped, because it becomes
//     authoritative once the relationship generation activates.
//  2. A cross-repo source run with an active relationship generation reopens.
//  3. A code-import source run bypasses the relationship gate (its generation
//     ID never appears in relationship_generations) and reopens.
//  4. A scope generation still pending is deferred, not stamped as inactive,
//     so it reopens after activation instead of being skipped forever.
//  5. Only a terminal (superseded) generation is stamped to the target epoch.
func TestRepoDependencyStaleEpochActivationGateLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db
	store := intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db})

	now := time.Date(2027, time.January, 2, 4, 0, 0, 0, time.UTC)
	older := now.Add(-time.Hour)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13843-gate-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13843-gate:%'`)
		_, _ = db.Exec(`DELETE FROM relationship_generations WHERE generation_id LIKE 'epoch13843-gate:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13843-gate:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13843-gate:%'`)
	})

	type gateCase struct {
		name, scopeStatus, relStatus, runPrefix string
	}
	cases := []gateCase{
		{name: "relpending", scopeStatus: "active", relStatus: "pending", runPrefix: "repo_dependency:"},
		{name: "relmissing", scopeStatus: "active", relStatus: "", runPrefix: "repo_dependency:"},
		{name: "relactive", scopeStatus: "active", relStatus: "active", runPrefix: "repo_dependency:"},
		{name: "codeimport", scopeStatus: "active", relStatus: "", runPrefix: "code_import_repo_dependency:"},
		{name: "scopepending", scopeStatus: "pending", relStatus: "", runPrefix: "package_consumption_repo_dependency:"},
	}
	for _, tc := range cases {
		scopeID := "epoch13843-gate:scope:" + tc.name
		genID := "epoch13843-gate:gen:" + tc.name
		unitID := "repository:epoch13843-gate-" + tc.name
		runID := tc.runPrefix + scopeID
		seedEpochTestScope(t, ctx, db, scopeID, genID, tc.scopeStatus, unitID, runID, older)
		if tc.relStatus != "" {
			seedEpochTestRelationshipGeneration(t, ctx, db, genID, scopeID, tc.relStatus, older)
		}
		insertEpochTestIntent(t, ctx, db, "epoch13843-gate-"+tc.name, "repo_dependency", scopeID, unitID, runID, genID, "{}", older, &older, 0)
	}

	reopened, stamped, err := store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now)
	if err != nil {
		t.Fatalf("first ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 2 || stamped != 0 {
		t.Fatalf("first pass reopened=%d stamped=%d, want 2 (relactive, codeimport) and 0", reopened, stamped)
	}
	for _, id := range []string{"epoch13843-gate-relactive", "epoch13843-gate-codeimport"} {
		if got := readEpochTestIntentState(t, ctx, db, id); got.completed || !got.reopenedAt.Valid {
			t.Fatalf("intent %s completed=%v reopened_at=%v, want reopened", id, got.completed, got.reopenedAt.Valid)
		}
	}
	for _, id := range []string{"epoch13843-gate-relpending", "epoch13843-gate-relmissing", "epoch13843-gate-scopepending"} {
		requireEpochTestIntentUntouched(t, ctx, db, id)
	}

	// Activation opens the gate: the relationship generation and the pending
	// scope generation flip to active, and the next pass reopens both rows.
	seedEpochTestRelationshipGeneration(t, ctx, db, "epoch13843-gate:gen:relpending", "epoch13843-gate:scope:relpending", "active", older)
	if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'active' WHERE generation_id = 'epoch13843-gate:gen:scopepending'`); err != nil {
		t.Fatalf("activate pending scope generation: %v", err)
	}
	reopened, stamped, err = store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("second ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 2 || stamped != 0 {
		t.Fatalf("second pass reopened=%d stamped=%d, want 2 (relpending, scopepending) and 0", reopened, stamped)
	}
	requireEpochTestIntentUntouched(t, ctx, db, "epoch13843-gate-relmissing")

	// A terminal generation is the only inactive shape stamped in place.
	if _, err := db.ExecContext(ctx, `UPDATE scope_generations SET status = 'superseded' WHERE generation_id = 'epoch13843-gate:gen:relmissing'`); err != nil {
		t.Fatalf("supersede relmissing scope generation: %v", err)
	}
	reopened, stamped, err = store.ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("third ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 0 || stamped != 1 {
		t.Fatalf("third pass reopened=%d stamped=%d, want 0 and 1 (superseded relmissing)", reopened, stamped)
	}
	if got := readEpochTestIntentState(t, ctx, db, "epoch13843-gate-relmissing"); !got.completed || got.epoch != 1 || got.reopenedAt.Valid {
		t.Fatalf("superseded relmissing = completed:%v epoch:%d reopened_at:%v, want completed epoch 1 never reopened",
			got.completed, got.epoch, got.reopenedAt.Valid)
	}
}

// interleavingBeginner runs hook exactly once, on its own connection, after
// the stale-epoch candidate scan and before the first later statement of the
// same ReopenStaleEpochIntents transaction. It reproduces a concurrent commit
// landing between classification and the locked UPDATE.
type interleavingBeginner struct {
	postgres.SQLDB
	hook func()
	once *sync.Once
}

func (b interleavingBeginner) Begin(ctx context.Context) (pgdb.Transaction, error) {
	tx, err := b.SQLDB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return &interleavingTx{Transaction: tx, hook: b.hook, once: b.once}, nil
}

type interleavingTx struct {
	pgdb.Transaction
	hook func()
	once *sync.Once
}

func (tx *interleavingTx) QueryContext(ctx context.Context, query string, args ...any) (pgdb.Rows, error) {
	if query != intentsstore.ListStaleEpochRepoDepCandidatesSQL {
		tx.once.Do(tx.hook)
	}
	return tx.Transaction.QueryContext(ctx, query, args...)
}

// TestRepoDependencyStaleEpochStampRechecksAcceptanceUnderLockLive proves the
// inactive-row stamp re-evaluates live acceptance under the row lock. The
// candidate scan classifies a row as inactive because its acceptance row
// names an older generation; a concurrent commit then advances acceptance to
// the row's generation before the locked UPDATE. The stamp must skip the row
// (it is now authoritative), leaving it below the target epoch so the next
// pass reopens and re-projects it instead of silently skipping it forever.
func TestRepoDependencyStaleEpochStampRechecksAcceptanceUnderLockLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db

	now := time.Date(2027, time.January, 2, 4, 10, 0, 0, time.UTC)
	older := now.Add(-time.Hour)
	const (
		scopeID  = "epoch13843-race:scope"
		genOld   = "epoch13843-race:gen:old"
		genNew   = "epoch13843-race:gen:new"
		unitID   = "repository:epoch13843-race"
		runID    = "code_import_repo_dependency:epoch13843-race:scope"
		intentID = "epoch13843-race-1"
	)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13843-race-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13843-race:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13843-race:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13843-race:%'`)
	})

	seedEpochTestScope(t, ctx, db, scopeID, genNew, "active", unitID, runID, older)
	if _, err := db.ExecContext(ctx, `INSERT INTO scope_generations
	      (generation_id, scope_id, trigger_kind, observed_at, ingested_at, status)
	      VALUES ($1, $2, 'manual', $3, $3, 'superseded')`, genOld, scopeID, older); err != nil {
		t.Fatalf("seed old scope generation: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE shared_projection_acceptance SET generation_id = $1 WHERE scope_id = $2`, genOld, scopeID); err != nil {
		t.Fatalf("point acceptance at old generation: %v", err)
	}
	insertEpochTestIntent(t, ctx, db, intentID, "repo_dependency", scopeID, unitID, runID, genNew, "{}", older, &older, 0)

	hookRan := false
	racing := interleavingBeginner{
		SQLDB: postgres.SQLDB{DB: db},
		once:  &sync.Once{},
		hook: func() {
			hookRan = true
			if _, err := db.ExecContext(ctx, `UPDATE shared_projection_acceptance SET generation_id = $1, updated_at = $2 WHERE scope_id = $3`, genNew, now, scopeID); err != nil {
				t.Errorf("advance acceptance mid-transaction: %v", err)
			}
		},
	}
	reopened, stamped, err := intentsstore.NewSharedIntentStore(racing).ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now)
	if err != nil {
		t.Fatalf("racing ReopenStaleEpochIntents() error = %v", err)
	}
	if !hookRan {
		t.Fatal("interleaving hook never ran; the row was not classified as an inactive stamp candidate")
	}
	if reopened != 0 || stamped != 0 {
		t.Fatalf("racing pass reopened=%d stamped=%d, want 0 and 0 (acceptance advanced before the locked stamp)", reopened, stamped)
	}
	requireEpochTestIntentUntouched(t, ctx, db, intentID)

	reopened, stamped, err = intentsstore.NewSharedIntentStore(postgres.SQLDB{DB: db}).ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("follow-up ReopenStaleEpochIntents() error = %v", err)
	}
	if reopened != 1 || stamped != 0 {
		t.Fatalf("follow-up pass reopened=%d stamped=%d, want 1 and 0 (now-accepted row re-projects)", reopened, stamped)
	}
}

// TestRepoDependencyStaleEpochReopenRechecksAuthorityUnderLockLive proves
// reopenStaleEpochIntentsSQL re-evaluates scope activation and the
// relationship-generation gate under the row lock. The candidate scan
// classifies a cross-repo row as an active reopen candidate; a concurrent
// commit then supersedes its relationship generation before the locked UPDATE.
// The reopen UPDATE must skip the row and return (0, 0) rather than reopening
// a row whose authority was revoked mid-transaction.
func TestRepoDependencyStaleEpochReopenRechecksAuthorityUnderLockLive(t *testing.T) {
	fixture := openAcceptanceMonotonicFixture(t)
	ctx := t.Context()
	db := fixture.db

	now := time.Date(2027, time.January, 2, 4, 15, 0, 0, time.UTC)
	older := now.Add(-time.Hour)
	const (
		scopeID  = "epoch13843-reopen-race:scope"
		genID    = "epoch13843-reopen-race:gen"
		unitID   = "repository:epoch13843-reopen-race"
		runID    = "repo_dependency:epoch13843-reopen-race:scope"
		intentID = "epoch13843-reopen-race-1"
	)

	t.Cleanup(func() {
		_, _ = db.Exec(`DELETE FROM shared_projection_intents WHERE intent_id LIKE 'epoch13843-reopen-race-%'`)
		_, _ = db.Exec(`DELETE FROM shared_projection_acceptance WHERE scope_id LIKE 'epoch13843-reopen-race:%'`)
		_, _ = db.Exec(`DELETE FROM relationship_generations WHERE generation_id LIKE 'epoch13843-reopen-race:%'`)
		_, _ = db.Exec(`DELETE FROM scope_generations WHERE generation_id LIKE 'epoch13843-reopen-race:%'`)
		_, _ = db.Exec(`DELETE FROM ingestion_scopes WHERE scope_id LIKE 'epoch13843-reopen-race:%'`)
	})

	seedEpochTestScope(t, ctx, db, scopeID, genID, "active", unitID, runID, older)
	seedEpochTestRelationshipGeneration(t, ctx, db, genID, scopeID, "active", older)
	insertEpochTestIntent(t, ctx, db, intentID, "repo_dependency", scopeID, unitID, runID, genID, "{}", older, &older, 0)

	hookRan := false
	racing := interleavingBeginner{
		SQLDB: postgres.SQLDB{DB: db},
		once:  &sync.Once{},
		hook: func() {
			hookRan = true
			if _, err := db.ExecContext(ctx, `UPDATE relationship_generations SET status = 'superseded' WHERE generation_id = $1`, genID); err != nil {
				t.Errorf("supersede relationship generation mid-transaction: %v", err)
			}
		},
	}
	reopened, stamped, err := intentsstore.NewSharedIntentStore(racing).ReopenStaleEpochIntents(ctx, "repo_dependency", 1, 16, now)
	if err != nil {
		t.Fatalf("racing ReopenStaleEpochIntents() error = %v", err)
	}
	if !hookRan {
		t.Fatal("interleaving hook never ran; the row was not classified as an active reopen candidate")
	}
	if reopened != 0 || stamped != 0 {
		t.Fatalf("racing pass reopened=%d stamped=%d, want 0 and 0 (relationship generation superseded before locked reopen)", reopened, stamped)
	}
	requireEpochTestIntentUntouched(t, ctx, db, intentID)
}
