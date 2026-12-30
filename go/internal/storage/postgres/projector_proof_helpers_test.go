// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
)

// claimMaintenanceProofDSN returns the administrative DSN the projector
// claim proofs create their disposable databases through, or skips.
//
// The runner's ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN/_DISPOSABLE pair wins;
// local runs fall back to the generic ESHU_POSTGRES_TEST_DSN/_DISPOSABLE
// pair. A family DSN set without its explicit opt-in fails closed: creating
// databases stays behind the opt-in, and a proof that cannot isolate itself
// must not run half-isolated. An unset pair skips, never fails.
func claimMaintenanceProofDSN(t *testing.T) string {
	t.Helper()
	if dsn := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")); dsn != "" {
		if os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN is set without ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1")
		}
		return dsn
	}
	if dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN")); dsn != "" {
		return dsn
	}
	t.Skip("set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN and ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1 " +
		"(or the ESHU_POSTGRES_TEST_DSN/_DISPOSABLE pair) to run the projector claim proofs")
	return ""
}

// configStateDriftTriggerHookFake implements ExecQueryer + Beginner +
// Transaction (every surface projectorqueue.ProjectorQueue.Ack needs) plus
// projectorqueue.ConfigStateDriftTrigger, recording every ExecContext call, the Commit call,
// and every TriggerConfigStateDrift call (with its scope/generation
// arguments) into one shared, ordered log.
type configStateDriftTriggerHookFake struct {
	log         *[]string
	triggerArgs *[][2]string
	triggerErr  error
}

func (f configStateDriftTriggerHookFake) ExecContext(context.Context, string, ...any) (sql.Result, error) {
	*f.log = append(*f.log, "exec")
	return projectorRowsAffectedResult{rowsAffected: 1}, nil
}

func (f configStateDriftTriggerHookFake) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	if query == projectorqueue.DeltaBaselineFenceQuery { // #7319 Ack fence read: no row keeps the existing path.
		return &recordingRows{}, nil
	}
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery { // #11016 probe: no terminal waits parked here.
		return &recordingRows{}, nil
	}
	if strings.Contains(query, "reducer_waiting_items") { // #10876 wake: no waits parked here.
		return &waitingWakeCountRows{}, nil
	}
	return nil, errors.New("query not expected in this test")
}

func (f configStateDriftTriggerHookFake) Begin(context.Context) (db.Transaction, error) {
	return f, nil
}

func (f configStateDriftTriggerHookFake) Commit() error {
	*f.log = append(*f.log, "commit")
	return nil
}

func (f configStateDriftTriggerHookFake) Rollback() error {
	*f.log = append(*f.log, "rollback")
	return nil
}

func (f configStateDriftTriggerHookFake) TriggerConfigStateDrift(_ context.Context, scopeID, generationID string) error {
	*f.log = append(*f.log, "hook-trigger")
	*f.triggerArgs = append(*f.triggerArgs, [2]string{scopeID, generationID})
	return f.triggerErr
}

// fenceGen is one seeded generation. minutesAgo orders ingested_at; activated
// sets activated_at.
type fenceGen struct {
	id, commit, status, baseline string
	isDelta, activated           bool
	minutesAgo                   int
}

func fenceWork(generationID string) projector.ScopeGenerationWork {
	return projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: fenceProofScope},
		Generation:   scope.ScopeGeneration{GenerationID: generationID},
		WorkItemID:   "projector_" + generationID,
		AttemptCount: 1,
	}
}

func generationState(t *testing.T, database *sql.DB, generationID string) string {
	t.Helper()
	var status string
	if err := database.QueryRow(`SELECT status FROM scope_generations WHERE generation_id = $1`,
		generationID).Scan(&status); err != nil {
		t.Fatalf("read generation %s: %v", generationID, err)
	}
	return status
}

