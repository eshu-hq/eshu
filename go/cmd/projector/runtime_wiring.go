// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/cpubudget"
	"github.com/eshu-hq/eshu/go/internal/graph"
	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/graphschemacompat"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/failure"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/reduceradmission"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
	storagenornicdb "github.com/eshu-hq/eshu/go/internal/storage/nornicdb"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/crossplane"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/gomodules"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	postgreswake "github.com/eshu-hq/eshu/go/internal/storage/postgres/wake"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	projectorConnectionTimeout           = 10 * time.Second
	defaultNornicDBCanonicalWriteTimeout = storagenornicdb.DefaultCanonicalWriteTimeout
	canonicalWriteTimeoutEnv             = "ESHU_CANONICAL_WRITE_TIMEOUT"
)

// buildCrossplaneRedriveSweeper constructs the Crossplane cross-scope
// SATISFIED_BY re-drive sweeper (issue #5476) shared by two callers: the live
// post-Ack hook wired into projectorQueue.CrossplaneRedrive in
// buildProjectorService, and the periodic catch-up loop
// (runCrossplaneRedriveCatchUpLoop) started from main.go. Both must be wired
// -- the live hook alone cannot recover a sweep that failed partway through
// its fan-out or whose process crashed mid-sweep (see
// crossplanestore.CrossplaneSatisfiedByRedriveSweeper's doc comment).
func buildCrossplaneRedriveSweeper(
	database postgres.SQLDB,
	reducerQueue postgres.ReducerQueue,
	instruments *telemetry.Instruments,
) crossplanestore.CrossplaneSatisfiedByRedriveSweeper {
	return crossplanestore.CrossplaneSatisfiedByRedriveSweeper{
		DB:       postgres.SQLQueryer(database),
		State:    crossplanestore.NewCrossplaneRedriveStateStore(database),
		Replayer: reducerQueue,
		// The delta-base leg (#10094): a claim living only in the base of a
		// delta-active scope is invisible to the active leg.
		DeltaBase:   postgres.NewFactStore(database),
		Owner:       "projector",
		Instruments: instruments,
	}
}

