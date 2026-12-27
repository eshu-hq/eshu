// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main //nolint:filelength // 503 lines: bootstrap projector assembly; the #8648 bounded derive-check wiring tipped it over

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector/githost"
	"github.com/eshu-hq/eshu/go/internal/collector/githost/preparse"
	"github.com/eshu-hq/eshu/go/internal/collector/gitsatellite"
	"github.com/eshu-hq/eshu/go/internal/content"
	"github.com/eshu-hq/eshu/go/internal/graph/capture"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	"github.com/eshu-hq/eshu/go/internal/relationships/tfstatebackend"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	phasegroup "github.com/eshu-hq/eshu/go/internal/storage/cypher/phase/group"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	linksfreshnessstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/freshness/links"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/lock"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const bootstrapIndexConnectionTimeout = 10 * time.Second

func buildBootstrapCollector(
	ctx context.Context,
	database bootstrapDB,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	cliArgs bootstrapArgs,
) (collectorDeps, error) {
	instrumentedDB := &postgres.InstrumentedDB{
		Inner:       database,
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "bootstrap-index",
	}

	config, err := githost.LoadRepoSyncConfig("bootstrap-index", getenv)
	if err != nil {
		return collectorDeps{}, err
	}
	applyBootstrapArgOverrides(&config, cliArgs)
	if cliArgs.Force && strings.TrimSpace(config.SourceMode) != "filesystem" && logger != nil {
		logger.Warn("bootstrap --force applies to filesystem source mode only; continuing without a forced re-parse",
			slog.String("source_mode", config.SourceMode))
	}
	discoveryOptions, err := githost.LoadDiscoveryOptionsFromEnv(getenv)
	if err != nil {
		return collectorDeps{}, err
	}

	snapshotOptions := githost.SatelliteOptions{
		BinaryPath:       gitsatellite.ResolveBinaryPath(getenv),
		ReposDir:         config.ReposDir,
		SCIP:             githost.LoadSnapshotSCIPConfig(getenv),
		ParseWorkers:     config.ParseWorkers,
		DiscoveryOptions: discoveryOptions,
		EmitDataflow:     githost.LoadEmitDataflowGate(getenv),
		GitlabHost:       config.GitlabHost,
	}
	source := &githost.GitSource{
		Component: "bootstrap-index",
		// Preparse stamps each stored generation's pre-parse identity, so the
		// ingester's first sweep can skip the parse (#7978 follow-up).
		Selector: &githost.NativeRepositorySelector{
			Config: config, Logger: logger,
			Preparse: func() preparse.Config { return githost.PreparseConfigFor(snapshotOptions, config, nil, nil) },
		},
		SnapshotOptions:        snapshotOptions,
		SnapshotWorkers:        config.SnapshotWorkers,
		LargeRepoThreshold:     config.LargeRepoThreshold,
		LargeRepoMaxConcurrent: config.LargeRepoMaxConcurrent,
		StreamBuffer:           config.StreamBuffer,
		Tracer:                 tracer,
		Instruments:            instruments,
		Logger:                 logger,
	}

	committer := newBootstrapIngestionStore(instrumentedDB, instruments, logger)
	// bootstrap-index runs the corpus-wide deferred relationship backfill as a
	// dedicated phase, so per-commit backfill would be duplicate work
	// (#4451, § T8).
	committer.SkipRelationshipBackfill = true

	return collectorDeps{
		source:      source,
		committer:   committer,
		commitLanes: commitLaneCount(getenv),
	}, nil
}

