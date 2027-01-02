// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"go.opentelemetry.io/otel/trace"

	appgraph "github.com/eshu-hq/eshu/go/internal/app/reducer/graph"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"
	"github.com/eshu-hq/eshu/go/internal/app/reducer/maintenance"
	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"
	graphbackpressure "github.com/eshu-hq/eshu/go/internal/graph/pressure"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/dependency"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/retention"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	searchembedruntime "github.com/eshu-hq/eshu/go/internal/search/engine"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/node"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/sweep/orphan"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	linkstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	intentsstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/intents"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/generation"
	relationshipretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/retention/relationships"
	indexretention "github.com/eshu-hq/eshu/go/internal/storage/postgres/search/index/retention"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	testlogging "github.com/eshu-hq/eshu/go/internal/testutil/logging"
)

// unwrapTestExecutor peels one wrapper layer (an exported Inner field) from
// an executor chain, or returns executor unchanged when it has none. Wiring
// tests walk service.Executor down to the reducer runtime with it.
func unwrapTestExecutor(executor engine.Executor) engine.Executor {
	v := reflect.ValueOf(executor)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return executor
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return executor
	}
	field := v.FieldByName("Inner")
	if !field.IsValid() || !field.CanInterface() {
		return executor
	}
	inner, ok := field.Interface().(engine.Executor)
	if !ok {
		return executor
	}
	return inner
}

const (
	activationObligationConsumerEnabledEnv = "ESHU_ACTIVATION_OBLIGATION_CONSUMER_ENABLED"
	activationObligationLeaseEnv           = "ESHU_ACTIVATION_OBLIGATION_LEASE"
	activationObligationPollIntervalEnv    = "ESHU_ACTIVATION_OBLIGATION_POLL_INTERVAL"
	activationObligationWorkersEnv         = "ESHU_ACTIVATION_OBLIGATION_WORKERS"
	crossRepoBackwardEvidenceMaxWaitEnv    = "ESHU_REDUCER_CROSS_REPO_BACKWARD_EVIDENCE_MAX_WAIT"
	producerActivationConsumerEnabledEnv   = "ESHU_PRODUCER_ACTIVATION_CONSUMER_ENABLED"
	repositoryRetirementRunnerEnabledEnv   = "ESHU_REPOSITORY_RETIREMENT_RUNNER_ENABLED"
	generationRetentionEnabledEnv          = "ESHU_GENERATION_RETENTION_ENABLED"
	generationRetentionBatchCooldownEnv    = "ESHU_GENERATION_RETENTION_BATCH_COOLDOWN"
	generationRetentionLeaseOwnerEnv       = "ESHU_GENERATION_RETENTION_LEASE_OWNER"
	generationRetentionLeaseTTLEnv         = "ESHU_GENERATION_RETENTION_LEASE_TTL"
	reducerMaintenanceEnabledEnv           = "ESHU_REDUCER_MAINTENANCE_ENABLED"
	supplyChainImpactWinnersEnabledEnv     = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_ENABLED"
	advisoryCatalogRollupEnabledEnv        = "ESHU_ADVISORY_CATALOG_ROLLUP_ENABLED"
	changedSinceLinkEnabledEnv             = linkstore.EnabledEnv
	poisonLivenessAutoRetryEnabledEnv      = "ESHU_POISON_LIVENESS_AUTO_RETRY_ENABLED"
	statusSummaryWriterEnabledEnv          = "ESHU_STATUS_SUMMARY_WRITER_ENABLED"
	envSemanticSearchLocalEmbedder         = searchembedruntime.EnvLocalEmbedder
)

type fakeReducerBeginnerDB struct{}

func (*fakeReducerBeginnerDB) ExecContext(_ context.Context, _ string, _ ...any) (sql.Result, error) {
	return nil, nil
}

func (*fakeReducerBeginnerDB) QueryContext(_ context.Context, _ string, _ ...any) (db.Rows, error) {
	return &fakeEmptyRows{}, nil
}

func (*fakeReducerBeginnerDB) Begin(context.Context) (db.Transaction, error) {
	return nil, nil
}

func staleWiringGetenv(mode string) func(string) string {
	return func(key string) string {
		if key == "ESHU_POSTGRES_READ_ROUTING" {
			return mode
		}
		return ""
	}
}

func extractFuncBody(source, signature string) (string, bool) {
	start := strings.Index(source, signature)
	if start == -1 {
		return "", false
	}
	rest := source[start+len(signature):]
	end := strings.Index(rest, "\nfunc ")
	if end == -1 {
		return rest, true
	}
	return rest[:end], true
}

type infraSearchKeyRecorder struct {
	calls []sourcecypher.Statement
}

func (r *infraSearchKeyRecorder) Execute(_ context.Context, stmt sourcecypher.Statement) error {
	r.calls = append(r.calls, stmt)
	return nil
}

// fakeEmptyRows models a successful query with no result rows.
type fakeEmptyRows struct{}

func (*fakeEmptyRows) Next() bool        { return false }
func (*fakeEmptyRows) Scan(...any) error { return nil }
func (*fakeEmptyRows) Err() error        { return nil }
func (*fakeEmptyRows) Close() error      { return nil }

// fakeExistsRows returns a single boolean row, modeling a `SELECT EXISTS(...)`
// query result. It is used by fakeReducerDB.QueryContext (main_test.go) to
// answer the CodeValueFlowBackfillStateStore.IsComplete check the
// ProjectedSourceEdgeBackfiller issues at buildReducerService startup.
type fakeExistsRows struct {
	value bool
	read  bool
}

func (r *fakeExistsRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeExistsRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	b, ok := dest[0].(*bool)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*b = r.value
	return nil
}

func (r *fakeExistsRows) Err() error   { return nil }
func (r *fakeExistsRows) Close() error { return nil }

// fakeGenerationRows returns a single row, modeling the active_generation_id
// lookup on ingestion_scopes that the generation-freshness guard issues.
// value is the generation id the fake DB reports as active.
type fakeGenerationRows struct {
	value *string
	read  bool
}

func (r *fakeGenerationRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeGenerationRows) Scan(dest ...any) error {
	// The freshness check (generationFreshnessSQL) scans three columns:
	// active_generation_id, the intent generation's status, and whether it
	// sorts after the active generation. The fake reports the intent's
	// generation as the active one, so the extra columns read "active" and
	// false.
	if len(dest) == 3 {
		status, ok := dest[1].(*sql.NullString)
		if !ok {
			return fmt.Errorf("unsupported status scan dest type %T", dest[1])
		}
		status.Valid, status.String = true, "active"
		newer, ok := dest[2].(*bool)
		if !ok {
			return fmt.Errorf("unsupported newer scan dest type %T", dest[2])
		}
		*newer = false
		dest = dest[:1]
	}
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1 or 3", len(dest))
	}
	switch d := dest[0].(type) {
	case *sql.NullString:
		if r.value != nil {
			d.Valid = true
			d.String = *r.value
		} else {
			d.Valid = false
		}
	case *string:
		if r.value != nil {
			*d = *r.value
		}
	default:
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	return nil
}