// heartbeatProofDB returns a fresh proof schema seeded with scope-hb, whose
// published generation is gen-pub. seedSQL adds the generation under test and
// its running projector row.
func heartbeatProofDB(t *testing.T, seedSQL string) *sql.DB {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	database := openLivenessProofDB(t, dsn)
	provisionLivenessSchema(t, database, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status, active_generation_id
) VALUES ('scope-hb', 'repository', 'github', 'proof/hb', 'git',
          'proof/hb', now(), now(), 'active', 'gen-pub');
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at,
    status, activated_at
) VALUES ('gen-pub', 'scope-hb', 'push', now() - interval '1 hour',
          now() - interval '1 hour', 'active', now() - interval '1 hour');
`+seedSQL)
	return database
}

func heartbeatProofWork(generationID string) projector.ScopeGenerationWork {
	return projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: "scope-hb"},
		Generation:   scope.ScopeGeneration{GenerationID: generationID},
		WorkItemID:   "projector_scope-hb_" + generationID,
		AttemptCount: 1,
	}
}

func insertProjectorSourceFairnessWork(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	updatedAt time.Time,
) {
	t.Helper()
	insertProjectorFairnessWorkWithLease(t, ctx, db, scopeID, generationID, "pending", updatedAt, nil)
}

// isDeadlock reports whether err carries SQLSTATE 40P01.
func isDeadlock(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "40P01"
}

func markerNullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

// openClaimDeadlockProofDB bootstraps a fresh disposable database on the
// public schema and returns a pool on it. The database is dropped when the
// test ends.
//
// Database-level isolation (not an isolated schema): the lane's 241a/241b
// authority migrations are public-only, so ApplyBootstrapWithOptions skips
// them on an isolated schema and the later 242a definition then fails with
// a missing eshu_security schema. A fresh database keeps the full install
// and stays private to the proof. It follows the Lane F
// disposable-public pattern (openDisposablePublicBootstrapDB).
func openClaimDeadlockProofDB(t *testing.T, dsn string, conns int) *sql.DB {
	t.Helper()
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	_, pool := openDisposablePublicBootstrapCloneDB(t, claimDeadlockProofAdminDSN(t, dsn), claimDeadlockProofOptIn(t, dsn),
		"set ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN and ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1 "+
			"(or the ESHU_POSTGRES_TEST_DSN/_DISPOSABLE pair) to run the projector claim proofs",
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		5*time.Minute,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	pool.SetMaxOpenConns(conns)
	pool.SetMaxIdleConns(conns)
	return pool
}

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

type projectorRowsAffectedResult struct {
	rowsAffected int64
}

func (r projectorRowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r projectorRowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

func proofDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN")
	if dsn == "" {
		t.Skip("set ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN to a disposable Postgres database")
	}
	return dsn
}

var (
	genActiveA = fenceGen{id: "gen-a", commit: "A", status: "active", activated: true, minutesAgo: 60}
	genActiveB = fenceGen{id: "gen-b", commit: "B", status: "active", activated: true, minutesAgo: 30}
)

// pendingDelta is the pending delta generation diffed from baseline, shared
// by the delta-baseline fence proofs. It stays at root for
// projector_queue_delta_baseline_concurrency_live_test.go, which Wave
// 1A-L3 (#13538) restored to its legacy root path.
func pendingDelta(baseline string) fenceGen {
	return fenceGen{id: "gen-d", commit: "D", status: "pending", isDelta: true, baseline: baseline, minutesAgo: 5}
}

// proofTargetDSN rewrites adminDSN to the database control is connected to
// (learned from current_database()), so race and lock-order proofs open
// genuinely independent sessions against the same disposable-database
// fixture instead of the shared administrative database. Host, credentials,
// and TLS carry over; only the database changes.
func proofTargetDSN(ctx context.Context, t *testing.T, control *sql.DB, adminDSN string) string {
	t.Helper()
	var database string
	if err := control.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	target, err := postgresproof.WithDatabase(adminDSN, database)
	if err != nil {
		t.Fatalf("retarget proof DSN at %q: %v", database, err)
	}
	return target
}

// provisionFenceProof seeds one scope, its generations, and a running work row
// owned by proof-worker (attempt 1) for each id in claimed.
func provisionFenceProof(t *testing.T, dsn, pointer string, gens []fenceGen, claimed ...string) *sql.DB {
	t.Helper()
	database := openLivenessProofDB(t, dsn)
	pointerSQL := "NULL"
	if pointer != "" {
		pointerSQL = "'" + pointer + "'"
	}
	var seed strings.Builder
	fmt.Fprintf(&seed, `INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id)