func buildBootstrapProjector(
	ctx context.Context,
	database bootstrapDB,
	canonicalWriter runtime.CanonicalWriter,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (projectorDeps, error) {
	instrumentedDB := &postgres.InstrumentedDB{
		Inner:       database,
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "bootstrap-index",
	}

	// LeaseOwner MUST be postgres.BootstrapIndexProjectorLeaseOwner, not a raw
	// literal: postgres.ProjectorQueue's config-state-drift runtime guard
	// (runConfigStateDriftTriggerHook) keys off this exact value to refuse
	// firing ConfigStateDriftTrigger on bootstrap-index's queue. Passing any
	// other string here would silently disable that guard.
	projectorQueue := postgres.NewProjectorQueue(instrumentedDB, postgres.BootstrapIndexProjectorLeaseOwner, time.Minute).
		WithClaimSourceSystem(string(scope.CollectorGit))
	// Exponential backoff + jitter (#4450): the one-shot bootstrap-index
	// projector must use the same PROJECTOR retry policy as the ingester so
	// same-instant retry failures don't reconverge on one visible_at and
	// self-reinforce into a retry storm. Without this the direct-constructed
	// queue keeps JitterFraction at its zero value (no jitter).
	projectorRetryPolicy, err := runtimecfg.LoadRetryPolicyConfig(getenv, "PROJECTOR")
	if err != nil {
		return projectorDeps{}, err
	}
	projectorQueue.RetryDelay, projectorQueue.MaxAttempts = projectorRetryPolicy.RetryDelay, projectorRetryPolicy.MaxAttempts
	projectorQueue.MaxRetryDelay = projectorRetryPolicy.MaxRetryDelay
	projectorQueue.JitterFraction = projectorRetryPolicy.JitterFraction
	// The queue owns the claim-conflict retry counter; without instruments a
	// bootstrap claim conflict is invisible to operators (#7122).
	projectorQueue.Instruments = instruments
	// #7127 PR-3b: with ESHU_CHANGED_SINCE_LINK_ENABLED on, Ack journals the
	// activation it commits into the changed-since ledger, as the ingester's
	// does; off (the default) Ack sends no ledger SQL.
	projectorQueue.ChangedSinceJournalEnabled = linksfreshnessstore.Enabled(getenv)
	reducerQueue := postgres.NewReducerQueue(instrumentedDB, "bootstrap-index", time.Minute)
	contentConfig, err := content.LoadWriterConfig(getenv)
	if err != nil {
		return projectorDeps{}, err
	}
	// Config-artifact derive (#8155): last step of every content Write; nil skips, refused checks stay live.
	// Bounded startup context so the encoding/fence checks fail fast on a wedged database.
	checkCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	configArtifactDeriver, err := postgres.NewConfigArtifactWriteDeriver(checkCtx, instrumentedDB, getenv, logger)
	if err != nil {
		return projectorDeps{}, err
	}
	runtime := runtime.Runtime{
		CanonicalWriter: canonicalWriter,
		ContentWriter: postgres.NewContentWriter(instrumentedDB).
			WithLogger(logger).
			WithInstruments(instruments).
			WithEntityBatchSize(contentConfig.EntityBatchSize).
			WithConfigArtifactDeriver(configArtifactDeriver).
			WithConfigArtifactTracer(tracer),
		IntentWriter:                  reducerQueue,
		PhasePublisher:                postgres.NewGraphProjectionPhaseStateStore(instrumentedDB),
		RepairQueue:                   postgres.NewGraphProjectionPhaseRepairQueueStore(instrumentedDB),
		PackageRegistryIdentityLocker: lockstore.PackageRegistryIdentityLocker{DB: instrumentedDB},
		Tracer:                        tracer,
		Instruments:                   instruments,
		Logger:                        logger,
	}

	return projectorDeps{
		workSource:        projectorQueue,
		factStore:         postgres.NewFactStore(instrumentedDB).WithInstruments(instruments).WithLogger(logger),
		runner:            runtime,
		workSink:          projectorQueue,
		heartbeater:       projectorQueue,
		heartbeatInterval: bootstrapProjectorHeartbeatInterval(projectorQueue.LeaseDuration),
		baselineFence:     projectorQueue,
		writeMarker:       projectorQueue,
	}, nil
}

// bootstrapProjectorHeartbeatInterval renews leases well before expiry while
// avoiding excessive wakeups for long lease durations.
func bootstrapProjectorHeartbeatInterval(leaseDuration time.Duration) time.Duration {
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

// neo4jBatchSize reads ESHU_NEO4J_BATCH_SIZE from the environment.
// Returns 0 (use default) if unset or invalid.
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

// openBootstrapCanonicalWriter opens the canonical graph writer for the
// configured backend. database is the already-open Postgres handle
// bootstrap-index's main() owns; it is threaded in, not opened here, so the
// #5443 MATCHES_STATE ownership resolver reuses the process's single
// Postgres connection instead of duplicating a lifecycle -- the same pattern
// cmd/projector's openProjectorCanonicalWriter and cmd/ingester's
// openIngesterCanonicalWriter follow.
func openBootstrapCanonicalWriter(
	parent context.Context,
	database bootstrapDB,
	getenv func(string) string,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
) (runtime.CanonicalWriter, io.Closer, *deployableUnitGapReader, error) {
	graphBackend, err := runtimecfg.LoadGraphBackend(getenv)
	if err != nil {
		return nil, nil, nil, err
	}
	// Differential capture (#6782 slice 3) opens before any datastore so a
	// half-configured capture fails closed with nothing to leak: the flag
	// without a directory errors here instead of running uncaptured.
	captureSession, err := capture.Open(getenv, "bootstrap-index")
	if err != nil {
		return nil, nil, nil, fmt.Errorf("open differential capture: %w", err)
	}
	driver, cfg, err := runtimecfg.OpenNeo4jDriver(parent, getenv)
	if err != nil {
		return nil, nil, nil, err
	}

	profileGroupStatements, err := bootstrapNeo4jProfileGroupStatements(getenv)
	if err != nil {
		_ = closeBootstrapNeo4jDriver(driver)
		return nil, nil, nil, err
	}
	warnUnboundedNeo4jWriteTimeout(slog.Default(), graphBackend, getenv)
	rawExecutor := bootstrapNeo4jExecutor{
		Driver:                 driver,
		DatabaseName:           cfg.DatabaseName,
		TxTimeout:              bootstrapCanonicalTransactionTimeout(graphBackend, getenv),
		ProfileGroupStatements: profileGroupStatements,
		Instruments:            instruments,
	}

	// The shared in-flight canonical permit pool (issue #4515, Lane B) is
	// constructed exactly ONCE here, per bootstrap-index run, and threaded
	// into bootstrapCanonicalExecutorForGraphBackend so every concurrent
	// canonical write this run performs — across every projector.Service
	// worker and every concurrent chunk in the entity-phase fan-out
	// (executeEntityPhaseGroupConcurrently) — draws from the same budget. See
	// newBootstrapCanonicalGate and bootstrapCanonicalExecutorForGraphBackend
	// for why the gate wraps the inner GroupExecutor layer rather than the
	// outer per-phase-group call. Default unset ceiling (both
	// ESHU_GRAPH_WRITE_MAX_IN_FLIGHT and
	// ESHU_GRAPH_WRITE_CANONICAL_MAX_IN_FLIGHT) yields a nil gate, so behavior
	// is unchanged until an operator opts in.
	canonicalGate := newBootstrapCanonicalGate(getenv, instruments)

	executor, err := bootstrapCanonicalExecutorForGraphBackend(
		rawExecutor,
		graphBackend,
		getenv,
		tracer,
		instruments,
		canonicalGate,
		captureSession,
	)
	if err != nil {
		_ = closeBootstrapNeo4jDriver(driver)
		return nil, nil, nil, err
	}

	writer, err := newBootstrapCanonicalNodeWriter(executor, graphBackend, neo4jBatchSize(getenv), instruments)
	if err != nil {
		_ = closeBootstrapNeo4jDriver(driver)
		return nil, nil, nil, err
	}
	writer = writer.WithTracer(tracer).WithTerraformStateOwnershipResolver(
		// driftOverlay routes the backend-anchor read through the shared
		// delta-overlay helper (#10006).
		bootstrapTerraformStateOwnershipResolver{resolver: tfstatebackend.NewResolver(postgres.TerraformDriftOverlay{
			Store:  postgres.NewFactStore(database).WithInstruments(instruments),
			Caller: postgres.TerraformBackendCallerBootstrapIndex,
		})},
	).WithTerraformStateConfigMatchResolver(
		bootstrapTerraformStateConfigMatchResolver{driver: driver, databaseName: cfg.DatabaseName},
	).WithKustomizeOverlayResolver(
		bootstrapKustomizeOverlayResolver{driver: driver, databaseName: cfg.DatabaseName},
	).WithRetiredRepositoryObserver(
		bootstrapRetiredRepositoryObserver(database),
	)
	labelBatchSizes := map[string]int(nil)
	orderedLabels := []string(nil)
	fileBatchSize := 0
	entityBatchSize := 0
	batchedEntityContainment := false
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		fileBatchSize, err = nornicDBPositiveIntEnv(getenv, nornicDBFileBatchSizeEnv, defaultNornicDBFileBatchSize)
		if err != nil {
			_ = closeBootstrapNeo4jDriver(driver)
			return nil, nil, nil, err
		}
		entityBatchSize, err = nornicDBPositiveIntEnv(getenv, nornicDBEntityBatchSizeEnv, defaultNornicDBEntityBatchSize)
		if err != nil {
			_ = closeBootstrapNeo4jDriver(driver)
			return nil, nil, nil, err
		}
		labelBatchSizes, err = nornicDBEntityLabelBatchSizes(getenv, entityBatchSize)
		if err != nil {
			_ = closeBootstrapNeo4jDriver(driver)
			return nil, nil, nil, err
		}
		batchedEntityContainment, err = nornicDBBatchedEntityContainmentEnabled(getenv)
		if err != nil {
			_ = closeBootstrapNeo4jDriver(driver)
			return nil, nil, nil, err
		}
		orderedLabels = orderedBootstrapEntityBatchLabels(labelBatchSizes)
	}
	writer = configureBootstrapCanonicalWriter(writer, bootstrapCanonicalWriterConfig{
		GraphBackend:                      graphBackend,
		FileBatchSize:                     fileBatchSize,
		EntityBatchSize:                   entityBatchSize,
		EntityLabelBatchSizes:             labelBatchSizes,
		DisableNornicDBBatchedContainment: !batchedEntityContainment,
		OrderedEntityLabelBatchSizeLabels: orderedLabels,
	})

	return writer, bootstrapNeo4jDriverCloser{Driver: driver, captureSession: captureSession}, &deployableUnitGapReader{
		driver:       driver,
		databaseName: cfg.DatabaseName,
	}, nil
}

type bootstrapNeo4jExecutor struct {
	Driver                 neo4jdriver.DriverWithContext
	DatabaseName           string
	TxTimeout              time.Duration
	ProfileGroupStatements bool
	Instruments            *telemetry.Instruments
}

func (e bootstrapNeo4jExecutor) ExecuteGroup(ctx context.Context, stmts []sourcecypher.Statement) error {
	if e.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}
	if len(stmts) == 0 {
		return nil
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	rawCounts, err := session.ExecuteWrite(ctx, func(tx neo4jdriver.ManagedTransaction) (any, error) {
		counts := make([]sourcecypher.StatementRetractionCounts, 0, len(stmts))
		err := phasegroup.ExecuteProfiledStatementGroup(ctx, stmts, func(ctx context.Context, stmt sourcecypher.Statement) error {
			result, runErr := tx.Run(ctx, stmt.Cypher, stmt.Parameters)
			if runErr != nil {
				return runErr
			}
			retirement := sourcecypher.CollectRetirementReport(ctx, stmt.Cypher, result)
			summary, consumeErr := result.Consume(ctx)
			if consumeErr != nil {
				return consumeErr
			}
			counts = append(counts, bootstrapStatementRetractionCounts(stmt, summary))
			sourcecypher.ReportRetirementWriteCounts(ctx, stmt.Cypher, stmt.Parameters, sourcecypher.WriteCountersFromSummary(summary.Counters()), retirement)
			return nil
		}, e.ProfileGroupStatements, nil)
		if err != nil {
			return nil, err
		}
		return counts, nil
	}, e.transactionConfigurers()...)
	if err != nil {
		return err
	}
	if counts, ok := rawCounts.([]sourcecypher.StatementRetractionCounts); ok {
		sourcecypher.RecordReconciliationDriftRetractionCounts(ctx, e.Instruments, counts)
	}
	return nil
}

func (e bootstrapNeo4jExecutor) Execute(ctx context.Context, statement sourcecypher.Statement) error {
	if e.Driver == nil {
		return fmt.Errorf("neo4j driver is required")
	}

	session := e.Driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeWrite,
		DatabaseName: e.DatabaseName,
	})
	defer func() {
		_ = session.Close(ctx)
	}()

	result, err := session.Run(ctx, statement.Cypher, statement.Parameters, e.transactionConfigurers()...)
	if err != nil {
		return err
	}
	retirement := sourcecypher.CollectRetirementReport(ctx, statement.Cypher, result)
	summary, err := result.Consume(ctx)
	if err == nil {
		sourcecypher.RecordReconciliationDriftRetractions(
			ctx,
			e.Instruments,
			statement,
			int64(summary.Counters().NodesDeleted()),
			int64(summary.Counters().RelationshipsDeleted()),
		)
		sourcecypher.ReportRetirementWriteCounts(ctx, statement.Cypher, statement.Parameters, sourcecypher.WriteCountersFromSummary(summary.Counters()), retirement)
	}
	return err
}