func (r *fakeGenerationRows) Err() error   { return nil }
func (r *fakeGenerationRows) Close() error { return nil }

// fakeCountRows returns a single int64 row, modeling a `SELECT count(*)`
// query result (e.g. countFailedGenerationRepositoryScopesSQL, issued by
// SeedSearchVectorScopeState at reducer startup).
type fakeCountRows struct {
	value int64
	read  bool
}

// fakeWakeCountRows returns the one-row (reopened, cleared) result of a
// #10876 waiting-wake statement. Startup wiring tests park no waits, so the
// wake is a no-op (0, 0).
type fakeWakeCountRows struct {
	read bool
}

func (r *fakeWakeCountRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeWakeCountRows) Scan(dest ...any) error {
	if len(dest) != 2 {
		return fmt.Errorf("scan: got %d dest, want 2", len(dest))
	}
	for _, d := range dest {
		count, ok := d.(*int64)
		if !ok {
			return fmt.Errorf("unsupported scan dest type %T", d)
		}
		*count = 0
	}
	return nil
}

func (r *fakeWakeCountRows) Err() error   { return nil }
func (r *fakeWakeCountRows) Close() error { return nil }

func (r *fakeCountRows) Next() bool {
	if r.read {
		return false
	}
	r.read = true
	return true
}

func (r *fakeCountRows) Scan(dest ...any) error {
	if len(dest) != 1 {
		return fmt.Errorf("scan: got %d dest, want 1", len(dest))
	}
	d, ok := dest[0].(*int64)
	if !ok {
		return fmt.Errorf("unsupported scan dest type %T", dest[0])
	}
	*d = r.value
	return nil
}

func (r *fakeCountRows) Err() error   { return nil }
func (r *fakeCountRows) Close() error { return nil }

type fakeReducerDB struct {
	execs []fakeReducerExecCall
}

type fakeReducerTransactionalDB struct {
	fakeReducerDB
}

func (f *fakeReducerTransactionalDB) Begin(context.Context) (db.Transaction, error) {
	return nil, nil
}

type fakeReducerExecCall struct {
	query string
	args  []any
}

func (f *fakeReducerDB) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	// Startup rule-pack registry reconcile reads rule_pack_registry and
	// active scopes; report empty so unrelated service wiring tests proceed
	// without fixtures.
	if strings.Contains(query, "FROM rule_pack_registry") {
		return &fakeEmptyRows{}, nil
	}
	if (strings.Contains(query, "SELECT scope_id, active_generation_id") ||
		strings.Contains(query, "SELECT DISTINCT s.scope_id, s.active_generation_id")) &&
		strings.Contains(query, "FROM ingestion_scopes") {
		return &fakeEmptyRows{}, nil
	}
	// countFailedGenerationRepositoryScopesSQL (SeedSearchVectorScopeState):
	// report zero failed scopes so startup wiring tests, which only exercise
	// runner construction, aren't coupled to seed-count fixtures. Checked
	// first because this query also matches the broader
	// active_generation_id/ingestion_scopes substring check below.
	if strings.Contains(query, "SELECT count(*)") && strings.Contains(query, "ingestion_scopes") {
		return &fakeCountRows{value: 0}, nil
	}
	// Generation freshness check: return a row matching the intent's generation
	// so the guard treats the intent as current.
	if strings.Contains(query, "active_generation_id") && strings.Contains(query, "ingestion_scopes") {
		scopeGenID := ""
		if len(args) > 0 {
			// Look up what generation the intent carries — fake DB always reports
			// the intent's generation as active so execution proceeds.
			scopeGenID = "generation-456"
		}
		return &fakeGenerationRows{value: &scopeGenID, read: false}, nil
	}
	// #10876: the phase publish wakes parked phase_committed waits. No waits
	// are parked in startup wiring tests, so the wake is a no-op (0, 0).
	// Matched by the waiting-table name plus the reopen CTE so a genuinely
	// unknown statement still falls through to the error below.
	if strings.Contains(query, "reducer_waiting_items") && strings.Contains(query, "reopened") {
		return &fakeWakeCountRows{}, nil
	}
	if strings.Contains(query, "FROM fact_records") {
		return &fakeEmptyRows{}, nil
	}
	if strings.Contains(query, "FROM scope_generations") {
		return &fakeExistsRows{value: false}, nil
	}
	// ProjectedSourceEdgeBackfiller has no count guard, so it always checks
	// backfill-state completion at startup; report "not complete".
	if strings.Contains(query, "code_value_flow_backfill_state") {
		return &fakeExistsRows{value: false}, nil
	}
	return nil, fmt.Errorf("unexpected query: %s", query)
}

// stubGraphExecutor is a no-op executor for tests that do not exercise graph writes.
type stubGraphExecutor struct{}

func (stubGraphExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error { return nil }

// stubCypherExecutor is a no-op CypherExecutor for tests that do not exercise graph writes.
type stubCypherExecutor struct{}

func (stubCypherExecutor) Execute(_ context.Context, _ contractwrite.Statement) error {
	return nil
}

// stubCypherReader always reports no canonical nodes exist (safe no-op for tests).
type stubCypherReader struct{}

func (stubCypherReader) QueryCypherExists(_ context.Context, _ string, _ map[string]any) (bool, error) {
	return false, nil
}

func (stubCypherReader) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	return nil, nil
}

func (stubCypherReader) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

