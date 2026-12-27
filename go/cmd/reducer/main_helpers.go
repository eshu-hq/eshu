// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/phase/repair"
	worker "github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/clock"
	"github.com/eshu-hq/eshu/go/internal/graph/readport"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/reducer/code/call/projection"
	"github.com/eshu-hq/eshu/go/internal/reducer/codeintel"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/gpphase"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/accepted"
	"github.com/eshu-hq/eshu/go/internal/reducer/searchvector"
	"github.com/eshu-hq/eshu/go/internal/reducer/sharedintent"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	edgewriter "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/code/reachability"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/incident"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/scope/completion"
	pgtfstate "github.com/eshu-hq/eshu/go/internal/storage/postgres/tfstate"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// reducerClaimLeaseDuration is the lease the reducer work queue grants a claimed
// item. The service heartbeats a running item every half of it, and the identity
// epoch cache bounds how long one waiter may block on other callers' flights to
// that same heartbeat interval (#7805). Both derive from this one value so the
// cache adds no knob of its own.
const reducerClaimLeaseDuration = time.Minute

// reducerHeartbeatInterval is how often the reducer service heartbeats a
// running item: half of the claim lease.
const reducerHeartbeatInterval = reducerClaimLeaseDuration / 2

// reducerWorkQueueLeaseOwner is the lease owner of the reducer work queue. The
// supply_chain_impact holder fan-out fences its own-item update on the same
// value the queue fences an acknowledgement on, so both read this constant.
const reducerWorkQueueLeaseOwner = "reducer"

