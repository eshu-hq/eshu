// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	pgrecovery "github.com/eshu-hq/eshu/go/internal/storage/postgres/recovery"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/app"
	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	graphschemacompat "github.com/eshu-hq/eshu/go/internal/graph/compat"
	"github.com/eshu-hq/eshu/go/internal/recovery"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/infra/inventory"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/telemetry/snapshot"
)

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-ingester"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	role, err := resolveIngesterRole(os.Args[1:], os.Getenv)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if err := run(context.Background(), role); err != nil {
		slog.Error("ingester failed", "error", err)
		os.Exit(1)
	}
}

func run(parent context.Context, role ingesterRole) error {
	tel, err := newIngesterTelemetry(parent)
	if err != nil {
		return err
	}
	defer func() {
		_ = tel.providers.Shutdown(context.Background())
	}()
	logger, tracer, instruments := tel.logger, tel.tracer, tel.instruments

	runtimecfg.ConfigureMemoryLimit(logger)
	// Reap adopted git-helper zombies: every fetch/clone orphans one
	// short-lived helper grandchild that reparents to PID 1, and without an
	// init process those zombies accumulate until fork fails pod-wide.
	runtimecfg.StartOrphanReaper(parent, logger)
	logger.Info("starting ingester", "role", string(role))

	stopPprof, err := startIngesterPprof(parent, logger)
	if err != nil {
		return err
	}
	defer stopPprof()

	db, err := openIngesterPostgres(parent, logger)
	if err != nil {
		return err
	}
	defer func() {
		_ = db.Close()
	}()

	// The queue gauges never query Postgres on a scrape: a background
	// refresher runs the bounded queue reads on its own goroutines and the
	// gauge callbacks serve the last snapshot (#7064). When a distinct physical
	// standby reader is configured, these non-admission Family 16 gauge refreshes
	// route to the standby reader pool and fall back to primary otherwise (#11233).
	queueObserver, _, closeQueueObserver, err := openIngesterQueueObserver(parent, os.Getenv, db, logger)
	if err != nil {
		return fmt.Errorf("open postgres queue gauge observer: %w", err)
	}
	defer func() {
		_ = closeQueueObserver()
	}()
	postgresRefresher, err := registerPostgresQueueGauges(instruments, tel.meter, queueObserver, os.Getenv, logger)
	if err != nil {
		return fmt.Errorf("register postgres queue gauges: %w", err)
	}

	canonicalWriter, canonicalCloser, err := openIngesterCanonicalWriterForRole(parent, role, postgres.SQLDB{DB: db}, os.Getenv, logger, tracer, instruments)
	if err != nil {
		return err
	}
	if canonicalCloser != nil {
		defer func() {
			_ = canonicalCloser.Close()
		}()
	}

	instrumentedDB := &postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: db},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "ingester",
	}

	// Intake listeners are validated and fully wired before the
	// collector/projector service exists, so a half-wired commit or
	// webhook contract fails startup before this process claims any work.
	commitListenerDB := &postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: db},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "commit_listener",
	}
	commitListener, err := prepareCommitListener(os.Getenv, commitListenerDB, instruments, logger)
	if err != nil {
		return err
	}
	webhookListener, err := prepareWebhookIntakeListener(parent, os.Getenv, db, tracer, instruments, logger)
	if err != nil {
		return err
	}

	runner, err := buildIngesterServiceForRole(
		instrumentedDB,
		canonicalWriter,
		os.Getenv,
		os.Getwd,
		os.Environ,
		tracer,
		instruments,
		logger,
		role,
	)
	if err != nil {
		return err
	}

	service, err := buildIngesterHostedService(db, runner, tel)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	loops := startIngesterBackgroundLoops(ctx, role, postgresRefresher, instrumentedDB, tel)
	commitDone := startPreparedListener(ctx, commitListener, stop)
	webhookDone := startPreparedListener(ctx, webhookListener, stop)

	runErr := service.Run(ctx)
	stop()
	loops.waitCrossplaneRedrive()
	loops.waitGoStaleEvidence()
	loops.waitPostgresGauges()
	return awaitIntakeListeners(runErr, commitDone, webhookDone)
}

// preparedListener is one validated intake lane (commit or webhook) that
// serves until the process context ends.
type preparedListener interface {
	start(context.Context) <-chan error
}

