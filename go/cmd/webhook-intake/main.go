// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/eshu-hq/eshu/go/internal/app"
	"github.com/eshu-hq/eshu/go/internal/buildinfo"
	"github.com/eshu-hq/eshu/go/internal/invariant"
	runtimecfg "github.com/eshu-hq/eshu/go/internal/runtime"
	statuspkg "github.com/eshu-hq/eshu/go/internal/status"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	webhookstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/webhook/intake"
	"github.com/eshu-hq/eshu/go/internal/workflow"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// claimPlaneRequestTimeout bounds one workflow.v1 HTTP round trip to
// eshu-workflow, matching hosted collectors' claim-plane request timeout.
const claimPlaneRequestTimeout = 10 * time.Second

func main() {
	if handled, err := buildinfo.PrintVersionFlag(os.Args[1:], os.Stdout, "eshu-webhook-intake"); handled {
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	if err := run(context.Background()); err != nil {
		slog.Error("webhook-intake failed", "error", err)
		os.Exit(1)
	}
}

func run(parent context.Context) error {
	bootstrap, err := telemetry.NewBootstrap("webhook-intake")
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

	logger := telemetry.NewLogger(bootstrap, "webhook-intake", "webhook-intake")
	tracer := providers.TracerProvider.Tracer(telemetry.DefaultSignalName)
	meter := providers.MeterProvider.Meter(telemetry.DefaultSignalName)
	instruments, err := telemetry.NewInstruments(meter)
	if err != nil {
		return fmt.Errorf("telemetry instruments: %w", err)
	}
	// Count invariant violations on eshu_dp_runtime_invariant_violations_total.
	invariant.SetViolationReporter(telemetry.InvariantReporter(instruments))
	runtimecfg.ConfigureMemoryLimit(logger)
	cfg, err := loadWebhookIntakeConfig(os.Getenv)
	if err != nil {
		return err
	}
	db, err := runtimecfg.OpenPostgres(parent, os.Getenv)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	// Repository webhooks stay on Postgres (webhook_triggers) for collector-git
	// and ingester. AWS, GCP, incident (PagerDuty/Jira), and GitHub Actions
	// webhooks submit directly to eshu-workflow over workflow.v1 (#13293).
	// When the workflow claim plane is configured, any remaining queued rows in
	// the four retired Postgres trigger tables are drained into workflow.v1
	// before serving HTTP; missing tables (42P01) are skipped cleanly.
	repositoryStore, err := openRepositoryTriggerStore(parent, db, tracer, instruments)
	if err != nil {
		return err
	}
	stores, submitter, err := buildIntakeStores(cfg, repositoryStore, logger, instruments)
	if err != nil {
		return err
	}
	if submitter != nil {
		if err := drainRetiredTriggerTables(parent, db, submitter, logger, tracer, instruments); err != nil {
			return fmt.Errorf("drain retired trigger tables: %w", err)
		}
	}
	intakeServer, err := buildIntakeServer(cfg, stores, logger, instruments, tracer)
	if err != nil {
		return err
	}

	runtimeConfig, err := runtimecfg.LoadConfig("webhook-intake")
	if err != nil {
		return err
	}
	statusReader := postgres.NewInstrumentedStatusStore(postgres.SQLQueryer{DB: db}, instruments)
	service, err := newIntakeApplication(runtimeConfig, statusReader, intakeServer.Mux(), providers.PrometheusHandler)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return service.Run(ctx)
}

// openRepositoryTriggerStore opens the Postgres repository trigger store
// (webhook_triggers) and runs EnsureSchema. Every error aborts startup so the
// host never serves repository intake without durable storage.
func openRepositoryTriggerStore(parent context.Context, db *sql.DB, tracer trace.Tracer, instruments *telemetry.Instruments) (intake.RepositoryStore, error) {
	repository := webhookstore.NewWebhookTriggerStore(&postgres.InstrumentedDB{
		Inner:       postgres.SQLDB{DB: db},
		Tracer:      tracer,
		Instruments: instruments,
		StoreName:   "webhook_triggers",
	})
	if err := repository.EnsureSchema(parent); err != nil {
		return nil, fmt.Errorf("webhook trigger schema: %w", err)
	}
	return repository, nil
}

// buildIntakeStores binds the repository Postgres store and, when
// ESHU_WORKFLOW_CLAIM_PLANE_URL is configured, routes AWS, GCP, incident, and
// Actions webhooks directly to eshu-workflow over workflow.v1. When the claim
// plane URL is unset, those four routes stay nil and fail closed with 503.
func buildIntakeStores(
	cfg webhookIntakeConfig,
	repository intake.RepositoryStore,
	logger *slog.Logger,
	instruments *telemetry.Instruments,
) (intake.Stores, *intake.WorkflowSubmitter, error) {
	claimPlaneURL := strings.TrimSpace(cfg.ClaimPlaneURL)
	if claimPlaneURL == "" {
		if logger != nil {
			logger.Warn("webhook-intake starting without workflow claim plane; aws, gcp, incident, and actions routes will fail closed with 503",
				slog.String("env", envClaimPlaneURL),
			)
		}
		return intake.Stores{Repository: repository}, nil, nil
	}
	client := workflow.NewClaimPlaneClient(claimPlaneURL, &http.Client{Timeout: claimPlaneRequestTimeout})
	client.Observe = claimPlaneRequestObserver(instruments)
	submitter, err := intake.NewWorkflowSubmitter(client, intake.WorkflowSubmitterConfig{
		AWSComponentMinInterval: cfg.AWSComponentMinInterval,
		Logger:                  logger,
	})
	if err != nil {
		return intake.Stores{}, nil, fmt.Errorf("build workflow submitter: %w", err)
	}
	if logger != nil {
		logger.Info("webhook-intake workflow claim plane configured",
			slog.Bool("claim_plane_configured", true),
		)
	}
	stores := submitter.Stores(repository)
	return stores, submitter, nil
}

// claimPlaneRequestObserver records eshu_dp_workflow_claim_plane_requests_total
// and eshu_dp_workflow_claim_plane_request_duration_seconds for every
// workflow.v1 call made by webhook-intake.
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

// buildIntakeServer constructs core's authenticated versioned intake API
// over the given stores. An empty Bearer fails closed inside
// intake.NewServerChecked: an intake API without authentication must never
// serve. The shared instruments make the intake routes emit the
// eshu_dp_webhook_* request-path series the freshness alert and dashboard
// query (#9811); nil disables metrics. The tracer makes them emit the
// webhook.handle and webhook.store spans (#9815); nil disables spans.
func buildIntakeServer(cfg webhookIntakeConfig, stores intake.Stores, logger *slog.Logger, instruments *telemetry.Instruments, tracer trace.Tracer) (*intake.Server, error) {
	return intake.NewServerChecked(intake.ServerConfig{
		Token:        strings.TrimSpace(cfg.IntakeToken),
		MaxBodyBytes: cfg.MaxRequestBodyBytes,
		Logger:       logger,
		Instruments:  instruments,
		Tracer:       tracer,
	}, stores)
}

func newIntakeApplication(
	runtimeConfig runtimecfg.Config,
	statusReader statuspkg.Reader,
	intakeMux http.Handler,
	prometheusHandler http.Handler,
) (app.Application, error) {
	adminMux, err := runtimecfg.NewStatusAdminMux(
		runtimeConfig.ServiceName,
		statusReader,
		intakeMux,
		runtimecfg.WithPrometheusHandler(prometheusHandler),
	)
	if err != nil {
		return app.Application{}, err
	}
	httpServer, err := runtimecfg.NewHTTPServer(runtimecfg.HTTPServerConfig{
		Addr:    runtimeConfig.ListenAddr,
		Handler: adminMux,
	})
	if err != nil {
		return app.Application{}, err
	}
	lifecycle, err := runtimecfg.NewLifecycle(runtimeConfig)
	if err != nil {
		return app.Application{}, err
	}
	combined := app.ComposeLifecycles(lifecycle, httpServer)

	metricsAddr := strings.TrimSpace(runtimeConfig.MetricsAddr)
	if metricsAddr != "" && metricsAddr != strings.TrimSpace(runtimeConfig.ListenAddr) {
		metricsServer, err := runtimecfg.NewStatusMetricsServer(
			runtimeConfig,
			statusReader,
			runtimecfg.WithPrometheusHandler(prometheusHandler),
		)
		if err != nil {
			return app.Application{}, err
		}
		if metricsServer != nil {
			combined = app.ComposeLifecycles(combined, metricsServer)
		}
	}

	return app.Application{
		Config:    runtimeConfig,
		Lifecycle: combined,
		Runner:    runtimecfg.ContextRunner{},
	}, nil
}
