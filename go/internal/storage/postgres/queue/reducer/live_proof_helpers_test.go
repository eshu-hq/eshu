// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer_test

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	contentstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/content"

	servicecatalog "github.com/eshu-hq/eshu/go/internal/reducer/catalog/service"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fixtures"
	semanticstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/semantic"
	"github.com/jackc/pgx/v5"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/backfill"

	reducercontract "github.com/eshu-hq/eshu/go/internal/contract/domain"
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	"github.com/eshu-hq/eshu/go/internal/projector"
	projectorruntime "github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/internal/pgshared"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/migrations"
	queuestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue"
	projectorqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/projector"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	retirementstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/retirement/store"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/testutil/postgresproof"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const acceptanceMonotonicRequiredEnv = "ESHU_REQUIRE_ACCEPTANCE_MONOTONIC_PROOF"

func activatePendingGen(t *testing.T, ctx context.Context, db *sql.DB, scopeID, generationID string, clock *time.Time) {
	t.Helper()
	if err := activatePendingGenErr(ctx, db, scopeID, generationID, clock); err != nil {
		t.Fatal(err)
	}
}

func activatePendingGenErr(ctx context.Context, db *sql.DB, scopeID, generationID string, clock *time.Time) error {
	seedProjectorRunningErr(ctx, db, scopeID, generationID, "waiting-proof-projector")
	queue := projectorqueue.NewProjectorQueue(postgres.SQLDB{DB: db}, "waiting-proof-projector", 10*time.Minute)
	if clock != nil {
		at := *clock
		queue.Now = func() time.Time { return at }
	}
	work := projector.ScopeGenerationWork{
		Scope:        scope.IngestionScope{ScopeID: scopeID},
		Generation:   scope.ScopeGeneration{GenerationID: generationID},
		WorkItemID:   projectorqueue.ProjectorWorkItemID(scopeID, generationID),
		AttemptCount: 1,
	}
	if err := queue.Ack(ctx, work, projectorruntime.Result{}); err != nil {
		return fmt.Errorf("projector ack %s/%s: %w", scopeID, generationID, err)
	}
	return nil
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

func assertCrossScopeConsumerState(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	wantStatus string,
	wantReplay bool,
) {
	t.Helper()
	var status string
	var replay bool
	if err := db.QueryRowContext(ctx, `
SELECT status, cross_scope_replay_required
FROM fact_work_items
WHERE work_item_id = $1
`, workItemID).Scan(&status, &replay); err != nil {
		t.Fatalf("read completion consumer %s: %v", workItemID, err)
	}
	if status != wantStatus || replay != wantReplay {
		t.Fatalf("completion consumer %s = status:%s replay:%t, want %s/%t", workItemID, status, replay, wantStatus, wantReplay)
	}
}

func backendPID(t *testing.T, ctx context.Context, conn *sql.DB) int {
	t.Helper()
	var pid int
	if err := conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatalf("read backend pid: %v", err)
	}
	return pid
}

func baselineIndexDefinitionForTest(t *testing.T, indexName string) postgres.Definition {
	t.Helper()
	for _, def := range postgres.BootstrapDefinitions() {
		if !strings.HasSuffix(def.Path, "001_baseline.sql") {
			continue
		}
		for _, head := range []string{
			"CREATE INDEX IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX IF NOT EXISTS " + indexName,
			"CREATE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
			"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS " + indexName,
		} {
			start := strings.Index(def.SQL, head)
			if start < 0 {
				continue
			}
			end := strings.Index(def.SQL[start:], ";\n")
			if end < 0 {
				t.Fatalf("baseline index statement for %s is unterminated", indexName)
			}
			stmt := def.SQL[start : start+end+1]
			// pg_dump emits plain CREATE INDEX; the retired migration
			// definitions built concurrently, and the tracked applier's
			// invalid-index cleanup keys on the CONCURRENTLY form.
			stmt = strings.Replace(stmt, "CREATE UNIQUE INDEX IF NOT EXISTS",
				"CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			stmt = strings.Replace(stmt, "CREATE INDEX IF NOT EXISTS",
				"CREATE INDEX CONCURRENTLY IF NOT EXISTS", 1)
			return postgres.Definition{
				Name: indexName,
				Path: "test/" + indexName + ".sql",
				SQL:  stmt + "\n",
			}
		}
	}
	t.Fatalf("001 baseline has no CREATE INDEX for %s", indexName)
	return postgres.Definition{}
}

func baselineStatementsForTest() []string {
	var out []string
	for _, def := range migrations.BootstrapDefinitions() {
		if !def.PublicOnly {
			out = append(out, def.SQL)
		}
	}
	return out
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

func deadLetterPoints(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	points := map[string]int64{}
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, m := range scopeMetrics.Metrics {
			if m.Name != deadLetterMetric {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("%s data = %T, want Sum[int64]", deadLetterMetric, m.Data)
			}
			for _, p := range sum.DataPoints {
				queue, _ := p.Attributes.Value(attribute.Key("queue"))
				class, _ := p.Attributes.Value(attribute.Key(telemetry.MetricDimensionFailureClass))
				points[queue.AsString()+"/"+class.AsString()] += p.Value
			}
		}
	}
	return points
}

func execBaselineForTest(ctx context.Context, exec baselineTestExecutor) error {
	for _, stmt := range baselineStatementsForTest() {
		if _, err := exec.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

type fakeBeginnerExecQueryer struct {
	fakeExecQueryer
	beginErr   error
	commitErr  error
	committed  bool
	rolledBack bool
}

type fakeExecQueryer struct {
	// mu guards every slice in this struct so the fake is safe to use from
	// concurrent ExecContext callers. The ContentWriter's parallel-batch
	// path (content_writer_batch.go) issues concurrent ExecContext calls per
	// upsert batch; the prior unguarded slice appends were racy under -race
	// and produced flaky ordering in tests that index db.execs.
	mu                               sync.Mutex
	execs                            []fakeExecCall
	execErrors                       []error
	execResults                      []sql.Result
	queries                          []fakeQueryCall
	callOrder                        []string
	recordCallOrder                  bool
	queryResponses                   []queueFakeRows
	beginReadOnlyRepeatableReadCalls int
	transactionQueryCalls            int
	transactionExecCalls             int
	transactionCommitCalls           int
	transactionRollbackCalls         int
	beginReadOnlyRepeatableReadErr   error
	transactionCommitErr             error
	transactionRollbackErr           error

	// deferredFactsByScope, when non-nil, routes the per-scope deferred backfill
	// fact query (backfill.ListDeferredScopedRelationshipFactRecordsQuery, issue #3710) to a
	// scope-keyed response instead of the FIFO queryResponses queue. The key is the
	// query's $3 scope_id argument. This keeps deferred-backfill fixtures
	// deterministic now that the load fans out one query per (scope, generation)
	// partition concurrently, so the FIFO order is no longer fixed. A scope absent
	// from the map yields zero rows.
	deferredFactsByScope map[string][][]any

	// stagedActiveGenerations accumulates the (repo_id, scope_id,
	// generation_id) rows this fake served for backfill.ActiveRepositoryGenerationsQuery,
	// so the deferred backfill's per-partition fan-in can re-read a scope's
	// active generation and get the same answer the batches did.
	stagedActiveGenerations [][]any

	// staleFingerprintRows answers the #7230 fingerprint reap's stale-id
	// reads (staleFingerprintEntityIDsSQL, staleFingerprintBandEntityIDsSQL)
	// keyed by query, independent of FIFO order. A query absent from the map
	// yields zero rows: shared fixtures model side tables whose entities all
	// still exist, so the reap reads nothing stale and issues no delete.
	staleFingerprintRows map[string][][]any

	// contentFilePathRows answers the #7447 full-snapshot reap's stored-path
	// read (listContentFilePathsSQL) with one {relative_path} row per stored
	// path, independent of FIFO order. Nil yields zero rows: shared fixtures
	// model a repository with nothing stored.
	contentFilePathRows [][]any

	// heldWorkItemRows answers the #11215 held-work-item probe
	// (heldWorkItemsQuery) with one row per colliding id, independent of FIFO
	// order. Nil yields zero rows: a shortfall is then a benign duplicate.
	heldWorkItemRows [][]any
}

type fakeResult struct{}

func (fakeResult) LastInsertId() (int64, error) { return 0, nil }

func (fakeResult) RowsAffected() (int64, error) { return 1, nil }

const (
	retirementRecheckGenerationsSQL         = retirementstore.RetirementRecheckGenerationsSQL
	retirementRecheckReducerRowsSQL         = retirementstore.RetirementRecheckReducerRowsSQL
	retirementRecheckLiveReducerLeasesSQL   = retirementstore.RetirementRecheckLiveReducerLeasesSQL
	retirementRecheckLiveProjectorLeasesSQL = retirementstore.RetirementRecheckLiveProjectorLeasesSQL
	fenceLiveReducerLeasesQuery             = retirementstore.FenceLiveReducerLeasesQuery
	fenceLiveProjectorLeasesQuery           = retirementstore.FenceLiveProjectorLeasesQuery
	fenceSupersedeGenerationsQuery          = retirementstore.FenceSupersedeGenerationsQuery
	fenceMarkProjectorRowsQuery             = retirementstore.FenceMarkProjectorRowsQuery
	fenceMarkReducerRowsQuery               = retirementstore.FenceMarkReducerRowsQuery
)

const generationRetentionMigratedSchemaRequiredEnv = "ESHU_REQUIRE_RETENTION_MIGRATED_SCHEMA_PROOF"

const graphProjectionPhaseStateSchemaSQL = pgshared.GraphProjectionPhaseStateSchemaSQL

func insertCrossScopeCompletionBaseConsumer(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	workItemID string,
	scopeID string,
	generationID string,
	domain reducercontract.Domain,
	now time.Time,
) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status,
    conflict_domain, conflict_key, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'succeeded',
          'intent', $1, '{}'::jsonb, $5, $5)
`, workItemID, scopeID, generationID, domain, now); err != nil {
		t.Fatalf("insert %s base consumer: %v", domain, err)
	}
}

func insertCrossScopeCompletionEvent(
	t *testing.T,
	ctx context.Context,
	db interface {
		QueryRowContext(context.Context, string, ...any) *sql.Row
	},
	domain reducercontract.Domain,
	status string,
	leaseOwner string,
	claimUntil time.Time,
	claimEpoch int64,
	createdAt time.Time,
) int64 {
	t.Helper()
	var eventID int64
	var owner any
	var until any
	if leaseOwner != "" {
		owner = leaseOwner
	}
	if !claimUntil.IsZero() {
		until = claimUntil
	}
	if err := db.QueryRowContext(ctx, `
INSERT INTO cross_scope_completion_events (
    producer_domain, producer_item_count,
    status, lease_owner, claim_until, claim_epoch, created_at, updated_at
) VALUES ($1, 1, $2, $3, $4, $5, $6, $6)
RETURNING event_id
`, domain, status, owner, until, claimEpoch, createdAt).Scan(&eventID); err != nil {
		t.Fatalf("insert %s completion event: %v", domain, err)
	}
	return eventID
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

type instrumentedTestExecQueryer struct {
	execCalled  bool
	queryCalled bool
	execErr     error
	queryErr    error
	queryResult *instrumentedTestRows
}

func moduleProductionSources(t *testing.T) map[string]string {
	t.Helper()
	_, here, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate this test file")
	}
	moduleRoot := filepath.Clean(filepath.Join(filepath.Dir(here), "..", "..", "..", "..", ".."))
	files := map[string]string{}
	err := filepath.WalkDir(filepath.Join(moduleRoot, "internal"), func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(moduleRoot, path)
		if err != nil {
			return err
		}
		files[rel] = string(src)
		return nil
	})
	if err != nil {
		t.Fatalf("walk module sources: %v", err)
	}
	return files
}

func mustExecGateArgs(t *testing.T, ctx context.Context, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		t.Fatalf("seed gate-precompute fixture: %v\nquery:\n%s\nargs: %#v", err, query, args)
	}
}

func newDeadLetterInstruments(t *testing.T) (*telemetry.Instruments, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	return inst, reader
}

func notYetActive(scope, gen string) error {
	return reducercontract.GenerationNotYetActiveError{ScopeID: scope, GenerationID: gen}
}

func openCrossScopeReadinessProofDB(t *testing.T, ctx context.Context, dsn string) *sql.DB {
	t.Helper()

	db, _ := openReducerFairnessDBWithSchema(t, ctx, dsn)
	return db
}

func openDisposablePublicBootstrapDB(
	t *testing.T,
	dsn, optIn, skipMessage string,
	apply func(context.Context, *sql.DB) error,
) *sql.DB {
	t.Helper()
	if dsn == "" {
		t.Skip(skipMessage)
	}
	if optIn != "1" {
		t.Skip("set ESHU_POSTGRES_DISPOSABLE=1 to run this proof on a disposable PostgreSQL database (absent opt-in skips, never fails)")
	}
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, apply)
	return database
}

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
	database := openIsolatedBootstrapSchema(t, disposableAdminDSN(t, dsn), optIn, prefix)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return database, ctx
}

func openReducerAckFanoutProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_DSN for the ACK/fanout contention proof")
	}
	t.Setenv("ESHU_POSTGRES_TEST_DSN", dsn)
	return openContainerImageIdentityAckDMLProofDB(t)
}

func openReducerAckReclaimProofDB(t *testing.T) *sql.DB {
	t.Helper()
	ctx, db := postgresproof.OpenDisposableDatabase(t,
		strings.TrimSpace(os.Getenv("ESHU_REDUCER_ACK_RECLAIM_PROOF_DSN")),
		os.Getenv("ESHU_REDUCER_ACK_RECLAIM_PROOF_DISPOSABLE"),
		90*time.Second)
	if err := applyQueueTestBootstrap(ctx, postgres.SQLDB{DB: db}); err != nil {
		t.Fatalf("apply ACK reclaim schema: %v", err)
	}
	return db
}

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

func openWaitingDB(t *testing.T, ctx context.Context) (*sql.DB, string) {
	t.Helper()
	dsn := reducerDomainFairnessDSN()
	if dsn == "" {
		t.Skip("set ESHU_REDUCER_FAIRNESS_PROOF_DSN or ESHU_POSTGRES_DSN to run the #10876 waiting proofs")
	}
	return openReducerFairnessDBWithSchema(t, ctx, dsn)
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

func probeRowLocked(t *testing.T, database *sql.DB, query string) bool {
	t.Helper()
	probe, err := database.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatalf("begin probe: %v", err)
	}
	defer func() { _ = probe.Rollback() }()
	_, err = probe.Exec(query)
	var pgErr *pgconn.PgError
	switch {
	case err == nil:
		return false
	case errors.As(err, &pgErr) && pgErr.Code == "55P03":
		return true
	default:
		t.Fatalf("probe %q: %v", query, err)
		return false
	}
}

type queueFakeRows struct {
	rows   [][]any
	err    error
	rowErr error
	index  int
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

func readWaitingRow(t *testing.T, ctx context.Context, db *sql.DB, id string) waitingRowState {
	t.Helper()
	var out waitingRowState
	if err := db.QueryRowContext(ctx, `
SELECT status, attempt_count, failure_class, visible_at FROM fact_work_items WHERE work_item_id = $1`, id).
		Scan(&out.status, &out.attempts, &out.failureClass, &out.visibleAt); err != nil {
		t.Fatalf("read waiting row %s: %v", id, err)
	}
	if err := db.QueryRowContext(ctx, `
SELECT count(*), min(waits_for_kind), min(first_deferred_at) FROM reducer_waiting_items WHERE work_item_id = $1`, id).
		Scan(&out.waitRows, &out.waitKind, &out.firstDeferred); err != nil {
		t.Fatalf("read waiting waits %s: %v", id, err)
	}
	return out
}

func readWakeRow(t *testing.T, ctx context.Context, db *sql.DB, id string) wakeRowState {
	t.Helper()
	var s wakeRowState
	var class sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT status, failure_class, attempt_count, reopened_at
FROM fact_work_items WHERE work_item_id = $1`, id).Scan(&s.status, &class, &s.attempts, &s.reopened); err != nil {
		t.Fatalf("read %s: %v", id, err)
	}
	s.class = class.String
	return s
}

