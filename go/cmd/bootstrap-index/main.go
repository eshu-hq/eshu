// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/collector"
	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	"github.com/eshu-hq/eshu/go/internal/projector"
	"github.com/eshu-hq/eshu/go/internal/projector/runtime"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	"github.com/eshu-hq/eshu/go/internal/telemetry"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

type bootstrapDB interface {
	db.ExecQueryer
	Close() error
}

type graphDeps struct {
	writer runtime.CanonicalWriter
	close  func() error
	// gapReconciler runs the #8316 deployable-unit gap reconciliation in
	// the maintenance pass, strictly before the correlation reopen. It is
	// a *deployableUnitGapReconciler in production; tests stub the
	// deployableUnitGapReconciliation seam. main wires it into
	// collectorDeps; runPipelined fails closed when it is nil so a
	// miswire can never silently disable the repair.
	gapReconciler deployableUnitGapReconciliation
}

type bootstrapCommitter interface {
	collector.Committer
	BackfillAllRelationshipEvidence(context.Context, trace.Tracer, *telemetry.Instruments) error
	MaterializeIaCReachability(context.Context, trace.Tracer, *telemetry.Instruments) error
	ReopenDeploymentMappingWorkItems(context.Context, trace.Tracer, *telemetry.Instruments) error
	// ReopenCodeImportRepoEdgeWorkItems replays succeeded code_import_repo_edge
	// reducer work items so they re-run once the cross-scope package-registry
	// owner facts they join against are present — the same after-the-fact
	// dependency ReopenDeploymentMappingWorkItems handles. Idempotent.
	ReopenCodeImportRepoEdgeWorkItems(context.Context, trace.Tracer, *telemetry.Instruments) error
	// ReopenSucceededReducerWorkItems replays succeeded reducer work items for the
	// given additive correlation domains (e.g. deployable_unit_correlation) so they
	// re-run once the resolved relationships they consume — produced by the
	// deployment_mapping reopen + cross-repo resolution in an earlier drain — exist.
	// Idempotent. It reports the actually-transitioned row count; the caller
	// emits the #11615 per-reason counter (maintenance_reopen for every
	// correlation domain) after its own commit point.
	ReopenSucceededReducerWorkItems(context.Context, trace.Tracer, *telemetry.Instruments, []string) (int64, error)
	// EnqueueConfigStateDriftIntents enqueues one config_state_drift reducer
	// intent per state_snapshot:* scope with an active generation. Phase 3.5
	// trigger required by the facts-first bootstrap ordering: drift consumes
	// both config-side parser facts and state-side collector facts, so the
	// reducer must re-claim those scopes after Phase 3 has reopened
	// deployment_mapping (see docs/internal/correlation-atlas/README.md and the
	// Phase 4 section of this binary's README.md).
	// Idempotent: the reducer queue dedupes on (domain, scope, generation).
	EnqueueConfigStateDriftIntents(context.Context, trace.Tracer, *telemetry.Instruments) error
}

type collectorDeps struct {
	source    collector.Source
	committer bootstrapCommitter
	// commitLanes is the number of concurrent commit lanes drainCollector
	// runs (#5130). Sized by commitLaneCount from
	// ESHU_BOOTSTRAP_COMMIT_LANES with a measured-plateau default.
	commitLanes int
	// gapReconciler runs the #8316 deployable-unit gap reconciliation in
	// the maintenance pass, strictly before the correlation reopen. It is
	// a *deployableUnitGapReconciler in production; tests stub the
	// deployableUnitGapReconciliation seam. runPipelined fails closed
	// when it is nil so a miswire can never silently disable the repair.
	gapReconciler deployableUnitGapReconciliation
}

// deployableUnitGapReconciliation is the maintenance-pass seam for the #8316
// deployable-unit gap reconciliation.
type deployableUnitGapReconciliation interface {
	Reconcile(context.Context) ([]string, int64, error)
}

type projectorDeps struct {
	workSource        projector.ProjectorWorkSource
	factStore         projector.FactStore
	runner            projector.ProjectionRunner
	workSink          projector.ProjectorWorkSink
	heartbeater       projector.ProjectorWorkHeartbeater
	heartbeatInterval time.Duration
	// baselineFence is the #7319 delta-baseline fence; drainProjector refuses
	// to run without it.
	baselineFence projector.DeltaBaselineFence
	// writeMarker is the #7389 projection write-start marker; drainProjector
	// refuses to run without it.
	writeMarker projector.ProjectionWriteMarker
}

