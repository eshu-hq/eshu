// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package handlers

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/collector"
	claimstore "github.com/eshu-hq/eshu/go/internal/collector/claim/store"

	"github.com/eshu-hq/eshu/go/internal/reducer/engine"
	statussummary "github.com/eshu-hq/eshu/go/internal/reducer/status/summary"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	statusstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/store"
	snapshots "github.com/eshu-hq/eshu/go/internal/storage/postgres/status/summary"
	statestore "github.com/eshu-hq/eshu/go/internal/storage/postgres/terraform/state"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"github.com/eshu-hq/eshu/go/internal/workflow/claimplane"
)

const (
	statusSummaryWriterEnabledEnv  = "ESHU_STATUS_SUMMARY_WRITER_ENABLED"
	statusSummaryWriterIntervalEnv = "ESHU_STATUS_SUMMARY_WRITER_INTERVAL"
	// workflowClaimPlaneURLEnv aliases the collector claim store's variable:
	// one deployment switch selects the split-DB shape for claims and for
	// the coordinator status read alike (#13558).
	workflowClaimPlaneURLEnv = claimstore.EnvClaimPlaneURL
)

// statusClaimPlaneClientFor builds the bounded claim-plane client the
// coordinator companion reads through when ESHU_WORKFLOW_CLAIM_PLANE_URL
// is set, or nil when it is unset or blank (the single-DB core read). An
// invalid URL is a startup error naming the variable, under the same
// strict rule the collector claim store applies; there is no fallback.
func statusClaimPlaneClientFor(
	getenv func(string) string,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*claimplane.ClaimPlaneClient, error) {
	raw := strings.TrimSpace(getenv(workflowClaimPlaneURLEnv))
	if raw == "" {
		return nil, nil
	}
	endpoint, err := claimstore.ParseClaimPlaneURL(raw)
	if err != nil {
		return nil, fmt.Errorf("status summary writer: %w", err)
	}
	client := claimplane.NewClaimPlaneClient(endpoint.String(), &http.Client{Timeout: claimstore.RequestTimeout})
	client.Observe = claimstore.RequestObserver(instruments)
	if logger != nil {
		logger.Info("status summary writer workflow claim plane selected",
			telemetry.EventAttr("status_summary_writer.workflow_claim_plane.selected"),
			slog.String("backend", "claim_plane"),
			slog.String("claim_plane_endpoint", endpoint.String()))
	}
	return client, nil
}

// statusSummaryWriterConfig is the reducer's status summary writer setting.
type statusSummaryWriterConfig struct {
	Enabled  bool
	Interval time.Duration
}

// loadStatusSummaryWriterConfig reads the ESHU_STATUS_SUMMARY_WRITER_*
// settings (#7009). The writer is off unless enabled. An unset interval is
// the 10 s default; an unparsable interval, or one below the 5 s floor, is a
// startup error rather than a silent default, because a faster cadence
// measurably slows reducer claims and a typo should not run one.
func loadStatusSummaryWriterConfig(getenv func(string) string) (statusSummaryWriterConfig, error) {
	cfg := statusSummaryWriterConfig{
		Enabled:  loadBoolOrDefault(getenv, statusSummaryWriterEnabledEnv, false),
		Interval: statussummary.DefaultInterval,
	}
	raw := strings.TrimSpace(getenv(statusSummaryWriterIntervalEnv))
	if raw == "" {
		return cfg, nil
	}
	interval, err := time.ParseDuration(raw)
	if err != nil {
		return statusSummaryWriterConfig{}, fmt.Errorf("%s=%q: %w", statusSummaryWriterIntervalEnv, raw, err)
	}
	if interval < statussummary.MinInterval {
		return statusSummaryWriterConfig{}, fmt.Errorf("%s=%s is below the %s minimum",
			statusSummaryWriterIntervalEnv, interval, statussummary.MinInterval)
	}
	cfg.Interval = interval
	return cfg, nil
}