func readWinnersWatermark(t *testing.T, ctx context.Context, db *sql.DB) time.Time {
	t.Helper()
	var at time.Time
	if err := db.QueryRowContext(ctx, `
SELECT materialized_at FROM supply_chain_impact_winners_materialization WHERE singleton = 1`).Scan(&at); err != nil {
		t.Fatalf("read winners watermark: %v", err)
	}
	return at.UTC()
}

type readinessMissError struct{ class string }

func (e readinessMissError) Error() string        { return e.class }
func (readinessMissError) Retryable() bool        { return true }
func (e readinessMissError) FailureClass() string { return e.class }

type reducerClaimBenchmarkConn struct {
	conn *sql.Conn
}

const recoverWedgedActiveGenerationsQuery = `
WITH wedged AS (
    SELECT
        generation.scope_id,
        generation.generation_id
    FROM scope_generations AS generation
    JOIN ingestion_scopes AS scope
      ON scope.scope_id = generation.scope_id
    CROSS JOIN (
        SELECT ARRAY(
            SELECT DISTINCT progressed_intent.projection_domain
            FROM shared_projection_intents AS progressed_intent
            WHERE progressed_intent.completed_at > $5
        ) AS progressed_domains
    ) AS liveness_progress
    WHERE generation.status = 'active'
      -- #10566 defense in depth: the synthetic advisory-groups slot scope
      -- is perpetually old and active, which is normal for it, not a
      -- wedge, so the sweep never considers it.
      AND scope.scope_kind <> 'synthetic'
      AND generation.activated_at IS NOT NULL
      AND generation.activated_at < $1
      AND scope.active_generation_id = generation.generation_id
      AND NOT EXISTS (
          SELECT 1
          FROM scope_generations AS newer
          WHERE newer.scope_id = generation.scope_id
            AND newer.generation_id <> generation.generation_id
            AND newer.status IN ('pending', 'active')
      )
      -- Downstream-blockage gate: only a generation with outstanding
      -- shared-projection work is wedged. Healthy quiet projected scopes have
      -- every intent completed and are excluded so they are never re-driven.
      AND EXISTS (
          SELECT 1
          FROM shared_projection_intents AS intent
          WHERE intent.generation_id = generation.generation_id
            AND intent.completed_at IS NULL
            -- Exact cross-repo repo_dependency work is owned by the shared
            -- resolver before and after backward evidence commits. Reopening
            -- source_local cannot advance that queue and can instead launch an
            -- obsolete full canonical replay while the resolver is progressing.
            -- Keep lookalike source runs and other domains actionable.
            AND NOT (
                intent.projection_domain = 'repo_dependency'
                AND (
                    intent.source_run_id = 'repo_dependency'
                    OR starts_with(intent.source_run_id, 'repo_dependency:')
                )
            )
      )
      -- Progress gate (#7265): outstanding work in a domain queue that is still
      -- completing intents is draining, not wedged.
      AND NOT ` + generationIntentProgressingPredicate + `
      -- Normal reducer backlog is progress, not a wedged generation. Do not
      -- re-drive source-local projection until reducer fact-work for the same
      -- generation has drained; otherwise a full-corpus bootstrap can reopen
      -- source_local after the one-shot bootstrap projector has exited.
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS reducer_work
          WHERE reducer_work.stage = 'reducer'
            AND reducer_work.scope_id = generation.scope_id
            AND reducer_work.generation_id = generation.generation_id
            AND reducer_work.status IN ('pending', 'claimed', 'running', 'retrying', 'failed', 'dead_letter')
      )
      -- A source-local projector row that is genuinely in flight must not be
      -- re-driven out from under it. "In flight" means either queued
      -- (pending/retrying, no active lease owner but still visible to the
      -- next live Claim()) or claimed/running with a lease that has not yet
      -- expired ($4 = now). Do not include succeeded here: a succeeded
      -- source-local row is the normal activation lifecycle state, and the
      -- liveness upsert below must be allowed to reopen it when downstream
      -- blockage still makes the generation wedged.
      --
      -- A claimed/running row whose lease HAS expired is not excluded here:
      -- it is an orphaned claim, not live work. This is the #4464 Bug 2 fix.
      -- The claim SQL (projectorqueue.ClaimProjectorWorkQuery) already ranks an
      -- expired-lease claimed/running row first and reclaims it directly, but
      -- that logic only runs when something calls Claim() again. When the
      -- sole source_local claimer (a one-shot bootstrap-index) dies holding
      -- claims, nothing else in the runtime topology issues that call — the
      -- continuous ingester's depends_on: bootstrap-index:
      -- condition: service_completed_successfully gate means ingester never
      -- starts after a bootstrap-index crash. Without this relaxation the
      -- expired-lease row looked permanently "in flight" to this sweep too,
      -- so the work was neither retried, failed, nor dead-lettered: a
      -- permanent wedge with zero dead-letters.
      AND NOT EXISTS (
          SELECT 1
          FROM fact_work_items AS projector_work
          WHERE projector_work.stage = 'projector'
            AND projector_work.domain = 'source_local'
            AND projector_work.scope_id = generation.scope_id
            AND projector_work.generation_id = generation.generation_id
            AND (
                projector_work.status IN ('pending', 'retrying')
                OR (
                    projector_work.status IN ('claimed', 'running')
                    AND projector_work.claim_until > $4
                )
            )
      )
      -- Budget gate. fact_work_items has no unique index over (stage, domain,
      -- scope_id, generation_id): the rebuild-from-facts refinalize prelude
      -- inserts a refinalize_<scope>_<gen> projector/source_local row next to the
      -- canonical projector_<scope>_<gen> row, so a bare scalar subquery here
      -- raised SQLSTATE 21000 and failed the whole sweep. The counter is only
      -- ever written on the canonical row (the upsert below), so the aggregate
      -- reads that value while staying safe for any number of siblings, and
      -- treats the budget as spent if any sibling row reports it spent.
      AND COALESCE(
          (
              SELECT MAX((existing.payload ->> 'liveness_recovery_attempts')::int)
              FROM fact_work_items AS existing
              WHERE existing.stage = 'projector'
                AND existing.domain = 'source_local'
                AND existing.scope_id = generation.scope_id
                AND existing.generation_id = generation.generation_id
          ),
          0
      ) < $2
    ORDER BY generation.activated_at ASC, generation.generation_id ASC
    LIMIT $3
),
re_enqueued AS (
    INSERT INTO fact_work_items (
        work_item_id,
        scope_id,
        generation_id,
        stage,
        domain,
        status,
        attempt_count,
        lease_owner,
        claim_until,
        visible_at,
        last_attempt_at,
        next_attempt_at,
        failure_class,
        failure_message,
        failure_details,
        payload,
        created_at,
        updated_at
    )
    SELECT
        'projector_' || wedged.scope_id || '_' || wedged.generation_id,
        wedged.scope_id,
        wedged.generation_id,
        'projector',
        'source_local',
        'pending',
        0,
        NULL,
        NULL,
        $4,
        NULL,
        NULL,
        NULL,
        NULL,
        NULL,
        jsonb_build_object('liveness_recovery_attempts', 1),
        $4,
        $4
    FROM wedged
    ON CONFLICT (work_item_id) DO UPDATE
    SET status = 'pending',
        lease_owner = NULL,
        claim_until = NULL,
        visible_at = EXCLUDED.visible_at,
        next_attempt_at = NULL,
        failure_class = NULL,
        failure_message = NULL,
        failure_details = NULL,
        payload = jsonb_set(
            COALESCE(fact_work_items.payload, '{}'::jsonb),
            '{liveness_recovery_attempts}',
            to_jsonb(
                -- The wedged CTE already excludes generations at or past the budget
                -- ($2), so a re-driven generation is always below it here. Cap with
                -- LEAST as defense-in-depth so the durable counter can never exceed
                -- the ceiling even if the selection gate changes.
                LEAST(COALESCE((fact_work_items.payload ->> 'liveness_recovery_attempts')::int, 0) + 1, $2)
            )
        ),
        updated_at = EXCLUDED.updated_at,
        reopened_at = ` + queuestore.ReopenedAtUpsertValue + `
    -- Re-verify the in-flight gate at write time, not only at the wedged
    -- CTE's read-time snapshot: a live worker's heartbeat can extend
    -- claim_until (or a fresh Claim() can move status to claimed/running)
    -- between the wedged SELECT and this UPDATE executing. Without this
    -- WHERE, the sweep could clobber that concurrently-renewed claim back to
    -- pending mid-write. Row-level locking on the UPDATE's target row makes
    -- this check atomic with the write.
    WHERE NOT (
        fact_work_items.status IN ('pending', 'retrying')
        OR (
            fact_work_items.status IN ('claimed', 'running')
            AND fact_work_items.claim_until > $4
        )
    )
    RETURNING
        scope_id,
        generation_id,
        (payload ->> 'liveness_recovery_attempts')::int AS liveness_recovery_attempts
)
SELECT scope_id, generation_id, liveness_recovery_attempts
FROM re_enqueued
ORDER BY scope_id, generation_id
`

func reducerClaimBenchmarkDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_CLAIM_BENCH_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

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

var (
	reducerClaimReadinessRequirementsCTE = pgshared.ReducerClaimReadinessRequirementsCTE
	reducerClaimReadinessCTEs            = pgshared.ReducerClaimReadinessCTEs
	reducerClaimReadinessRequirementsSQL = pgshared.ReducerClaimReadinessRequirementsSQL
)

var reducerConflictBlockageQuery = `
WITH ` + activeFactWorkItemsCTE + `,
` + reducerConflictBlockageCTEs + `
` + reducerConflictBlockageSelect + `
ORDER BY ` + reducerConflictBlockageOrder + `
LIMIT 10
`

var (
	reducerWorkItemID               = reducerqueue.ReducerWorkItemID
	reducerConflictDomainKey        = reducerqueue.ReducerConflictDomainKey
	reducerPlatformGraphConflictKey = reducerqueue.ReducerPlatformGraphConflictKey
)

const (
	activateProjectorGenerationQuery      = projectorqueue.ActivateProjectorGenerationQuery
	updateProjectorScopeGenerationQuery   = projectorqueue.UpdateProjectorScopeGenerationQuery
	heldWorkItemsQuery                    = reducerqueue.HeldWorkItemsQuery
	terminalGenerationActiveWaitKeysQuery = reducerqueue.TerminalGenerationActiveWaitKeysQuery
	waitingSatisfiedQuery                 = reducerqueue.WaitingSatisfiedQuery
	claimProjectorWorkQuery               = projectorqueue.ClaimProjectorWorkQuery
	reducerConflictDomainPlatformGraph    = reducerqueue.ReducerConflictDomainPlatformGraph
)

func reducerContentionGateRunFilters(t *testing.T, workflow string) []string {
	t.Helper()
	literalExpr := regexp.MustCompile(`-run '([^']+)'`)
	dynamicExpr := regexp.MustCompile(`reducer_contention_shards\.py --selector --step '([^']+)'`)
	steps := regexp.MustCompile(`(?m)^      - name:`).Split(workflow, -1)
	var filters []string
	for _, step := range steps {
		if !postgresContentionGateStepPattern.MatchString(step) {
			continue
		}
		if match := literalExpr.FindStringSubmatch(step); len(match) == 2 {
			filters = append(filters, match[1])
			continue
		}
		if match := dynamicExpr.FindStringSubmatch(step); len(match) == 2 {
			filters = append(filters, resolveContentionStepSelector(t, match[1]))
			continue
		}
		t.Fatal("a Postgres proof step has neither a literal -run filter nor a dynamic --selector --step call")
	}
	if len(filters) == 0 {
		t.Fatal("the reducer contention gate no longer runs a -run filter; this guard cannot read it")
	}
	return filters
}

func resolveContentionStepSelector(t *testing.T, step string) string {
	t.Helper()
	script := filepath.Join("..", "..", "..", "..", "..", "..", "scripts", "lib", "reducer_contention_shards.py")
	out, err := exec.Command("python3", script, "--selector", "--step", step).CombinedOutput()
	if err != nil {
		t.Fatalf("resolve contention selector for %q: %v: %s", step, err, string(out))
	}
	sel := strings.TrimSpace(string(out))
	if sel == "" {
		t.Fatalf("empty contention selector for %q", step)
	}
	return sel
}

func reducerDomainFairnessDSN() string {
	if dsn := strings.TrimSpace(os.Getenv("ESHU_REDUCER_FAIRNESS_PROOF_DSN")); dsn != "" {
		return dsn
	}
	return strings.TrimSpace(os.Getenv("ESHU_POSTGRES_DSN"))
}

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

func relationshipGenerationStatus(t *testing.T, ctx context.Context, db *sql.DB, generationID string) string {
	t.Helper()
	var status string
	if err := db.QueryRowContext(ctx,
		`SELECT status FROM relationship_generations WHERE generation_id = $1`,
		generationID).Scan(&status); err != nil {
		t.Fatalf("read relationship generation %s status: %v", generationID, err)
	}
	return status
}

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

func requirePoints(t *testing.T, got, want map[string]int64) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s points = %v, want %v", deadLetterMetric, got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("%s points = %v, want %v", deadLetterMetric, got, want)
		}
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

type retryableReducerTestError struct {
	message string
}

type runtimeFenceGraph struct {
	committed atomic.Bool
	reads     atomic.Int64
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

func seedContainerImageIdentityAckGeneration(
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
`, scopeID, generationID); err != nil {
		t.Fatalf("seed ACK attempt fence generation %s: %v", generationID, err)
	}
}

func seedContainerImageIdentityAckScope(
	t *testing.T,
	ctx context.Context,
	db *sql.DB,
	scopeID string,
) {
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
		t.Fatalf("seed ACK attempt fence scope: %v", err)
	}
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

func seedNarrowRetryRow(t *testing.T, ctx context.Context, db *sql.DB, workItemID, scopeID, genID, domain, failureClass string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO fact_work_items (
    work_item_id, scope_id, generation_id, stage, domain, status, attempt_count,
    last_attempt_at, visible_at, failure_class, failure_message, payload, created_at, updated_at
) VALUES ($1, $2, $3, 'reducer', $4, 'retrying', 1, $5::timestamptz, $5::timestamptz + interval '10 minutes', $6, 'narrow wait proof', '{}'::jsonb, $5::timestamptz, $5::timestamptz)`,
		workItemID, scopeID, genID, domain, at, failureClass); err != nil {
		t.Fatalf("seed narrow retry row %s: %v", workItemID, err)
	}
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

func seedWaitingScope(t *testing.T, ctx context.Context, db *sql.DB, scopeID, activeGen, pendingGen string, at time.Time) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `
INSERT INTO ingestion_scopes (scope_id, scope_kind, source_system, source_key, parent_scope_id,
    collector_kind, partition_key, observed_at, ingested_at, status, active_generation_id, payload)
VALUES ($1, 'repository', 'git', $1, NULL, 'git', $1, $2, $2, 'active', $3, '{}'::jsonb)`, scopeID, at, activeGen); err != nil {
		t.Fatalf("seed waiting scope %s: %v", scopeID, err)
	}
	addOwnGateGeneration(t, ctx, db, scopeID, activeGen, at, "active")
	addOwnGateGeneration(t, ctx, db, scopeID, pendingGen, at, "pending")
}

const serviceLineageScopeRequiredEnv = "ESHU_REQUIRE_SERVICE_LINEAGE_SCOPE_PROOF"

func setWakeRow(t *testing.T, ctx context.Context, db *sql.DB, id, status, class string, attempts int) {
	t.Helper()
	if _, err := db.ExecContext(ctx, `UPDATE fact_work_items
SET status = $2, failure_class = NULLIF($3, ''), failure_message = 'seeded', attempt_count = $4
WHERE work_item_id = $1`, id, status, class, attempts); err != nil {
		t.Fatalf("set %s: %v", id, err)
	}
}

var (
	supersedeInactiveReducerGenerationsPredicate = pgshared.SupersedeInactiveReducerGenerationsPredicate
	supersedeInactiveReducerGenerationsCTE       = pgshared.SupersedeInactiveReducerGenerationsCTE
)

