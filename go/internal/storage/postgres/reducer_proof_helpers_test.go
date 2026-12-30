// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
)

func ackFanoutProbeConnection(t *testing.T, ctx context.Context, database *sql.DB, name string) ackFanoutProbeConn {
	t.Helper()
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	if _, err = conn.ExecContext(ctx, `SELECT set_config('application_name',$1,false),set_config('lock_timeout','5s',false),set_config('deadlock_timeout','100ms',false)`, name); err != nil {
		t.Fatal(err)
	}
	return ackFanoutProbeConn{conn}
}

func analyzeReducerClaimBenchmarkTables(ctx context.Context, database db.Executor) error {
	for _, tableName := range []string{
		"ingestion_scopes",
		"scope_generations",
		"fact_work_items",
		"graph_projection_phase_state",
		"domain_readiness_gates",
	} {
		if _, err := database.ExecContext(ctx, "ANALYZE "+tableName); err != nil {
			return fmt.Errorf("analyze %s: %w", tableName, err)
		}
	}
	return nil
}

func applyReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor) error {
	for _, stmt := range append(baselineStatementsForTest(),
		reducerClaimCapabilityColumnsSchemaSQL,
		pgshared.GraphProjectionPhaseStateSchemaSQL,
	) {
		if _, err := database.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("apply benchmark schema: %w", err)
		}
	}
	return nil
}

func countRefreshCompletionEvents(t *testing.T, ctx context.Context, db *sql.DB, domain string) (events int, items int64) {
	t.Helper()
	if err := db.QueryRowContext(ctx, `
SELECT count(*), COALESCE(sum(producer_item_count), 0)
FROM cross_scope_completion_events
WHERE producer_domain = $1
  AND status = 'pending'
`, domain).Scan(&events, &items); err != nil {
		t.Fatalf("read refresh completion events for %s: %v", domain, err)
	}
	return events, items
}

func createReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor, schemaName string) error {
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		return fmt.Errorf("set search_path: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public"); err != nil {
		return fmt.Errorf("install pg_trgm: %w", err)
	}
	return applyReducerClaimBenchmarkSchema(ctx, database)
}

// cteBody slices the body of the CTE that starts at startMarker from the
// shipped query, ending before endMarker. It scopes a pin to one CTE when
// the pinned text legitimately appears in several.
func cteBody(query, startMarker, endMarker string) string {
	start := strings.Index(query, startMarker)
	if start < 0 {
		return ""
	}
	rest := query[start:]
	end := strings.Index(rest, endMarker)
	if end < 0 {
		return rest
	}
	return rest[:end]
}

// discardCypherExecutor accepts every write; the guard must fail the pass
// before any deployment-source statement runs.
type discardCypherExecutor struct{}

func (discardCypherExecutor) Execute(context.Context, contractwrite.Statement) error {
	return nil
}

// enrolledBackwardEvidenceRow is one fan-in readiness row of the enrolled
// phase.
func enrolledBackwardEvidenceRow() []gpphase.PhaseState {
	return []gpphase.PhaseState{ownGenerationPhaseRow("scope-pc", "gen-pc",
		gpphase.KeyspaceCrossRepoEvidence, gpphase.PhaseBackwardEvidenceCommitted)}
}