func bootstrapStatementRetractionCounts(
	statement sourcecypher.Statement,
	summary neo4jdriver.ResultSummary,
) sourcecypher.StatementRetractionCounts {
	counters := summary.Counters()
	return sourcecypher.StatementRetractionCounts{
		Statement:            statement,
		NodesDeleted:         int64(counters.NodesDeleted()),
		RelationshipsDeleted: int64(counters.RelationshipsDeleted()),
	}
}

func (e bootstrapNeo4jExecutor) transactionConfigurers() []func(*neo4jdriver.TransactionConfig) {
	if e.TxTimeout <= 0 {
		return nil
	}
	return []func(*neo4jdriver.TransactionConfig){neo4jdriver.WithTxTimeout(e.TxTimeout)}
}

// bootstrapCanonicalTransactionTimeout returns the server-side transaction timeout for graph writes.
// NornicDB keeps its ESHU_CANONICAL_WRITE_TIMEOUT default; Neo4j falls back
// to its 300s default (issue #7471) unless the variable is explicitly configured.
func bootstrapCanonicalTransactionTimeout(graphBackend runtimecfg.GraphBackend, getenv func(string) string) time.Duration {
	if graphBackend == runtimecfg.GraphBackendNornicDB {
		return nornicDBCanonicalWriteTimeout(getenv)
	}
	return neo4jCanonicalWriteTimeout(getenv)
}