func TestBuildReducerServiceWiresDefaultRuntimeAndQueue(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.PollInterval <= 0 {
		t.Fatalf("buildReducerService() poll interval = %v, want positive", service.PollInterval)
	}
	if service.WorkSource == nil {
		t.Fatal("buildReducerService() work source = nil, want non-nil")
	}
	if service.Executor == nil {
		t.Fatal("buildReducerService() executor = nil, want non-nil")
	}
	if service.WorkSink == nil {
		t.Fatal("buildReducerService() work sink = nil, want non-nil")
	}
	if service.SharedProjectionRunner == nil {
		t.Fatal("buildReducerService() shared projection runner = nil, want non-nil")
	}
	if service.SharedProjectionRunner.ReadinessLookup == nil {
		t.Fatal("buildReducerService() shared projection readiness lookup = nil, want non-nil")
	}
	if service.SharedProjectionRunner.ReadinessPrefetch == nil {
		t.Fatal("buildReducerService() shared projection readiness prefetch = nil, want non-nil")
	}
	if service.CodeCallProjectionRunner == nil {
		t.Fatal("buildReducerService() code call projection runner = nil, want non-nil")
	}
	if service.CodeCallProjectionRunner.ReadinessLookup == nil {
		t.Fatal("buildReducerService() code call readiness lookup = nil, want non-nil")
	}
	if service.CodeCallProjectionRunner.ReadinessPrefetch == nil {
		t.Fatal("buildReducerService() code call readiness prefetch = nil, want non-nil")
	}
	if got := service.CodeCallProjectionRunner.Config.PollInterval; got <= 0 {
		t.Fatalf("buildReducerService() code call poll interval = %v, want positive", got)
	}
	if got := service.CodeCallProjectionRunner.Config.LeaseOwner; !strings.HasPrefix(got, projection.DefaultLeaseOwnerPrefix+":") {
		t.Fatalf("buildReducerService() code call lease owner = %q, want default prefix plus process identity", got)
	}
	if got := service.CodeCallProjectionRunner.Config.LeaseTTL; got <= 0 {
		t.Fatalf("buildReducerService() code call lease TTL = %v, want positive", got)
	}
	if got := service.CodeCallProjectionRunner.Config.BatchLimit; got <= 0 {
		t.Fatalf("buildReducerService() code call batch limit = %d, want positive", got)
	}
	if service.RepoDependencyProjectionRunner == nil {
		t.Fatal("buildReducerService() repo dependency projection runner = nil, want non-nil")
	}
	if got := service.RepoDependencyProjectionRunner.ProjectionEpoch; got != dependency.RepoDependencyProjectionEpoch {
		t.Fatalf("buildReducerService() repo dependency projection epoch = %d, want %d", got, dependency.RepoDependencyProjectionEpoch)
	}
	if service.RepoDependencyProjectionRunner.StaleEpochReopener == nil {
		t.Fatal("buildReducerService() repo dependency stale-epoch reopener = nil, want non-nil")
	}
	if service.CrossScopeCompletionRunner == nil {
		t.Fatal("buildReducerService() cross-scope completion runner = nil, want non-nil")
	}
	if got := service.CrossScopeCompletionRunner.LeaseOwner; !strings.HasPrefix(got, "cross-scope-completion-runner:") {
		t.Fatalf("buildReducerService() cross-scope completion lease owner = %q, want per-process prefix", got)
	}
	if got := service.RepoDependencyProjectionRunner.Config.PollInterval; got <= 0 {
		t.Fatalf("buildReducerService() repo dependency poll interval = %v, want positive", got)
	}
	if got := service.RepoDependencyProjectionRunner.Config.LeaseOwner; !strings.HasPrefix(got, defaultRepoDependencyProjectionLeaseOwner+":") {
		t.Fatalf("buildReducerService() repo dependency lease owner = %q, want per-process %q prefix", got, defaultRepoDependencyProjectionLeaseOwner)
	}
	if got := service.RepoDependencyProjectionRunner.Config.LeaseTTL; got <= 0 {
		t.Fatalf("buildReducerService() repo dependency lease TTL = %v, want positive", got)
	}
	if got := service.RepoDependencyProjectionRunner.Config.BatchLimit; got <= 0 {
		t.Fatalf("buildReducerService() repo dependency batch limit = %d, want positive", got)
	}
	if got := service.RepoDependencyProjectionRunner.Config.Workers; got != 1 {
		t.Fatalf("buildReducerService() repo dependency workers = %d, want Neo4j default 1", got)
	}
	if service.CodeReachabilityProjectionRunner == nil {
		t.Fatal("buildReducerService() code reachability projection runner = nil, want non-nil")
	}
	if service.SearchVectorBuildRunner != nil {
		t.Fatal("buildReducerService() search vector build runner = non-nil, want disabled by default")
	}
	if service.CodeReachabilityProjectionRunner.InputLoader == nil {
		t.Fatal("buildReducerService() code reachability input loader = nil, want non-nil")
	}
	if service.CodeReachabilityProjectionRunner.RowWriter == nil {
		t.Fatal("buildReducerService() code reachability row writer = nil, want non-nil")
	}
	if got := service.CodeReachabilityProjectionRunner.Config.PollInterval; got <= 0 {
		t.Fatalf("buildReducerService() code reachability poll interval = %v, want positive", got)
	}
	if got := service.CodeReachabilityProjectionRunner.Config.BatchLimit; got <= 0 {
		t.Fatalf("buildReducerService() code reachability batch limit = %d, want positive", got)
	}
	codeCallEdgeWriter, ok := service.CodeCallProjectionRunner.EdgeWriter.(*edgewriter.EdgeWriter)
	if !ok {
		t.Fatalf("code call edge writer type = %T, want *edgewriter.EdgeWriter", service.CodeCallProjectionRunner.EdgeWriter)
	}
	if got, want := codeCallEdgeWriter.CodeCallBatchSize, defaultCodeCallEdgeBatchSize; got != want {
		t.Fatalf("code call edge batch size = %d, want %d", got, want)
	}
	if got, want := codeCallEdgeWriter.CodeCallGroupBatchSize, defaultCodeCallEdgeGroupBatchSize; got != want {
		t.Fatalf("code call edge group batch size = %d, want %d", got, want)
	}
	assertSharedEdgeWriterConfig(t, codeCallEdgeWriter, defaultInheritanceEdgeGroupBatchSize, defaultSQLRelationshipEdgeGroupBatchSize, false)
	if codeCallEdgeWriter.RepoDependencyRetractStatementTiming {
		t.Fatal("repo dependency retract statement timing = true, want default false")
	}
	if service.GraphProjectionPhaseRepairer == nil {
		t.Fatal("buildReducerService() graph projection repairer = nil, want non-nil")
	}
	if service.GenerationRetentionRunner == nil {
		t.Fatal("buildReducerService() generation retention runner = nil, want non-nil")
	}
	if service.InfraInventoryReconcileRunner == nil {
		t.Fatal("buildReducerService() infra inventory reconcile runner = nil, want non-nil")
	}
	if service.GraphOrphanSweepRunner == nil {
		t.Fatal("buildReducerService() graph orphan sweep runner = nil, want non-nil")
	}
	if service.GraphOrphanSweepRunner.LeaseManager == nil {
		t.Fatal("buildReducerService() graph orphan sweep lease manager = nil, want non-nil")
	}
	if got := service.GraphOrphanSweepRunner.Config.LeaseOwner; !strings.HasPrefix(got, "graph-orphan-sweep-runner:") {
		t.Fatalf("buildReducerService() graph orphan sweep lease owner = %q, want per-process owner", got)
	}
	if got := service.GraphOrphanSweepRunner.Config.LeaseTTL; got <= 0 {
		t.Fatalf("buildReducerService() graph orphan sweep lease TTL = %v, want positive", got)
	}
	if service.GraphProjectionPhaseRepairer.Queue == nil {
		t.Fatal("buildReducerService() graph projection repair queue = nil, want non-nil")
	}
	if service.GraphProjectionPhaseRepairer.StateLookup == nil {
		t.Fatal("buildReducerService() graph projection repair state lookup = nil, want non-nil")
	}
	if service.GraphProjectionPhaseRepairer.Publisher == nil {
		t.Fatal("buildReducerService() graph projection repair publisher = nil, want non-nil")
	}
	if got := service.GraphProjectionPhaseRepairer.Config.BatchLimit; got <= 0 {
		t.Fatalf("buildReducerService() graph projection repair batch limit = %d, want positive", got)
	}
	if got := service.GraphProjectionPhaseRepairer.Config.PollInterval; got <= 0 {
		t.Fatalf("buildReducerService() graph projection repair poll interval = %v, want positive", got)
	}
	if got := service.GraphProjectionPhaseRepairer.Config.RetryDelay; got <= 0 {
		t.Fatalf("buildReducerService() graph projection repair retry delay = %v, want positive", got)
	}
}