// startPreparedListener starts a prepared lane and cancels the process
// context when the lane fails, so a dead intake listener never leaves
// the ingester claiming work behind it. A nil lane (dark) returns nil.
func startPreparedListener[T preparedListener](ctx context.Context, lane T, stop context.CancelFunc) <-chan error {
	// A dark lane is a typed-nil prepared listener whose start returns a
	// nil channel, so there is nothing to forward.
	raw := lane.start(ctx)
	if raw == nil {
		return nil
	}
	done := make(chan error, 1)
	go func() {
		err := <-raw
		if listenerServeFailed(err) {
			stop()
		}
		done <- err
	}()
	return done
}

// awaitPreparedListener waits for one started lane to drain. A nil
// channel means the lane was dark, so there is nothing to wait for.
func awaitPreparedListener(done <-chan error) error {
	if done == nil {
		return nil
	}
	return <-done
}

// awaitIntakeListeners always drains both intake lanes before run
// returns, so the deferred canonical-writer, queue-observer, database,
// and telemetry closes execute strictly after both HTTP servers stop
// serving. Neither a service.Run error nor one lane's serve failure may
// skip the other lane's drain; every failure is joined for the caller.
func awaitIntakeListeners(runErr error, commitDone, webhookDone <-chan error) error {
	commitErr := awaitPreparedListener(commitDone)
	webhookErr := awaitPreparedListener(webhookDone)

	errs := make([]error, 0, 3)
	if runErr != nil {
		errs = append(errs, runErr)
	}
	if listenerServeFailed(commitErr) {
		errs = append(errs, commitErr)
	}
	if listenerServeFailed(webhookErr) {
		errs = append(errs, webhookErr)
	}
	return errors.Join(errs...)
}

// ingesterTelemetry bundles the OTEL handles run wires into every store
// and service the ingester builds.
type ingesterTelemetry struct {
	providers   *telemetry.Providers
	logger      *slog.Logger
	tracer      trace.Tracer
	meter       metric.Meter
	instruments *telemetry.Instruments
}

// newIngesterTelemetry bootstraps the OTEL providers, logger, tracer,
// meter, and instruments, and registers the invariant-violation reporter.
func newIngesterTelemetry(parent context.Context) (*ingesterTelemetry, error) {
	bootstrap, err := telemetry.NewBootstrap("ingester")
	if err != nil {
		return nil, fmt.Errorf("telemetry bootstrap: %w", err)
	}
	logger := newCanonicalLogger(bootstrap, nil)
	providers, err := telemetry.NewProviders(parent, bootstrap)
	if err != nil {
		return nil, fmt.Errorf("telemetry providers: %w", err)
	}
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		_ = providers.Shutdown(context.Background())
		return nil, fmt.Errorf("telemetry instruments: %w", err)
	}
	// Count invariant violations on eshu_dp_runtime_invariant_violations_total.
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
	return &ingesterTelemetry{
		providers:   providers,
		logger:      logger,
		tracer:      providers.TracerProvider.Tracer(telemetry.DefaultSignalName),
		meter:       meter,
		instruments: instruments,
	}, nil
}

// startIngesterPprof starts the optional pprof server and returns its
// stop function (a no-op when no pprof address is configured).
func startIngesterPprof(parent context.Context, logger *slog.Logger) (func(), error) {
	pprofSrv, err := runtimecfg.NewPprofServer(os.Getenv)
	if err != nil {
		return nil, fmt.Errorf("pprof server: %w", err)
	}
	if pprofSrv == nil {
		return func() {}, nil
	}
	if err := pprofSrv.Start(parent); err != nil {
		return nil, fmt.Errorf("pprof server start: %w", err)
	}
	logger.Info("pprof server listening", "addr", pprofSrv.Addr())
	return func() { _ = pprofSrv.Stop(context.Background()) }, nil
}

// openIngesterPostgres opens the runtime Postgres pool and proves the
// writer-session fence and graph-schema compatibility before any work.
func openIngesterPostgres(parent context.Context, logger *slog.Logger) (*sql.DB, error) {
	db, err := runtimecfg.OpenPostgresForWorkload(parent, os.Getenv, runtimecfg.PostgresWorkloadRuntime)
	if err != nil {
		return nil, err
	}
	// The fence in migration 109 marks content writes from connections
	// without the derive-aware writer setting; say loudly if ours lack it.
	inventory.VerifyWriterSession(parent, statusstore.SQLQueryer{DB: db}, logger)
	if _, err := graphschemacompat.RequireCompatibleForRuntime(parent, statusstore.SQLQueryer{DB: db}, os.Getenv); err != nil {
		_ = db.Close()
		return nil, err
	}
	return db, nil
}

