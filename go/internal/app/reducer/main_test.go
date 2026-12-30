// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	contractwrite "github.com/eshu-hq/eshu/go/internal/contract/graph/write"

	"github.com/eshu-hq/eshu/go/internal/app/reducer/handlers"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	lockstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
)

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
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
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
		postgres.NewSharedIntentStore(database),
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
		postgres.NewSharedIntentStore(database),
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
		postgres.NewSharedIntentStore(database),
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
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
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
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, obligationConsumerDisabledGetenv(func(string) string { return "" }), nil, nil, nil, nil)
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
	service, err := buildReducerService(context.Background(), database, stubGraphExecutor{}, stubCypherExecutor{}, postgres.NewSharedIntentStore(database), stubCypherReader{}, stubCypherReader{}, func(name string) string {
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