VALUES ('%s', 'repository', 'github', 'proof/fence', 'git', 'proof/fence', now(), now(), 'active', %s);
`, fenceProofScope, pointerSQL)
	for _, g := range gens {
		baseline, activated := "NULL", "NULL"
		if g.baseline != "" {
			baseline = "'" + g.baseline + "'"
		}
		if g.activated {
			activated = fmt.Sprintf("now() - interval '%d minutes'", g.minutesAgo)
		}
		fmt.Fprintf(&seed, `INSERT INTO scope_generations (generation_id, scope_id, trigger_kind, observed_at,
    ingested_at, status, activated_at, source_commit_sha, is_delta, delta_baseline_commit_sha)
VALUES ('%[1]s', '%[2]s', 'snapshot', now() - interval '%[3]d minutes', now() - interval '%[3]d minutes',
    '%[4]s', %[5]s, '%[6]s', %[7]t, %[8]s);
`, g.id, fenceProofScope, g.minutesAgo, g.status, activated, g.commit, g.isDelta, baseline)
	}
	for _, id := range claimed {
		fmt.Fprintf(&seed, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain,
    status, attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at)
VALUES ('projector_%[1]s', '%[2]s', '%[1]s', 'projector', 'source_local', 'running', 1, 'proof-worker',
    now() + interval '5 minutes', now(), '{}'::jsonb, now(), now());
`, id, fenceProofScope)
	}
	provisionLivenessSchema(t, database, seed.String())
	return database
}

func readFenceState(t *testing.T, database *sql.DB, target string) fenceState {
	t.Helper()
	var state fenceState
	var details sql.NullString
	if err := database.QueryRowContext(context.Background(), `
SELECT
    (SELECT status FROM fact_work_items WHERE generation_id = $1),
    (SELECT COALESCE(failure_class, '') FROM fact_work_items WHERE generation_id = $1),
    (SELECT failure_details FROM fact_work_items WHERE generation_id = $1),
    (SELECT status FROM scope_generations WHERE generation_id = $1),
    (SELECT COALESCE(active_generation_id, '') FROM ingestion_scopes WHERE scope_id = $2),
    COALESCE((SELECT string_agg(generation_id, ',') FROM scope_generations WHERE scope_id = $2 AND status = 'active'), '')`,
		target, fenceProofScope,
	).Scan(&state.work, &state.class, &details, &state.target, &state.pointer, &state.active); err != nil {
		t.Fatalf("read fence state: %v", err)
	}
	if details.Valid {
		if err := json.Unmarshal([]byte(details.String), &state.details); err != nil {
			t.Fatalf("decode failure_details %q: %v", details.String, err)
		}
	}
	return state
}

func readWriteMarkerState(ctx context.Context, t *testing.T, database *sql.DB) string {
	t.Helper()
	var state string
	if err := database.QueryRowContext(ctx, readWriteMarkerInterleaveState).Scan(&state); err != nil {
		t.Fatalf("read gen-il state: %v", err)
	}
	return state
}

type recordingExecQueryer struct {
	beginCalls int
	execs      []recordedExecCall
	queries    []recordedExecCall
	result     sql.Result
	results    []sql.Result
	// queryRows are returned by QueryContext in order; empty rows once used up.
	queryRows []db.Rows
	// wakeErr, when set, fails the waiting-table wake statement so tests can
	// prove a post-commit wake failure never fails the committed operation.
	wakeErr error
}