func bootstrapNeo4jProfileGroupStatements(getenv func(string) string) (bool, error) {
	raw := strings.TrimSpace(getenv("ESHU_NEO4J_PROFILE_GROUP_STATEMENTS"))
	if raw == "" {
		return false, nil
	}
	enabled, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("parse ESHU_NEO4J_PROFILE_GROUP_STATEMENTS=%q: %w", raw, err)
	}
	return enabled, nil
}

type bootstrapNeo4jDriverCloser struct {
	Driver neo4jdriver.DriverWithContext
	// captureSession surfaces a stashed streaming failure at shutdown. It
	// is nil unless differential capture opened a session; records already
	// stream to disk as statements execute, so Close never replays them.
	captureSession *capture.Session
}

func (c bootstrapNeo4jDriverCloser) Close() error {
	var sessionErr error
	if c.captureSession != nil {
		sessionErr = c.captureSession.Close()
	}
	return errors.Join(sessionErr, closeBootstrapNeo4jDriver(c.Driver))
}

func closeBootstrapNeo4jDriver(driver neo4jdriver.DriverWithContext) error {
	if driver == nil {
		return nil
	}

	closeCtx, cancel := context.WithTimeout(context.Background(), bootstrapIndexConnectionTimeout)
	defer cancel()
	return driver.Close(closeCtx)
}
