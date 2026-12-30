// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	gpphase "github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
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

// auditWakeCensus checks every wake site across all wake kinds against
// registry and returns the violations, sorted.
func auditWakeCensus(files map[string]*ast.File, registry map[string]wakeCensusEntry) []string {
	var violations []string
	seen := map[string]bool{}
	for _, site := range collectWakeCensusSites(files) {
		seen[site.key] = true
		entry, ok := registry[site.key]
		switch {
		case !ok:
			violations = append(violations, site.key+": unregistered "+site.callee+" wake site (db "+site.dbArg+
				"): register it with a post-commit re-wake or a written reason (#11228/#11250)")
		case entry.class == wakeCensusForwarder:
			if !wakeCensusParams(site.function)[site.dbArg] || !waitingWakeHelpers[site.function.Name.Name] {
				violations = append(violations, site.key+": registered forwarder but "+site.dbArg+" is not its own database parameter of a wake helper")
			}
		case entry.class == wakeCensusPostCommitHelper:
			if strings.TrimSpace(entry.reason) == "" {
				violations = append(violations, site.key+": post_commit_helper site without a written reason")
			}
			callers, bad := postCommitHelperCallersSafe(files, site.function.Name.Name)
			if callers == 0 {
				violations = append(violations, site.key+": post_commit_helper has no callers in package")
			}
			for _, caller := range bad {
				violations = append(violations, site.key+": post_commit_helper called before Commit by "+caller)
			}
		case entry.class == wakeCensusCallerOwnedTx:
			if strings.TrimSpace(entry.reason) == "" {
				violations = append(violations, site.key+": caller_owned_tx site without a written reason")
			}
		case site.inTx && entry.class != wakeCensusInTxRewoken:
			violations = append(violations, site.key+": "+site.callee+" wakes on open transaction "+site.dbArg+
				" but is registered "+string(entry.class)+": it needs a post-commit re-wake (#11228/#11250)")
		case entry.class == wakeCensusInTxRewoken && !site.inTx:
			violations = append(violations, site.key+": registered in_tx_rewoken but "+site.dbArg+
				" is not an open transaction: reclassify the site")
		case entry.class == wakeCensusInTxRewoken && !callsAfterCommit(site.function, entry.rewake):
			violations = append(violations, site.key+": in-tx wake without a call to "+entry.rewake+" after Commit")
		case entry.class == wakeCensusPostCommit && !wakeFollowsAnyCommit(site):
			violations = append(violations, site.key+": registered post_commit but the function opens a transaction "+
				"and does not commit it before this wake, or commits after it")
		case entry.class != wakeCensusInTxRewoken && strings.TrimSpace(entry.reason) == "":
			violations = append(violations, site.key+": "+string(entry.class)+" site without a written reason")
		}
	}
	for key := range registry {
		if !seen[key] {
			violations = append(violations, key+": stale census entry, no wake site found")
		}
	}
	sort.Strings(violations)
	return violations
}

// backendPID reads the Postgres backend pid serving conn. Because the fixture
// connections cap MaxOpenConns at 1, this pid is stable for every subsequent
// statement on conn, including the one the waiter parks on.
func backendPID(t *testing.T, ctx context.Context, conn *sql.DB) int {
	t.Helper()
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("read backend pid: %v", err)
	}
	return pid
}

// callsAfterCommit reports whether fn calls target after a Commit call or
// Commit method-value invocation.
func callsAfterCommit(fn *ast.FuncDecl, target string) bool {
	var commitPos token.Pos
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if pos, ok := isCommitRef(n); ok {
			if commitPos == token.NoPos {
				commitPos = pos
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if wakeCensusCallee(call) == target && commitPos != token.NoPos && call.Pos() > commitPos {
			found = true
		}
		return true
	})
	return found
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

// fallbackResolvedMetric is the #11228 counter of waits a fallback (the
// audit or the backstop) resolved instead of a wake.
const fallbackResolvedMetric = "eshu_dp_reducer_waiting_fallback_resolved_total"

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

func keyBoundedCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	out := map[string]int64{}
	for _, scope := range rm.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "eshu_dp_reducer_waiting_key_bounded_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("key bounded metric data is %T, want Sum[int64]", metric.Data)
			}
			for _, point := range sum.DataPoints {
				reason, _ := point.Attributes.Value("reason")
				out[reason.AsString()] += point.Value
			}
		}
	}
	return out
}

func mustExecGateArgs(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("seed gate-precompute fixture: %v\nquery:\n%s\nargs: %#v", err, query, args)
	}
}