func (r *recordingExecQueryer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	r.execs = append(r.execs, recordedExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	if r.result != nil {
		return r.result, nil
	}
	if len(r.results) > 0 {
		result := r.results[0]
		r.results = r.results[1:]
		return result, nil
	}
	return proofResult{}, nil
}

func (r *recordingExecQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	r.queries = append(r.queries, recordedExecCall{
		query: query,
		args:  append([]any(nil), args...),
	})
	// #10876: an activation or phase publish reopens parked waits in the
	// same transaction. No waits are parked in these fixtures, so the wake
	// is a no-op (0, 0). Matched by the waiting-table name plus the reopen
	// CTE, ahead of the scripted rows, so the wake never consumes a staged
	// response and a genuinely unknown statement still yields the empty
	// row below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		if r.wakeErr != nil {
			return nil, r.wakeErr
		}
		return &waitingWakeCountRows{}, nil
	}
	// #11016: the terminal-wait probe lists parked generation_active waits
	// on terminal generations. No waits are parked in these fixtures, so
	// it answers zero keys without consuming a staged response, like the
	// wake arm above.
	if query == reducerqueue.TerminalGenerationActiveWaitKeysQuery {
		return &recordingRows{}, nil
	}
	if len(r.queryRows) > 0 {
		rows := r.queryRows[0]
		r.queryRows = r.queryRows[1:]
		return rows, nil
	}
	return &recordingRows{}, nil
}

func (r *recordingExecQueryer) Begin(context.Context) (db.Transaction, error) {
	r.beginCalls++
	return recordingTransaction{parent: r}, nil
}

type recordingRows struct{}

func (r *recordingRows) Next() bool        { return false }
func (r *recordingRows) Scan(...any) error { return nil }
func (r *recordingRows) Err() error        { return nil }
func (r *recordingRows) Close() error      { return nil }

type retryableTestError struct {
	message string
}

func (e *retryableTestError) Error() string {
	return e.message
}

func (e *retryableTestError) Retryable() bool {
	return true
}

// searchPathPeer opens a second connection on the proof schema of database.
func searchPathPeer(t *testing.T, dsn string, database *sql.DB) *sql.DB {
	t.Helper()
	var searchPath string
	if err := database.QueryRowContext(context.Background(), "SHOW search_path").Scan(&searchPath); err != nil {
		t.Fatalf("read search_path: %v", err)
	}
	peer := openLivenessProofDB(t, dsn)
	if _, err := peer.ExecContext(context.Background(), "SET search_path TO "+searchPath); err != nil {
		t.Fatalf("set peer search_path: %v", err)
	}
	return peer
}