// configureReducerQueue builds the reducer work queue and applies the retry,
// claim-domain, projector-drain, and semantic-claim tuning loaded from the
// environment, logging the source-local-projector and semantic-claim-limit
// settings when they are active. Extracted from buildReducerService to keep
// main.go within the repo file-size budget.
func configureReducerQueue(
	database db.ExecQueryer,
	retryCfg runtimecfg.RetryPolicyConfig,
	claimDomains []reducercontract.Domain,
	projectorDrainGate bool,
	getenv func(string) string,
	graphBackend runtimecfg.GraphBackend,
	clk clock.Clock,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (postgres.ReducerQueue, error) {
	workQueue := postgres.NewReducerQueue(database, reducerWorkQueueLeaseOwner, reducerClaimLeaseDuration)
	// Injected clock for lease TTL / claim visibility / retry timing (#4121);
	// clock.System().Now() == time.Now() in production, swappable for replay.
	workQueue.Now = clk.Now
	workQueue.RetryDelay = retryCfg.RetryDelay
	workQueue.MaxAttempts = retryCfg.MaxAttempts
	// Exponential backoff + jitter (#4450): without these, same-instant
	// failures reconverge on one visible_at and self-reinforce into a retry
	// storm. See runtime.RetryPolicyConfig's doc comment for the formula.
	workQueue.MaxRetryDelay = retryCfg.MaxRetryDelay
	workQueue.JitterFraction = retryCfg.JitterFraction
	workQueue.Instruments = instruments
	funnelEnabled, err := loadReducerBatchClaimFunnelEnabled(getenv)
	if err != nil {
		return postgres.ReducerQueue{}, err
	}
	workQueue.FunnelTelemetryEnabled = funnelEnabled
	if logger != nil {
		logger.Info(
			"batch-claim funnel census configured",
			"funnel_telemetry_enabled", funnelEnabled,
		)
	}
	workQueue.Logger = logger
	workQueue.ClaimDomains = claimDomains
	workQueue.RequireProjectorDrainBeforeClaim = projectorDrainGate
	workQueue.ExpectedSourceLocalProjectors = loadReducerExpectedSourceLocalProjectors(getenv)
	workQueue.SemanticEntityClaimLimit = loadReducerSemanticEntityClaimLimit(getenv, graphBackend)
	if workQueue.ExpectedSourceLocalProjectors > 0 && logger != nil {
		logger.Info(
			"semantic reducers will wait for expected source-local projectors",
			"expected_source_local_projectors", workQueue.ExpectedSourceLocalProjectors,
		)
	}
	if projectorDrainGate && logger != nil {
		logger.Info(
			"semantic reducer claim limit configured",
			"semantic_entity_claim_limit", workQueue.SemanticEntityClaimLimit,
		)
	}
	return workQueue, nil
}

// configureGraphProjectionRepairQueue builds the readiness repair queue with the
// injected clock so its bookkeeping timestamps share the queue/lease time source
// (#4121). Extracted from buildReducerService to keep the entrypoint within the
// repo file-size budget.
func configureGraphProjectionRepairQueue(
	database db.ExecQueryer,
	clk clock.Clock,
) *postgres.GraphProjectionPhaseRepairQueueStore {
	queue := postgres.NewGraphProjectionPhaseRepairQueueStore(database)
	queue.Now = clk.Now
	return queue
}

// graphProjectionPhaseRepairerFor builds the readiness repair runner with the
// injected clock (#4121) so its due-time selection and retry backoff use the
// same time source as the reducer queue. Extracted from buildReducerService to
// keep the entrypoint within the repo file-size budget.
func graphProjectionPhaseRepairerFor(
	queue gpphase.PhaseRepairQueue,
	database db.ExecQueryer,
	stateStore *postgres.GraphProjectionPhaseStateStore,
	config repair.Config,
	clk clock.Clock,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *repair.Repairer {
	return &repair.Repairer{
		Queue:       queue,
		AcceptedGen: postgres.NewAcceptedGenerationLookup(database),
		StateLookup: stateStore,
		Publisher:   stateStore,
		Config:      config,
		Now:         clk.Now,
		Instruments: instruments,
		Logger:      logger,
	}
}

// reducerGraphDrainFor returns a ReducerGraphDrain when the projector drain gate
// is enabled, otherwise nil. Extracted from buildReducerService to keep main.go
// within the repo file-size budget.
func reducerGraphDrainFor(enabled bool, queryer db.Queryer) projection.ReducerGraphDrain {
	if !enabled {
		return nil
	}
	return postgres.NewReducerGraphDrain(queryer)
}

// registerReducerObservableGauges wires the reducer's OpenTelemetry observable
// gauges and returns the background refreshers that feed them, graph first
// then Postgres. The worker-pool gauge (eshu_dp_worker_pool_active, backed by
// activeWorkers) reads an in-memory atomic counter and stays on the scrape.
// Every other gauge never touches its backend on a scrape: background
// refreshers run the bounded graph reads (#7062; see
// registerGraphBackedGauges) and Postgres reads (#7064; see
// registerPostgresBackedGauges) on their own goroutines, and the gauge
// callbacks serve the last snapshot. The poison stuck-gauge is wired
// unconditionally (unlike the recovery runner) so the dead-letter/poison
// class is always visible to an operator regardless of whether bounded
// auto-retry is enabled (#4740).
// It lives here rather than in main.go to keep that file within the file-size
// budget.
func registerReducerObservableGauges(
	ctx context.Context,
	instruments *telemetry.Instruments,
	meter metric.Meter,
	database *sql.DB,
	activeWorkers *atomic.Int64,
	graphOrphanObserver telemetry.GraphOrphanObserver,
	graphReader readport.GraphQuery,
	getenv func(string) string,
	logger *slog.Logger,
) (graphRefresher *snapshot.Refresher, postgresRefresher *snapshot.Refresher, err error) {
	queueObserver, _, closeQueueObserver, err := openReducerQueueObserver(ctx, getenv, database, logger)
	if err != nil {
		return nil, nil, fmt.Errorf("open reducer queue gauge observer: %w", err)
	}
	defer func() {
		if err != nil {
			_ = closeQueueObserver()
		}
	}()
	workerObserver := reducerWorkerObserver{active: activeWorkers}
	if err := telemetry.RegisterObservableGauges(instruments, meter, nil, workerObserver); err != nil {
		return nil, nil, fmt.Errorf("register worker observable gauge: %w", err)
	}

	acceptanceObserver := postgres.NewSharedProjectionAcceptanceStore(postgres.SQLDB{DB: database})
	workflowFamilyQueueObserver := postgres.NewWorkflowControlStore(postgres.SQLDB{DB: database})
	activeGenerationObserver := activeGenerationAgeObserverFor(postgres.SQLDB{DB: database}, loadGenerationLivenessConfig(getenv))
	poisonObserver := poisonLivenessObserverFor(postgres.SQLDB{DB: database})
	postgresRefresher, err = registerPostgresBackedGauges(
		instruments, meter, queueObserver, acceptanceObserver,
		workflowFamilyQueueObserver, workflowFamilyQueueObserver, activeGenerationObserver, poisonObserver,
		getenv, logger,
	)
	if err != nil {
		return nil, nil, err
	}
	if err := registerContentPolicyRawRowsGauge(postgresRefresher, instruments, meter, contentPolicyRawRowsObserverFor(database)); err != nil {
		return nil, nil, err
	}

	graphRefresher, err = registerGraphBackedGauges(instruments, meter, graphReader, graphOrphanObserver, getenv, logger)
	if err != nil {
		return nil, nil, err
	}
	attachPostgresGaugeCloser(postgresRefresher, closeQueueObserver)
	return graphRefresher, postgresRefresher, nil
}

func graphOrphanObserver(service reducer.Service) telemetry.GraphOrphanObserver {
	if service.GraphOrphanSweepRunner == nil || service.GraphOrphanSweepRunner.Sweeper == nil {
		return nil
	}
	observer, _ := service.GraphOrphanSweepRunner.Sweeper.(telemetry.GraphOrphanObserver)
	return observer
}

// main is the reducer entrypoint. It prints the version when requested, then
// runs the service loop. It lives in this helper file rather than main.go to
// keep that file within the repo file-size budget.
func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-reducer"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(context.Background()); err != nil {
		slog.Error("reducer failed", "error", err)
		os.Exit(1)
	}
}