// projectorAdmissionIntentWriter wraps the reducer queue with the
// projector's admission writer: per-source leg on when configured, global
// gate on only by explicit operator marks.
func projectorAdmissionIntentWriter(
	database db.Queryer,
	inner runtime.ReducerIntentWriter,
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (runtime.ReducerIntentWriter, error) {
	return reduceradmission.ProjectorAdmissionIntentWriter(database, inner, getenv, instruments, logger)
}

func buildProjectorService(
	database postgres.SQLDB,
	canonicalWriter runtime.CanonicalWriter,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (projector.Service, error) {
	projectorQueue := postgres.NewProjectorQueue(database, "projector", time.Minute)
	reducerQueue := postgres.NewReducerQueue(database, "projector", time.Minute)
	retryInjector, err := loadProjectorRetryInjector(getenv)
	if err != nil {
		return projector.Service{}, err
	}
	retryPolicy, err := loadProjectorRetryPolicy(getenv)
	if err != nil {
		return projector.Service{}, err
	}
	projectorQueue.RetryDelay = retryPolicy.RetryDelay
	projectorQueue.MaxAttempts = retryPolicy.MaxAttempts
	// Exponential backoff + jitter (#4450): without these, same-instant
	// failures reconverge on one visible_at and self-reinforce into a retry
	// storm. See runtime.RetryPolicyConfig's doc comment for the formula.
	projectorQueue.MaxRetryDelay = retryPolicy.MaxRetryDelay
	projectorQueue.JitterFraction = retryPolicy.JitterFraction
	projectorQueue.Instruments = instruments
	goEvidenceStore := newProjectorGoEvidenceFencer(database, instruments)
	projectorQueue.GoEvidenceFencer = goEvidenceStore
	projectorQueue.GoStaleEvidenceFencer = newProjectorGoStaleEvidenceFencer(goEvidenceStore, instruments)
	// Closes the Crossplane cross-scope SATISFIED_BY XRD-lag false-negative
	// window (issue #5476): after Ack activates a generation, re-drive any
	// OTHER scope's unresolved Claims matching a newly-active XRD. See
	// crossplanestore.CrossplaneSatisfiedByRedriveSweeper's doc comment. This live
	// hook alone cannot recover from a transient error or crash mid-sweep;
	// runCrossplaneRedriveCatchUpLoop (wired in main.go from the SAME
	// buildCrossplaneRedriveSweeper helper) is the required recovery path --
	// see that function's doc comment (issue #5476 P1-a).
	projectorQueue.CrossplaneRedrive = buildCrossplaneRedriveSweeper(database, reducerQueue, instruments)

	// The standalone projector shares the ingester's per-source admission
	// leg (#10882 decision 3) so committed hosted generations cannot bypass
	// pacing at the last hop. The global database-protection gate stays off
	// here unless an operator sets a mark for this process: with no
	// thresholds set the writer comes back unwrapped.
	intentWriter, err := projectorAdmissionIntentWriter(database, reducerQueue, getenv, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}
	projectorQueue.ConfigStateDriftTrigger = newProjectorConfigStateDriftTrigger(intentWriter, database, instruments)
	runner, err := buildProjectorRuntime(database, canonicalWriter, intentWriter, retryInjector, getenv, tracer, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}

	sourcePacer, err := reduceradmission.NewSourcePacer(database, getenv, instruments, logger)
	if err != nil {
		return projector.Service{}, err
	}
	var workWakeDSN string
	if pgCfg, pgErr := runtimecfg.LoadPostgresConfig(getenv); pgErr == nil {
		workWakeDSN = pgCfg.DSN
	}
	workWakeListener, fallbackPoll, err := postgreswake.NewListenerFromEnv(
		getenv,
		workWakeDSN,
		postgreswake.StageProjector,
		[]string{postgreswake.ChannelProjector},
		instruments,
		logger,
	)
	if err != nil {
		return projector.Service{}, fmt.Errorf("configure projector work wake: %w", err)
	}
	var workWake projector.WorkWakeSource
	if workWakeListener != nil {
		workWake = workWakeListener
	}

	return projector.Service{
		PollInterval:         time.Second,
		WorkWake:             workWake,
		FallbackPollInterval: fallbackPoll,
		// #10882 F8: a slowed source's claim is released before any write.
		SourcePacer: sourcePacer,
		// #11435: fail fast before LoadProjectionFacts when global marks are enabled.
		AdmissionPrechecker: reduceradmission.AdmissionPrecheckerFromWriter(intentWriter),
		WorkSource:          projectorQueue,
		FactStore:           postgres.NewFactStore(database).WithInstruments(instruments).WithLogger(logger),
		Runner:              runner,
		WorkSink:            projectorQueue,
		Heartbeater:         projectorQueue,
		// #7319: the fence runs before every projection and inside Ack.
		DeltaBaselineFence: projectorQueue,
		// #7389: the write marker runs after LoadFacts, before the first write.
		WriteMarker:       projectorQueue,
		HeartbeatInterval: projectorHeartbeatInterval(projectorQueue.LeaseDuration),
		Tracer:            tracer,
		Instruments:       instruments,
		Logger:            logger,
		Workers:           projectorWorkerCount(getenv),
	}, nil
}

func projectorHeartbeatInterval(leaseDuration time.Duration) time.Duration {
	if leaseDuration <= 0 {
		return time.Minute
	}
	interval := leaseDuration / 3
	if interval <= 0 {
		return time.Second
	}
	if interval > time.Minute {
		return time.Minute
	}
	return interval
}

func projectorWorkerCount(getenv func(string) string) int {
	if raw := strings.TrimSpace(getenv("ESHU_PROJECTOR_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	n := cpubudget.UsableCPUs()
	if n > 8 {
		n = 8
	}
	if n < 1 {
		n = 1
	}
	return n
}

func buildProjectorRuntime(
	database postgres.SQLDB,
	canonicalWriter runtime.CanonicalWriter,
	intentWriter runtime.ReducerIntentWriter,
	retryInjector failure.RetryInjector,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (runtime.Runtime, error) {
	contentConfig, err := content.LoadWriterConfig(getenv)
	if err != nil {
		return runtime.Runtime{}, err
	}
	// Config-artifact derive (#8155): last step of every content Write; nil skips, refused checks stay live.
	// Bounded startup context so the encoding/fence checks fail fast on a wedged database.
	checkCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	configArtifactDeriver, err := postgres.NewConfigArtifactWriteDeriver(checkCtx, database, getenv, logger)
	if err != nil {
		return runtime.Runtime{}, err
	}

	return runtime.Runtime{
		CanonicalWriter:               canonicalWriter,
		ContentWriter:                 postgres.NewContentWriter(database).WithInstruments(instruments).WithEntityBatchSize(contentConfig.EntityBatchSize).WithConfigArtifactDeriver(configArtifactDeriver).WithConfigArtifactTracer(tracer),
		IntentWriter:                  intentWriter,
		PhasePublisher:                postgres.NewGraphProjectionPhaseStateStore(database),
		RepairQueue:                   postgres.NewGraphProjectionPhaseRepairQueueStore(database),
		RetryInjector:                 retryInjector,
		PackageRegistryIdentityLocker: lockstore.PackageRegistryIdentityLocker{DB: database},
		Tracer:                        tracer,
		Instruments:                   instruments,
		Logger:                        logger,
	}, nil
}

func openProjectorCanonicalWriter(
	parent context.Context,
	database postgres.SQLDB,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) (runtime.CanonicalWriter, io.Closer, error) {
	graphBackend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return nil, nil, err
	}
	// Differential capture (#6782 slice 3) opens before any datastore so a
	// half-configured capture fails closed with nothing to leak: the flag
	// without a directory errors here instead of running uncaptured.
	captureSession, err := capture.Open(getenv, "projector")
	if err != nil {
		return nil, nil, fmt.Errorf("open differential capture: %w", err)
	}
	nornicDBConfig := projectorNornicDBConfig{}
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		nornicDBConfig, err = loadProjectorNornicDBConfig(getenv)
		if err != nil {
			return nil, nil, err
		}
	}
	// Re-checks the applied graph schema marker while this process runs, so a
	// schema application recorded underneath an already-started projector stops
	// its canonical writes instead of only refusing the next one to start.
	schemaFence, err := graphschemacompat.NewWriteFenceForRuntime(postgres.SQLQueryer(database), getenv)
	if err != nil {
		return nil, nil, err
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(parent, getenv)
	if err != nil {
		return nil, nil, err
	}

	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	rawExecutor := projectorNeo4jExecutor{
		Driver:       driver,
		DatabaseName: cfg.DatabaseName,
		TxTimeout:    projectorCanonicalTransactionTimeout(graphBackend, getenv),
		Instruments:  instruments,
	}
	if nornicDBConfig.GroupedWritesRequested {
		slog.Warn("NornicDB canonical grouped writes requested; committing per dependency phase — whole-materialization atomic is unsupported on NornicDB (#4027)",
			"graph_backend", string(graphBackend),
			"env_var", projectorNornicDBCanonicalGroupedWritesEnv)
	}
	executor := projectorCanonicalExecutorForGraphBackend(
		rawExecutor,
		graphBackend,
		nornicDBConfig,
		getenv,
		tracer,
		instruments,
		captureSession,
	)
	writer, err := newProjectorCanonicalNodeWriter(executor, graphBackend, neo4jBatchSize(getenv), instruments)
	if err != nil {
		_ = projectorNeo4jDriverCloser{Driver: driver, captureSession: captureSession}.Close()
		return nil, nil, err
	}
	writer = decorateProjectorCanonicalWriter(
		writer,
		tracer,
		driver,
		cfg.DatabaseName,
		schemaFence.Check,
		database,
		instruments,
	)
	writer = configureProjectorCanonicalWriter(writer, graphBackend, nornicDBConfig)

	return writer,
		projectorNeo4jDriverCloser{Driver: driver, captureSession: captureSession},
		nil
}

// decorateProjectorCanonicalWriter attaches the projector's resolvers, schema
// fence, and #8316 retired-repository observer to a fresh canonical writer.
func decorateProjectorCanonicalWriter(
	writer *sourcecypher.CanonicalNodeWriter,
	tracer trace.Tracer,
	driver neo4jdriver.DriverWithContext,
	databaseName string,
	schemaCheck func(context.Context) error,
	database postgres.SQLDB,
	instruments *telemetry.Instruments,
) *sourcecypher.CanonicalNodeWriter {
	return writer.WithTracer(tracer).WithTerraformStateOwnershipResolver(
		// driftOverlay routes the backend-anchor read through the shared
		// delta-overlay helper (#10006).
		projectorTerraformStateOwnershipResolver{resolver: tfstatebackend.NewResolver(postgres.TerraformDriftOverlay{
			Store:  postgres.NewFactStore(database).WithInstruments(instruments),
			Caller: postgres.TerraformBackendCallerProjector,
		})},
	).WithTerraformStateConfigMatchResolver(
		projectorTerraformStateConfigMatchResolver{driver: driver, databaseName: databaseName},
	).WithKustomizeOverlayResolver(
		projectorKustomizeOverlayResolver{driver: driver, databaseName: databaseName},
	).WithSchemaWriteFence(schemaCheck).WithRetiredRepositoryObserver(
		projectorRetiredRepositoryObserver(database),
	)
}

// newProjectorCanonicalNodeWriter builds the canonical writer with the #7245
// infra search key dialect resolved from the configured graph backend: Neo4j
// writes the key, NornicDB keeps its statements byte for byte.
func newProjectorCanonicalNodeWriter(
	executor sourcecypher.Executor,
	graphBackend runtimecfg.GraphBackend,
	batchSize int,
	instruments *telemetry.Instruments,
) (*sourcecypher.CanonicalNodeWriter, error) {
	searchKey, err := search.DialectForBackend(graph.SchemaBackend(graphBackend))
	if err != nil {
		return nil, err
	}
	return sourcecypher.NewCanonicalNodeWriterWithDialect(executor, batchSize, instruments, searchKey), nil
}

// projectorRetiredRepositoryObserver invalidates the
// deployable_unit_correlation reopen fingerprints of every repository the
// path-conflict retirement deleted (#8316), so the next maintenance pass
// re-opens the items that lost edges with the retired node. On NornicDB the
// bare retirement reports no id and the observer never fires; the gap
// reconciliation covers those losses.
func projectorRetiredRepositoryObserver(database postgres.SQLDB) sourcecypher.RetiredRepositoryObserver {
	fingerprints := postgres.NewRelationshipStore(database)
	return func(ctx context.Context, repoIDs []string) error {
		_, err := fingerprints.InvalidateDeployableUnitReopenFingerprintsForRepos(ctx, repoIDs)
		return err
	}
}

func projectorNornicDBCanonicalWriteTimeout(getenv func(string) string) time.Duration {
	raw := strings.TrimSpace(getenv(canonicalWriteTimeoutEnv))
	if raw == "" {
		return defaultNornicDBCanonicalWriteTimeout
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		return defaultNornicDBCanonicalWriteTimeout
	}
	return parsed
}

// projectorCanonicalTransactionTimeout returns the server-side transaction
// timeout for projector graph writes. NornicDB keeps its
// ESHU_CANONICAL_WRITE_TIMEOUT default; Neo4j falls back to its 300s default
// (issue #7471) unless the variable is explicitly configured.
func projectorCanonicalTransactionTimeout(
	graphBackend runtimecfg.GraphBackend,
	getenv func(string) string,
) time.Duration {
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		return projectorNornicDBCanonicalWriteTimeout(getenv)
	}
	return neo4jCanonicalWriteTimeout(getenv)
}

func neo4jBatchSize(getenv func(string) string) int {
	raw := strings.TrimSpace(getenv("ESHU_NEO4J_BATCH_SIZE"))
	if raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func newProjectorGoEvidenceFencer(database db.ExecQueryer, instruments *telemetry.Instruments) gomodules.Store {
	return gomodules.NewStore(database).
		WithHolderReopener(postgres.ReopenSupplyChainImpactHolderInTransaction).
		WithGoEvidenceLockObserver(func(ctx context.Context, wait time.Duration, timedOut bool) {
			instruments.RecordGoFenceAdvisoryLockWait(ctx, wait, timedOut)
		})
}