// narrowCapCause is a retryable workload resolution deferral that carries the
// verdict-time sets, as the real error does.
type narrowCapCause struct {
	repos    []string
	blocking []string
}

func (e narrowCapCause) Error() string { return "narrow cap cause" }

func (e narrowCapCause) Retryable() bool { return true }

func (e narrowCapCause) FailureClass() string {
	return "workload_materialization_resolution_not_ready"
}

func (e narrowCapCause) CorpusWaitRepoIDs() []string { return e.repos }

func (e narrowCapCause) CorpusWaitBlockingScopeIDs() []string { return e.blocking }

// openCrossScopeReadinessProofDB builds the fairness schema and then applies
// the two later fact_work_items migrations this proof needs.
//
// Retry and acknowledgement both write columns the base fairness fixture does
// not create: cross_scope_replay_required (migration 093, the completion
// fanout's replay flag) and provenance_edge_identity_upgrade_required
// (migration 096). Without them Fail and Ack fail with "column ... does not
// exist" -- which is a fixture gap, not a product defect, and exactly the kind
// of thing only a real-Postgres run surfaces.
func openCrossScopeReadinessProofDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return db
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

func planCTESection(t *testing.T, plan []string, name string) []string {
	t.Helper()
	start := -1
	for i, line := range plan {
		if strings.TrimSpace(line) == "CTE "+name {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("explain plan has no CTE %q section:\n%s", name, strings.Join(plan, "\n"))
	}
	end := len(plan)
	for i := start + 1; i < len(plan); i++ {
		trimmed := strings.TrimSpace(plan[i])
		if strings.HasPrefix(trimmed, "CTE ") && !strings.HasPrefix(trimmed, "CTE Scan") {
			end = i
			break
		}
	}
	return plan[start:end]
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

// readinessMissError stands in for any of the reducer's in-handler
// readiness-gate errors: retryable, self-classifying, and carrying the class
// under test. Every one of them has this exact shape (a Retryable() returning
// true plus a FailureClass() returning the class), which is what the go/ast
// guard in reducer_queue_readiness_enrollment_test.go keys on.
type readinessMissError struct{ class string }

func (e readinessMissError) Error() string        { return e.class }
func (readinessMissError) Retryable() bool        { return true }
func (e readinessMissError) FailureClass() string { return e.class }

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

// requeuePoints returns the requeue counter's data points keyed by reason.
func requeuePoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != requeueMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", requeueMetric, m.Data)
			}
			for _, p := range sum.DataPoints {
				for _, attr := range p.Attributes.ToSlice() {
					if string(attr.Key) == telemetry.MetricDimensionReason {
						points[attr.Value.AsString()] += p.Value
					}
				}
			}
		}
	}
	return points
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

func requireRequeuePoints(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s points = %v, want %v", requeueMetric, got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s points = %v, want %v", requeueMetric, got, want)
		}
	}
}

// retryableReducerTestError is a retryable reducer failure used to prove
// the queue retries within the attempt budget and dead-letters past it.
type retryableReducerTestError struct {
	message string
}

func (e retryableReducerTestError) Error() string {
	return e.message
}

func (e retryableReducerTestError) Retryable() bool {
	return true
}

type rowsAffectedResult struct {
	rowsAffected int64
}

func (r rowsAffectedResult) LastInsertId() (int64, error) { return 0, nil }
func (r rowsAffectedResult) RowsAffected() (int64, error) { return r.rowsAffected, nil }

// runtimeFenceGraph models the canonical graph: the repository's two
// WorkloadInstance rows exist only once the producer committed them.
type runtimeFenceGraph struct {
	committed atomic.Bool
	reads     atomic.Int64
}

func (g *runtimeFenceGraph) GetRuntimeInstancesForRepos(
	_ context.Context,
	repoIDs []string,
) (map[string][]servicecatalog.ServiceRuntimeInstance, error) {
	g.reads.Add(1)
	if !g.committed.Load() {
		return map[string][]servicecatalog.ServiceRuntimeInstance{}, nil
	}
	out := map[string][]servicecatalog.ServiceRuntimeInstance{}
	for _, repoID := range repoIDs {
		if repoID == runtimeFenceRepoID {
			out[repoID] = []servicecatalog.ServiceRuntimeInstance{
				{PlatformKind: "kubernetes", Environment: "prod", WorkloadRef: "workload-instance:checkout:prod"},
				{PlatformKind: "kubernetes", Environment: "stage", WorkloadRef: "workload-instance:checkout:stage"},
			}
		}
	}
	return out, nil
}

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

func seedGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string, now time.Time) {
	t.Helper()
	mustExecGateArgs(t, ctx, db, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status,
    active_generation_id, payload
) VALUES ($1, 'cloud', 'aws', $1, NULL, 'aws', $1, $2, $2, 'active', $3, '{}'::jsonb)`,
		scopeID, now, generationID)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'fair', $3, $3, 'active', $3, NULL, '{}'::jsonb)`,
		generationID, scopeID, now)
}

func seedReducerAckReclaimGeneration(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, is_delta,
    observed_at, ingested_at, status
) VALUES (
    $2, $1, 'synthetic', FALSE,
    clock_timestamp(), clock_timestamp(), 'active'
)
ON CONFLICT DO NOTHING
`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK reclaim generation: %v", err)
	}
}

func seedReducerAckReclaimScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (
    scope_id, scope_kind, source_system, source_key, collector_kind,
    partition_key, observed_at, ingested_at, status
) VALUES (
    $1, 'repository', 'git', $1, 'reducer', $1,
    clock_timestamp(), clock_timestamp(), 'active'
)
`, scopeID); err != nil {
		t.Fatalf("seed ACK reclaim scope: %v", err)
	}
}

func seedReducerAckReclaimWorkItem(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	scopeID string,
	generationID string,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain,
    conflict_domain, conflict_key, status, attempt_count,
    payload, created_at, updated_at
) VALUES (
    $1, $2, $3, 'reducer', 'gcp_resource_materialization',
    'intent', $1, 'pending', 0,
    jsonb_build_object(
        'entity_key', $1::text,
        'reason', 'issue 6162 ack reclaim lease-safety proof',
        'fact_id', $1::text,
        'source_system', 'git'
    ),
    clock_timestamp(), clock_timestamp()
)
`, workItemID, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK reclaim work item: %v", err)
	}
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

// seedStaleGateScope plants one scope whose active generation is
// gen-active (ingested at now) with an older superseded generation
// gen-old (ingested a day earlier), for the #10863 gate proofs.
func seedStaleGateScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID string, now time.Time) {
	t.Helper()
	seedGateScope(t, ctx, db, scopeID, "gen-active-"+scopeID, now)
	mustExecGateArgs(t, ctx, db, `