// newCrossScopeCompletionStore builds the reducer's completion queue and hands
// it the service logger, so the warning its post-commit manifest-marker count
// writes on failure (#10972) reaches the operator's log stream. It lives here
// to keep main.go within the repo file-size budget.
func newCrossScopeCompletionStore(database db.ExecQueryer, logger *slog.Logger) *completionstore.CrossScopeCompletionStore {
	store := completionstore.NewCrossScopeCompletionStore(database)
	store.Logger = logger
	return store
}

// reducerDomainStrings renders reducer domains as plain strings for structured
// log fields. It lives here rather than in main.go to keep that file within the
// repo file-size budget.
func reducerDomainStrings(domains []reducercontract.Domain) []string {
	values := make([]string, 0, len(domains))
	for _, domain := range domains {
		values = append(values, string(domain))
	}
	return values
}

// incidentRepositoryCorrelationWiring builds the production adapters for the
// durable incident -> repository correlation domain (#2161). The applied-routing
// loader supplies the PagerDuty provider service id and the Terraform backend
// locator; the backend resolver maps that locator to a single owning config
// repository using the same tfstatebackend join the config/state and cloud
// runtime drift domains use, so every backend-ownership consumer agrees. Only
// confident single-owner resolutions emit a durable edge; weaker signals stay
// provenance-only and fail-closed. It is extracted from the entrypoint so the
// reducer command stays within the repo file-size budget.
func incidentRepositoryCorrelationWiring(database db.ExecQueryer, instruments *telemetry.Instruments) (
	incident.AppliedPagerDutyServiceRoutingLoader,
	incident.BackendRepositoryResolver,
	incident.IncidentRepositoryCorrelationWriter,
) {
	// driftOverlay routes the backend-anchor read through the shared
	// delta-overlay helper (#10006) so a delta-active scope still
	// resolves its owner.
	driftOverlay := postgres.TerraformDriftOverlay{Store: postgres.NewFactStore(database).WithInstruments(instruments), Caller: pgtfstate.TerraformBackendCallerReducer}
	loader := incidentstore.PostgresAppliedPagerDutyServiceRoutingLoader{DB: database}
	resolver := incidentstore.BackendRepositoryResolverAdapter{
		Resolver: tfstatebackend.NewResolver(driftOverlay),
	}
	writer := incident.PostgresIncidentRepositoryCorrelationWriter{DB: database}
	return loader, resolver, writer
}