func testReducerTruthContract(canonicalKind string) truth.Contract {
	return truth.Contract{
		CanonicalKind: canonicalKind,
		SourceLayers: []truth.Layer{
			truth.LayerSourceDeclaration,
		},
	}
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

var wakeProducerTerminalConsumersSQL = pgshared.WakeProducerTerminalConsumersSQL

const (
	activeFactWorkItemsScopeStateCTE  = pgshared.ActiveFactWorkItemsScopeStateCTE
	activeFactWorkItemsScopeJoinWhere = pgshared.ActiveFactWorkItemsScopeJoinWhere
	activeFactWorkItemsFromWhere      = pgshared.ActiveFactWorkItemsFromWhere
	activeFactWorkItemsCTE            = pgshared.ActiveFactWorkItemsCTE
	activeFactWorkItemsPerRowCTE      = pgshared.ActiveFactWorkItemsPerRowCTE
)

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

type baselineTestExecutor interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func currentProofDatabase(ctx context.Context, t *testing.T, db *sql.DB) string {
	t.Helper()
	var database string
	if err := db.QueryRowContext(ctx, "SELECT current_database()").Scan(&database); err != nil {
		t.Fatalf("read proof database: %v", err)
	}
	return database
}

const deadLetterMetric = "eshu_dp_queue_dead_letters_total"

func disposableAdminDSN(t *testing.T, dsn string) string {
	t.Helper()
	return postgresproof.DisposableAdminDSN(t, dsn)
}

type fakeExecCall struct {
	query string
	args  []any
}

type fakeQueryCall struct {
	query       string
	args        []any
	execMode    pgx.QueryExecMode
	hasExecMode bool
}

const generationIntentProgressingPredicate = `EXISTS (
          SELECT 1
          FROM shared_projection_intents AS progress_intent
          WHERE progress_intent.generation_id = generation.generation_id
            AND progress_intent.completed_at IS NULL
            AND NOT (
                progress_intent.projection_domain = 'repo_dependency'
                AND (
                    progress_intent.source_run_id = 'repo_dependency'
                    OR starts_with(progress_intent.source_run_id, 'repo_dependency:')
                )
            )
            AND progress_intent.projection_domain = ANY (liveness_progress.progressed_domains)
      )`

type instrumentedTestRows struct {
	closed bool
}

func openContainerImageIdentityAckDMLProofDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("ESHU_POSTGRES_TEST_DSN"))
	if dsn == "" {
		t.Skip("set ESHU_POSTGRES_TEST_DSN to run the ACK attempt fence proof")
	}
	return sharedAckProofSchemaCache.acquire(
		t,
		dsn,
		ackProofSchemaVariantFull,
		func(ctx context.Context, db *sql.DB) error {
			return postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: db})
		},
	)
}

func openIsolatedBootstrapSchema(t *testing.T, dsn, optIn, prefix string) *sql.DB {
	t.Helper()
	_, database := postgresproof.OpenDisposableBootstrapDatabase(t, dsn, optIn, 5*time.Minute, func(ctx context.Context, database *sql.DB) error {
		if err := postgres.ApplyBootstrap(ctx, postgres.SQLDB{DB: database}); err != nil {
			return fmt.Errorf("apply bootstrap schema: %w", err)
		}
		return nil
	})
	return database
}

var postgresContentionGateStepPattern = regexp.MustCompile(`go test \./internal/storage/postgres/(?:facts/store/|ingestion/|intents/|liveness/|retention/generation/|status/store/|queue/(?:projector|reducer)/)? -run`)

var reducerConflictBlockageCTEs = statusstore.ReducerConflictBlockageCTEs

const (
	activeWorkDetailStatuses                       = statusstore.ActiveWorkDetailStatuses
	activeWorkGroupedThreshold                     = statusstore.ActiveWorkGroupedThreshold
	activeWorkLiveFractionEstimate                 = statusstore.ActiveWorkLiveFractionEstimate
	activeWorkModeDetail                           = statusstore.ActiveWorkModeDetail
	activeWorkModeGrouped                          = statusstore.ActiveWorkModeGrouped
	activeWorkSectionBacklog                       = statusstore.ActiveWorkSectionBacklog
	activeWorkSectionBlockage                      = statusstore.ActiveWorkSectionBlockage
	activeWorkSectionMode                          = statusstore.ActiveWorkSectionMode
	activeWorkSectionQueue                         = statusstore.ActiveWorkSectionQueue
	activeWorkSectionStage                         = statusstore.ActiveWorkSectionStage
	activeWorkSummaryHistoryCTEs                   = statusstore.ActiveWorkSummaryHistoryCTEs
	activeWorkSummaryModeCTE                       = statusstore.ActiveWorkSummaryModeCTE
	activeWorkSummaryModeSection                   = statusstore.ActiveWorkSummaryModeSection
	activeWorkSummaryQueueSelect                   = statusstore.ActiveWorkSummaryQueueSelect
	activeWorkSummaryScopeStateCTEs                = statusstore.ActiveWorkSummaryScopeStateCTEs
	activeWorkSummaryStageCountsSelect             = statusstore.ActiveWorkSummaryStageCountsSelect
	activeWorkSummaryWorkInput                     = statusstore.ActiveWorkSummaryWorkInput
	awsCloudScanStatusQuery                        = statusstore.AWSCloudScanStatusQuery
	awsWarningPerRowLimit                          = statusstore.AWSWarningPerRowLimit
	changedSinceClassificationCTEs                 = statusstore.ChangedSinceClassificationCTEs
	changedSinceDeltaActiveQuery                   = statusstore.ChangedSinceDeltaActiveQuery
	changedSinceDeltaQuery                         = statusstore.ChangedSinceDeltaQuery
	changedSinceExcludeReducerDerivedKinds         = statusstore.ChangedSinceExcludeReducerDerivedKinds
	changedSincePayloadDigestInput                 = statusstore.ChangedSincePayloadDigestInput
	collectorFactEvidenceQuery                     = statusstore.CollectorFactEvidenceQuery
	collectorGenerationDeadLetterStatusQuery       = statusstore.CollectorGenerationDeadLetterStatusQuery
	domainBacklogCTEs                              = statusstore.DomainBacklogCTEs
	domainBacklogOrder                             = statusstore.DomainBacklogOrder
	domainBacklogSelect                            = statusstore.DomainBacklogSelect
	generationTransitionsQuery                     = statusstore.GenerationTransitionsQuery
	latestQueueFailureOrder                        = statusstore.LatestQueueFailureOrder
	latestQueueFailureSelect                       = statusstore.LatestQueueFailureSelect
	producerActivityQuery                          = statusstore.ProducerActivityQuery
	queueSnapshotSelect                            = statusstore.QueueSnapshotSelect
	reducerConflictBlockageLimit                   = statusstore.ReducerConflictBlockageLimit
	reducerConflictBlockageOrder                   = statusstore.ReducerConflictBlockageOrder
	reducerConflictBlockageSelect                  = statusstore.ReducerConflictBlockageSelect
	reducerConflictBlockedCTE                      = statusstore.ReducerConflictBlockedCTE
	reducerConflictInflightLeasesCTE               = statusstore.ReducerConflictInflightLeasesCTE
	registryMetadataTargetStatusQuery              = statusstore.RegistryMetadataTargetStatusQuery
	registryWarningSkippedCountsQuery              = statusstore.RegistryWarningSkippedCountsQuery
	stageCountsOrder                               = statusstore.StageCountsOrder
	stageCountsSelect                              = statusstore.StageCountsSelect
	supplyChainImpactStuckPartialStatusQuery       = statusstore.SupplyChainImpactStuckPartialStatusQuery
	workflowCollectorBackpressureFailureClassQuery = statusstore.WorkflowCollectorBackpressureFailureClassQuery
	workflowCollectorBackpressureQuery             = statusstore.WorkflowCollectorBackpressureQuery
	workflowCollectorTerminalFailuresQuery         = statusstore.WorkflowCollectorTerminalFailuresQuery
	workflowCoordinatorCollectorInstancesQuery     = statusstore.WorkflowCoordinatorCollectorInstancesQuery
)

const requeueMetric = "eshu_dp_reducer_requeue_total"

func seedProjectorRunningErr(ctx context.Context, db *sql.DB, scopeID, generationID, leaseOwner string) error {
	if _, err := db.ExecContext(ctx, `INSERT INTO fact_work_items (work_item_id, scope_id, generation_id, stage, domain, status,
        attempt_count, lease_owner, claim_until, visible_at, payload, created_at, updated_at)
        VALUES ($1, $2, $3, 'projector', 'source_local', 'running', 1, $4, now() + interval '10 minutes', now(), '{}'::jsonb, now(), now())
        ON CONFLICT (work_item_id) DO UPDATE SET status = 'running', lease_owner = EXCLUDED.lease_owner, attempt_count = 1`,
		projectorqueue.ProjectorWorkItemID(scopeID, generationID), scopeID, generationID, leaseOwner); err != nil {
		return fmt.Errorf("seed projector running %s/%s: %w", scopeID, generationID, err)
	}
	return nil
}

type waitingRowState struct {
	status        string
	attempts      int
	failureClass  sql.NullString
	visibleAt     sql.NullTime
	waitRows      int
	waitKind      sql.NullString
	firstDeferred sql.NullTime
}

type wakeRowState struct {
	status   string
	class    string
	attempts int
	reopened sql.NullTime
}

const (
	ackProofSchemaVariantFull   = "full"
	ackProofSchemaVariantPre529 = "pre529"
)