func insertReducerFairnessWorkItem(t *testing.T, ctx context.Context, db *sql.DB, item reducerFairnessWorkItem) {
	t.Helper()
	sourceSystem := strings.TrimSpace(item.sourceSystem)
	if sourceSystem == "" {
		sourceSystem = "aws"
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
    conflict_key, status, attempt_count, payload, created_at, updated_at
) VALUES ($1::text, $2, $3, 'reducer', $4, $5, $6, 'pending', 0,
    jsonb_build_object('entity_key', $1::text, 'reason', 'fairness', 'fact_id', $1::text, 'source_system', $7::text),
    $8, $8)`,
		item.workItemID, item.scopeID, item.generationID, item.domain,
		item.conflictDomain, item.conflictKey, sourceSystem, item.updatedAt); err != nil {
		t.Fatalf("insert fairness work item %q: %v", item.workItemID, err)
	}
}

func intentIDSet(intents []reducercontract.Intent) map[string]bool {
	out := map[string]bool{}
	for _, in := range intents {
		out[in.IntentID] = true
	}
	return out
}

func mustExecGateArgs(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("seed gate-precompute fixture: %v\nquery:\n%s\nargs: %#v", err, query, args)
	}
}

// openReducerAckFanoutFreshProofDB mirrors openReducerAckFanoutProofDB but
// provisions an isolated fresh schema for proofs that execute DDL (such as
// CREATE FUNCTION / CREATE TRIGGER) so schema-cached DML slots stay clean.
func openReducerAckFanoutFreshProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN for the ACK/fanout contention proof")
	}
	t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	return openContainerImageIdentityAckCapabilityProofDB(t)
}

// Match the contention job's ESHU_POSTGRES_DSN contract while reusing the
// existing isolated-schema bootstrap helper, which takes the test DSN name.
func openReducerAckFanoutProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN for the ACK/fanout contention proof")
	}
	t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	return openContainerImageIdentityAckDMLProofDB(t)
}

// openReducerFairnessClaimerDB opens an independent single-connection handle
// on the fairness proof's disposable database. Concurrency proofs give each
// concurrent claimer its own handle so that N claimers hold N live Postgres
// connections and their claim statements truly interleave at the database;
// sharing one handle (which caps at a single pooled connection) would serialize
// them and make a fence/atomicity proof vacuous. targetDSN is the second
// value openReducerFairnessDBWithSchema returns.
func openReducerFairnessClaimerDB(t *testing.T, ctx context.Context, targetDSN string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", targetDSN)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func openReducerFairnessDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()
	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return db
}

// openReducerFairnessDBWithSchema bootstraps a fresh disposable database on
// the public schema and returns the owning handle plus a DSN targeting that
// database, so concurrency proofs can open additional independent
// connections against the SAME database (see openReducerFairnessClaimerDB),
// which is required to exercise real concurrent claim statements rather
// than serializing behind one pooled connection.
//
// Database-level isolation (not an isolated schema): the lane's 241a/241b
// authority migrations are public-only, so ApplyBootstrapWithOptions skips
// them on an isolated schema and the later 242a definition then fails with
// a missing eshu_security schema. A fresh database keeps the full install
// and stays private to the proof.
//
// The layout derives from applyQueueTestBootstrap (#6680):
// the previous hand-picked definition list silently fell behind the
// production schema on every migration a claim or Ack path depended on
// (provenance_edge_identity_upgrade_required, projector_scope_claim_fences,
// delta_baseline_commit_sha, ...).
// TestReducerFairnessIsolatedSchemaDerivesFromBootstrap guards the
// derivation against the same production bootstrap.
func openReducerFairnessDBWithSchema(t *testing.T, ctx context.Context, dsn string) (*sql.DB, string) {
	t.Helper()
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("retarget fairness proof DSN: %v", err)
	}
	// Clones the process template (#10148 PR-A) instead of bootstrapping again.
	template := postgresproof.OpenBootstrapTemplate(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute,
		postgresproof.FlavourPublicWithoutContentSearchIndexes,
		func(ctx context.Context, database *sql.DB) error {
			return applyQueueTestBootstrap(ctx, pgshared.SQLDB{DB: database})
		})
	_, database := postgresproof.OpenBootstrapTemplateClone(t, admin,
		reducerFairnessProofOptIn(t, dsn), 5*time.Minute, template)
	target, err := postgresproof.WithDatabase(admin, currentProofDatabase(ctx, t, database))
	if err != nil {
		t.Fatalf("target fairness proof database: %v", err)
	}
	return database, target
}

func readReducerSupersedeReadinessWorkItemStatus(
	t *testing.T, ctx context.Context, db *sql.DB, workItemID string,
) (status string, failureClass string) {
	t.Helper()
	row := db.QueryRowContext(ctx, `
SELECT status, COALESCE(failure_class, '')
FROM fact_work_items
WHERE work_item_id = $1`, workItemID)
	if err := row.Scan(&status, &failureClass); err != nil {
		t.Fatalf("read work item %q status: %v", workItemID, err)
	}
	return status, failureClass
}

type reducerClaimBenchmarkConn struct {
	conn *sql.Conn
}

func (c reducerClaimBenchmarkConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c reducerClaimBenchmarkConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func reducerClaimBenchmarkDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_CLAIM_BENCH_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

// reducerClaimCapabilityColumnsSchemaSQL keeps minimal Claim/ClaimBatch test
// schemas aligned with the post-base fact_work_items columns referenced by
// production SQL. These harnesses intentionally omit fact_records, so
// applying the complete container-image migrations would add unrelated schema
// dependencies.
//
// The tracked set is derived, not listed:
// TestReducerClaimCapabilityColumnsSchemaTracksClaimSQL extracts every
// fact_work_items column the production claim/ack constants reference and
// requires this statement to define each one the base fact_work_items
// migration does not. The reopened_at and last_requeue_reason columns below
// duplicate their companion migrations (reducer_work_item_reopened_at and
// fact_work_items_last_requeue_reason), which harnesses also apply; keeping
// them declared here lets the derived assertion read against this one
// statement instead of re-encoding each harness's composition.
const reducerClaimCapabilityColumnsSchemaSQL = `
ALTER TABLE fact_work_items
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_claim_epoch BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v2_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        container_image_identity_v3_authorized_status
        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS
        provenance_edge_identity_upgrade_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        cross_scope_replay_required
        BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS
        reopened_at
        TIMESTAMPTZ NULL,
    ADD COLUMN IF NOT EXISTS
        last_requeue_reason
        TEXT NULL,
    ADD COLUMN IF NOT EXISTS
        replay_attempt_baseline
        BIGINT NOT NULL DEFAULT 0
`

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

// reducerFairnessProofOptIn routes the disposable opt-in for the DSN the
// caller resolved through reducerDomainFairnessDSN (or, for one enrolled
// proof, ESHU_POSTGRES_TEST_DSN directly): the fairness family's own
// opt-in, fail-closed when the family DSN is set without it, else the
// generic fallback the local pair sets. An opt-in other than "1" skips in
// openDisposablePublicBootstrapDB: a proof that cannot isolate itself must
// not run half-isolated.
func reducerFairnessProofOptIn(t *testing.T, dsn string) string {
	t.Helper()
	if family := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); family != "" && dsn == family {
		if os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE") != "1" {
			t.Fatal("ESHU_REDUCER_FAIRNESS_PROOF_DSN is set without ESHU_REDUCER_FAIRNESS_PROOF_DISPOSABLE=1")
		}
		return "1"
	}
	return os.Getenv("ESHU_POSTGRES_DISPOSABLE")
}

type reducerFairnessWorkItem struct {
	workItemID     string
	scopeID        string
	generationID   string
	domain         string
	conflictDomain string
	conflictKey    string
	sourceSystem   string
	updatedAt      time.Time
}

func refreshAckIntent(workItemID string, domain reducercontract.Domain, claimedAt time.Time) reducercontract.Intent {
	return reducercontract.Intent{IntentID: workItemID, Domain: domain, ClaimedAt: &claimedAt}
}

func refreshAckResult(writes int, signals map[string]float64) reducercontract.Result {
	return reducercontract.Result{CanonicalWrites: writes, SubSignals: signals}
}

// requireParkedWait fails unless exactly one wait of the given kind parks
// the scope generation: the #10876 set-aside, not a counting retry. The
// parked row stays invisible until the providing save wakes it (or the
// 10-minute backstop lapses), so this pins the parking mechanism behind a
// fenced-out claim rather than only its outcome.
func requireParkedWait(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string, kind reducerqueue.WaitingWakeKind, want int) {
	t.Helper()
	var waits int
	if err := db.QueryRowContext(ctx,
		`SELECT count(*) FROM reducer_waiting_items WHERE scope_id = $1 AND generation_id = $2 AND waits_for_kind = $3`,
		scopeID, generationID, string(kind)).Scan(&waits); err != nil {
		t.Fatalf("count parked %s waits for %s/%s: %v", kind, scopeID, generationID, err)
	}
	if waits != want {
		t.Fatalf("parked %s waits for %s/%s = %d, want %d", kind, scopeID, generationID, waits, want)
	}
}

type rowsAffectedResult struct {
	rowsAffected int64
}

func (r rowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

func runtimeFenceQueue(db *sql.DB, owner string, domain reducercontract.Domain, clock func() time.Time) reducerqueue.ReducerQueue {
	return func() reducerqueue.ReducerQueue {
		queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, owner, time.Minute)
		queue.RetryDelay = time.Second
		queue.MaxAttempts = 3
		queue.ClaimDomains = []reducercontract.Domain{domain}
		queue.Now = clock
		return queue
	}()
}

func seedReducerClaimBenchmarkScopes(ctx context.Context, database db.Executor, scopeCount int, now time.Time) error {
	if _, err := database.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
)
SELECT
    'scope-bench-' || series.i::text,
    'repository',
    'git',
    'bench-repo-' || series.i::text,
    NULL,
    'git',
    'bench-repo-' || series.i::text,
    $1,
    $1,
    'active',
    'generation-bench-' || series.i::text,
    '{}'::jsonb
FROM generate_series(1, $2) AS series(i)`, now, scopeCount); err != nil {
		return fmt.Errorf("insert benchmark scope: %w", err)
	}
	if _, err := database.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
)
SELECT
    'generation-bench-' || series.i::text,
    'scope-bench-' || series.i::text,
    'snapshot',
    'bench',
    $1,
    $1,
    'active',
    $1,
    NULL,
    '{}'::jsonb
