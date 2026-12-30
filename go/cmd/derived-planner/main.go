// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/app"
	buildinfo "github.com/eshu-hq/eshu/go/internal/contract/build"
	"github.com/eshu-hq/eshu/go/internal/contract/invariant"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	derivedplanner "github.com/eshu-hq/eshu/go/internal/workflow/planner"
	derivedext "github.com/eshu-hq/eshu/go/internal/workflow/planner/componentextension"
	derivedpkgreg "github.com/eshu-hq/eshu/go/internal/workflow/planner/packageregistry"
	derivedreach "github.com/eshu-hq/eshu/go/internal/workflow/planner/reachability"
	derivedscanner "github.com/eshu-hq/eshu/go/internal/workflow/planner/scannerimage"
	derivedsecalert "github.com/eshu-hq/eshu/go/internal/workflow/planner/securityalert"
	derivedtfstate "github.com/eshu-hq/eshu/go/internal/workflow/planner/tfstate"
	derivedvuln "github.com/eshu-hq/eshu/go/internal/workflow/planner/vulnerability"
)

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-derived-planner"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(context.Background(), os.Args[1:]); err != nil {
		slog.Error("derived-planner failed", "error", err)
		os.Exit(1)
	}
}

func parsePlannerFlags(args []string) (plannerFlags, error) {
	fs := flag.NewFlagSet("eshu-derived-planner", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var flags plannerFlags
	fs.BoolVar(
		&flags.EnableSecurityAlertOrg,
		"enable-security-alert-org",
		false,
		"Enable core derived planning for org-scoped security_alert instances (requires eshu-workflow org-scope skip guard).",
	)
	fs.StringVar(
		&flags.ScannerImageDiscoveryMode,
		"scanner-image-discovery-mode",
		string(derivedscanner.ModeDisabled),
		"Derived running-image scanner discovery mode: disabled, local, or hosted.",
	)
	fs.Int64Var(
		&flags.ScannerImageDiscoveryRevision,
		"scanner-image-discovery-revision",
		1,
		"Positive policy revision for scanner running-image discovery cursors.",
	)
	fs.StringVar(
		&flags.ScannerImageLocalScopes,
		"scanner-image-local-scopes",
		"",
		"Comma-separated allowlisted source scope IDs for local scanner running-image discovery.",
	)
	fs.Int64Var(
		&flags.ScannerImageRolePolicyRevision,
		"scanner-image-role-policy-revision",
		0,
		"Expected eshu_security.role_policy_state policy revision for scanner running-image discovery.",
	)
	fs.StringVar(
		&flags.ScannerImageDatabaseIdentity,
		"scanner-image-database-identity",
		"",
		"Expected eshu_security.role_policy_state database identity UUID for scanner running-image discovery.",
	)
	if err := fs.Parse(args); err != nil {
		return plannerFlags{}, fmt.Errorf("parse derived-planner flags: %w", err)
	}
	return flags, nil
}

func run(parent context.Context, args []string) error {
	flags, err := parsePlannerFlags(args)
	if err != nil {
		return err
	}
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

	logger := newCanonicalLogger(bootstrap, nil)
	tracer := providers.TracerProvider.Tracer(telemetry.DefaultSignalName)
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		return fmt.Errorf("telemetry instruments: %w", err)
	}
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
	runtimecfg.ConfigureMemoryLimit(logger)

	cfg, err := loadPlannerConfigWithFlags(flags, os.Getenv)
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

	registry, tickReconcilers, err := buildPlannerRegistry(sqlDB, cfg, claimPlane, tracer, instruments, vulnMetrics, logger)
	if err != nil {
		return fmt.Errorf("derived planner registry: %w", err)
	}

	service := derivedplanner.Service{
		ClaimPlane:                 claimPlane,
		Registry:                   registry,
		ComponentActivationPlanner: &derivedext.Planner{Logger: logger},
		TickReconcilers:            tickReconcilers,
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

func buildPlannerRegistry(
	sqlDB *sql.DB,
	cfg plannerConfig,
	runStatus derivedscanner.RunStatusReader,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	vulnMetrics *derivedvuln.Metrics,
	logger *slog.Logger,
) (*derivedplanner.Registry, []derivedplanner.TickReconciler, error) {
	vulnPlanner := &derivedvuln.Planner{
		Instruments: instruments,
		Metrics:     vulnMetrics,
		Logger:      logger,
	}
	buildVulnerabilityAdapters(sqlDB, vulnPlanner)

	reachPlanner := &derivedreach.Planner{
		GenerationRetentionSoftCutoff: cfg.GenerationRetentionSoftCutoff,
		Instruments:                   instruments,
		Logger:                        logger,
	}
	buildReachabilityAdapters(sqlDB, reachPlanner, tracer, instruments)

	scannerImagePlanner := &derivedscanner.Planner{
		Policy:    cfg.ScannerImageDiscovery,
		RunStatus: runStatus,
		Logger:    logger,
	}
	buildScannerImageAdapters(sqlDB, scannerImagePlanner)

	scannerWorkerPlanner, err := derivedplanner.NewCompositeFamilyPlanner(
		scope.CollectorScannerWorker,
		reachPlanner,
		scannerImagePlanner,
	)
	if err != nil {
		return nil, nil, err
	}

	pkgRegPlanner := &derivedpkgreg.Planner{Logger: logger}
	buildPackageRegistryAdapters(sqlDB, pkgRegPlanner)

	tfstatePlanner := &derivedtfstate.Planner{Logger: logger}
	buildTerraformStateAdapters(sqlDB, tfstatePlanner, instruments, logger)

	secAlertPlanner := &derivedsecalert.Planner{Logger: logger}
	buildSecurityAlertAdapters(sqlDB, secAlertPlanner, tracer, instruments, logger)

	planners := []derivedplanner.FamilyPlanner{
		vulnPlanner,
		scannerWorkerPlanner,
		pkgRegPlanner,
		tfstatePlanner,
	}
	if cfg.EnableSecurityAlertOrg {
		planners = append(planners, secAlertPlanner)
	}
	registry, err := derivedplanner.NewRegistry(planners...)
	if err != nil {
		return nil, nil, err
	}
	return registry, []derivedplanner.TickReconciler{scannerImagePlanner}, nil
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

// newCanonicalLogger builds the canonical JSON logger and binds it as
// slog.Default, so package-level slog calls and helpers that fall back
// to slog.Default emit canonical records instead of Go's plain-text
// handler output (#13579). A nil writer uses the canonical destination;
// tests pass a capture buffer.
func newCanonicalLogger(bootstrap telemetry.Bootstrap, writer io.Writer) *slog.Logger {
	logger := telemetry.NewLogger(bootstrap, "derived-planner", "derived-planner")
	if writer != nil {
		logger = telemetry.NewLoggerWithWriter(bootstrap, "derived-planner", "derived-planner", writer)
	}
	slog.SetDefault(logger)
	return logger
}