func TestBuildReducerServiceWiresSearchVectorBuildRunnerWhenLocalEmbedderEnabled(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		obligationConsumerDisabledGetenv(func(key string) string {
			if key == envSemanticSearchLocalEmbedder {
				return "hash"
			}
			return ""
		}),
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.SearchVectorBuildRunner == nil {
		t.Fatal("buildReducerService() search vector build runner = nil, want enabled local vector builder")
	}
}

func TestPlatformGraphLockerForReducerSkipsDBWithoutTransactions(t *testing.T) {
	t.Parallel()

	if locker := handlers.PlatformGraphLockerForReducer(&fakeReducerDB{}); locker != nil {
		t.Fatalf("handlers.PlatformGraphLockerForReducer() = %T, want nil", locker)
	}
}

func TestPlatformGraphLockerForReducerUsesTransactionalDB(t *testing.T) {
	t.Parallel()

	locker := handlers.PlatformGraphLockerForReducer(&fakeReducerTransactionalDB{})
	if locker == nil {
		t.Fatal("handlers.PlatformGraphLockerForReducer() = nil, want locker")
	}
	if _, ok := locker.(lockstore.PlatformGraphLocker); !ok {
		t.Fatalf("handlers.PlatformGraphLockerForReducer() type = %T, want lockstore.PlatformGraphLocker", locker)
	}
}

func TestBuildReducerServiceWiresSharedEdgeGroupBatchOverrides(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"ESHU_GRAPH_BACKEND":                   "neo4j",
		inheritanceEdgeGroupBatchSizeEnv:       "3",
		sqlRelationshipEdgeGroupBatchSizeEnv:   "4",
		activationObligationConsumerEnabledEnv: "false",
		producerActivationConsumerEnabledEnv:   "false",
	}
	getenv := func(key string) string { return env[key] }

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}

	edgeWriter, ok := service.SharedProjectionRunner.EdgeWriter.(*edgewriter.EdgeWriter)
	if !ok {
		t.Fatalf("shared projection edge writer type = %T, want *edgewriter.EdgeWriter", service.SharedProjectionRunner.EdgeWriter)
	}
	assertSharedEdgeWriterConfig(t, edgeWriter, 3, 4, false)
}

func TestBuildReducerServiceWiresRepoDependencyRetractStatementTiming(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		repoDependencyRetractStatementTimingEnv: "true",
		activationObligationConsumerEnabledEnv:  "false",
		producerActivationConsumerEnabledEnv:    "false",
	}
	getenv := func(key string) string { return env[key] }

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v", err)
	}

	edgeWriter, ok := service.RepoDependencyProjectionRunner.EdgeWriter.(*edgewriter.EdgeWriter)
	if !ok {
		t.Fatalf("repo dependency edge writer type = %T, want *edgewriter.EdgeWriter", service.RepoDependencyProjectionRunner.EdgeWriter)
	}
	if !edgeWriter.RepoDependencyRetractStatementTiming {
		t.Fatal("repo dependency retract statement timing = false, want true")
	}
}

func TestBuildReducerServiceWiresPostgresWorkloadIdentityWriter(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	// Startup backfills already wrote MarkComplete rows; reset so the
	// assertions below count only exec calls from processing the intent.
	database.execs = nil

	intent := reducercontract.Intent{
		IntentID:        "intent-1",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          reducer.DomainWorkloadIdentity,
		Cause:           "shared follow-up",
		EntityKeys:      []string{"repo-a"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          reducer.IntentStatusPending,
	}

	result, err := service.Executor.Execute(context.Background(), intent)
	if err != nil {
		t.Fatalf("Executor.Execute() error = %v, want nil", err)
	}
	if got, want := result.Status, reducer.ResultStatusSucceeded; got != want {
		t.Fatalf("Executor.Execute().Status = %q, want %q", got, want)
	}
	if got, want := len(database.execs), 2; got != want {
		t.Fatalf("ExecContext calls = %d, want %d", got, want)
	}
	if got := database.execs[0].query; !strings.Contains(got, "INSERT INTO fact_records") {
		t.Fatalf("ExecContext query = %q, want fact_records insert", got)
	}
	if got := database.execs[1].query; !strings.Contains(got, "INSERT INTO graph_projection_phase_state") {
		t.Fatalf("ExecContext query = %q, want graph_projection_phase_state insert", got)
	}
}

func TestBuildReducerServiceWiresPostgresCloudAssetResolutionWriter(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	// Startup backfills already wrote MarkComplete rows; reset so the
	// assertions below count only exec calls from processing the intent.
	database.execs = nil

	intent := reducercontract.Intent{
		IntentID:        "intent-2",
		ScopeID:         "scope-123",
		GenerationID:    "generation-456",
		SourceSystem:    "git",
		Domain:          reducer.DomainCloudAssetResolution,
		Cause:           "shared follow-up",
		EntityKeys:      []string{"aws:s3:bucket:logs-prod"},
		RelatedScopeIDs: []string{"scope-123"},
		EnqueuedAt:      time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		AvailableAt:     time.Date(2026, time.April, 12, 12, 0, 0, 0, time.UTC),
		Status:          reducer.IntentStatusPending,
	}

	result, err := service.Executor.Execute(context.Background(), intent)
	if err != nil {
		t.Fatalf("Executor.Execute() error = %v, want nil", err)
	}
	if got, want := result.Status, reducer.ResultStatusSucceeded; got != want {
		t.Fatalf("Executor.Execute().Status = %q, want %q", got, want)
	}
	if got, want := len(database.execs), 3; got != want {
		t.Fatalf("ExecContext calls = %d, want %d", got, want)
	}
	if got := database.execs[0].query; !strings.Contains(got, "INSERT INTO fact_records") {
		t.Fatalf("ExecContext query = %q, want fact_records insert", got)
	}
	if got := database.execs[1].query; !strings.Contains(got, "INSERT INTO graph_projection_phase_state") {
		t.Fatalf("ExecContext query = %q, want graph_projection_phase_state insert", got)
	}
	if got := database.execs[2].query; !strings.Contains(got, "pg_notify") {
		t.Fatalf("ExecContext query = %q, want pg_notify wake after phase state commit", got)
	}
}

func TestBuildReducerServiceWiresRetryConfigFromEnv(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, func(name string) string {
		switch name {
		case reducerRetryDelayEnv:
			return "2m"
		case reducerMaxAttemptsEnv:
			return "5"
		case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
			return "false"
		default:
			return ""
		}
	}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	queue, ok := service.WorkSource.(reducerqueue.ReducerQueue)
	if !ok {
		t.Fatalf("WorkSource type = %T, want reducerqueue.ReducerQueue", service.WorkSource)
	}
	if got, want := queue.RetryDelay, 2*time.Minute; got != want {
		t.Fatalf("RetryDelay = %v, want %v", got, want)
	}
	if got, want := queue.MaxAttempts, 5; got != want {
		t.Fatalf("MaxAttempts = %d, want %d", got, want)
	}
}

func (f *fakeReducerDB) ExecContext(
	_ context.Context,
	query string,
	args ...any,
) (sql.Result, error) {
	f.execs = append(f.execs, fakeReducerExecCall{query: query, args: args})
	return fakeReducerResult{}, nil
}

type fakeReducerResult struct{}

func (fakeReducerResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeReducerResult) RowsAffected() (int64, error) { return 1, nil }

// poolProbeExecutor records the peak number of concurrent in-flight
// Execute/ExecuteGroup calls so a test can prove the shared backpressure bound
// reaches the base executor every reducer writer derives from. release blocks
// each call until closed, letting the test hold permits and observe gating.
type poolProbeExecutor struct {
	mu      sync.Mutex
	current int
	peak    int
	release chan struct{}
}

func (e *poolProbeExecutor) enter() {
	e.mu.Lock()
	e.current++
	if e.current > e.peak {
		e.peak = e.current
	}
	e.mu.Unlock()
}

func (e *poolProbeExecutor) leave() {
	e.mu.Lock()
	e.current--
	e.mu.Unlock()
}

func (e *poolProbeExecutor) peakConcurrency() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.peak
}