FROM generate_series(1, $2) AS series(i)`, now, scopeCount); err != nil {
		return fmt.Errorf("insert benchmark generation: %w", err)
	}
	return nil
}

func seedReducerFairnessScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, now time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', 'gen-fair', '{}'::jsonb)`,
		scopeID, now); err != nil {
		t.Fatalf("insert fairness scope: %v", err)
	}
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ('gen-fair', $1, 'snapshot', 'fair', $2, $2, 'active', $2, NULL, '{}'::jsonb)`,
		scopeID, now); err != nil {
		t.Fatalf("insert fairness generation: %v", err)
	}
}

func seedValueFlowRefreshAckWorkItem(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	domain reducercontract.Domain,
	scopeID string,
	generationID string,
	leaseOwner string,
	claimUntil time.Time,
	updatedAt time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain,
    conflict_domain, conflict_key, status, attempt_count,
    lease_owner, claim_until, last_attempt_at, payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', $4,
    'intent', $1, 'claimed', 1,
    $5, $6, $7,
    jsonb_build_object(
        'entity_key', $1::text,
        'reason', 'value-flow refresh emit-gate proof',
        'source_system', 'reducer'
    ),
    $7, $7
)
`, workItemID, scopeID, generationID, string(domain), leaseOwner, claimUntil, updatedAt); err != nil {
		t.Fatalf("seed value-flow refresh ACK work item %s: %v", workItemID, err)
	}
}

