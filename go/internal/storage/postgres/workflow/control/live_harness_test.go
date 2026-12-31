// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package control

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fake"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"github.com/eshu-hq/eshu/go/internal/workflow/vulnconfig"
	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// sqlDB adapts a *sql.DB to db.ExecQueryer for live proofs in this package.
// The root postgres.SQLDB adapter cannot be imported here without closing
// an import cycle through the root compatibility aliases, so the proofs
// carry the two-method adapter they need.
type sqlDB struct {
	DB *sql.DB
}

func (database sqlDB) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return database.DB.QueryContext(ctx, query, args...)
}

func (database sqlDB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return database.DB.ExecContext(ctx, query, args...)
}

// openIsolatedLiveDB opens a disposable database for a live proof, applying
// the repository migrations in filename order plus the workflow control
// schema, and skipping unless ESHU_POSTGRES_DSN and the disposable opt-in
// are set. The full root bootstrap also installs Go-generated definitions
// these proofs do not read; the coordinator repoint proof must confirm the
// scheduled live shards still pass against this harness.
func openIsolatedLiveDB(t *testing.T, prefix, skipMessage string) (*sql.DB, context.Context) {
	t.Helper()
	dsn := os.Getenv("ESHU_POSTGRES_DSN")
	if dsn == "" {
		t.Skip(skipMessage)
	}
	optIn := os.Getenv("ESHU_POSTGRES_DISPOSABLE")
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	admin, err := postgresproof.WithDatabase(dsn, "postgres")
	if err != nil {
		t.Fatalf("derive postgres administrative DSN: %v", err)
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, admin, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		if err := applyLiveProofSchema(ctx, database); err != nil {
			return err
		}
		return NewWorkflowControlStore(sqlDB{DB: database}).EnsureSchema(ctx)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	_ = prefix
	return database, ctx
}

// applyLiveProofSchema installs the full shipped schema, public-only
// definitions included, into a disposable database. The proofs run in the
// database's public schema, where the workflow claim statements read
// scanner_image_scan_results and the scale proof reads
// eshu_security.role_policy_state, both created by the public-only baseline.
func applyLiveProofSchema(ctx context.Context, database *sql.DB) error {
	return execBaselineDefinitionsForTest(ctx, database, true)
}

// rowsAffectedResult is the staged Exec result the replay-ack proofs use.
type rowsAffectedResult struct {
	rowsAffected int64
}

func (r rowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// fakeTransactionalDB is the staged transactional handle the reconcile
// proofs drive: one staged response queue plus a Beginner handing out
// staged transactions in order.
type fakeTransactionalDB struct {
	fake.ExecQueryer
	fake.Beginner
}

// fakeResultWithRowsAffected is a tiny sql.Result stand-in for tests that
// only need to control RowsAffected().
type fakeResultWithRowsAffected struct {
	rowsAffected int64
}

func (r fakeResultWithRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r fakeResultWithRowsAffected) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// fakeRowsAffected is the counting result the projection proofs stage.
type fakeRowsAffected struct {
	n int64
}

func (r fakeRowsAffected) LastInsertId() (int64, error) { return 0, nil }
func (r fakeRowsAffected) RowsAffected() (int64, error) { return r.n, nil }

// affectedResult is a sql.Result whose RowsAffected is configurable.
type affectedResult struct {
	affected int64
}

func (r affectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r affectedResult) RowsAffected() (int64, error) { return r.affected, nil }

const publicAdvisoryOwnedConfiguration = `{"scan_interval":"45m","targets":[{"source":"osv","scope_id":"vuln-intel://osv/npm","ecosystem":"npm","queries":[{"package":{"name":"lodash","ecosystem":"npm"},"version":"4.17.20"}]}],"public_advisory_targets":[{"scope_id":"vuln-intel://osv/npm","max_age_seconds":3600}]}`

// counterTotal sums every Int64 counter data point for the named metric.
func counterTotal(rm metricdata.ResourceMetrics, name string) int64 {
	var total int64
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
		}
	}
	return total
}