type (
	openBootstrapDBFn              func(context.Context, func(string) string, *slog.Logger, time.Duration) (bootstrapDB, error)
	applyBootstrapFn               func(context.Context, bootstrapDB, *slog.Logger) error
	finalizeContentSearchIndexesFn func(context.Context, bootstrapDB) error
	openGraphFn                    func(context.Context, bootstrapDB, func(string) string, trace.Tracer, *telemetry.Instruments) (graphDeps, error)
	buildCollectorFn               func(context.Context, bootstrapDB, func(string) string, trace.Tracer, *telemetry.Instruments, *slog.Logger) (collectorDeps, error)
	buildProjectorFn               func(context.Context, bootstrapDB, runtime.CanonicalWriter, func(string) string, trace.Tracer, *telemetry.Instruments, *slog.Logger) (projectorDeps, error)
	discoveryAdvisorySink          func(collector.DiscoveryAdvisoryReport) error
)

const contentSearchIndexFinalizationTimeout = 15 * time.Minute

func main() {
	if handled, err := printBootstrapIndexVersionFlag(os.Args[1:], os.Stdout); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	cliArgs, err := parseBootstrapArgs(os.Args[1:])
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		_, _ = fmt.Fprint(os.Stderr, bootstrapUsage())
		os.Exit(1)
	}
	if cliArgs.ShowHelp {
		_, _ = fmt.Fprint(os.Stdout, bootstrapUsage())
		return
	}

	collectorFn := func(ctx context.Context, database bootstrapDB, getenv func(string) string, tracer trace.Tracer, instruments *telemetry.Instruments, logger *slog.Logger) (collectorDeps, error) {
		return buildBootstrapCollector(ctx, database, getenv, tracer, instruments, logger, cliArgs)
	}

	if err := run(
		context.Background(),
		os.Getenv,
		openBootstrapDB,
		applySchemaFromEnv(os.Getenv),
		func(ctx context.Context, database bootstrapDB) error {
			beginner, ok := database.(db.Beginner)
			if !ok {
				return fmt.Errorf("bootstrap database does not support transactions")
			}
			return postgres.EnsureContentSearchIndexes(ctx, beginner)
		},
		productionSecretLines(),
		ensureBootstrapGraphSchema,
		openBootstrapGraph,
		collectorFn,
		buildBootstrapProjector,
	); err != nil {
		slog.Error("bootstrap-index failed", "error", err)
		os.Exit(1)
	}
}

func printBootstrapIndexVersionFlag(args []string, stdout io.Writer) (bool, error) {
	return buildinfo.PrintVersionFlag(args, stdout, "eshu-bootstrap-index")
}