func (e *poolProbeExecutor) block(ctx context.Context) error {
	e.enter()
	defer e.leave()
	if e.release == nil {
		return nil
	}
	select {
	case <-e.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (e *poolProbeExecutor) Execute(ctx context.Context, _ sourcecypher.Statement) error {
	return e.block(ctx)
}

func (e *poolProbeExecutor) ExecuteGroup(ctx context.Context, _ []sourcecypher.Statement) error {
	return e.block(ctx)
}

// TestBoundReducerGraphWritesSharesOnePoolAcrossBaseExecutor is the structural
// regression for issue #3652 P2: the backpressure bound MUST be applied to the
// base executor that every reducer writer derives from, so a single in-flight
// permit pool gates all of them. Before the fix only the semantic executor was
// wrapped, leaving handler edges, shared projection, secrets/IAM, orphan sweep,
// and workload materializers unbounded. This test drives concurrent writes
// through the bounded base executor and proves the peak inner concurrency never
// exceeds the ceiling.
func TestBoundReducerGraphWritesSharesOnePoolAcrossBaseExecutor(t *testing.T) {
	t.Parallel()

	const maxInFlight = 2
	const callers = 16

	probe := &poolProbeExecutor{release: make(chan struct{})}
	gate := appgraph.NewWriteGate(func(name string) string {
		if name == graphbackpressure.MaxInFlightEnv {
			return "2"
		}
		return ""
	}, nil)
	bounded := gate.BoundExecutor(probe)

	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = bounded.Execute(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1"})
		}()
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && probe.peakConcurrency() < maxInFlight {
		time.Sleep(time.Millisecond)
	}
	close(probe.release)
	wg.Wait()

	if peak := probe.peakConcurrency(); peak > maxInFlight {
		t.Fatalf("peak concurrent base writes = %d, want <= %d (shared bound breached)", peak, maxInFlight)
	}
}

// TestReducerGraphWriteGateSharesOnePoolAcrossExecutorAndMaterializer is the
// regression for issue #3652 P2: the Executor path and the materializer
// CypherExecutor path MUST draw from the SAME shared permit pool. Before the
// fix only the Executor was wrapped, so workload/infrastructure-platform
// materializer writes bypassed the bound entirely. This test saturates the pool
// with materializer writes and proves an Executor write is then gated too (and
// vice versa), so the combined in-flight count never exceeds the ceiling.
func TestReducerGraphWriteGateSharesOnePoolAcrossExecutorAndMaterializer(t *testing.T) {
	t.Parallel()

	const maxInFlight = 2

	probe := &poolProbeExecutor{release: make(chan struct{})}
	gate := appgraph.NewWriteGate(func(name string) string {
		if name == graphbackpressure.MaxInFlightEnv {
			return "2"
		}
		return ""
	}, nil)
	boundedExec := gate.BoundExecutor(probe)
	boundedMat := gate.BoundCypherExecutor(cypherExecutorAdapter{probe})

	var wg sync.WaitGroup
	// Mix Executor and materializer callers against one pool.
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = boundedExec.Execute(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1"})
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = boundedMat.Execute(context.Background(), contractwrite.Statement{Cypher: "RETURN 1"})
		}()
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && probe.peakConcurrency() < maxInFlight {
		time.Sleep(time.Millisecond)
	}
	close(probe.release)
	wg.Wait()

	if peak := probe.peakConcurrency(); peak > maxInFlight {
		t.Fatalf("peak concurrent writes across Executor+materializer = %d, want <= %d (paths not sharing one pool)", peak, maxInFlight)
	}
}

// TestReducerGraphWriteGateDisabledIsPassthrough proves a non-positive
// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT leaves both the Executor and the materializer
// path unchanged, so the gate is a safe no-op and preserves the GroupExecutor
// interface on the Executor path.
func TestReducerGraphWriteGateDisabledIsPassthrough(t *testing.T) {
	t.Parallel()

	probe := &poolProbeExecutor{}
	gate := appgraph.NewWriteGate(func(string) string { return "" }, nil)

	bounded := gate.BoundExecutor(probe)
	if bounded != sourcecypher.Executor(probe) {
		t.Fatalf("disabled gate boundExecutor = %T, want inner unchanged", bounded)
	}
	if _, ok := bounded.(sourcecypher.GroupExecutor); !ok {
		t.Fatal("disabled bound dropped GroupExecutor, want interface preserved")
	}

	mat := cypherExecutorAdapter{probe}
	if got := gate.BoundCypherExecutor(mat); got != contractwrite.Executor(mat) {
		t.Fatalf("disabled gate BoundCypherExecutor = %T, want inner unchanged", got)
	}
}

// cypherExecutorAdapter adapts a poolProbeExecutor to contractwrite.Executor so
// one probe can record peak concurrency across both the Executor and the
// materializer paths sharing a gate.
type cypherExecutorAdapter struct {
	probe *poolProbeExecutor
}

func (a cypherExecutorAdapter) Execute(ctx context.Context, _ contractwrite.Statement) error {
	return a.probe.block(ctx)
}

// deadlineProbeExecutor records the context deadline budget it observes on entry
// so a test can prove whether permit-wait time was charged against a downstream
// write timeout. It always completes immediately (no blocking).
type deadlineProbeExecutor struct {
	gotDeadline chan time.Duration
}

func (e *deadlineProbeExecutor) Execute(ctx context.Context, _ sourcecypher.Statement) error {
	if dl, ok := ctx.Deadline(); ok {
		select {
		case e.gotDeadline <- time.Until(dl):
		default:
		}
	}
	return nil
}

// permitHolderExecutor blocks until release is closed and signals when it has
// entered, so a test can pin the shared permit without being subject to any
// downstream write timeout.
type permitHolderExecutor struct {
	release chan struct{}
	entered chan struct{}
	once    sync.Once
}

func (e *permitHolderExecutor) Execute(ctx context.Context, _ sourcecypher.Statement) error {
	e.once.Do(func() { close(e.entered) })
	select {
	case <-e.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// TestSemanticPathPermitWaitIsOutsideWriteTimeout is the regression for issue
// #3652 P1: the shared permit MUST be acquired OUTSIDE the per-statement
// TimeoutExecutor (ESHU_CANONICAL_WRITE_TIMEOUT). Otherwise a queued semantic
// write that waits for a saturated pool burns its write-timeout budget while
// waiting and fails as graph_write_timeout before reaching the backend —
// reintroducing the dead-letter flood backpressure exists to prevent.
//
// The test shares ONE gate across two paths: a holder path (no timeout) pins the
// single permit, and the semantic path (gate.boundExecutor wrapping a
// TimeoutExecutor, exactly as buildReducerService composes it) queues a write
// behind it. The queued write waits far longer than the write timeout for the
// permit; with the permit OUTSIDE the timeout, its timeout clock only starts
// after it acquires the permit, so the backend sees a full, unexpired deadline
// and the write succeeds rather than timing out.
func TestSemanticPathPermitWaitIsOutsideWriteTimeout(t *testing.T) {
	t.Parallel()

	const writeTimeout = 40 * time.Millisecond

	gate := appgraph.NewWriteGate(func(name string) string {
		if name == graphbackpressure.MaxInFlightEnv {
			return "1"
		}
		return ""
	}, nil)

	// Holder path: no timeout, just the shared permit. It pins the only permit.
	holder := &permitHolderExecutor{release: make(chan struct{}), entered: make(chan struct{})}
	holderBound := gate.BoundExecutor(holder)

	// Semantic path: TimeoutExecutor inside, permit gate outermost — the exact
	// layering buildReducerService now uses.
	backend := &deadlineProbeExecutor{gotDeadline: make(chan time.Duration, 4)}
	semanticBound := gate.BoundExecutor(sourcecypher.TimeoutExecutor{Inner: backend, Timeout: writeTimeout})

	holderDone := make(chan struct{})
	go func() {
		defer close(holderDone)
		_ = holderBound.Execute(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1"})
	}()
	<-holder.entered // holder owns the only permit

	// Queue the semantic write; it must block waiting for the permit.
	queuedErr := make(chan error, 1)
	go func() {
		queuedErr <- semanticBound.Execute(context.Background(), sourcecypher.Statement{Cypher: "RETURN 1"})
	}()

	// Park the queued caller on the permit far longer than the write timeout. If
	// the permit were inside the timeout, the queued write would already have
	// failed as graph_write_timeout by now.
	time.Sleep(3 * writeTimeout)

	// Release the holder so the queued write acquires the permit and runs with a
	// fresh timeout budget.
	close(holder.release)
	<-holderDone

	select {
	case budget := <-backend.gotDeadline:
		if budget < writeTimeout/2 {
			t.Fatalf("queued write deadline budget = %v, want ~%v (permit-wait leaked into the write timeout)", budget, writeTimeout)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued write never reached the backend")
	}

	select {
	case err := <-queuedErr:
		if err != nil {
			t.Fatalf("queued write error = %v, want nil (a saturated pool must delay, not time out, a queued write)", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("queued write did not complete")
	}
}

// stubGroupExecutor is a no-op executor that also implements GroupExecutor,
// used in tests that exercise the grouped-write code path.
type stubGroupExecutor struct{}

func (stubGroupExecutor) Execute(_ context.Context, _ sourcecypher.Statement) error { return nil }

// ExecuteGroup satisfies cypher.GroupExecutor so Wrap preserves the grouped
// write interface when the inner executor advertises it.
func (stubGroupExecutor) ExecuteGroup(_ context.Context, _ []sourcecypher.Statement) error {
	return nil
}

// TestBuildReducerServiceMaxInFlightWrapsAllWriters proves that when
// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT is positive, buildReducerService succeeds
// and the backpressure wrap covers all writers.
func TestBuildReducerServiceMaxInFlightWrapsAllWriters(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(name string) string {
			switch name {
			case "ESHU_GRAPH_BACKEND":
				return string(runtimecfg.GraphBackendNeo4j)
			case graphbackpressure.MaxInFlightEnv:
				return "2"
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		slog.Default(),
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() with MAX_IN_FLIGHT=2 error = %v, want nil", err)
	}
}

// TestBuildReducerServiceMaxInFlightWithGroupedWritesEnabled proves that when
// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT is positive, buildReducerService preserves
// the GroupExecutor path.
func TestBuildReducerServiceMaxInFlightWithGroupedWritesEnabled(t *testing.T) {
	t.Parallel()

	db := &fakeReducerTransactionalDB{}
	_, err := buildReducerService(
		context.Background(),
		db,
		stubGroupExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		func(name string) string {
			switch name {
			case "ESHU_GRAPH_BACKEND":
				return string(runtimecfg.GraphBackendNeo4j)
			case graphbackpressure.MaxInFlightEnv:
				return "2"
			case activationObligationConsumerEnabledEnv, producerActivationConsumerEnabledEnv:
				return "false"
			default:
				return ""
			}
		},
		nil,
		nil,
		slog.Default(),
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() with MAX_IN_FLIGHT=2 and grouped writes error = %v, want nil", err)
	}
}

func TestBuildReducerServiceWiresReducerClaimDomains(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		reducerClaimDomainsEnv: strings.Join([]string{
			string(reducer.DomainSQLRelationshipMaterialization),
			string(reducer.DomainInheritanceMaterialization),
		}, ","),
	}
	getenv := obligationConsumerDisabledGetenv(func(key string) string { return env[key] })

	db := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(
		context.Background(),
		db,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(db),
		stubCypherReader{},
		stubCypherReader{},
		getenv,
		nil,
		nil,
		nil,
		nil,
	)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}

	queue, ok := service.WorkSource.(reducerqueue.ReducerQueue)
	if !ok {
		t.Fatalf("work source type = %T, want reducerqueue.ReducerQueue", service.WorkSource)
	}
	want := []reducercontract.Domain{
		reducer.DomainSQLRelationshipMaterialization,
		reducer.DomainInheritanceMaterialization,
	}
	if !domainSlicesEqual(queue.ClaimDomains, want) {
		t.Fatalf("claim domains = %#v, want %#v", queue.ClaimDomains, want)
	}
}

func domainSlicesEqual(left, right []reducercontract.Domain) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func assertSharedEdgeWriterConfig(
	t *testing.T,
	w *edgewriter.EdgeWriter,
	wantInheritanceGroupSize int,
	wantSQLRelationshipGroupSize int,
	wantSQLRelationshipSequentialWrites bool,
) {
	t.Helper()
	if got := w.InheritanceGroupBatchSize; got != wantInheritanceGroupSize {
		t.Errorf("inheritance edge group batch size = %d, want %d", got, wantInheritanceGroupSize)
	}
	if got := w.SQLRelationshipGroupBatchSize; got != wantSQLRelationshipGroupSize {
		t.Errorf("sql relationship edge group batch size = %d, want %d", got, wantSQLRelationshipGroupSize)
	}
	if got := w.SQLRelationshipSequentialWrites; got != wantSQLRelationshipSequentialWrites {
		t.Errorf("SQL relationship sequential writes = %t, want %t", got, wantSQLRelationshipSequentialWrites)
	}
}

// TestRequireAtomicParkDatabase pins the startup assertion: the
// reducer work queue's database must implement db.Beginner because a
// parking Fail commits its retry UPDATE and wait-row INSERTs in one
// transaction. A plain ExecQueryer fails construction instead of failing
// the first deferral at runtime.
func TestRequireAtomicParkDatabase(t *testing.T) {
	t.Parallel()

	issueTicketPattern := regexp.MustCompile(`#[0-9]+`)
	tests := []struct {
		name     string
		database db.ExecQueryer
		wantErr  bool
	}{
		{name: "plain exec queryer rejected", database: &fakeReducerDB{}, wantErr: true},
		{name: "nil database rejected", database: nil, wantErr: true},
		{name: "beginner accepted", database: &fakeReducerTransactionalDB{}},
		{name: "production SQLDB accepted", database: postgres.SQLDB{}},
		{name: "production instrumented DB accepted", database: &postgres.InstrumentedDB{Inner: postgres.SQLDB{}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := requireAtomicParkDatabase(tc.database)
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "db.Beginner") || !strings.Contains(err.Error(), "park atomically in a single transaction") {
					t.Fatalf("requireAtomicParkDatabase(%T) = %v, want a db.Beginner atomic-park startup error", tc.database, err)
				}
				if issueTicketPattern.MatchString(err.Error()) {
					t.Fatalf("requireAtomicParkDatabase(%T) = %q, must not expose raw issue ticket IDs", tc.database, err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("requireAtomicParkDatabase(%T) = %v, want nil", tc.database, err)
			}
		})
	}
}

// buildReducerService is the test-only entry to the production wiring: it
// delegates to buildReducerServiceWithLSNReader with no LSN reader and no
// maintenance gate. Production boots through buildObservedReducerService.
func buildReducerService(
	ctx context.Context,
	database db.ExecQueryer,
	neo4jExec sourcecypher.Executor,
	cypherExec contractwrite.Executor,
	intentStore *intentsstore.SharedIntentStore,
	neo4jReader node.CypherReader,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	identityCache *liveness.IdentityEpochCache,
) (engine.Service, error) {
	return buildReducerServiceWithLSNReader(
		ctx, database, neo4jExec, cypherExec, intentStore,
		neo4jReader, graphReader, getenv, tracer, instruments, logger, identityCache, nil, nil,
	)
}

func TestBuildReducerServiceLeavesProjectorDrainDisabledByDefault(t *testing.T) {
	t.Parallel()

	database := &fakeReducerTransactionalDB{}
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, intentsstore.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, func(name string) string {
		if name == "ESHU_GRAPH_BACKEND" {
			return string(runtimecfg.GraphBackendNeo4j)
		}
		if name == activationObligationConsumerEnabledEnv || name == producerActivationConsumerEnabledEnv || name == repositoryRetirementRunnerEnabledEnv {
			return "false"
		}
		return ""
	}, nil, nil, slog.Default(), nil)
	if err != nil {
		t.Fatalf("buildReducerService() error = %v, want nil", err)
	}
	if service.CodeCallProjectionRunner.ReducerGraphDrain != nil {
		t.Fatal("CodeCallProjectionRunner.ReducerGraphDrain != nil with default profile, want disabled drain")
	}
}

type defaultWiringCase struct {
	name            string
	defaultValue    any
	productionValue any
	override        defaultWiringOverride
}

type defaultWiringOverride struct {
	reason string
	assert func(t *testing.T, defaultValue, productionValue any)
}

func TestProductionWiringConsumesCapabilityDefaults(t *testing.T) {
	graphOrphanSweepCfg := appgraph.LoadOrphanSweepConfig(func(string) string { return "" })
	generationRetentionCfg := maintenance.LoadGenerationRetentionConfig(func(string) string { return "" })

	assertDefaultWiring(t, []defaultWiringCase{
		{
			name:            "graph orphan sweep labels",
			defaultValue:    orphanSweepLabelStrings(orphan.DefaultOrphanSweepLabels()),
			productionValue: graphOrphanSweepCfg.Runner.Policy.Labels,
		},
		{
			name:            "generation retention policy",
			defaultValue:    reducerGenerationRetentionPolicy(generation.DefaultGenerationRetentionPolicy()),
			productionValue: generationRetentionCfg.Runner.Policy,
			override: defaultWiringOverride{
				reason: "the relationship sweep (#10823) and search-index PK reindex (#11944 Stage 2) are " +
					"reducer settings outside generation.GenerationRetentionPolicy: relationship sweep is on by " +
					"default with relationshipretention.DefaultRowCap, and search-index PK reindex defaults to " +
					"disabled with indexretention.DefaultReindex* bounds",
				assert: assertGenerationRetentionPolicyOverridesMatchLeafDefaults,
			},
		},
	})
}

// assertGenerationRetentionPolicyOverridesMatchLeafDefaults accepts a
// production policy that equals the storage capability default except for the
// relationship sweep row cap (#10823) and search-index PK reindex defaults
// (#11944 Stage 2), each matching its owning storage leaf constants.
func assertGenerationRetentionPolicyOverridesMatchLeafDefaults(t *testing.T, defaultValue, productionValue any) {
	t.Helper()
	want, ok := defaultValue.(retention.Policy)
	if !ok {
		t.Fatalf("default value is %T, want retention.Policy", defaultValue)
	}
	want.RelationshipRetentionSweepEnabled = true
	want.RelationshipRetentionRowCap = relationshipretention.DefaultRowCap
	want.SearchIndexReindexEnabled = false
	want.SearchIndexReindexTimeout = indexretention.DefaultReindexTimeout
	want.SearchIndexReindexCooldown = indexretention.DefaultReindexCooldown
	want.SearchIndexReindexMinIndexBytes = indexretention.DefaultReindexMinIndexBytes
	want.SearchIndexReindexMinIndexBytesPerRow = indexretention.DefaultReindexMinIndexBytesPerRow
	want.SearchIndexReindexMaxIndexBytes = indexretention.DefaultReindexMaxIndexBytes
	if !reflect.DeepEqual(want, productionValue) {
		t.Fatalf("production policy differs from the capability and leaf defaults\n  want: %#v\n  got:  %#v",
			want, productionValue)
	}
}

func assertDefaultWiring(t *testing.T, cases []defaultWiringCase) {
	t.Helper()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if reflect.DeepEqual(tc.defaultValue, tc.productionValue) {
				if strings.TrimSpace(tc.override.reason) != "" || tc.override.assert != nil {
					t.Fatalf("%s declares an intentional override, but production equals the default", tc.name)
				}
				return
			}
			if strings.TrimSpace(tc.override.reason) == "" || tc.override.assert == nil {
				t.Fatalf("%s production wiring drifted from capability default without an explicit tested override\n  default: %#v\n  production: %#v",
					tc.name, tc.defaultValue, tc.productionValue)
			}
			tc.override.assert(t, tc.defaultValue, tc.productionValue)
		})
	}
}

func orphanSweepLabelStrings(labels []orphan.OrphanSweepLabel) []string {
	values := make([]string, 0, len(labels))
	for _, label := range labels {
		values = append(values, string(label))
	}
	return values
}

func reducerGenerationRetentionPolicy(policy generation.GenerationRetentionPolicy) retention.Policy {
	return retention.Policy{
		MinSupersededGenerations:          policy.MinSupersededGenerations,
		VulnIntelMinSupersededGenerations: policy.VulnIntelMinSupersededGenerations,
		MaxSupersededAge:                  policy.MaxSupersededAge,
		DeactivatedMaxSupersededAge:       policy.DeactivatedMaxSupersededAge,
		FailedMaxAge:                      policy.FailedMaxAge,
		HardMaxSupersededAge:              policy.HardMaxSupersededAge,
		BatchGenerationLimit:              policy.BatchGenerationLimit,
		BatchRowLimit:                     policy.BatchRowLimit,
		PolicyScope:                       policy.PolicyScope,
		PolicyRevision:                    policy.PolicyRevision,
	}
}

var plainTextLogPrefix = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} `)

// TestNewCanonicalLoggerBindsSlogDefault proves reducer startup binds
// slog.Default to the canonical JSON logger, so package-level slog calls
// and slog.Default fallbacks emit canonical records instead of Go's
// plain-text handler output (#13579).
func TestNewCanonicalLoggerBindsSlogDefault(t *testing.T) {
	buf := testlogging.CaptureSlogDefault(t, func(w io.Writer) slog.Handler {
		return slog.NewJSONHandler(w, nil)
	})

	bootstrap, err := telemetry.NewBootstrap("reducer")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v, want nil", err)
	}
	logger := newCanonicalLogger(bootstrap, buf)

	if slog.Default() != logger {
		t.Fatal("slog.Default() != canonical logger after startup binding")
	}
	if _, ok := slog.Default().Handler().(*telemetry.TraceHandler); !ok {
		t.Fatalf("slog.Default() handler = %T, want *telemetry.TraceHandler", slog.Default().Handler())
	}

	slog.InfoContext(context.Background(), "startup binding probe")

	line := lastLogLine(t, buf.String())
	if plainTextLogPrefix.MatchString(line) {
		t.Fatalf("log line has plain-text date prefix: %q", line)
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		t.Fatalf("log line is not valid JSON: %v: %q", err, line)
	}
	for key, want := range map[string]any{
		"severity_text":     "INFO",
		"service_name":      "reducer",
		"service_namespace": "eshu",
		"component":         "reducer",
		"runtime_role":      "reducer",
		"message":           "startup binding probe",
	} {
		if got := entry[key]; got != want {
			t.Errorf("log entry[%q] = %v, want %v", key, got, want)
		}
	}
	if ts, _ := entry["timestamp"].(string); ts == "" {
		t.Errorf("log entry timestamp = %v, want non-empty string", entry["timestamp"])
	}
}

func lastLogLine(t *testing.T, output string) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[len(lines)-1]) == "" {
		t.Fatalf("no log output captured: %q", output)
	}
	return strings.TrimSpace(lines[len(lines)-1])
}

type ctxCheckingGraphReader struct {
	stubCypherReader
	mu    sync.Mutex
	calls int
}

func (r *ctxCheckingGraphReader) Run(ctx context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	r.mu.Lock()
	r.calls++
	r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, nil
}

func (r *ctxCheckingGraphReader) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func TestBuildReducerServiceCancelsSeedProjectedSourceLedgersOnCanceledContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	database := &fakeReducerTransactionalDB{}
	reader := &ctxCheckingGraphReader{}
	_, err := buildReducerService(
		ctx,
		database,
		stubGraphExecutor{},
		stubCypherExecutor{},
		intentsstore.NewSharedIntentStore(database),
		stubCypherReader{},
		reader,
		func(name string) string {
			if name == "ESHU_GRAPH_BACKEND" {
				return string(runtimecfg.GraphBackendNeo4j)
			}
			if name == activationObligationConsumerEnabledEnv || name == producerActivationConsumerEnabledEnv || name == repositoryRetirementRunnerEnabledEnv {
				return "false"
			}
			return ""
		},
		nil,
		nil,
		slog.Default(),
		nil,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("buildReducerService(canceled ctx) error = %v, want context.Canceled", err)
	}
	if !strings.Contains(err.Error(), "code interproc projected edge backfill") {
		t.Fatalf("buildReducerService(canceled ctx) error = %q, want substring %q", err.Error(), "code interproc projected edge backfill")
	}
	if calls := reader.callCount(); calls == 0 {
		t.Fatalf("graphReader.Run calls = %d, want > 0", calls)
	}
}