func queueTestBootstrapCurrentSchema(ctx context.Context, exec db.Executor) (string, bool) {
	if sqldb, ok := exec.(postgres.SQLDB); ok {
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

var sharedAckProofSchemaCache = &ackProofSchemaCache{
	slots: map[string][]*ackProofSchemaSlot{},
}

type ackProofSchemaCache struct {
	mu    sync.Mutex
	slots map[string][]*ackProofSchemaSlot
}

type ackProofSchemaSlot struct {
	dsn                  string
	variant              string
	workSchema           string
	baselineSchema       string
	adminDB              *sql.DB
	userTables           []string
	triggerDisableTables []string
	seededTables         []ackProofSeededTable
	sequences            []ackProofSequenceBaseline
	catalogFingerprint   string
	inUse                bool
}

func (c *ackProofSchemaCache) acquire(
	t *testing.T,
	dsn string,
	variant string,
	apply func(context.Context, *sql.DB) error,
) *sql.DB {
	t.Helper()
	key := ackProofSchemaCacheKey(dsn, variant)
	slot := c.checkoutIdleSlot(key)
	if slot == nil {
		slot = createAckProofSchemaSlot(t, dsn, variant, apply)
		c.registerCheckedOutSlot(key, slot)
	}

	// Register slot reset/release BEFORE opening the test's *sql.DB so LIFO
	// t.Cleanup closes db (via openActiveOCIWarningIndexProofDB) first, leaving
	// zero active test sessions on workSchema when reset runs.
	t.Cleanup(func() {
		resetCtx, resetCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer resetCancel()
		if err := slot.reset(resetCtx); err != nil {
			c.evictAndDropSlot(key, slot)
			t.Errorf("reset cached ACK proof schema %s (%s): %v", slot.workSchema, variant, err)
			return
		}
		c.releaseSlot(slot)
	})

	return openActiveOCIWarningIndexProofDB(
		t,
		activeOCIWarningIndexSchemaDSN(t, dsn, slot.workSchema),
	)
}

func (c *ackProofSchemaCache) checkoutIdleSlot(key string) *ackProofSchemaSlot {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, slot := range c.slots[key] {
		if !slot.inUse {
			slot.inUse = true
			return slot
		}
	}
	return nil
}

func (c *ackProofSchemaCache) registerCheckedOutSlot(key string, slot *ackProofSchemaSlot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot.inUse = true
	c.slots[key] = append(c.slots[key], slot)
}

func (c *ackProofSchemaCache) releaseSlot(slot *ackProofSchemaSlot) {
	c.mu.Lock()
	defer c.mu.Unlock()
	slot.inUse = false
}

func (c *ackProofSchemaCache) evictAndDropSlot(key string, target *ackProofSchemaSlot) {
	c.mu.Lock()
	list := c.slots[key]
	for i, s := range list {
		if s == target {
			c.slots[key] = append(list[:i], list[i+1:]...)
			break
		}
	}
	if len(c.slots[key]) == 0 {
		delete(c.slots, key)
	}
	c.mu.Unlock()
	_ = target.drop()
}

func (s *ackProofSchemaSlot) drop() error {
	if s.adminDB == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var errs []error
	for _, schema := range []string{s.workSchema, s.baselineSchema} {
		if schema == "" {
			continue
		}
		if _, err := s.adminDB.ExecContext(ctx, "DROP SCHEMA IF EXISTS "+quoteSQLIdentifier(schema)+" CASCADE"); err != nil {
			errs = append(errs, fmt.Errorf("drop ACK proof cache schema %s: %w", schema, err))
		}
	}
	if err := s.adminDB.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close ACK proof cache admin handle: %w", err))
	}
	s.adminDB = nil
	return errors.Join(errs...)
}

func (s *ackProofSchemaSlot) captureBaseline(ctx context.Context) error {
	tables, err := listAckProofSchemaUserTables(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}
	s.userTables = tables

	truncateTables, err := listAckProofTruncateTriggerTables(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}

	nonEmpty, err := listAckProofNonEmptyTables(ctx, s.adminDB, s.workSchema, tables)
	if err != nil {
		return err
	}
	fkEdges, err := listAckProofFKEdges(ctx, s.adminDB, s.workSchema, nonEmpty)
	if err != nil {
		return err
	}
	orderedSeededNames, err := orderAckProofSeededTables(nonEmpty, fkEdges)
	if err != nil {
		return err
	}

	seeded := make([]ackProofSeededTable, 0, len(orderedSeededNames))
	for _, tbl := range orderedSeededNames {
		cols, hasAlwaysIdentity, err := listAckProofInsertableColumns(ctx, s.adminDB, s.workSchema, tbl)
		if err != nil {
			return err
		}
		snapshotSQL := fmt.Sprintf(
			"CREATE TABLE %s.%s AS TABLE %s.%s",
			quoteSQLIdentifier(s.baselineSchema),
			quoteSQLIdentifier(tbl),
			quoteSQLIdentifier(s.workSchema),
			quoteSQLIdentifier(tbl),
		)
		if _, err := s.adminDB.ExecContext(ctx, snapshotSQL); err != nil {
			return fmt.Errorf("snapshot baseline table %s.%s: %w", s.workSchema, tbl, err)
		}
		seeded = append(seeded, ackProofSeededTable{
			name:              tbl,
			columns:           cols,
			hasAlwaysIdentity: hasAlwaysIdentity,
		})
	}
	s.seededTables = seeded

	disableSet := map[string]struct{}{}
	for _, tbl := range truncateTables {
		disableSet[tbl] = struct{}{}
	}
	for _, tbl := range orderedSeededNames {
		disableSet[tbl] = struct{}{}
	}
	disableTables := make([]string, 0, len(disableSet))
	for tbl := range disableSet {
		disableTables = append(disableTables, tbl)
	}
	sort.Strings(disableTables)
	s.triggerDisableTables = disableTables

	seqs, err := captureAckProofSequences(ctx, s.adminDB, s.workSchema)
	if err != nil {
		return err
	}
	s.sequences = seqs

	fpTx, err := s.adminDB.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return fmt.Errorf("begin baseline catalog fingerprint tx: %w", err)
	}
	defer func() { _ = fpTx.Rollback() }()
	if _, err := fpTx.ExecContext(
		ctx,
		"SET LOCAL search_path TO "+quoteSQLIdentifier(s.workSchema)+", public",
	); err != nil {
		return fmt.Errorf("pin baseline catalog fingerprint search_path: %w", err)
	}
	fp, err := captureAckProofCatalogFingerprint(ctx, fpTx, s.workSchema)
	if err != nil {
		return err
	}
	s.catalogFingerprint = fp
	return nil
}

func (s *ackProofSchemaSlot) reset(ctx context.Context) error {
	tx, err := s.adminDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin reset transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(
		ctx,
		"SET LOCAL search_path TO "+quoteSQLIdentifier(s.workSchema)+", public",
	); err != nil {
		return fmt.Errorf("pin reset search_path: %w", err)
	}

	for _, tbl := range s.triggerDisableTables {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf("ALTER TABLE %s.%s DISABLE TRIGGER USER", quoteSQLIdentifier(s.workSchema), quoteSQLIdentifier(tbl)),
		); err != nil {
			return fmt.Errorf("disable user triggers on %s: %w", tbl, err)
		}
	}

	dirtyTables, err := listAckProofNonEmptyTables(ctx, tx, s.workSchema, s.userTables)
	if err != nil {
		return fmt.Errorf("scan dirty tables: %w", err)
	}
	if len(dirtyTables) > 0 {
		quoted := make([]string, len(dirtyTables))
		for i, tbl := range dirtyTables {
			quoted[i] = quoteSQLIdentifier(s.workSchema) + "." + quoteSQLIdentifier(tbl)
		}
		if _, err := tx.ExecContext(
			ctx,
			"TRUNCATE TABLE "+strings.Join(quoted, ", ")+" RESTART IDENTITY CASCADE",
		); err != nil {
			return fmt.Errorf("truncate dirty tables: %w", err)
		}
	}

	for _, tbl := range s.seededTables {
		if _, err := tx.ExecContext(ctx, buildAckProofSeedRestoreSQL(s.workSchema, s.baselineSchema, tbl)); err != nil {
			return fmt.Errorf("restore baseline table %s: %w", tbl.name, err)
		}
	}

	for _, tbl := range s.triggerDisableTables {
		if _, err := tx.ExecContext(
			ctx,
			fmt.Sprintf("ALTER TABLE %s.%s ENABLE TRIGGER USER", quoteSQLIdentifier(s.workSchema), quoteSQLIdentifier(tbl)),
		); err != nil {
			return fmt.Errorf("re-enable user triggers on %s: %w", tbl, err)
		}
	}

	for _, seq := range s.sequences {
		qualified := quoteSQLIdentifier(s.workSchema) + "." + quoteSQLIdentifier(seq.name)
		if _, err := tx.ExecContext(ctx, "SELECT setval($1::regclass, $2, $3)", qualified, seq.lastValue, seq.isCalled); err != nil {
			return fmt.Errorf("restore sequence %s: %w", seq.name, err)
		}
	}

	gotFP, err := captureAckProofCatalogFingerprint(ctx, tx, s.workSchema)
	if err != nil {
		return fmt.Errorf("verify post-reset catalog fingerprint: %w", err)
	}
	if gotFP != s.catalogFingerprint {
		return fmt.Errorf("catalog drift detected in DML-only cached schema %s (DDL mutation requires fresh opener): got=%s want=%s", s.workSchema, gotFP, s.catalogFingerprint)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit reset transaction: %w", err)
	}
	return nil
}

func (f *fakeExecQueryer) BeginReadOnlyRepeatableRead(
	_ context.Context,
) (db.Transaction, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beginReadOnlyRepeatableReadCalls++
	if f.beginReadOnlyRepeatableReadErr != nil {
		return nil, f.beginReadOnlyRepeatableReadErr
	}
	return &fakeReadOnlyRepeatableReadTransaction{parent: f}, nil
}

func (f *instrumentedTestExecQueryer) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	f.execCalled = true
	if f.execErr != nil {
		return nil, f.execErr
	}
	return &instrumentedTestResult{}, nil
}

func (f *instrumentedTestExecQueryer) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	f.queryCalled = true
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	if f.queryResult != nil {
		return f.queryResult, nil
	}
	return &instrumentedTestRows{}, nil
}

func (c reducerClaimBenchmarkConn) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return c.conn.ExecContext(ctx, query, args...)
}

func (c reducerClaimBenchmarkConn) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return c.conn.QueryContext(ctx, query, args...)
}

func (e retryableReducerTestError) Error() string {
	return e.message
}

func (e retryableReducerTestError) Retryable() bool {
	return true
}

func (f *fakeExecQueryer) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "exec:"+query)
	}
	f.execs = append(f.execs, fakeExecCall{query: query, args: args})
	if len(f.execErrors) > 0 {
		err := f.execErrors[0]
		f.execErrors = f.execErrors[1:]
		return nil, err
	}
	if len(f.execResults) > 0 {
		result := f.execResults[0]
		f.execResults = f.execResults[1:]
		return result, nil
	}
	return fakeResult{}, nil
}