// readSourceClaimableSignals runs the grouped claimable-signal query on a
// read-only queryer, mirroring the status publication read the exec-mode
// proofs compare against.
func readSourceClaimableSignals(
	ctx context.Context,
	queryer db.Queryer,
	asOf time.Time,
	config workflow.SourceBackpressureConfig,
) ([]workflow.SourceQueueSignal, error) {
	rows, err := queryer.QueryContext(ctx, pgshared.SourceClaimableSignalQuery, pgshared.UnpreparedSignalArgs(
		asOf.UTC(), asOf.UTC().Add(-config.EngageAge), asOf.UTC().Add(-config.ReleaseAge))...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var signals []workflow.SourceQueueSignal
	for rows.Next() {
		var source string
		var ageSeconds float64
		var depth, pastEngage, pastRelease int64
		if err := rows.Scan(&source, &ageSeconds, &depth, &pastEngage, &pastRelease); err != nil {
			return nil, err
		}
		age := time.Duration(ageSeconds * float64(time.Second))
		if age < 0 {
			age = 0
		}
		signals = append(signals, workflow.SourceQueueSignal{
			SourceSystem:       source,
			OldestClaimableAge: age,
			ClaimableDepth:     depth,
			RowsPastEngageAge:  pastEngage,
			RowsPastReleaseAge: pastRelease,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return signals, nil
}

// tenantGrantMutation builds the fully-boundaried claim mutation the
// tenant-boundary proofs heartbeat with.
func tenantGrantMutation(now time.Time) workflow.ClaimMutation {
	return workflow.ClaimMutation{
		WorkItemID:         "work-item-tenant-grant",
		ClaimID:            "claim-tenant-grant",
		FencingToken:       11,
		OwnerID:            "collector-owner",
		ObservedAt:         now,
		LeaseDuration:      time.Minute,
		TenantID:           "tenant-a",
		WorkspaceID:        "workspace-a",
		SubjectClass:       "collector",
		PolicyRevisionHash: "policy-a",
	}
}

func projectionRow(t *testing.T, ctx context.Context, database *sql.DB, instanceID string) projectionState {
	t.Helper()
	var state projectionState
	if err := database.QueryRowContext(ctx, `SELECT extension_hosted, scan_interval_ns, projection_version, projection_current
FROM collector_instances WHERE instance_id = $1`, instanceID).Scan(&state.hosted, &state.intervalNS, &state.version, &state.current); err != nil {
		t.Fatalf("read projection of %s: %v", instanceID, err)
	}
	return state
}

// reducerClaimBenchmarkConn adapts one pooled connection to the executor
// surface the claim-shape proofs drive.
type reducerClaimBenchmarkConn struct {
	conn *sql.Conn
}

func (c reducerClaimBenchmarkConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c reducerClaimBenchmarkConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

var collectorInstanceProjectionRoleSeq atomic.Int64

// collectorInstanceProjectionReaderConn returns a pinned connection running as
// a fresh NOLOGIN role holding exactly the documented grant plus any extra
// statements (column grants on the failure tables for the list proof).
func collectorInstanceProjectionReaderConn(t *testing.T, ctx context.Context, database *sql.DB, extraGrants ...string) (*sql.Conn, string) {
	t.Helper()
	role := fmt.Sprintf("projection_reader_%d_%d", time.Now().UnixNano(), collectorInstanceProjectionRoleSeq.Add(1))
	statements := []string{
		`CREATE ROLE ` + role + ` NOLOGIN`,
		`GRANT USAGE ON SCHEMA public TO ` + role,
		`GRANT SELECT (` + collectorInstanceProjectionReaderColumns + `) ON collector_instances TO ` + role,
	}
	for _, grant := range extraGrants {
		statements = append(statements, strings.ReplaceAll(grant, "{role}", role))
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	t.Cleanup(func() {
		_, _ = database.ExecContext(context.Background(), `DROP OWNED BY `+role)
		_, _ = database.ExecContext(context.Background(), `DROP ROLE IF EXISTS `+role)
	})
	conn, err := database.Conn(ctx)
	if err != nil {
		t.Fatalf("pin a connection: %v", err)
	}
	t.Cleanup(func() {
		_, _ = conn.ExecContext(context.Background(), `RESET ROLE`)
		_ = conn.Close()
	})
	if _, err := conn.ExecContext(ctx, `SET ROLE `+role); err != nil {
		t.Fatalf("set role: %v", err)
	}
	return conn, role
}

func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

// projectedInstance is one row of the satellite read.
type projectedInstance struct {
	instanceID      string
	kind            string
	enabled         bool
	deactivated     bool
	extensionHosted bool
	scanInterval    time.Duration
}

// readProjectedInstances runs the satellite read on conn and fails the test on
// any row that is not current.
func readProjectedInstances(t *testing.T, ctx context.Context, conn *sql.Conn) []projectedInstance {
	t.Helper()
	rows, err := conn.QueryContext(ctx, `SELECT `+collectorInstanceProjectionReaderColumns+`
FROM collector_instances ORDER BY collector_kind, instance_id`)
	if err != nil {
		t.Fatalf("projected read: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []projectedInstance
	for rows.Next() {
		var row projectedInstance
		var deactivatedAt sql.NullTime
		var hosted sql.NullBool
		var intervalNS sql.NullInt64
		var current bool
		if err := rows.Scan(&row.instanceID, &row.kind, &row.enabled, &deactivatedAt, &hosted, &intervalNS, &current); err != nil {
			t.Fatalf("scan projected row: %v", err)
		}
		if !current || !hosted.Valid {
			t.Fatalf("row %s projection_current=%t extension_hosted=%+v, want every reconciled row current", row.instanceID, current, hosted)
		}
		row.deactivated, row.extensionHosted, row.scanInterval = deactivatedAt.Valid, hosted.Bool, time.Duration(intervalNS.Int64)
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("projected read: %v", err)
	}
	return got
}

// coreInstances is core's own answer, from listCoordinatorCollectorInstances.
func coreInstances(t *testing.T, ctx context.Context, database *sql.DB) []projectedInstance {
	t.Helper()
	rows, err := database.QueryContext(ctx, `SELECT instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns FROM collector_instances ORDER BY instance_id`)
	if err != nil {
		t.Fatalf("list collector instances: %v", err)
	}
	defer func() { _ = rows.Close() }()
	var got []projectedInstance
	for rows.Next() {
		var row projectedInstance
		var deactivated sql.NullTime
		var hosted sql.NullBool
		var interval sql.NullInt64
		if err := rows.Scan(&row.instanceID, &row.kind, &row.enabled, &deactivated, &hosted, &interval); err != nil {
			t.Fatalf("scan collector instance: %v", err)
		}
		row.deactivated = deactivated.Valid
		row.extensionHosted = hosted.Valid && hosted.Bool
		if interval.Valid {
			row.scanInterval = time.Duration(interval.Int64)
		}
		got = append(got, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("list collector instances rows: %v", err)
	}
	return got
}

const progLiveInstance = "osv-live-9776"

func progLiveWindowStart(bucket int64) int64 {
	return bucket * int64((30 * time.Minute).Seconds())
}

func (database sqlDB) Begin(ctx context.Context) (db.Transaction, error) {
	tx, err := database.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	return sqlTx{Tx: tx}, nil
}

// sqlTx adapts a *sql.Tx to db.Transaction for live proofs.
type sqlTx struct {
	Tx *sql.Tx
}

func (t sqlTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, query, args...)
}

func (t sqlTx) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return t.Tx.QueryContext(ctx, query, args...)
}

func (t sqlTx) Commit() error { return t.Tx.Commit() }

func (t sqlTx) Rollback() error { return t.Tx.Rollback() }

func progLiveAdvanceFor(slots []int, bucket int64) vulnconfig.OwnedTargetSlotAdvance {
	return vulnconfig.OwnedTargetSlotAdvance{
		CollectorKind:       scope.CollectorVulnerabilityIntelligence,
		CollectorInstanceID: progLiveInstance,
		DerivationKind:      vulnconfig.SlotDerivationKindVulnerability,
		WindowStartUnix:     progLiveWindowStart(bucket),
		PlannedAt:           time.Now(),
		Slots:               slots,
	}
}

// failCommitTx fails Commit to prove admission rollback.
type failCommitTx struct {
	db.Transaction
}

func (failCommitTx) Commit() error { return errors.New("commit failed") }

// openDisposablePublicBootstrapCloneDB clones a disposable database from
// the shared bootstrap template for the scale proofs.
func openDisposablePublicBootstrapCloneDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	flavour string,
	timeout time.Duration,
	apply func(context.Context, *sql.DB) error,
) (context.Context, *sql.DB) {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set the family disposable opt-in to 1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	template := postgresproof.OpenBootstrapTemplate(t, dsn, optIn, timeout, flavour, apply)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	t.Cleanup(cancel)
	db, cleanup, err := postgresproof.CloneBootstrapTemplate(ctx, dsn, optIn, template)
	if err != nil {
		t.Fatalf("clone bootstrap template database: %v", err)
	}
	t.Cleanup(cleanup)
	return ctx, db
}

// execBaselineForTest installs the baseline into the connection's current
// schema, which may be an isolated non-public schema, so it leaves out the
// public-only definitions: they create database-global authority objects that
// only a public-schema bootstrap may install. A proof that needs those objects
// runs in a disposable database and uses applyLiveProofSchema.
func execBaselineForTest(ctx context.Context, exec db.Executor) error {
	return execBaselineDefinitionsForTest(ctx, exec, false)
}

// execBaselineDefinitionsForTest replays every shipped bootstrap definition
// one at a time, so a sole CREATE INDEX CONCURRENTLY definition does not run
// inside a multi-statement transaction block. It includes the public-only
// definitions only when includePublicOnly is set.
func execBaselineDefinitionsForTest(ctx context.Context, exec db.Executor, includePublicOnly bool) error {
	if _, err := exec.ExecContext(ctx, `DO $$ BEGIN IF current_schema() IS NOT NULL AND current_schema() <> 'public' THEN EXECUTE 'SET search_path TO ' || quote_ident(current_schema()) || ', public'; END IF; END $$;`); err != nil {
		return fmt.Errorf("widen search_path: %w", err)
	}
	if _, err := exec.ExecContext(ctx, "SELECT pg_advisory_xact_lock(7260006809); CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;"); err != nil {
		return fmt.Errorf("install pg_trgm: %w", err)
	}
	for _, def := range migrations.BootstrapDefinitions() {
		if def.PublicOnly && !includePublicOnly {
			continue
		}
		if _, err := exec.ExecContext(ctx, def.SQL); err != nil {
			return fmt.Errorf("apply %s: %w", def.Path, err)
		}
	}
	return nil
}

func containsSQLForTest(s, substr string) bool {
	normalize := func(x string) string {
		return strings.Join(strings.Fields(strings.ToLower(x)), " ")
	}
	return strings.Contains(normalize(s), normalize(substr))
}

func createReducerClaimBenchmarkSchema(ctx context.Context, database db.Executor, schemaName string) error {
	if _, err := database.ExecContext(ctx, "CREATE SCHEMA "+schemaName); err != nil {
		return fmt.Errorf("create schema: %w", err)
	}
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schemaName+", public"); err != nil {
		return fmt.Errorf("set search_path: %w", err)
	}
	return execBaselineForTest(ctx, database)
}

// seedReducerQueue10862Replay plants the #10862 waiting mix on a disposable
// Postgres behind the benchmark schema. createdAt spread reproduces the
// measured queue age (oldest ~30d) deterministically: row i of n lands at
// oldest + i*span/n, so the replay carries both the old tail and fresh rows.
func seedReducerQueue10862Replay(t *testing.T, ctx context.Context, database db.Executor, schema string, now time.Time) int {
	t.Helper()
	rows := replay10862Mix()
	const scopeCount = 600
	oldest := time.Date(2026, time.October, 19, 5, 21, 48, 0, time.UTC)
	if _, err := database.ExecContext(ctx, "SET search_path TO "+schema+", public"); err != nil {
		t.Fatalf("set replay search_path: %v", err)
	}
	scopeValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		scopeValue = append(scopeValue, fmt.Sprintf(
			"('scope-replay-%d','repository','git','replay-repo-%d',NULL,'git','replay-repo-%d','active','generation-replay-%d','{}'::jsonb,'%s','%s')",
			i, i, i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO ingestion_scopes (
scope_id, scope_kind, source_system, source_key, parent_scope_id,
collector_kind, partition_key, status, active_generation_id, payload,
observed_at, ingested_at) VALUES `+strings.Join(scopeValue, ",")); err != nil {
		t.Fatalf("insert replay scopes: %v", err)
	}
	genValue := make([]string, 0, scopeCount)
	for i := 1; i <= scopeCount; i++ {
		genValue = append(genValue, fmt.Sprintf(
			"('generation-replay-%d','scope-replay-%d','snapshot','replay','%s','%s','active','%s',NULL,'{}'::jsonb)",
			i, i,
			oldest.Format(time.RFC3339), oldest.Format(time.RFC3339), oldest.Format(time.RFC3339)))
	}
	if _, err := database.ExecContext(ctx, `INSERT INTO scope_generations (
generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
ingested_at, status, activated_at, superseded_at, payload) VALUES `+strings.Join(genValue, ",")); err != nil {
		t.Fatalf("insert replay generations: %v", err)
	}
	span := now.Sub(oldest)
	n := len(rows)
	for start := 0; start < n; start += 500 {
		end := start + 500
		if end > n {
			end = n
		}
		values := make([]string, 0, end-start)
		for i := start; i < end; i++ {
			row := rows[i]
			created := oldest.Add(time.Duration(float64(i) / float64(n) * float64(span)))
			scopeOrdinal := (i % scopeCount) + 1
			visible := "NULL"
			nextAttempt := "NULL"
			failureClass := "NULL"
			if row.status == "retrying" {
				visible = "'" + created.Format(time.RFC3339) + "'"
				nextAttempt = "'" + created.Format(time.RFC3339) + "'"
				failureClass = "'reducer_retryable'"
			}
			ts := created.Format(time.RFC3339)
			values = append(values, fmt.Sprintf(
				"('replay-work-%d','scope-replay-%d','generation-replay-%d','reducer','%s','scope',NULL,'%s',%d,NULL,NULL,%s,NULL,%s,%s,NULL,NULL,"+
					"jsonb_build_object('entity_key','replay-entity','reason','10862-replay','fact_id','replay-fact-%d','source_system','replay'),'%s','%s')",
				i, scopeOrdinal, scopeOrdinal, string(row.domain), row.status, row.attempts,
				visible, nextAttempt, failureClass, i, ts, ts))

		}
		if _, err := database.ExecContext(ctx, `INSERT INTO fact_work_items (
work_item_id, scope_id, generation_id, stage, domain, conflict_domain,
conflict_key, status, attempt_count, lease_owner, claim_until, visible_at,
last_attempt_at, next_attempt_at, failure_class, failure_message,
failure_details, payload, created_at, updated_at) VALUES `+strings.Join(values, ",")); err != nil {
			t.Fatalf("insert replay work items [%d:%d]: %v", start, end, err)
		}
	}
	return n
}

var sourceClaimableSignalQuery = pgshared.SourceClaimableSignalQuery

var boundedSourceSignalQuery = pgshared.BoundedSourceSignalQuery

var reducerClaimReadinessRequirementsCTE = pgshared.ReducerClaimReadinessRequirementsCTE

func reducerClaimBenchmarkDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_CLAIM_BENCH_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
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

func percentileSorted(samples []float64, p float64) float64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	idx := int(p * float64(len(sorted)-1))
	return sorted[idx]
}

// TestReducerQueue10862ReplayShapeAndDrain replays the #10862 QA waiting
// mix on a disposable Postgres and drains it through the shipped single
// Claim/Ack path. It asserts the replay reproduces the baseline shape
// (counts exact, age tail present, burst present) and that hand-out cost
// stays flat as the queue drains: second-half claim p95 within 1.10x of
// first-half p95, the same budget the claim-latency gate sets for
// same-shape comparisons.
//
// Operator-gated like BenchmarkReducerQueueClaimDeepQueue: it needs
// ESHU_REDUCER_CLAIM_BENCH_DSN (or ESHU_POSTGRES_DSN) and never touches QA.
// Batch-claim coverage stays NOT_CHECKED. The drain loop exercises the
// single-claim SQL only: it orders by (updated_at, work_item_id), while
// the production batch path orders by domain priority, in-flight counts,
// and fairness rank before that pair. The two rankings are NOT
// equivalent, so this replay proves hand-out cost stays flat for the
// single-claim path on the baseline shape — it does not prove anything
// about batch hand-out cost or order.

// activeFactWorkItemsPerRowCTE mirrors the reducer generation filter CTE
// the takeability reference queries compose.
const activeFactWorkItemsPerRowCTE = `
active_fact_work_items AS (
  SELECT work.*
  FROM fact_work_items AS work
  JOIN ingestion_scopes AS scope
    ON scope.scope_id = work.scope_id
  JOIN scope_generations AS stale_generation
    ON stale_generation.scope_id = work.scope_id
   AND stale_generation.generation_id = work.generation_id
  LEFT JOIN scope_generations AS active_generation
    ON scope.active_generation_id = active_generation.generation_id
   AND active_generation.scope_id = work.scope_id
  WHERE NOT (
    work.stage = 'reducer'
    AND work.status IN ('pending', 'retrying', 'failed', 'dead_letter')
    AND (
      (
        active_generation.generation_id IS NOT NULL
        AND work.generation_id <> scope.active_generation_id
        AND (
          stale_generation.ingested_at < active_generation.ingested_at
          OR (
            stale_generation.ingested_at = active_generation.ingested_at
            AND stale_generation.generation_id < active_generation.generation_id
          )
        )
      )
      OR (
        scope.active_generation_id IS NULL
        AND stale_generation.status = 'superseded'
      )
    )
  )
)
`

func reducerNonCountingFailureClassPredicateSQL(alias string) string {
	return "(" + alias + ".failure_class = 'readiness_not_yet_published')"
}

type replay10862Row struct {
	domain   reducercontract.Domain
	status   string
	attempts int
}

func replay10862Mix() []replay10862Row {
	mix := []struct {
		domain   reducercontract.Domain
		pending  int
		retrying int
	}{
		{reducercontract.DomainSupplyChainImpact, 5845, 46},
		{reducercontract.DomainAdvisoryGroupProjection, 725, 982},
		{reducercontract.DomainWorkloadMaterialization, 248, 54},
		{reducercontract.DomainDeploymentMapping, 216, 0},
		{reducercontract.DomainDeployableUnitCorrelation, 1, 156},
		{reducercontract.DomainContainerImageIdentity, 150, 0},
		{reducercontract.DomainPlatformInfraMaterialization, 125, 0},
		{reducercontract.DomainEshuSearchDocument, 81, 0},
		{reducercontract.DomainCodeImportRepoEdge, 51, 0},
		{reducercontract.DomainAWSCloudRuntimeDrift, 9, 0},
		{reducercontract.DomainRationaleMaterialization, 6, 0},
		{reducercontract.DomainRuntimeDeclarationProjection, 6, 0},
		{reducercontract.DomainSubmodulePin, 6, 0},
		{reducercontract.DomainCodeownersOwnership, 5, 0},
		{reducercontract.DomainSecurityAlertReconciliation, 1, 0},
	}
	var rows []replay10862Row
	for _, m := range mix {
		for i := 0; i < m.pending; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "pending"})
		}
		for i := 0; i < m.retrying; i++ {
			rows = append(rows, replay10862Row{domain: m.domain, status: "retrying", attempts: 1})
		}
	}
	return rows
}

// TestReplay10862MixShape is the hermetic guard for the baseline shape
// pins: it runs without a database so static CI legs fail if the seed mix
// drifts from the measured counts the evidence note records.

const collectorInstanceProjectionLiveSkip = "set ESHU_POSTGRES_DSN to run the collector-instance projection live proofs"

const collectorInstanceProjectionReaderColumns = "instance_id, collector_kind, enabled, deactivated_at, extension_hosted, scan_interval_ns, projection_current"

// projectionState is one row's stored projection, read as the owner.
type projectionState struct {
	hosted     sql.NullBool
	intervalNS sql.NullInt64
	version    sql.NullInt64
	current    bool
}