func staleGateQueue(db *sql.DB, owner string, now time.Time) reducerqueue.ReducerQueue {
	return func() reducerqueue.ReducerQueue {
		queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, owner, time.Hour)
		queue.Now = func() time.Time { return now }
		return queue
	}()
}

func staleGateRowStatus(t *testing.T, ctx context.Context, db *sql.DB, workItemID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		`SELECT status FROM fact_work_items WHERE work_item_id = $1`, workItemID).Scan(&status); err != nil {
		t.Fatalf("read status of %q: %v", workItemID, err)
	}
	return status
}

func valueFlowRefreshAckQueue(db *sql.DB, owner string, now time.Time) reducerqueue.ReducerQueue {
	return func() reducerqueue.ReducerQueue {
		queue := reducerqueue.NewReducerQueue(pgshared.SQLDB{DB: db}, owner, time.Minute)
		queue.Now = func() time.Time { return now }
		return queue
	}()
}

// waitingWakeCountRows stubs the one-row (reopened, cleared) result of a
// #10876 waiting-wake statement for hermetic Ack/activation tests.
type waitingWakeCountRows struct {
	reopened, cleared int64
	done              bool
}

func (r *waitingWakeCountRows) Next() bool   { ok := !r.done; r.done = true; return ok }
func (r *waitingWakeCountRows) Err() error   { return nil }
func (r *waitingWakeCountRows) Close() error { return nil }
func (r *waitingWakeCountRows) Scan(dest ...any) error {
	*dest[0].(*int64) = r.reopened
	*dest[1].(*int64) = r.cleared
	return nil
}

type zeroRowsResult struct{}

func (zeroRowsResult) LastInsertId() (int64, error) { return 0, nil }

func (zeroRowsResult) RowsAffected() (int64, error) { return 0, nil }

type ackFanoutProbeConn struct{ *sql.Conn }

func (c ackFanoutProbeConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.Conn.QueryContext(ctx, query, args...)
}

// applyQueueTestBootstrap applies the shipped bootstrap definitions
// sequentially on a disposable test database, mirroring the queue
// packages' helper of the same name. Isolated (non-public) test schemas
// skip def.PublicOnly definitions, matching
// skipPublicOnlyDefinitionsForIsolatedTestBootstrap; public schemas and
// unqueryable executors fail closed and apply everything.
func applyQueueTestBootstrap(ctx context.Context, exec db.Executor) error {
	schema, ok := queueTestBootstrapCurrentSchema(ctx, exec)
	skipPublicOnly := ok && schema != "" && schema != "public"
	for _, def := range migrations.BootstrapDefinitions() {
		if skipPublicOnly && def.PublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Name, err)
		}
	}
	return nil
}

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if sqldb, ok := exec.(pgshared.SQLDB); ok {
		if sqldb.DB == nil {
			return "", false
		}
		var schema string
		if err := sqldb.DB.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	}); ok {
		var schema string
		if err := queryer.QueryRowContext(ctx, `SELECT current_schema()`).Scan(&schema); err != nil {
			return "", false
		}
		return schema, true
	}
	if queryer, ok := exec.(db.Queryer); ok {
		rows, err := queryer.QueryContext(ctx, `SELECT current_schema()`)
		if err != nil {
			return "", false
		}
		defer func() { _ = rows.Close() }()
		if !rows.Next() {
			return "", false
		}
		var schema string
		if err := rows.Scan(&schema); err != nil || rows.Err() != nil {
			return "", false
		}
		return schema, true
	}
	return "", false
}

// currentProofDatabase returns the database a proof handle is connected to.
func currentProofDatabase(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	return database
}

// parsePositiveInt parses a benchmark shape field as a positive integer.
// It lived in reducer_queue_claim_readiness_bench_test.go before Wave
// 1A-L3 (#13538) moved that file into queue/reducer; root benchmark tests
// (status_active_generation_index_bench_test.go) still call it here.
func parsePositiveInt(raw string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	return value, err == nil && value > 0
}
