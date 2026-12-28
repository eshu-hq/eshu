// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintgate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// iacReachabilityAdvisoryLockClass and iacReachabilityAdvisoryLockID
	// elect one maintenance replica per refresh pass, so concurrent
	// reducers never duplicate the corpus-wide materialization.
	iacReachabilityAdvisoryLockClass = 5318
	iacReachabilityAdvisoryLockID    = 13460

	iacReachabilityRefreshLoopName    = "iac_reachability"
	iacReachabilityRefreshIntervalEnv = "ESHU_IAC_REACHABILITY_REFRESH_INTERVAL"

	defaultIaCReachabilityRefreshInterval = 15 * time.Minute
	iacReachabilityGateFastPoll           = time.Second
	iacReachabilityGateIdlePoll           = 30 * time.Second
)

// iacReachabilityRefreshConfig configures the recurring IaC reachability
// materialization loop (#13460).
type iacReachabilityRefreshConfig struct {
	// Interval is the wait between corpus-wide materialization passes.
	Interval time.Duration
}

// loadIaCReachabilityRefreshConfig reads
// ESHU_IAC_REACHABILITY_REFRESH_INTERVAL (default 15m). A value that does
// not parse, or is not positive, stops startup with an error naming the
// variable, following loadSecretLinesRepairConfig.
func loadIaCReachabilityRefreshConfig(getenv func(string) string) (iacReachabilityRefreshConfig, error) {
	config := iacReachabilityRefreshConfig{Interval: defaultIaCReachabilityRefreshInterval}
	if getenv == nil {
		return config, nil
	}
	if raw := strings.TrimSpace(getenv(iacReachabilityRefreshIntervalEnv)); raw != "" {
		interval, err := time.ParseDuration(raw)
		if err != nil || interval <= 0 {
			return iacReachabilityRefreshConfig{}, fmt.Errorf("%s=%q: want a positive duration such as 15m", iacReachabilityRefreshIntervalEnv, raw)
		}
		config.Interval = interval
	}
	return config, nil
}

// iacReachabilityRefresher runs one gated, elected materialization pass per
// interval. materialize and tryLeadership are seams so tests can observe
// gate and election behavior without a live database; production wiring
// binds them in newIaCReachabilityRefresher.
type iacReachabilityRefresher struct {
	interval      time.Duration
	gate          *maintgate.Gate
	gateFastPoll  time.Duration
	gateIdlePoll  time.Duration
	logger        *slog.Logger
	materialize   func(context.Context) error
	tryLeadership func(context.Context, func(context.Context) error) (bool, error)
}

func newIaCReachabilityRefresher(
	cfg iacReachabilityRefreshConfig,
	db *sql.DB,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) *iacReachabilityRefresher {
	refresher := &iacReachabilityRefresher{
		interval:     cfg.Interval,
		gate:         gate,
		gateFastPoll: iacReachabilityGateFastPoll,
		gateIdlePoll: iacReachabilityGateIdlePoll,
		logger:       logger,
	}
	if db != nil {
		refresher.materialize = func(passCtx context.Context) error {
			store := postgres.NewIngestionStore(postgres.SQLDB{DB: db})
			store.Logger = logger
			return store.MaterializeIaCReachability(passCtx, tracer, instruments)
		}
		refresher.tryLeadership = func(ctx context.Context, fn func(context.Context) error) (bool, error) {
			return withAdvisoryLeadership(ctx, db, iacReachabilityAdvisoryLockClass, iacReachabilityAdvisoryLockID, fn)
		}
	}
	return refresher
}

// run passes once at startup, then once per interval, until ctx is done.
func (r *iacReachabilityRefresher) run(ctx context.Context) {
	interval := r.interval
	if interval <= 0 {
		interval = defaultIaCReachabilityRefreshInterval
	}
	for {
		r.pass(ctx)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// pass runs one refresh: shared maintenance gate first (released when the
// pass ends, never held across ticks), then the (5318, 13460) advisory
// election, then the corpus-wide streaming materialization. A paused gate,
// a contended lock, or a failed pass is logged and skipped; none of them
// stops the reducer.
func (r *iacReachabilityRefresher) pass(ctx context.Context) {
	if r.materialize == nil || r.tryLeadership == nil {
		if r.logger != nil {
			r.logger.Error("iac reachability refresh skipped: refresher is not wired to a database")
		}
		return
	}
	release, paused, gateErr := acquireMaintenanceGate(ctx, r.gate, iacReachabilityRefreshLoopName, r.gateFastPoll, r.gateIdlePoll)
	if gateErr != nil {
		if ctx.Err() == nil && r.logger != nil {
			r.logger.Warn("iac reachability refresh gate acquisition failed", "error", gateErr)
		}
		return
	}
	if paused {
		if r.logger != nil {
			r.logger.Info("iac reachability refresh skipped: maintenance gate paused")
		}
		return
	}
	defer release()

	started := time.Now()
	ran, err := r.tryLeadership(ctx, func(passCtx context.Context) error {
		return r.materialize(passCtx)
	})
	if ctx.Err() != nil {
		return
	}
	if r.logger == nil {
		return
	}
	switch {
	case err != nil:
		r.logger.Error("iac reachability refresh pass failed", "error", err, "duration_seconds", time.Since(started).Seconds())
	case !ran:
		r.logger.Info("iac reachability refresh contended: another replica holds the advisory lock", "duration_seconds", time.Since(started).Seconds())
	default:
		r.logger.Info("iac reachability refresh pass complete", "duration_seconds", time.Since(started).Seconds())
	}
}

// startIaCReachabilityRefresher launches refresher under ctx and returns a
// wait function for shutdown before the database closes.
func startIaCReachabilityRefresher(ctx context.Context, refresher *iacReachabilityRefresher) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		refresher.run(ctx)
	}()
	return func() { <-done }
}

// startIaCReachabilityRefresh builds and starts the production refresher.
func startIaCReachabilityRefresh(
	ctx context.Context,
	cfg iacReachabilityRefreshConfig,
	db *sql.DB,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) func() {
	if db == nil {
		if logger != nil {
			logger.Error("iac reachability refresh not started: database is required")
		}
		return func() {}
	}
	return startIaCReachabilityRefresher(ctx, newIaCReachabilityRefresher(cfg, db, tracer, instruments, logger, gate))
}