// codeReachabilityProjectionRunnerFor wires the reachability read-model runner.
// It reuses the backend-aware reducer worker count (ESHU_REDUCER_WORKERS) as the
// disjoint-partition fan-out so operators tune both with one knob; the runner
// resolves concurrency <= 0 (including ESHU_REDUCER_WORKERS=0 maintenance-only
// mode, #11939) to its CPU-clamped default concurrency. The #10870 idle-probe
// knobs (backoff cap, audit cadence, kill-switch) flow from the environment
// with package defaults.
func codeReachabilityProjectionRunnerFor(
	database db.ExecQueryer,
	sharedCfg worker.RunnerConfig,
	concurrency int,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *codeintel.CodeReachabilityProjectionRunner {
	store := reachabilitystore.NewCodeReachabilityStore(database)
	store.Logger = logger
	store.DeltaLoadObserver = instruments.RecordCodeReachabilityDeltaLoad
	maxPollInterval, auditInterval, idleProbeDisabled := loadCodeReachabilityProjectionIdleTuning(getenv)
	return &codeintel.CodeReachabilityProjectionRunner{
		InputLoader: store,
		RowWriter:   store,
		Config: codeintel.CodeReachabilityProjectionRunnerConfig{
			PollInterval:     sharedCfg.PollInterval,
			BatchLimit:       sharedCfg.BatchLimit,
			Concurrency:      concurrency,
			MaxPollInterval:  maxPollInterval,
			AuditInterval:    auditInterval,
			DisableIdleProbe: idleProbeDisabled,
		},
		Instruments: instruments,
		Logger:      logger,
	}
}

// searchVectorSeedTimeout bounds the synchronous seeder call at startup so a
// slow Postgres connection or large corpus never blocks the reducer
// indefinitely before the build runner starts.
const searchVectorSeedTimeout = 5 * time.Minute

// seedSearchVectorScopeState seeds the #4233 versioned scope-state tables
// exactly once at reducer startup, after schema apply. It gates on the same
// condition that wires the runner (nil runner = vectors disabled). The caller
// provides the startup context; this function wraps it with a bounded timeout.
func seedSearchVectorScopeState(
	seedCtx context.Context,
	runner *searchvector.SearchVectorBuildRunner,
	database db.ExecQueryer,
	logger *slog.Logger,
) error {
	if runner == nil {
		return nil
	}
	identity := postgres.EshuSearchVectorIdentity{
		ProviderProfileID:  runner.Config.ProviderProfileID,
		SourceClass:        runner.Config.SourceClass,
		EmbeddingModelID:   runner.Config.EmbeddingModelID,
		VectorIndexVersion: runner.Config.VectorIndexVersion,
	}
	if logger != nil {
		logger.Info(
			"seeding search vector scope state",
			"provider_profile_id", identity.ProviderProfileID,
			"embedding_model_id", identity.EmbeddingModelID,
		)
	}
	seedStart := time.Now()
	seedCtx, seedCancel := context.WithTimeout(seedCtx, searchVectorSeedTimeout)
	defer seedCancel()
	result, err := postgres.SeedSearchVectorScopeState(seedCtx, database, identity)
	if err != nil {
		return fmt.Errorf("seed search vector scope state: %w", err)
	}
	if logger != nil {
		// Both counts are logged every restart (the seeder is idempotent, so
		// projection_rows_seeded is 0 on a steady-state corpus) so an operator
		// can tell "fully seeded" from "N scopes permanently excluded from
		// search/vector projection until re-ingested" without cross-referencing
		// ingestion_scopes.status separately.
		logger.Info(
			"search vector scope state seeded",
			"duration", time.Since(seedStart).String(),
			"projection_rows_seeded", result.ProjectionRowsSeeded,
			"failed_generation_scopes_skipped", result.FailedScopesSkipped,
		)
	}
	return nil
}

// newRepoDependencyProjectionRunner builds the source-repo-owned repo
// dependency graph-projection runner, gating projection authority on the
// relationship generation being active (published) so the graph never runs
// ahead of the Postgres relationship read models. Extracted from
// buildReducerService to keep main.go within the repo file-size budget.
func newRepoDependencyProjectionRunner(
	intentStore *postgres.SharedIntentStore,
	database db.ExecQueryer,
	edgeWriter *edgewriter.EdgeWriter,
	workQueue postgres.ReducerQueue,
	relationshipGenerationActive accepted.RelationshipGenerationActiveLookup,
	acceptedGenerationPrefetch sharedintent.AcceptedGenerationPrefetch,
	workloadReadinessPrefetch gpphase.ReadinessPrefetch,
	repoDependencyCfg reducer.RepoDependencyProjectionRunnerConfig,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *reducer.RepoDependencyProjectionRunner {
	// accepted.GatePrefetchOnActive lives in the maintenance/accepted leaf
	// (issues #6061, #7648) and is declared over its own local Lookup
	// / Prefetch aliases so a family subpackage never imports
	// the reducer root. Those aliases interoperate with the reducer-root types
	// of the same shape (identical underlying types, alias side unnamed) for
	// Lookup alone, but Prefetch nests that
	// named return type one level down, where the reducer-root and accepted
	// spellings are no longer the identical type Go assignability requires. The
	// two thin closures below adapt across that boundary once, here, rather
	// than importing the reducer root into maintenance.
	gatedPrefetch := accepted.GatePrefetchOnActive(
		func(ctx context.Context, intents []sharedintent.Row) (accepted.Lookup, error) {
			return acceptedGenerationPrefetch(ctx, intents)
		},
		relationshipGenerationActive,
		instruments,
	)
	return &reducer.RepoDependencyProjectionRunner{
		IntentReader:                    intentStore,
		LeaseManager:                    intentStore,
		AcceptanceUnitGate:              postgres.NewRepoDependencyAcceptanceUnitGate(reducerBeginner(database)),
		EdgeWriter:                      edgeWriter,
		WorkloadMaterializationReplayer: workQueue,
		WorkloadReadinessPrefetch:       workloadReadinessPrefetch,
		// #7670: the acceptance row is not rewritten when recover-generations
		// retires a scope generation, so the lane can owe a workload replay
		// for a generation that no longer exists. The runtime's own
		// freshness check lets the runner skip it instead of quarantining.
		GenerationFreshness: postgres.NewGenerationFreshnessCheck(database),
		// Gate repo-dependency graph-projection authority on the relationship
		// generation being active (published). Acceptance rows are committed
		// atomically with the projection intents, but the runner derives
		// authority from those acceptance rows alone; without this gate the
		// graph could project edges for a generation that activation has not
		// yet published, running ahead of the Postgres relationship read
		// models (which filter on relationship_generations.status = 'active').
		AcceptedGen: accepted.GateOnActive(
			postgres.NewAcceptedGenerationLookup(database),
			relationshipGenerationActive,
			instruments,
		),
		AcceptedGenPrefetch: func(ctx context.Context, intents []sharedintent.Row) (sharedintent.AcceptedGenerationLookup, error) {
			return gatedPrefetch(ctx, intents)
		},
		// #6184: cross-repo artifact/edge loss happens on every
		// backend/profile, so quiescence is wired unconditionally.
		CanonicalQuiescence: postgres.NewReducerGraphDrain(database),
		Config:              repoDependencyCfg,
		Tracer:              tracer,
		Instruments:         instruments,
		Logger:              logger,
	}
}

// newReducerFactStore builds the reducer's shared FactStore: the identity
// epoch cache when one is configured, plus the process instruments and
// logger, so every FactStore signal (the #9991 manifest delta-union WARN, the
// #7797 union log) reaches the operator.
func newReducerFactStore(
	database db.ExecQueryer,
	identityCache *postgres.IdentityEpochCache,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) *postgres.FactStore {
	store := postgres.NewFactStore(database)
	if identityCache != nil {
		store = postgres.NewFactStoreWithIdentityCache(database, identityCache)
	}
	return store.WithInstruments(instruments).WithLogger(logger)
}

const supplyChainImpactWinnersShardsEnv = "ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS"

// loadSupplyChainImpactWinnersShards parses ESHU_SUPPLY_CHAIN_IMPACT_WINNERS_SHARDS
// ("1" default, or "16" for 16 independent hash-sharded workers, #11940).
func loadSupplyChainImpactWinnersShards(getenv func(string) string) (int, error) {
	if getenv == nil {
		return 1, nil
	}
	switch raw := strings.TrimSpace(getenv(supplyChainImpactWinnersShardsEnv)); raw {
	case "", "1":
		return 1, nil
	case "16":
		return postgres.SupplyChainImpactWinnersShardCount, nil
	default:
		return 0, fmt.Errorf("%s=%q: want 1 or %d", supplyChainImpactWinnersShardsEnv, raw, postgres.SupplyChainImpactWinnersShardCount)
	}
}