func run(
	ctx context.Context,
	getenv func(string) string,
	openDBFn openBootstrapDBFn,
	schemaFn applyBootstrapFn,
	finalizeContentSearchIndexesFn finalizeContentSearchIndexesFn,
	secretLines secretLinesLifecycle,
	graphSchemaFn ensureBootstrapGraphSchemaFn,
	graphFn openGraphFn,
	collectorFn buildCollectorFn,
	projectorFn buildProjectorFn,
) (err error) {
	// Initialize telemetry
	bootstrap, err := telemetry.NewBootstrap("bootstrap-index")
	if err != nil {
		return fmt.Errorf("telemetry bootstrap: %w", err)
	}
	providers, err := telemetry.NewProviders(ctx, bootstrap)
	if err != nil {
		return fmt.Errorf("telemetry providers: %w", err)
	}
	defer func() {
		_ = providers.Shutdown(context.Background())
	}()

	logger := telemetry.NewLogger(bootstrap, "collector", "bootstrap-index")
	tracer := providers.TracerProvider.Tracer(telemetry.DefaultSignalName)
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		return fmt.Errorf("telemetry instruments: %w", err)
	}
	// Count invariant violations on eshu_dp_runtime_invariant_violations_total.
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))

	runtimecfg.ConfigureMemoryLimit(logger)
	logger.Info("starting bootstrap-index")

	pprofSrv, err := runtimecfg.NewPprofServer(getenv)
	if err != nil {
		return fmt.Errorf("pprof server: %w", err)
	}
	if pprofSrv != nil {
		if err := pprofSrv.Start(ctx); err != nil {
			return fmt.Errorf("pprof server start: %w", err)
		}
		logger.Info("pprof server listening", "addr", pprofSrv.Addr())
		defer func() {
			_ = pprofSrv.Stop(context.Background())
		}()
	}

	// The schema ownership wait bounds three sequential waits before any work
	// starts: the deferred-writer probe (a reducer rebuild), the run lock, and
	// the schema apply.
	schemaOptions, err := schemaOptionsFromEnv(getenv, logger)
	if err != nil {
		return err
	}
	database, err := openBootstrapDatabaseWithPoolBudget(ctx, getenv, logger, schemaOptions.OwnershipWait, openDBFn)
	if err != nil {
		return err
	}
	// The fence in migration 109 marks content writes from connections
	// without the derive-aware writer setting; say loudly if ours lack it.
	inventory.VerifyWriterSession(ctx, database, logger)
	defer func() {
		if closeErr := database.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	// One deferred bulk load at a time: hold the run lock from before the
	// schema apply until after finalize, on every path. The epoch fence alone
	// cannot stop an earlier finalizer from publishing ready over a concurrent
	// load's underived rows, so a second run waits (bounded), then fails naming
	// the holder (#7125).
	releaseBulkLoad, err := secretLines.lock(ctx, database, logger, schemaOptions.OwnershipWait)
	if err != nil {
		logger.ErrorContext(ctx, "secret lines bulk load lock refused",
			"event_name", "secret_lines.bulk_load_lock_refused",
			telemetry.FailureClassAttr("secret_lines_bulk_load_lock_refused"),
			"error", err)
		return err
	}
	defer func() {
		if releaseErr := releaseBulkLoad(ctx); releaseErr != nil {
			logger.ErrorContext(ctx, "secret lines bulk load lock release failed",
				"event_name", "secret_lines.bulk_load_lock_release_failed",
				telemetry.FailureClassAttr("secret_lines_bulk_load_lock_release_failure"),
				"error", releaseErr)
			err = errors.Join(err, releaseErr)
		}
	}()

	if err = schemaFn(ctx, database, logger); err != nil {
		return err
	}
	// Every connection of this pool skips the write-time secret-line derivation
	// (secretlines.DeferredSessionSQL), so readiness must be off, durably,
	// before the first content write (#7125).
	secretEpoch, err := secretLines.begin(ctx, database)
	if err != nil {
		return err
	}
	if err = graphSchemaFn(ctx, database, getenv, logger); err != nil {
		return err
	}

	gd, err := graphFn(ctx, database, getenv, tracer, instruments)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := gd.close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	cd, err := collectorFn(ctx, database, getenv, tracer, instruments, logger)
	if err != nil {
		return err
	}

	// Build projector deps before starting collector so both can run concurrently.
	// The Postgres projector queue uses FOR UPDATE SKIP LOCKED, so concurrent
	// collection (producing queue items) and projection (claiming them) is safe.
	pd, err := projectorFn(ctx, database, gd.writer, getenv, tracer, instruments, logger)
	if err != nil {
		return err
	}

	workers := projectionWorkerCount(getenv)
	// Bound commit lanes by the shared Postgres pool AFTER the projection
	// worker count is known: every lane holds an open transaction on the
	// pool it shares with the concurrent projector (#5135 review). Log the
	// full derivation — requested, pool size, reserve, effective — so an
	// operator can see WHY the effective count differs from the request.
	requestedLanes := cd.commitLanes
	maxOpenConns := postgresMaxOpenConns(getenv)
	cd.commitLanes = effectiveCommitLanes(requestedLanes, maxOpenConns, workers)
	cd.gapReconciler = gd.gapReconciler // Postgres store + graph probe handles ride the graph deps.
	logger.Info(
		"starting pipelined bootstrap",
		slog.Int("projection_workers", workers),
		slog.Int("commit_lanes_requested", requestedLanes),
		slog.Int("commit_lanes", cd.commitLanes),
		slog.Int("postgres_max_open_conns", maxOpenConns),
		slog.Int("commit_lane_reserve", commitLaneReserve(workers)),
		telemetry.PhaseAttr(telemetry.PhaseEmission),
	)

	reportPath := strings.TrimSpace(getenv("ESHU_DISCOVERY_REPORT"))
	reports := make([]collector.DiscoveryAdvisoryReport, 0)
	var reportSink discoveryAdvisorySink
	if reportPath != "" {
		reportSink = func(report collector.DiscoveryAdvisoryReport) error {
			reports = append(reports, report)
			return nil
		}
	}

	pipelineErr := runPipelined(ctx, cd, pd, workers, tracer, instruments, logger, reportSink)
	if reportPath != "" {
		if writeErr := writeDiscoveryAdvisoryReports(reportPath, reports); writeErr != nil {
			return errors.Join(pipelineErr, writeErr)
		}
	}
	if pipelineErr != nil {
		return pipelineErr
	}

	return finalizeBootstrapContent(ctx, database, logger, instruments, finalizeContentSearchIndexesFn, secretLines, secretEpoch)
}

func recordContentSearchIndexFinalizationDuration(
	ctx context.Context,
	instruments *telemetry.Instruments,
	start time.Time,
) float64 {
	duration := time.Since(start).Seconds()
	if instruments != nil {
		instruments.BootstrapPipelinePhaseDuration.Record(
			ctx,
			duration,
			metric.WithAttributes(
				telemetry.AttrBootstrapPhase(telemetry.BootstrapPhaseContentIndexFinalization),
				telemetry.AttrCollectorKind("bootstrap-index"),
			),
		)
	}
	return duration
}
