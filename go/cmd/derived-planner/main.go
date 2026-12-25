// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/app"
	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/derivedplanner"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/derivedplanner/vulnerability"
	"github.com/eshu-hq/eshu/go/internal/invariant"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-derived-planner"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(context.Background()); err != nil {
		slog.Error("derived-planner failed", "error", err)
		os.Exit(1)
	}
}

func run(parent context.Context) error {
	bootstrap, err := telemetry.NewBootstrap("derived-planner")
	if err != nil {
		return fmt.Errorf("telemetry bootstrap: %w", err)
	}
	providers, err := telemetry.NewProviders(parent, bootstrap)
	if err != nil {
		return fmt.Errorf("telemetry providers: %w", err)
	}
	defer func() {
		_ = providers.Shutdown(context.Background())
	}()

	logger := telemetry.NewLogger(bootstrap, "derived-planner", "derived-planner")
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		return fmt.Errorf("telemetry instruments: %w", err)
	}
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
	runtimecfg.ConfigureMemoryLimit(logger)

	cfg, err := loadPlannerConfig(os.Getenv)
	if err != nil {
		return err
	}

	sqlDB, err := runtimecfg.OpenPostgresForWorkload(parent, os.Getenv, runtimecfg.PostgresWorkloadCoordinator)
	if err != nil {
		return err
	}
	defer func() { _ = sqlDB.Close() }()

	engineMetrics, err := derivedplanner.NewMetrics(meter)
	if err != nil {
		return fmt.Errorf("derived planner metrics: %w", err)
	}
	vulnMetrics, err := derivedvuln.NewMetrics(meter)
	if err != nil {
		return fmt.Errorf("vulnerability derived planner metrics: %w", err)
	}

	claimPlane := workflow.NewClaimPlaneClient(cfg.ClaimPlaneURL, &http.Client{Timeout: defaultClaimPlaneHTTP})
	claimPlane.Observe = claimPlaneRequestObserver(instruments)

	vulnPlanner := &derivedvuln.Planner{
		Instruments: instruments,
		Metrics:     vulnMetrics,
		Logger:      logger,
	}
	buildVulnerabilityAdapters(sqlDB, vulnPlanner)

	registry, err := derivedplanner.NewRegistry(vulnPlanner)
	if err != nil {
		return fmt.Errorf("derived planner registry: %w", err)
	}

	service := derivedplanner.Service{
		ClaimPlane: claimPlane,
		Registry:   registry,
		Config: derivedplanner.Config{
			ReconcileInterval: cfg.ReconcileInterval,
		},
		Metrics: engineMetrics,
		Logger:  logger,
	}

	statusReader := postgres.NewInstrumentedStatusStore(postgres.SQLQueryer{DB: sqlDB}, instruments)
	application, err := app.NewHostedWithStatusServer(
		"derived-planner",
		service,
		statusReader,
		runtimecfg.WithPrometheusHandler(providers.PrometheusHandler),
	)
	if err != nil {
		return err
	}

	logger.InfoContext(parent, "derived planner starting",
		"claim_plane_endpoint", cfg.ClaimPlaneURL,
		"reconcile_interval", cfg.ReconcileInterval.String(),
		"registered_families", registry.Kinds(),
	)

	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return application.Run(ctx)
}

func claimPlaneRequestObserver(instruments *telemetry.Instruments) workflow.ClaimPlaneObserver {
	if instruments == nil || instruments.WorkflowClaimPlaneRequests == nil ||
		instruments.WorkflowClaimPlaneRequestDuration == nil {
		return nil
	}
	return func(ctx context.Context, operation string, outcome workflow.ClaimPlaneOutcome, elapsed time.Duration) {
		attrs := metric.WithAttributes(telemetry.AttrOperation(operation), telemetry.AttrOutcome(string(outcome)))
		instruments.WorkflowClaimPlaneRequests.Add(ctx, 1, attrs)
		instruments.WorkflowClaimPlaneRequestDuration.Record(ctx, elapsed.Seconds(), attrs)
	}
}