func (f *fakeExecQueryer) QueryContext(
	_ context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recordCallOrder {
		f.callOrder = append(f.callOrder, "query:"+query)
	}
	call := newFakeQueryCall(query, args)
	f.queries = append(f.queries, call)
	args = call.args

	// Route the per-scope deferred backfill fact query to a scope-keyed response
	// when configured, independent of FIFO order (issue #3710). args[2] is the $3
	// scope_id parameter.
	if f.deferredFactsByScope != nil && query == backfill.ListDeferredScopedRelationshipFactRecordsQuery {
		scopeID, _ := scopeIDFromDeferredFactArgs(args)
		return &queueFakeRows{rows: f.deferredFactsByScope[scopeID]}, nil
	}

	// The partition memo gate's batched lookup (issue #3624 Track 1 / B') always
	// resolves to "no memo rows" here, independent of FIFO order: existing
	// deferred-backfill fixtures model a fresh/bootstrap corpus with no prior
	// memo state, so every candidate partition is correctly a memo MISS and the
	// legacy full-load path this fake exercises is unaffected. A test that wants
	// to exercise a memo HIT constructs its own queryer instead of this shared
	// fake.
	if query == backfill.LookupDeferredBackfillPartitionMemosQuery {
		return &queueFakeRows{}, nil
	}

	// The #12701 remote-state reader scan answers "no reads" (see
	// remote_state_fakes_test.go).
	if isTerraformRemoteStateReaderScan(query) {
		return &queueFakeRows{}, nil
	}

	// The partition memo write's ArgoCD-bearing check (issue #3624 Track 1 / B')
	// always resolves to "no ArgoCD-bearing partitions" here, independent of
	// FIFO order: none of the shared fixture's facts carry an ArgoCD marker, so
	// every memo candidate is correctly non-ArgoCD-bearing and gets a memo row.
	// A test exercising the ArgoCD carve-out constructs its own queryer instead.
	if query == backfill.LookupArgoCDManifestScopeIndexQuery || query == backfill.ListArgoCDBearingPartitionsQuery {
		return &queueFakeRows{}, nil
	}

	// The version-1 key fallback probe (issue #10875) always resolves to zero
	// missing rows here, independent of FIFO order: fixtures model a corpus
	// whose sidecar state the loader path under test does not manage, so the
	// probe must not consume a scripted response staged for a later query.
	if query == backfill.DeferredRelationshipKeyFallbackProbeSQL {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// The open-retirement source-filter probe (issue #10822) resolves to
	// zero open retirements here, independent of FIFO order, for the same
	// reason as the fallback probe above.
	if query == backfill.OpenRepositoryRetirementsCountQuery {
		return &queueFakeRows{rows: [][]any{{int64(0)}}}, nil
	}

	// #11213 and #11215: a write whose rows-affected count falls short of the
	// attempt (fakeResult reports none, and ON CONFLICT DO NOTHING coalescing is
	// scripted the same way) runs one primary-key probe for a held row that
	// belongs to a different owner. The probe answers independent of FIFO order,
	// like the arms above, so it never consumes a response staged for a later
	// query: heldWorkItemRows when a test stages a collision, otherwise zero rows
	// (fixtures model no foreign owner).
	if query == heldWorkItemsQuery {
		return &queueFakeRows{rows: f.heldWorkItemRows}, nil
	}
	if strings.Contains(query, "JOIN fact_records AS f ON f.fact_id = t.fact_id") {
		return &queueFakeRows{}, nil
	}

	// #10876: the phase publish wakes parked phase_committed waits, on the
	// outer queryer when the caller passes no transaction. No waits are
	// parked in these fixtures, so the wake is a no-op (0, 0), independent
	// of FIFO order like the arms above: the wake must not consume a
	// scripted response staged for a later query. Matched by the
	// waiting-table name plus the reopen CTE so a genuinely unknown
	// statement still falls through to the error below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &queueFakeRows{rows: [][]any{{int64(0), int64(0)}}}, nil
	}

	// #11015: the projector Claim sweep wake lists parked generation_active
	// waits on terminal generations. No waits are parked in these fixtures,
	// so the probe answers zero keys, independent of FIFO order like the
	// arms above: it must not consume a scripted response staged for the
	// claim itself.
	if query == terminalGenerationActiveWaitKeysQuery {
		return &queueFakeRows{}, nil
	}

	// The fan-in's under-lock generation re-read (backfill.LoadActiveGenerationForScope)
	// is answered from the SAME rows the fixture already staged for the
	// corpus-wide backfill.ActiveRepositoryGenerationsQuery below, rather than from the
	// FIFO queue. That is the honest answer for a fake: the fan-in's question is
	// "is this scope still on the generation the batch committed against", and
	// the fixture's staged active-generation rows are that corpus's answer. It
	// also keeps every existing deferred-backfill fixture working without
	// staging an extra per-partition response, which fixtures could not do
	// deterministically anyway now that publication fans out concurrently.
	if query == staleFingerprintEntityIDsSQL || query == staleFingerprintBandEntityIDsSQL {
		return &queueFakeRows{rows: f.staleFingerprintRows[query]}, nil
	}
	if query == listContentFilePathsSQL {
		return &queueFakeRows{rows: f.contentFilePathRows}, nil
	}

	if strings.HasPrefix(query, backfill.ActiveScopeGenerationStateQuery) {
		rows := f.stagedActiveGenerationRow(args)
		if len(rows) == 0 {
			return &queueFakeRows{}, nil
		}
		return &queueFakeRows{rows: [][]any{{rows[0][0], "active"}}}, nil
	}
	if strings.HasPrefix(query, backfill.ActiveScopeGenerationQuery) {
		return &queueFakeRows{rows: f.stagedActiveGenerationRow(args)}, nil
	}

	if len(f.queryResponses) == 0 {
		if strings.Contains(query, "SELECT (SELECT count(*) FROM done) AS matched") {
			// #10879 phase 1: terminal statements (ack, fail/dead-letter,
			// retry, batch terminals) report the main-table match count
			// through QueryContext instead of RowsAffected. Before the
			// lane every statement ran under ExecContext, where this
			// fake defaulted success, so an unstaged terminal statement
			// answers matched=1. Tests asserting rejection or a zero
			// match stage an explicit count response, which the FIFO
			// branch above serves first.
			return &queueFakeRows{rows: [][]any{{int64(1)}}}, nil
		}
		if query == waitingSatisfiedQuery {
			// #10876: the set-aside re-check on a fake with no staged
			// provider state answers unsatisfied: the wait parks and the
			// provider wake (or a staged live test) reopens it later.
			return &queueFakeRows{rows: [][]any{{false}}}, nil
		}
		if isWorkflowCoordinatorStatusQuery(query) {
			return &queueFakeRows{}, nil
		}
		if query == semanticstore.SemanticExtractionObservabilityQuery ||
			query == semanticQueueDepthQuery ||
			query == semanticQueueOldestAgeQuery {
			return &queueFakeRows{}, nil
		}
		if strings.Contains(query, "INSERT INTO fact_records") && strings.Contains(query, "RETURNING fact_id") {
			// Default: every fact_id in the batch is accepted (no fencing
			// conflict). Tests simulating a fenced-out fact_id stage an explicit
			// queryResponses entry instead.
			return &queueFakeRows{rows: fakeAcceptedFactIDRows(args)}, nil
		}
		if query == updateSingleMetadataOnlyContentFileQuery {
			// Default: no stored row matches the incoming record, so the
			// metadata-only UPDATE touches nothing and the row falls through
			// to the guarded upsert. Tests simulating a lineage-only rewrite
			// stage an explicit queryResponses entry with the updated key.
			return &queueFakeRows{}, nil
		}
		return nil, fmt.Errorf("unexpected query: %s", query)
	}

	rows := f.queryResponses[0]
	f.queryResponses = f.queryResponses[1:]
	if rows.err != nil {
		return nil, rows.err
	}
	if query == backfill.ActiveRepositoryGenerationsQuery {
		// Remember the corpus's active generations so the fan-in's per-scope
		// re-read above can answer consistently with what the batches saw.
		f.stagedActiveGenerations = append(f.stagedActiveGenerations, rows.rows...)
	}

	return &rows, nil
}

func (f *fakeExecQueryer) stagedActiveGenerationRow(args []any) [][]any {
	if len(args) == 0 {
		return nil
	}
	scopeID, ok := args[0].(string)
	if !ok {
		return nil
	}
	for _, row := range f.stagedActiveGenerations {
		if len(row) < 3 {
			continue
		}
		if rowScope, ok := row[1].(string); ok && rowScope == scopeID {
			return [][]any{{row[2]}}
		}
	}
	return nil
}

func (r *queueFakeRows) Next() bool {
	return r.index < len(r.rows)
}

func (r *queueFakeRows) Scan(dest ...any) error {
	if r.index >= len(r.rows) {
		return errors.New("scan called without row")
	}
	row := fixtures.PadQueueFakeRow(r.rows[r.index], len(dest))
	if len(dest) != len(row) {
		return fmt.Errorf("scan destination count = %d, want %d", len(dest), len(row))
	}

	for i := range dest {
		switch target := dest[i].(type) {
		case *string:
			value, ok := row[i].(string)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want string", i, row[i])
			}
			*target = value
		case *bool:
			value, ok := row[i].(bool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want bool", i, row[i])
			}
			*target = value
		case *[]byte:
			value, ok := row[i].([]byte)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []byte", i, row[i])
			}
			*target = value
		case *time.Time:
			value, ok := row[i].(time.Time)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want time.Time", i, row[i])
			}
			*target = value
		case *int:
			value, ok := row[i].(int)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int", i, row[i])
			}
			*target = value
		case *int64:
			value, ok := row[i].(int64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want int64", i, row[i])
			}
			*target = value
		case *float64:
			value, ok := row[i].(float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want float64", i, row[i])
			}
			*target = value
		case *[]float64:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *array.Float64Array:
			value, ok := row[i].([]float64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want []float64", i, row[i])
			}
			*target = append((*target)[:0], value...)
		case *sql.NullString:
			value, ok := row[i].(sql.NullString)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullString", i, row[i])
			}
			*target = value
		case *sql.NullBool:
			value, ok := row[i].(sql.NullBool)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullBool", i, row[i])
			}
			*target = value
		case *sql.NullInt64:
			value, ok := row[i].(sql.NullInt64)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullInt64", i, row[i])
			}
			*target = value
		case *sql.NullTime:
			value, ok := row[i].(sql.NullTime)
			if !ok {
				return fmt.Errorf("row[%d] type = %T, want sql.NullTime", i, row[i])
			}
			*target = value
		default:
			return fmt.Errorf("unsupported scan target %T", dest[i])
		}
	}

	r.index++
	return nil
}

func (r *queueFakeRows) Err() error { return r.rowErr }

func (r *queueFakeRows) Close() error { return nil }

func ackProofSchemaCacheKey(dsn, variant string) string {
	return dsn + "\x00" + variant
}

func ackProofRandomHex(t testing.TB) string {
	t.Helper()
	var buf [6]byte
	if _, err := rand.Read(buf[:]); err != nil {
		t.Fatalf("generate ACK proof schema suffix: %v", err)
	}
	return hex.EncodeToString(buf[:])
}

// createAckProofSchemaSlot creates one schema slot for (dsn, variant).
func createAckProofSchemaSlot(
	t *testing.T,
	dsn string,
	variant string,
	apply func(context.Context, *sql.DB) error,
) *ackProofSchemaSlot {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	adminDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open ACK proof cache admin database: %v", err)
	}
	adminDB.SetMaxOpenConns(2)
	adminDB.SetMaxIdleConns(1)
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping ACK proof cache admin database: %v", err)
	}

	suffix := ackProofRandomHex(t)
	slot := &ackProofSchemaSlot{
		dsn:            dsn,
		variant:        variant,
		workSchema:     fmt.Sprintf("eshu_ack_cache_%s_%s", variant, suffix),
		baselineSchema: fmt.Sprintf("eshu_ack_base_%s_%s", variant, suffix),
		adminDB:        adminDB,
	}
	cleanupOnFailure := func() {
		_ = slot.drop()
	}

	postgresproof.InstallTrigramExtension(ctx, t, adminDB)
	for _, schema := range []string{slot.workSchema, slot.baselineSchema} {
		if _, err := adminDB.ExecContext(ctx, "CREATE SCHEMA "+quoteSQLIdentifier(schema)); err != nil {
			cleanupOnFailure()
			t.Fatalf("create ACK proof cache schema %s: %v", schema, err)
		}
	}

	buildDB, err := sql.Open("pgx", activeOCIWarningIndexSchemaDSN(t, dsn, slot.workSchema))
	if err != nil {
		cleanupOnFailure()
		t.Fatalf("open ACK proof cache build handle: %v", err)
	}
	buildDB.SetMaxOpenConns(2)
	buildDB.SetMaxIdleConns(2)
	if err := buildDB.PingContext(ctx); err != nil {
		_ = buildDB.Close()
		cleanupOnFailure()
		t.Fatalf("ping ACK proof cache build handle: %v", err)
	}
	if err := apply(ctx, buildDB); err != nil {
		_ = buildDB.Close()
		cleanupOnFailure()
		t.Fatalf("bootstrap ACK proof cache schema (%s): %v", variant, err)
	}
	if err := buildDB.Close(); err != nil {
		cleanupOnFailure()
		t.Fatalf("close ACK proof cache build handle: %v", err)
	}

	if err := slot.captureBaseline(ctx); err != nil {
		cleanupOnFailure()
		t.Fatalf("capture ACK proof cache baseline (%s): %v", variant, err)
	}
	return slot
}