// seedClaimMaintenanceScopes inserts one git scope per id.
func seedClaimMaintenanceScopes(t *testing.T, database *sql.DB, scopeIDs ...string) {
	t.Helper()
	for _, scopeID := range scopeIDs {
		if _, err := database.Exec(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES ($1, 'repository', 'git', $1, 'git', $1, now(), now(), 'active')
`, scopeID); err != nil {
			t.Fatalf("insert scope %s: %v", scopeID, err)
		}
	}
}

// seedClaimMaintenanceWork inserts one generation and its projector work row.
// age orders ingested_at and updated_at; claimUntil is relative to now.
func seedClaimMaintenanceWork(
	t *testing.T,
	database *sql.DB,
	scopeID, generationID, generationStatus, workStatus string,
	age time.Duration,
	claimUntil *time.Duration,
) {
	t.Helper()
	at := time.Now().UTC().Add(-age)
	if _, err := database.Exec(`
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at, status
) VALUES ($1, $2, 'push', $3, $3, $4)
`, generationID, scopeID, at, generationStatus); err != nil {
		t.Fatalf("insert generation %s: %v", generationID, err)
	}
	var until any
	owner := any(nil)
	if claimUntil != nil {
		until = time.Now().UTC().Add(*claimUntil)
		owner = "other-worker"
	}
	if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at, last_attempt_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4, 1, $5, $6, $7,
          '{}'::jsonb, $7, $7, $7)
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, workStatus, owner, until, at); err != nil {
		t.Fatalf("insert work %s: %v", generationID, err)
	}
}

func seedProjectorSourceFairnessScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
	sourceSystem string,
	now time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'repository', $2, $1, NULL, $2, $1, $3, $3, 'pending', NULL, '{}'::jsonb)`,
		scopeID, sourceSystem, now); err != nil {
		t.Fatalf("insert projector fairness scope %q: %v", scopeID, err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', $1, $3, $3, 'pending', NULL, NULL, '{}'::jsonb)`,
		generationID, scopeID, now); err != nil {
		t.Fatalf("insert projector fairness generation %q: %v", generationID, err)
	}
}

// seedSortedLockScope inserts one scope for the given source system.
func seedSortedLockScope(t *testing.T, database *sql.DB, scopeID, sourceSystem string) {
	t.Helper()
	if _, err := database.Exec(`
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES ($1, 'repository', $2, $1, $2, $1, now(), now(), 'active')
`, scopeID, sourceSystem); err != nil {
		t.Fatalf("insert scope %s: %v", scopeID, err)
	}
}

// seedSupersededClaimScope seeds the #7130 claim hazard: gen-old is
// superseded, gen-new is active and published, and gen-new's projector row
// succeeded. The scope's projector_scope_claim_fences row comes from the
// ingestion_scopes insert trigger, as in every #7115 claim fixture.
func seedSupersededClaimScope(t *testing.T, database *sql.DB, scopeID string, rows ...supersededClaimRow) time.Time {
	t.Helper()
	seedClaimMaintenanceScopes(t, database, scopeID)
	oldSupersededAt := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Microsecond)
	for _, seed := range []struct {
		query string
		args  []any
	}{
		{query: `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, observed_at, ingested_at,
    status, activated_at, superseded_at
) VALUES ($1 || '-gen-old', $1, 'push', now() - interval '2 hours', now() - interval '2 hours',
          'superseded', now() - interval '2 hours', $2),
         ($1 || '-gen-new', $1, 'push', now() - interval '1 hour', now() - interval '1 hour',
          'active', now() - interval '30 minutes', NULL)`, args: []any{scopeID, oldSupersededAt}},
		{
			query: `UPDATE ingestion_scopes SET active_generation_id = $1 || '-gen-new' WHERE scope_id = $1`,
			args:  []any{scopeID},
		},
		{query: `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, visible_at, payload, created_at, updated_at
) VALUES ('projector_' || $1 || '_' || $1 || '-gen-new', $1, $1 || '-gen-new', 'projector',
          'source_local', 'succeeded', 1, NULL, '{}'::jsonb,
          now() - interval '1 hour', now() - interval '30 minutes')`, args: []any{scopeID}},
	} {
		if _, err := database.Exec(seed.query, seed.args...); err != nil {
			t.Fatalf("seed superseded claim scope %s: %v", scopeID, err)
		}
	}
	for _, row := range rows {
		var until, owner any
		if row.claimUntil != nil {
			until = time.Now().UTC().Add(*row.claimUntil)
			owner = "zombie-worker"
		}
		if _, err := database.Exec(`
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, visible_at, payload,
    created_at, updated_at
) VALUES ($1, $2, $2 || '-gen-old', 'projector', 'source_local', $3, 1, $4, $5,
          now() - interval '10 minutes', '{}'::jsonb,
          now() - interval '10 minutes', now() - interval '10 minutes')
`, row.workItemID, scopeID, row.status, owner, until); err != nil {
			t.Fatalf("seed work %s: %v", row.workItemID, err)
		}
	}
	return oldSupersededAt
}