INSERT INTO scope_generations (
    generation_id, scope_id, trigger_kind, freshness_hint, observed_at,
    ingested_at, status, activated_at, superseded_at, payload
) VALUES ($1, $2, 'snapshot', 'fair', $3, $3, 'superseded', $3, $4, '{}'::jsonb)`,
		"gen-old-"+scopeID, scopeID, now.Add(-24*time.Hour), now)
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

func waitForReducerRowLockWaiter(t *testing.T, ctx context.Context, db *sql.DB, pid, blockerPID int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := db.QueryRowContext(ctx, `SELECT $2::int = ANY(pg_blocking_pids($1))`, pid, blockerPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("backend %d never reached held first row", pid)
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

// wakeCensusEntry registers one call site, keyed "file:function".
type wakeCensusEntry struct {
	class wakeCensusClass
	// rewake names the post-commit re-wake an in_tx_rewoken site must call
	// after its Commit.
	rewake string
	// reason is the written reason the window cannot occur.
	reason string
}

// wakeCensusParseSources parses the non-test Go files in each dir. Files in "."
// are keyed by basename; files in subdirectories are keyed by their slash path
// relative to "." (for example "queue/projector/ack.go").
func wakeCensusParseSources(t *testing.T, dirs ...string) map[string]*ast.File {
	t.Helper()
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for _, dir := range dirs {
		paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			file, err := parser.ParseFile(fset, path, src, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			files[filepath.ToSlash(filepath.Clean(path))] = file
		}
	}
	return files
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

// collectWakeCensusSites returns every wake helper call across all wake kinds
// in files.
func collectWakeCensusSites(files map[string]*ast.File) []wakeCensusSite {
	var sites []wakeCensusSite
	for name, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			txNames := wakeCensusTxIdents(fn)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				callee := wakeCensusCallee(call)
				if !waitingWakeHelpers[callee] || len(call.Args) < 2 {
					return true
				}
				dbArg := wakeCensusExprText(call.Args[1])
				sites = append(sites, wakeCensusSite{
					key: name + ":" + fn.Name.Name, callee: callee, dbArg: dbArg,
					inTx: txNames[dbArg], callPos: call.Pos(), function: fn,
				})
				return true
			})
		}
	}
	return sites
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

// isCommitRef reports whether n is either a Commit() call or a Commit method
// value (such as s.timePhase(..., tx.Commit)).
func isCommitRef(n ast.Node) (token.Pos, bool) {
	switch v := n.(type) {
	case *ast.CallExpr:
		if wakeCensusCallee(v) == "Commit" {
			return v.Pos(), true
		}
	case *ast.SelectorExpr:
		if v.Sel.Name == "Commit" {
			return v.Pos(), true
		}
	}
	return token.NoPos, false
}

// postCommitHelperCallersSafe reports whether every caller of helperName in
// files calls it after a Commit (and at least one caller exists).
func postCommitHelperCallersSafe(files map[string]*ast.File, helperName string) (int, []string) {
	callers := 0
	var bad []string
	for fileName, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || fn.Name.Name == helperName {
				continue
			}
			called := false
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && wakeCensusCallee(call) == helperName {
					called = true
				}
				return true
			})
			if !called {
				continue
			}
			callers++
			if !callsAfterCommit(fn, helperName) {
				bad = append(bad, fileName+":"+fn.Name.Name)
			}
		}
	}
	sort.Strings(bad)
	return callers, bad
}

// requeueMetric is the per-reason reducer requeue counter (#11615).
const requeueMetric = "eshu_dp_reducer_requeue_total"

// waitingWakeHelpers are EVERY function or method that issues or forwards a
// reducer_waiting_items wake across ALL seven reducerqueue.WaitingWakeKind values (#11228,
// #11250). Every helper carries its database/transaction argument at Args[1].
var waitingWakeHelpers = map[string]bool{
	"WakeWaitingByKey":                            true,
	"WakeGenerationActiveWaits":                   true,
	"WakeGenerationActiveWaitsBestEffort":         true,
	"WakeTerminalGenerationActiveWaits":           true,
	"WakeTerminalGenerationActiveWaitsBestEffort": true,
	"WakeAckActivationWaits":                      true,
	"WakeProducerTerminalAfterAck":                true,
	"wakeProducerTerminalAfterAckWithPlan":        true,
	"wakeProducerTerminalCrossScope":              true,
	"WakeNarrowedCorpusWaitsForScope":             true,
	"WakeWinnersWatermark":                        true,
	"wakeWinnersWaits":                            true,
	"WakeExactPhaseWaits":                         true,
	"lockAndWake":                                 true,
}

// wakeCensusCallee returns the called function or method name.
func wakeCensusCallee(call *ast.CallExpr) string {
	switch fn := call.Fun.(type) {
	case *ast.Ident:
		return fn.Name
	case *ast.SelectorExpr:
		return fn.Sel.Name
	}
	return ""
}

// wakeCensusClass is how one waiting wake call site avoids the #11228/#11250
// window: a wake inside an open provider transaction cannot see a wait row
// that commits inside that window, so it needs a post-commit re-wake or a
// verified structural guarantee that the window cannot occur.
type wakeCensusClass string

const (
	// wakeCensusForwarder passes its own database or transaction parameter to
	// another wake helper; because the forwarder itself is in
	// waitingWakeHelpers, every caller of it is censused instead.
	wakeCensusForwarder wakeCensusClass = "forwarder"
	// wakeCensusInTxRewoken wakes on an open transaction and re-runs the
	// same wake after the commit through the named re-wake function.
	wakeCensusInTxRewoken wakeCensusClass = "in_tx_rewoken"
	// wakeCensusPostCommit wakes on the pool after the provider's own
	// statement committed (autocommit) or inside a post-commit re-wake helper,
	// so the provider write is visible to every park re-check that starts
	// after it.
	wakeCensusPostCommit wakeCensusClass = "post_commit"
	// wakeCensusPostCommitHelper opens its own short transaction solely to
	// run a waiting wake (for example to pin SET LOCAL lock_timeout) AFTER its
	// caller's provider transaction already committed. Every caller in the
	// package must invoke it after Commit.
	wakeCensusPostCommitHelper wakeCensusClass = "post_commit_helper"
	// wakeCensusCallerOwnedTx wakes on a store handle that may be either a
	// pool (autocommit) or a caller-owned transaction (audited by
	// TestWaitingWakeCallerOwnedTxPhaseStoreAudit).
	wakeCensusCallerOwnedTx wakeCensusClass = "caller_owned_tx"
	// wakeCensusParker is a parker waking its own key after its re-check
	// saw the provider: not a provider site.
	wakeCensusParker wakeCensusClass = "parker"
	// wakeCensusAudit is the slow audit, a fallback that reads committed
	// state on the pool.
	wakeCensusAudit wakeCensusClass = "audit"
)

// wakeCensusParams returns fn's parameter names.
func wakeCensusParams(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	for _, field := range fn.Type.Params.List {
		for _, n := range field.Names {
			names[n.Name] = true
		}
	}
	return names
}

// wakeFollowsAnyCommit reports whether a pool wake is ordered after its
// function's own transaction: a function that begins a transaction must
// commit it before the wake, and no Commit may follow the wake.
func wakeFollowsAnyCommit(site wakeCensusSite) bool {
	begins := false
	var firstCommit, lastCommit token.Pos
	ast.Inspect(site.function.Body, func(n ast.Node) bool {
		if pos, ok := isCommitRef(n); ok {
			if firstCommit == token.NoPos {
				firstCommit = pos
			}
			if pos > lastCommit {
				lastCommit = pos
			}
			return true
		}
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		if strings.Contains(wakeCensusCallee(call), "Begin") {
			begins = true
		}
		return true
	})
	if lastCommit > site.callPos {
		return false
	}
	return !begins || (firstCommit != token.NoPos && firstCommit < site.callPos)
}

// wakeCensusExprText renders a short expression (identifier, selector, star).
func wakeCensusExprText(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return wakeCensusExprText(v.X) + "." + v.Sel.Name
	case *ast.StarExpr:
		return "*" + wakeCensusExprText(v.X)
	}
	return ""
}

// wakeCensusSite is one call of a wake helper found in the source.
type wakeCensusSite struct {
	key      string // file:function
	callee   string
	dbArg    string
	inTx     bool
	callPos  token.Pos
	function *ast.FuncDecl
}

// wakeCensusTxIdents names the identifiers in fn bound to an open
// transaction: assigned from a Begin call, or a parameter typed as a
// transaction.
func wakeCensusTxIdents(fn *ast.FuncDecl) map[string]bool {
	names := map[string]bool{}
	for _, field := range fn.Type.Params.List {
		if t := wakeCensusExprText(field.Type); strings.Contains(t, "Transaction") || strings.HasSuffix(t, "sql.Tx") {
			for _, n := range field.Names {
				names[n.Name] = true
			}
		}
	}
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok || len(assign.Rhs) != 1 {
			return true
		}
		call, ok := assign.Rhs[0].(*ast.CallExpr)
		if !ok || !strings.Contains(wakeCensusCallee(call), "Begin") {
			return true
		}
		if id, ok := assign.Lhs[0].(*ast.Ident); ok {
			names[id.Name] = true
		}
		return true
	})
	return names
}

const (
	boundedShutdownTestBoundedClass  = "reducer_handler_abandoned_at_shutdown_bounded"
	boundedShutdownTestOriginalClass = "reducer_handler_abandoned_at_shutdown"
	runtimeFenceRepoID               = "repo-checkout"
	runtimeFenceRepoScope            = "git-repository-scope:repo-checkout"
	runtimeFenceRepoGen              = "gen-checkout-7816"
	runtimeFenceCatalogScope         = "git-repository-scope:repo-catalog-7816"
	runtimeFenceCatalogGen           = "gen-catalog-7816"
	runtimeFenceProducerItem         = "wm-checkout-7816"
	runtimeFenceCatalogItem          = "catalog-7816"
)

// openReducerAckReclaimProofDB opens the ACK-reclaim proof's disposable
// schema for reducer_queue_reenqueue_live_test.go, restored to its legacy
// root path by Wave 1A-L3 (#13538); the queue/reducer copy serves the
// batch ACK-reclaim proof that moved with the lane.
func openReducerAckReclaimProofDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx, db := postgresproof.OpenDisposableDatabase(t,
		strings.TrimSpace(os.Getenv("ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN")),
		os.Getenv("ESHU_REDUCER_ACK_RECLAIM_PROOF_DISPOSABLE"),
		90*time.Second)
	if err := applyQueueTestBootstrap(ctx, SQLDB{DB: db}); err != nil {
		t.Fatalf("apply ACK reclaim schema: %v", err)
	}
	return db
}

// parsePositiveInt parses a benchmark shape field as a positive integer.
// It lived in reducer_queue_claim_readiness_bench_test.go before Wave
// 1A-L3 (#13538) moved that file into queue/reducer; root benchmark tests
// (status_active_generation_index_bench_test.go) still call it here.
func parsePositiveInt(raw string) (int, bool) {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	return value, err == nil && value > 0
}