// WithStatusSummaryWriter returns service with its StatusSummaryWriter set
// from the environment (nil when maintenance or the writer is disabled), or
// the startup error for an invalid interval.
func WithStatusSummaryWriter(
	service engine.Service,
	maintenanceEnabled bool,
	getenv func(string) string,
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (engine.Service, error) {
	if !maintenanceEnabled {
		service.StatusSummaryWriter = nil
		return service, nil
	}
	writer, err := statusSummaryWriterFor(getenv, database, tracer, instruments, logger)
	if err != nil {
		return engine.Service{}, err
	}
	service.StatusSummaryWriter = writer
	return service, nil
}

// statusSummaryWriterFor builds the status summary writer (the active-work
// summary and, as a companion row of the same pass, the Terraform-state admin
// evidence), or returns
// nil when ESHU_STATUS_SUMMARY_WRITER_ENABLED is not true, so the default
// reducer starts no writer goroutine and issues no writer SQL. The statement
// and its digest come from the storage package; the database must open
// transactions because a pass locks, computes, and upserts in one.
func statusSummaryWriterFor(
	getenv func(string) string,
	database db.ExecQueryer,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) (*statussummary.Runner, error) {
	cfg, err := loadStatusSummaryWriterConfig(getenv)
	if err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, nil
	}
	beginner, ok := database.(db.Beginner)
	if !ok {
		return nil, fmt.Errorf("status summary writer: database %T cannot open transactions", database)
	}
	// The coordinator row stores the per-source stuck verdict, so the writer
	// loads the same ESHU_SOURCE_BACKPRESSURE_* thresholds the live reader
	// does (#10882 F7). A partial set is a startup error.
	sourceBackpressure, err := collector.LoadSourceBackpressureConfig(getenv)
	if err != nil {
		return nil, fmt.Errorf("status summary writer: %w", err)
	}
	// Split-DB deployments read the coordinator snapshot from the claim
	// plane; unset keeps the core Postgres read (#13558). The interface
	// stays nil (not a typed nil) so the storage layer sees the fallback.
	claimPlaneClient, err := statusClaimPlaneClientFor(getenv, instruments, logger)
	if err != nil {
		return nil, err
	}
	var coordinatorClient statusstore.CoordinatorStatusClient
	if claimPlaneClient != nil {
		coordinatorClient = claimPlaneClient
	}
	return &statussummary.Runner{
		DB: beginner,
		Statement: statussummary.Statement{
			ModelKey:     snapshots.ModelActiveWorkSummary,
			SourceSHA256: statusstore.ActiveWorkSummarySourceSHA256(),
			Compute:      statusstore.ReadActiveWorkSummaryEntries,
		},
		// The Terraform-state admin evidence is a second row in the same pass
		// (#7009): its own digest, as_of guard and compute time.
		Companions: []statussummary.Statement{{
			ModelKey:     snapshots.ModelTerraformState,
			SourceSHA256: statestore.SummarySourceSHA256(),
			Compute: func(ctx context.Context, queryer db.Queryer, _ time.Time) ([]snapshots.Entry, error) {
				return statestore.SummaryEntries(ctx, queryer)
			},
		}, {
			// The workflow coordinator snapshot is the third row of the pass
			// (#8828), last so its cost never delays the others.
			ModelKey:     snapshots.ModelCoordinatorSnapshot,
			SourceSHA256: statusstore.CoordinatorSummarySourceSHA256(),
			Compute: func(ctx context.Context, queryer db.Queryer, asOf time.Time) ([]snapshots.Entry, error) {
				return statusstore.ReadCoordinatorSummaryEntriesWithClient(ctx, queryer, coordinatorClient, asOf, sourceBackpressure)
			},
		}},
		Interval:    cfg.Interval,
		Tracer:      tracer,
		Instruments: instruments,
		Logger:      logger,
	}, nil
}