func captureAckProofCatalogFingerprint(ctx context.Context, q ackProofSQLQueryer, schema string) (string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT kind, entry
FROM (
	SELECT 'relation' AS kind,
	       format('%s kind=%s persist=%s rls=%s/%s opts=%s acl=%s owner=%s',
	              c.relname, c.relkind, c.relpersistence, c.relrowsecurity, c.relforcerowsecurity,
	              coalesce(c.reloptions::text, ''), coalesce(c.relacl::text, ''), pg_get_userbyid(c.relowner)) AS entry
	FROM pg_class AS c
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'column' AS kind,
	       format('%s.%s #%s %s notnull=%s default=%s ident=%s gen=%s coll=%s acl=%s opts=%s storage=%s',
	              c.relname, a.attname, a.attnum, format_type(a.atttypid, a.atttypmod), a.attnotnull,
	              coalesce(pg_get_expr(d.adbin, d.adrelid), ''), a.attidentity, a.attgenerated,
	              a.attcollation::regcollation, coalesce(a.attacl::text, ''),
	              coalesce((SELECT array_agg(opt ORDER BY opt) FROM unnest(a.attoptions) AS opt WHERE opt !~ '^pg_attver=[0-9]+$')::text, ''),
	              a.attstorage) AS entry
	FROM pg_attribute AS a
	JOIN pg_class AS c ON c.oid = a.attrelid
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	LEFT JOIN pg_attrdef AS d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
	WHERE n.nspname = $1
	  AND a.attnum > 0
	  AND NOT a.attisdropped
	UNION ALL
	SELECT 'index' AS kind,
	       format('%s valid=%s ready=%s live=%s opts=%s',
	              pg_get_indexdef(i.indexrelid), i.indisvalid, i.indisready, i.indislive,
	              coalesce(ic.reloptions::text, '')) AS entry
	FROM pg_index AS i
	JOIN pg_class AS ic ON ic.oid = i.indexrelid
	JOIN pg_namespace AS n ON n.oid = ic.relnamespace
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'constraint' AS kind,
	       format('%s %s %s validated=%s',
	              coalesce(rel.relname, ''), con.conname, pg_get_constraintdef(con.oid), con.convalidated) AS entry
	FROM pg_constraint AS con
	JOIN pg_namespace AS n ON n.oid = con.connamespace
	LEFT JOIN pg_class AS rel ON rel.oid = con.conrelid
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'function' AS kind,
	       format('%s(%s) md5=%s secdef=%s lang=%s config=%s acl=%s owner=%s vol=%s',
	              p.proname, pg_get_function_identity_arguments(p.oid), md5(p.prosrc), p.prosecdef,
	              l.lanname, coalesce(p.proconfig::text, ''), coalesce(p.proacl::text, ''),
	              pg_get_userbyid(p.proowner), p.provolatile) AS entry
	FROM pg_proc AS p
	JOIN pg_namespace AS n ON n.oid = p.pronamespace
	JOIN pg_language AS l ON l.oid = p.prolang
	WHERE n.nspname = $1
	UNION ALL
	SELECT 'trigger' AS kind,
	       format('%s %s enabled=%s', c.relname, pg_get_triggerdef(t.oid), t.tgenabled) AS entry
	FROM pg_trigger AS t
	JOIN pg_class AS c ON c.oid = t.tgrelid
	JOIN pg_namespace AS n ON n.oid = c.relnamespace
	WHERE n.nspname = $1
	  AND NOT t.tgisinternal
	UNION ALL
	SELECT 'policy' AS kind,
	       format('%s %s cmd=%s permissive=%s roles=%s qual=%s check=%s',
	              tablename, policyname, cmd, permissive, roles::text,
	              coalesce(qual, ''), coalesce(with_check, '')) AS entry
	FROM pg_policies
	WHERE schemaname = $1
	UNION ALL
	SELECT 'type' AS kind,
	       format('%s %s %s',
	              t.typname, t.typtype,
	              coalesce((SELECT string_agg(e.enumlabel, ',' ORDER BY e.enumsortorder) FROM pg_enum AS e WHERE e.enumtypid = t.oid), '')) AS entry
	FROM pg_type AS t
	JOIN pg_namespace AS n ON n.oid = t.typnamespace
	WHERE n.nspname = $1
	  AND t.typtype IN ('e', 'd')
	UNION ALL
	SELECT 'sequence' AS kind,
	       format('%s %s start=%s inc=%s min=%s max=%s cycle=%s cache=%s',
	              sequencename, data_type, start_value, increment_by, min_value, max_value, cycle, cache_size) AS entry
	FROM pg_sequences
	WHERE schemaname = $1
) AS catalog_surface
ORDER BY kind, entry
`, schema)
	if err != nil {
		return "", fmt.Errorf("query catalog fingerprint for %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()

	h := sha256.New()
	for rows.Next() {
		var kind, entry string
		if err := rows.Scan(&kind, &entry); err != nil {
			return "", fmt.Errorf("scan catalog fingerprint row: %w", err)
		}
		_, _ = h.Write([]byte(kind))
		_, _ = h.Write([]byte{'\t'})
		_, _ = h.Write([]byte(entry))
		_, _ = h.Write([]byte{'\n'})
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("iterate catalog fingerprint rows: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type ackProofSQLQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func listAckProofSchemaUserTables(ctx context.Context, q ackProofSQLQueryer, schema string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT c.relname
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind IN ('r', 'p')
  AND NOT c.relispartition
  AND c.relname <> 'eshu_schema_migrations'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list user tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan user table name: %w", err)
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listAckProofTruncateTriggerTables(ctx context.Context, q ackProofSQLQueryer, schema string) ([]string, error) {
	rows, err := q.QueryContext(ctx, `
SELECT DISTINCT c.relname
FROM pg_trigger AS t
JOIN pg_class AS c ON c.oid = t.tgrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND NOT t.tgisinternal
  AND pg_get_triggerdef(t.oid) ~* '\yTRUNCATE\y'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list ON TRUNCATE trigger tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan ON TRUNCATE trigger table: %w", err)
		}
		tables = append(tables, name)
	}
	return tables, rows.Err()
}