// buildIngesterHostedService assembles the hosted service with its status
// reader (retry policies applied), recovery handler, and metrics handler.
func buildIngesterHostedService(db *sql.DB, runner compositeRunner, tel *ingesterTelemetry) (app.Application, error) {
	retryPolicy, err := loadIngesterRetryPolicy(os.Getenv)
	if err != nil {
		return app.Application{}, err
	}
	statusReader := statuspkg.WithRetryPolicies(
		statusstore.NewInstrumentedStatusStore(statusstore.SQLQueryer{DB: db}, tel.instruments),
		statuspkg.MergeRetryPolicies(
			statuspkg.DefaultRetryPolicies(),
			statuspkg.RetryPolicySummary{
				Stage:       "projector",
				MaxAttempts: retryPolicy.MaxAttempts,
				RetryDelay:  retryPolicy.RetryDelay,
			},
		)...,
	)
	recoveryStore := pgrecovery.NewRecoveryStore(postgres.SQLDB{DB: db}, pgrecovery.WithRecoveryInstruments(tel.instruments))
	recoveryHandler, err := recovery.NewHandler(recoveryStore)
	if err != nil {
		return app.Application{}, err
	}
	httpRecovery, err := runtimecfg.NewRecoveryHandler(recoveryHandler)
	if err != nil {
		return app.Application{}, err
	}
	return app.NewHostedWithStatusServer(
		"ingester", runner, statusReader,
		runtimecfg.WithRecoveryHandler(httpRecovery),
		runtimecfg.WithPrometheusHandler(tel.providers.PrometheusHandler),
	)
}

// ingesterBackgroundLoops holds the join functions for the background
// loops run starts under the shutdown context.
type ingesterBackgroundLoops struct {
	waitPostgresGauges    func()
	waitGoStaleEvidence   func()
	waitCrossplaneRedrive func()
}

// startIngesterBackgroundLoops starts the gauge refresher and the
// catch-up loops under the shutdown context. Callers stop the context
// first and then join each loop before the deferred database close runs
// (LIFO), so a shutdown never fails an in-flight read against a closed
// pool (#7064).
func startIngesterBackgroundLoops(
	ctx context.Context,
	role ingesterRole,
	postgresRefresher *snapshot.Refresher,
	instrumentedDB *postgres.InstrumentedDB,
	tel *ingesterTelemetry,
) ingesterBackgroundLoops {
	loops := ingesterBackgroundLoops{
		waitPostgresGauges:    startPostgresQueueGauges(ctx, postgresRefresher),
		waitGoStaleEvidence:   func() {},
		waitCrossplaneRedrive: func() {},
	}
	// The Go stale-evidence catch-up fences projector-owned evidence and
	// Crossplane redrive catch-up (#5476 P1-a) recovers sweeps the live
	// post-Ack hook left mid-fan-out; both belong to the projector role,
	// so a collect-only process starts neither loop and the joins are
	// no-ops.
	if role.includesProjector() {
		loops.waitGoStaleEvidence = startIngesterGoStaleEvidenceCatchUp(
			ctx,
			newIngesterGoStaleEvidenceFencer(newIngesterGoEvidenceFencer(instrumentedDB, tel.instruments), tel.instruments),
			tel.logger,
		)
		loops.waitCrossplaneRedrive = startCrossplaneRedriveCatchUp(
			ctx,
			buildIngesterCrossplaneRedriveSweeper(instrumentedDB, tel.instruments),
			tel.logger,
		)
	}
	return loops
}

// newCanonicalLogger builds the canonical JSON logger and binds it as
// slog.Default, so package-level slog calls and helpers that fall back
// to slog.Default emit canonical records instead of Go's plain-text
// handler output (#13579). A nil writer uses the canonical destination;
// tests pass a capture buffer.
func newCanonicalLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	logger := telemetry.NewLoggerWithWriter(bootstrap, "collector", "ingester", writer)
	slog.SetDefault(logger)
	return logger
}
