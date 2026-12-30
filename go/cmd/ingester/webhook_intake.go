// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	webhookstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/webhook"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
	"github.com/eshu-hq/eshu/go/internal/workflow/webhook/intake"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// claimPlaneRequestTimeout bounds one workflow.v1 HTTP round trip to
// eshu-workflow, matching hosted collectors' claim-plane request timeout.
const claimPlaneRequestTimeout = 10 * time.Second

// Webhook-intake HTTP server timeouts, mirroring the commit listener's
// bounds (commit_listener.go) sized for this lane: the satellite submits
// a small JSON body and one request makes at most one 10s claim-plane
// round trip (claimPlaneRequestTimeout) plus a Postgres trigger write,
// so a 15s read bound and a 30s write bound leave headroom over that
// chain while a trickling header or body can never pin a connection.
const (
	webhookIntakeReadHeaderTimeout = 10 * time.Second
	webhookIntakeReadTimeout       = 15 * time.Second
	webhookIntakeWriteTimeout      = 30 * time.Second
	webhookIntakeIdleTimeout       = 60 * time.Second
)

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
			logger.Warn("webhook intake starting without workflow claim plane; aws, gcp, incident, and actions routes will fail closed with 503",
				slog.String("env", envClaimPlaneURL),
			)
		}
		return intake.Stores{Repository: repository}, nil, nil
	}
	client := claimplane.NewClaimPlaneClient(claimPlaneURL, &http.Client{Timeout: claimPlaneRequestTimeout})
	client.Observe = claimPlaneRequestObserver(instruments)
	submitter, err := intake.NewWorkflowSubmitter(client, intake.WorkflowSubmitterConfig{
		AWSComponentMinInterval: cfg.AWSComponentMinInterval,
		Logger:                  logger,
	})
	if err != nil {
		return intake.Stores{}, nil, fmt.Errorf("build workflow submitter: %w", err)
	}
	if logger != nil {
		logger.Info("webhook intake workflow claim plane configured",
			slog.Bool("claim_plane_configured", true),
		)
	}
	stores := submitter.Stores(repository)
	return stores, submitter, nil
}

// claimPlaneRequestObserver records eshu_dp_workflow_claim_plane_requests_total
// and eshu_dp_workflow_claim_plane_request_duration_seconds for every
// workflow.v1 call made by the ingester-hosted webhook intake.
func claimPlaneRequestObserver(instruments *telemetry.Instruments) claimplane.ClaimPlaneObserver {
	if instruments == nil || instruments.WorkflowClaimPlaneRequests == nil ||
		instruments.WorkflowClaimPlaneRequestDuration == nil {
		return nil
	}
	return func(ctx context.Context, operation string, outcome claimplane.ClaimPlaneOutcome, elapsed time.Duration) {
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

// preparedWebhookIntakeListener is one validated, fully wired webhook
// intake lane that has not bound its socket yet. Preparing it before
// the ingester builds its collector/projector service keeps a
// half-wired ESHU_WEBHOOK_INTAKE_* contract fail-closed: the process
// refuses to claim work whose trigger surface it cannot serve.
type preparedWebhookIntakeListener struct {
	listenAddr      string
	mux             *http.ServeMux
	logger          *slog.Logger
	shutdownTimeout time.Duration
}

// prepareWebhookIntakeListener reads the intake contract and, when
// enabled, ensures the webhook_triggers schema and wires the intake
// stores and server. A nil listener with a nil error means the lane is
// dark: both ESHU_WEBHOOK_INTAKE_LISTEN and ESHU_WEBHOOK_INTAKE_TOKEN
// are unset. The four retired Postgres trigger tables are never read
// or written here; migration 559 drops them.
func prepareWebhookIntakeListener(
	parent context.Context,
	getenv func(string) string,
	db *sql.DB,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*preparedWebhookIntakeListener, error) {
	cfg, err := webhookIntakeConfigFromEnv(getenv)
	if err != nil {
		return nil, err
	}
	if cfg == nil {
		return nil, nil
	}
	repositoryStore, err := openRepositoryTriggerStore(parent, db, tracer, instruments)
	if err != nil {
		return nil, err
	}
	stores, _, err := buildIntakeStores(*cfg, repositoryStore, logger, instruments)
	if err != nil {
		return nil, err
	}
	intakeServer, err := buildIntakeServer(*cfg, stores, logger, instruments, tracer)
	if err != nil {
		return nil, err
	}
	return &preparedWebhookIntakeListener{
		listenAddr:      cfg.ListenAddr,
		mux:             intakeServer.Mux(),
		logger:          logger,
		shutdownTimeout: ingesterShutdownTimeout(getenv),
	}, nil
}

// start serves the prepared mux on its own goroutine and reports the
// terminal error on the returned channel. A nil prepared listener
// returns a nil channel, so a dark lane never completes a select.
func (p *preparedWebhookIntakeListener) start(ctx context.Context) <-chan error {
	if p == nil {
		return nil
	}
	ch := make(chan error, 1)
	go func() {
		ch <- runWebhookIntakeListener(ctx, p.listenAddr, p.mux, p.logger, p.shutdownTimeout)
	}()
	return ch
}

// newWebhookIntakeServer constructs the webhook intake HTTP server with
// bounded header, read, write, and idle timeouts so a stalled or
// trickling request cannot pin a connection past ReadTimeout.
func newWebhookIntakeServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: webhookIntakeReadHeaderTimeout,
		ReadTimeout:       webhookIntakeReadTimeout,
		WriteTimeout:      webhookIntakeWriteTimeout,
		IdleTimeout:       webhookIntakeIdleTimeout,
	}
}

// runWebhookIntakeListener serves the intake mux until the process
// context ends, then drains gracefully under the shared shutdown
// deadline. It maps the expected closed-server error to nil so a
// graceful stop is not a failure.
func runWebhookIntakeListener(
	ctx context.Context,
	listenAddr string,
	handler http.Handler,
	logger *slog.Logger,
	shutdownTimeout time.Duration,
) error {
	server := newWebhookIntakeServer(listenAddr, handler)
	logger.Info("webhook intake listener listening",
		telemetry.EventAttr("runtime.webhook_intake.listening"),
		slog.String("addr", listenAddr),
	)
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	select {
	case <-ctx.Done():
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer shutdownCancel()
		return server.Shutdown(shutdownCtx)
	case err := <-errCh:
		if !listenerServeFailed(err) {
			return nil
		}
		return err
	}
}