func listAckProofNonEmptyTables(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	tables []string,
) ([]string, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	// Check all tables in one round trip via UNION ALL of EXISTS probes.
	parts := make([]string, len(tables))
	for i, tbl := range tables {
		parts[i] = fmt.Sprintf(
			"SELECT %d AS ord, EXISTS (SELECT 1 FROM %s.%s LIMIT 1) AS has_rows",
			i,
			quoteSQLIdentifier(schema),
			quoteSQLIdentifier(tbl),
		)
	}
	rows, err := q.QueryContext(ctx, strings.Join(parts, " UNION ALL "))
	if err != nil {
		return nil, fmt.Errorf("probe non-empty tables in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var nonEmpty []string
	for rows.Next() {
		var ord int
		var hasRows bool
		if err := rows.Scan(&ord, &hasRows); err != nil {
			return nil, fmt.Errorf("scan table non-empty probe: %w", err)
		}
		if hasRows {
			nonEmpty = append(nonEmpty, tables[ord])
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(nonEmpty)
	return nonEmpty, nil
}

func listAckProofFKEdges(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	tables []string,
) ([]ackProofFKEdge, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	tableSet := make(map[string]struct{}, len(tables))
	for _, tbl := range tables {
		tableSet[tbl] = struct{}{}
	}
	rows, err := q.QueryContext(ctx, `
SELECT child.relname, parent.relname
FROM pg_constraint AS con
JOIN pg_namespace AS ns ON ns.oid = con.connamespace
JOIN pg_class AS child ON child.oid = con.conrelid
JOIN pg_class AS parent ON parent.oid = con.confrelid
JOIN pg_namespace AS parent_ns ON parent_ns.oid = parent.relnamespace
WHERE con.contype = 'f'
  AND ns.nspname = $1
  AND parent_ns.nspname = $1
ORDER BY child.relname, parent.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list FK edges in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var edges []ackProofFKEdge
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			return nil, fmt.Errorf("scan FK edge: %w", err)
		}
		if _, ok := tableSet[child]; !ok {
			continue
		}
		if _, ok := tableSet[parent]; !ok {
			continue
		}
		edges = append(edges, ackProofFKEdge{child: child, parent: parent})
	}
	return edges, rows.Err()
}

func listAckProofInsertableColumns(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
	table string,
) (columns []string, hasAlwaysIdentity bool, err error) {
	rows, err := q.QueryContext(ctx, `
SELECT a.attname, a.attidentity
FROM pg_attribute AS a
JOIN pg_class AS c ON c.oid = a.attrelid
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relname = $2
  AND a.attnum > 0
  AND NOT a.attisdropped
  AND a.attgenerated = ''
ORDER BY a.attnum
`, schema, table)
	if err != nil {
		return nil, false, fmt.Errorf("list columns for %s.%s: %w", schema, table, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var name, identity string
		if err := rows.Scan(&name, &identity); err != nil {
			return nil, false, fmt.Errorf("scan column for %s.%s: %w", schema, table, err)
		}
		columns = append(columns, name)
		if identity == "a" {
			hasAlwaysIdentity = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(columns) == 0 {
		return nil, false, fmt.Errorf("no insertable columns found for %s.%s", schema, table)
	}
	return columns, hasAlwaysIdentity, nil
}

func captureAckProofSequences(
	ctx context.Context,
	q ackProofSQLQueryer,
	schema string,
) ([]ackProofSequenceBaseline, error) {
	rows, err := q.QueryContext(ctx, `
SELECT c.relname
FROM pg_class AS c
JOIN pg_namespace AS n ON n.oid = c.relnamespace
WHERE n.nspname = $1
  AND c.relkind = 'S'
ORDER BY c.relname
`, schema)
	if err != nil {
		return nil, fmt.Errorf("list sequences in %s: %w", schema, err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan sequence name: %w", err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	seqs := make([]ackProofSequenceBaseline, 0, len(names))
	for _, name := range names {
		var lastVal int64
		var isCalled bool
		query := fmt.Sprintf("SELECT last_value, is_called FROM %s.%s", quoteSQLIdentifier(schema), quoteSQLIdentifier(name))
		if err := q.QueryRowContext(ctx, query).Scan(&lastVal, &isCalled); err != nil {
			return nil, fmt.Errorf("read sequence state %s.%s: %w", schema, name, err)
		}
		seqs = append(seqs, ackProofSequenceBaseline{
			name:      name,
			lastValue: lastVal,
			isCalled:  isCalled,
		})
	}
	return seqs, nil
}

// orderAckProofSeededTables returns tables sorted so every FK parent precedes
// its child, breaking ties alphabetically. Self-references are ignored. Any
// cycle returns an error so callers never attempt a broken insert order.
func orderAckProofSeededTables(tables []string, edges []ackProofFKEdge) ([]string, error) {
	unique := make([]string, 0, len(tables))
	seen := make(map[string]struct{}, len(tables))
	for _, tbl := range tables {
		if _, ok := seen[tbl]; ok {
			continue
		}
		seen[tbl] = struct{}{}
		unique = append(unique, tbl)
	}

	sort.Strings(unique)

	inDegree := make(map[string]int, len(unique))
	children := make(map[string][]string, len(unique))
	edgeSeen := map[ackProofFKEdge]struct{}{}
	for _, edge := range edges {
		if edge.child == edge.parent {
			continue
		}
		if _, ok := seen[edge.child]; !ok {
			continue
		}
		if _, ok := seen[edge.parent]; !ok {
			continue
		}
		if _, dup := edgeSeen[edge]; dup {
			continue
		}
		edgeSeen[edge] = struct{}{}
		children[edge.parent] = append(children[edge.parent], edge.child)
		inDegree[edge.child]++
	}
	for parent := range children {
		sort.Strings(children[parent])
	}

	ready := make([]string, 0, len(unique))
	for _, tbl := range unique {
		if inDegree[tbl] == 0 {
			ready = append(ready, tbl)
		}
	}

	ordered := make([]string, 0, len(unique))
	for len(ready) > 0 {
		curr := ready[0]
		ready = ready[1:]
		ordered = append(ordered, curr)
		for _, child := range children[curr] {
			inDegree[child]--
			if inDegree[child] == 0 {
				idx, _ := slices.BinarySearch(ready, child)
				ready = slices.Insert(ready, idx, child)
			}
		}
	}
	if len(ordered) != len(unique) {
		var cycle []string
		for _, tbl := range unique {
			if inDegree[tbl] > 0 {
				cycle = append(cycle, tbl)
			}
		}
		return nil, fmt.Errorf("seeded table FK cycle prevents deterministic restore: %s", strings.Join(cycle, ", "))
	}
	return ordered, nil
}

func buildAckProofSeedRestoreSQL(workSchema, baselineSchema string, tbl ackProofSeededTable) string {
	cols := make([]string, len(tbl.columns))
	for i, col := range tbl.columns {
		cols[i] = quoteSQLIdentifier(col)
	}
	colList := strings.Join(cols, ", ")
	override := ""
	if tbl.hasAlwaysIdentity {
		override = " OVERRIDING SYSTEM VALUE"
	}
	return fmt.Sprintf(
		"INSERT INTO %s.%s (%s)%s SELECT %s FROM %s.%s",
		quoteSQLIdentifier(workSchema),
		quoteSQLIdentifier(tbl.name),
		colList,
		override,
		colList,
		quoteSQLIdentifier(baselineSchema),
		quoteSQLIdentifier(tbl.name),
	)
}

func quoteSQLIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

type ackProofFKEdge struct {
	child  string
	parent string
}

type ackProofSeededTable struct {
	name              string
	columns           []string
	hasAlwaysIdentity bool
}

type ackProofSequenceBaseline struct {
	name      string
	lastValue int64
	isCalled  bool
}

func activeOCIWarningIndexSchemaDSN(t *testing.T, dsn string, schema string) string {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse warning-index proof DSN: %v", err)
	}
	query := parsed.Query()
	query.Set("search_path", schema+",public")
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func fakeAcceptedFactIDRows(args []any) [][]any {
	rows := make([][]any, 0, len(args)/columnsPerFactRow)
	for off := 0; off < len(args); off += columnsPerFactRow {
		rows = append(rows, []any{args[off].(string)})
	}
	return rows
}

type fakeReadOnlyRepeatableReadTransaction struct {
	parent *fakeExecQueryer
}

type instrumentedTestResult struct{}

func (f *instrumentedTestResult) LastInsertId() (int64, error) { return 0, nil }
func (f *instrumentedTestResult) RowsAffected() (int64, error) { return 1, nil }

// instrumentedTestRows implements Rows.
func isTerraformRemoteStateReaderScan(query string) bool {
	return strings.Contains(query, `@> '[{"data_type": "terraform_remote_state"}]'`)
}

func isWorkflowCoordinatorStatusQuery(query string) bool {
	return strings.Contains(query, "FROM collector_instances") ||
		strings.Contains(query, "FROM workflow_runs") ||
		strings.Contains(query, "FROM workflow_work_items") ||
		strings.Contains(query, "JOIN workflow_work_items") ||
		strings.Contains(query, "FROM workflow_run_completeness") ||
		strings.Contains(query, "FROM workflow_claims") ||
		strings.Contains(query, "FROM aws_scan_status") ||
		strings.Contains(query, "FROM collector_generation_dead_letters") ||
		isTerraformStateAdminQuery(query)
}

func newFakeQueryCall(query string, args []any) fakeQueryCall {
	call := fakeQueryCall{query: query, args: args}
	if len(args) > 0 {
		if mode, ok := args[0].(pgx.QueryExecMode); ok {
			call.execMode = mode
			call.hasExecMode = true
			call.args = args[1:]
		}
	}
	return call
}

func openActiveOCIWarningIndexProofDB(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open warning-index proof database: %v", err)
	}
	db.SetMaxOpenConns(2)
	db.SetMaxIdleConns(2)
	t.Cleanup(func() { _ = db.Close() })
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatalf("ping warning-index proof database: %v", err)
	}
	return db
}

func scopeIDFromDeferredFactArgs(args []any) (string, bool) {
	if len(args) < 3 {
		return "", false
	}
	scopeID, ok := args[2].(string)
	return scopeID, ok
}

const semanticQueueDepthQuery = `
SELECT 'semantic_extraction' AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
GROUP BY status
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       status,
       COUNT(*)::BIGINT AS count
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain, status
ORDER BY queue, status
`

const semanticQueueOldestAgeQuery = `
SELECT 'semantic_extraction' AS queue,
       GREATEST(
         COALESCE(
           EXTRACT(
             EPOCH FROM (
               $1 - MIN(created_at)
                 FILTER (WHERE status IN ('pending', 'claimed', 'retrying')
                         AND provider_job = true)
             )
           ),
           0
         ),
         0
       ) AS oldest_age_seconds
FROM semantic_extraction_jobs
WHERE status IN ('pending', 'claimed', 'retrying')
  AND provider_job = true
HAVING COUNT(*) > 0
UNION ALL
SELECT 'cross_scope_completion.' || producer_domain AS queue,
       GREATEST(
         COALESCE(EXTRACT(EPOCH FROM ($1 - MIN(created_at))), 0),
         0
       ) AS oldest_age_seconds
FROM cross_scope_completion_events
WHERE status IN ('pending', 'claimed', 'running', 'retrying')
GROUP BY producer_domain
HAVING COUNT(*) > 0
`

func (f *instrumentedTestRows) Next() bool        { return false }
func (f *instrumentedTestRows) Scan(...any) error { return nil }
func (f *instrumentedTestRows) Err() error        { return nil }
func (f *instrumentedTestRows) Close() error      { f.closed = true; return nil }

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

func isTerraformStateAdminQuery(query string) bool {
	return strings.Contains(query, "FROM ranked_generations") ||
		strings.Contains(query, "FROM warning_rows")
}

func (tx *fakeReadOnlyRepeatableReadTransaction) QueryContext(
	ctx context.Context,
	query string,
	args ...any,
) (db.Rows, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionQueryCalls++
	tx.parent.mu.Unlock()
	return tx.parent.QueryContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) ExecContext(
	ctx context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	tx.parent.mu.Lock()
	tx.parent.transactionExecCalls++
	tx.parent.mu.Unlock()
	return tx.parent.ExecContext(ctx, query, args...)
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Commit() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionCommitCalls++
	return tx.parent.transactionCommitErr
}

func (tx *fakeReadOnlyRepeatableReadTransaction) Rollback() error {
	tx.parent.mu.Lock()
	defer tx.parent.mu.Unlock()
	tx.parent.transactionRollbackCalls++
	return tx.parent.transactionRollbackErr
}

const (
	staleFingerprintEntityIDsSQL             = contentstore.StaleFingerprintEntityIDsSQL
	staleFingerprintBandEntityIDsSQL         = contentstore.StaleFingerprintBandEntityIDsSQL
	listContentFilePathsSQL                  = contentstore.ListContentFilePathsSQL
	updateSingleMetadataOnlyContentFileQuery = contentstore.UpdateSingleMetadataOnlyContentFileQuery
	contentEntityBatchSize                   = contentstore.ContentEntityBatchSize
	upsertContentEntityBatchPrefix           = contentstore.UpsertContentEntityBatchPrefix
	upsertContentEntityBatchSuffix           = contentstore.UpsertContentEntityBatchSuffix
)

const (
	// columnsPerFactRow is the number of columns in the fact_records INSERT:
	// the 17 content columns plus domain_family (#11944) appended last. The
	// conflict clause deliberately leaves domain_family out of DO UPDATE SET
	// (it is a pure function of fact_kind), so a cross-family kind change on
	// an existing row fails closed on the 506 CHECK instead of moving leaves.
	columnsPerFactRow = pgshared.ColumnsPerFactRow
)

func (f *fakeBeginnerExecQueryer) Begin(context.Context) (db.Transaction, error) {
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	return &fakeTransaction{owner: f}, nil
}

type fakeTransaction struct {
	owner *fakeBeginnerExecQueryer
}

func (tx *fakeTransaction) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return tx.owner.ExecContext(ctx, query, args...)
}

func (tx *fakeTransaction) QueryContext(ctx context.Context, query string, args ...any) (db.Rows, error) {
	return tx.owner.QueryContext(ctx, query, args...)
}

func (tx *fakeTransaction) Commit() error {
	if tx.owner.commitErr != nil {
		return tx.owner.commitErr
	}
	tx.owner.committed = true
	return nil
}

func (tx *fakeTransaction) Rollback() error {
	tx.owner.rolledBack = true
	return nil
}

type replay10862Row struct {
	domain   reducercontract.Domain
	status   string
	attempts int
}

// replay10862Mix is the measured QA waiting mix. The advisory rows are the
// vulnerability burst the issue requires (advisory_group_projection =
// vulnerability-advisory projection; 982 of its 1,707 rows retrying).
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