// supersededClaimRow is one extra projector work row on a scope's retired
// generation. claimUntil is relative to now; nil leaves the row unleased.
type supersededClaimRow struct {
	workItemID string
	status     string
	claimUntil *time.Duration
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

// withDSNParam appends one query parameter to a URL-form DSN.
func withDSNParam(dsn, param string) string {
	if strings.Contains(dsn, "?") {
		return dsn + "&" + param
	}
	return dsn + "?" + param
}

// workState reads status, failure_class, and lease owner for one work row.
func workState(t *testing.T, database *sql.DB, scopeID, generationID string) (string, string, string) {
	t.Helper()
	var status string
	var failureClass, owner sql.NullString
	if err := database.QueryRow(`
SELECT status, failure_class, lease_owner FROM fact_work_items WHERE work_item_id = $1
`, projectorqueue.ProjectorWorkItemID(scopeID, generationID)).Scan(&status, &failureClass, &owner); err != nil {
		t.Fatalf("read work %s: %v", generationID, err)
	}
	return status, failureClass.String, owner.String
}

// claimDeadlockProofAdminDSN resolves the administrative DSN openClaimDeadlockProofDB
// creates its disposable database through: the passed family DSN retargeted
// at the postgres maintenance database (scheduled runners name a fresh
// per-group database the helper must not install into).
func claimDeadlockProofAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget claim deadlock proof DSN: %v", err)
	}
	return admin
}

// claimDeadlockProofOptIn routes the disposable opt-in for the DSN the
// caller resolved: the claim-deadlock family's own opt-in (fail-closed when
// the family DSN is set without it), the supersession family's for the
// write-marker replay proof, the fairness family's for the isolated-schema
// derivation guard's reference database, else the generic fallback the
// local pair sets. An opt-in other than "1" skips in
// openDisposablePublicBootstrapDB: a proof that cannot isolate itself must
// not run half-isolated.
func claimDeadlockProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DSN is set without ESHU_PROJECTOR_CLAIM_DEADLOCK_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	for _, family := range [][2]string{
		{"ESHU_PROJECTOR_SUPERSESSION_PROOF_DSN", "ESHU_PROJECTOR_SUPERSESSION_PROOF_DISPOSABLE"},
		{"ESHU_REDUCER_FAIRNESS_PROOF_DSN", "ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE"},
	} {
		if value := strings.TrimSpace(os.Getenv(family[0])); value != "" && dsn == value {
			return os.Getenv(family[1])
		}
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

const fenceProofScope = "scope-fence"

// fenceState is the durable outcome a refusal row asserts.
type fenceState struct {
	work, class, target, pointer, active string
	details                              map[string]string
}

func insertProjectorFairnessWorkWithLease(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID, generationID, status string,
	updatedAt time.Time,
	claimUntil *time.Time,
) {
	t.Helper()
	var owner any
	if claimUntil != nil {
		owner = "other-worker"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    attempt_count, lease_owner, claim_until, payload, created_at, updated_at, visible_at
) VALUES ($1, $2, $3, 'projector', 'source_local', $4,
          0, $5, $6, '{}'::jsonb, $7, $7, $7)`,
		projectorqueue.ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, status, owner, claimUntil, updatedAt); err != nil {
		t.Fatalf("insert projector fairness work %q/%q: %v", scopeID, generationID, err)
	}
}

// pausedClaimApplicationName tags the session whose claim the proof trigger
// pauses, so the test can find it in pg_stat_activity.
const pausedClaimApplicationName = "eshu_7108_paused_claimer"

type recordedExecCall struct {
	query string
	args  []any
}

type recordingTransaction struct {
	parent *recordingExecQueryer
}

func (tx recordingTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx recordingTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.parent.QueryContext(ctx, query, args...)
}

func (recordingTransaction) Commit() error { return nil }

func (recordingTransaction) Rollback() error { return nil }
