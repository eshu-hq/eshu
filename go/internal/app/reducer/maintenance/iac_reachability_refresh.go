// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strings"
	"time"

	maintgate "github.com/eshu-hq/eshu/go/internal/reducer/maintenance/gate"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	pgingestion "github.com/eshu-hq/eshu/go/internal/storage/postgres/ingestion"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	"go.opentelemetry.io/otel/trace"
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
	// defaultIaCReachabilityPassTimeout bounds one materialization pass so
	// a wedged database can never pin its shared maintgate slot forever.
	defaultIaCReachabilityPassTimeout = 10 * time.Minute
	iacReachabilityGateFastPoll       = time.Second
	iacReachabilityGateIdlePoll       = 30 * time.Second
)

// IaCReachabilityRefreshConfig configures the recurring IaC reachability
// materialization loop (#13460).
type IaCReachabilityRefreshConfig struct {
	// Interval is the wait between corpus-wide materialization passes.
	Interval time.Duration
}

// LoadIaCReachabilityRefreshConfig reads
// ESHU_IAC_REACHABILITY_REFRESH_INTERVAL (default 15m). A value that does
// not parse, or is not positive, stops startup with an error naming the
// variable, following loadSecretLinesRepairConfig.
func LoadIaCReachabilityRefreshConfig(getenv func(string) string) (IaCReachabilityRefreshConfig, error) {
	config := IaCReachabilityRefreshConfig{Interval: defaultIaCReachabilityRefreshInterval}
	if getenv == nil {
		return config, nil
	}
	if raw := strings.TrimSpace(getenv(iacReachabilityRefreshIntervalEnv)); raw != "" {
		interval, err := time.ParseDuration(raw)
		if err != nil {
			return IaCReachabilityRefreshConfig{}, fmt.Errorf("%s=%q: want a positive duration such as 15m: %w", iacReachabilityRefreshIntervalEnv, raw, err)
		}
		if interval <= 0 {
			return IaCReachabilityRefreshConfig{}, fmt.Errorf("%s=%q: want a positive duration such as 15m", iacReachabilityRefreshIntervalEnv, raw)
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
	interval time.Duration
	// passTimeout bounds one pass; zero uses
	// defaultIaCReachabilityPassTimeout. It is a field so tests can prove
	// a wedged pass gives its maintgate slot back promptly.
	passTimeout   time.Duration
	gate          *maintgate.Gate
	gateFastPoll  time.Duration
	gateIdlePoll  time.Duration
	logger        *slog.Logger
	materialize   func(context.Context) error
	tryLeadership func(context.Context, func(context.Context) error) (bool, error)
}

// newIaCReachabilityRefresher binds materialize to the shared db and
// tryLeadership to the dedicated lockPool. The lock session must never
// come from db: withAdvisoryLeadership pins one connection for the whole
// pass, so a shared MaxOpenConns=1 pool would starve the materializer's
// first query forever (the pool-of-one deadlock the ArgoCD scope-index
// and secret-lines lock pools exist to avoid).
func newIaCReachabilityRefresher(
	cfg IaCReachabilityRefreshConfig,
	db *sql.DB,
	lockPool *sql.DB,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) *iacReachabilityRefresher {
	refresher := &iacReachabilityRefresher{
		interval:     cfg.Interval,
		passTimeout:  defaultIaCReachabilityPassTimeout,
		gate:         gate,
		gateFastPoll: iacReachabilityGateFastPoll,
		gateIdlePoll: iacReachabilityGateIdlePoll,
		logger:       logger,
	}
	if db != nil {
		refresher.materialize = func(passCtx context.Context) error {
			store := pgingestion.NewIngestionStore(postgres.SQLDB{DB: db})
			store.Logger = logger
			return store.MaterializeIaCReachability(passCtx, tracer, instruments)
		}
	}
	if lockPool != nil {
		refresher.tryLeadership = func(ctx context.Context, fn func(context.Context) error) (bool, error) {
			return withAdvisoryLeadership(ctx, lockPool, iacReachabilityAdvisoryLockClass, iacReachabilityAdvisoryLockID, fn)
		}
	}
	return refresher
}

// run passes once at startup, then once per interval, until ctx is done.
// When the shared maintenance gate pauses a poll (concurrency limit, index
// build, replay lag, or probe error), acquireMaintenanceGate has already
// slept for fastPoll or idlePoll, so run retries immediately instead of
// waiting a full refresh interval.
func (r *iacReachabilityRefresher) run(ctx context.Context) {
	interval := r.interval
	if interval <= 0 {
		interval = defaultIaCReachabilityRefreshInterval
	}
	for {
		if paused := r.pass(ctx); paused {
			if ctx.Err() != nil {
				return
			}
			continue
		}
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
// election, then the corpus-wide streaming materialization. It returns
// paused=true when the shared maintenance gate declined this poll after its
// backoff sleep so run can retry promptly. A contended lock or failed pass
// is logged and waits for the next interval; none of them stops the reducer.
func (r *iacReachabilityRefresher) pass(ctx context.Context) (paused bool) {
	if r.materialize == nil || r.tryLeadership == nil {
		if r.logger != nil {
			r.logger.Error("iac reachability refresh skipped: refresher is not wired to a database")
		}
		return false
	}
	release, gatePaused, gateErr := acquireMaintenanceGate(ctx, r.gate, iacReachabilityRefreshLoopName, r.gateFastPoll, r.gateIdlePoll)
	if gateErr != nil {
		if ctx.Err() == nil && r.logger != nil {
			r.logger.Warn("iac reachability refresh gate acquisition failed", "error", gateErr)
		}
		return false
	}
	if gatePaused {
		if r.logger != nil {
			r.logger.Debug("iac reachability refresh paused by maintenance gate")
		}
		return true
	}
	defer release()

	passTimeout := r.passTimeout
	if passTimeout <= 0 {
		passTimeout = defaultIaCReachabilityPassTimeout
	}
	passCtx, cancel := context.WithTimeout(ctx, passTimeout)
	defer cancel()

	started := time.Now()
	ran, err := r.tryLeadership(passCtx, func(leaderCtx context.Context) error {
		return r.materialize(leaderCtx)
	})
	if ctx.Err() != nil {
		return false
	}
	if r.logger == nil {
		return false
	}
	switch {
	case err != nil:
		r.logger.Error("iac reachability refresh pass failed", "error", err, "duration_seconds", time.Since(started).Seconds())
	case !ran:
		r.logger.Info("iac reachability refresh contended: another replica holds the advisory lock", "duration_seconds", time.Since(started).Seconds())
	default:
		r.logger.Info("iac reachability refresh pass complete", "duration_seconds", time.Since(started).Seconds())
	}
	return false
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

// StartIaCReachabilityRefresh builds and starts the production refresher.
// It refuses to start without a dedicated lock pool distinct from the
// shared db, mirroring StartArgoCDManifestScopeIndexMaintenance: the
// advisory-lock session is pinned for the whole pass, so taking it from a
// shared MaxOpenConns=1 pool self-deadlocks the materializer.
func StartIaCReachabilityRefresh(
	ctx context.Context,
	cfg IaCReachabilityRefreshConfig,
	db *sql.DB,
	lockPool *sql.DB,
	tracer trace.Tracer,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
	gate *maintgate.Gate,
) func() {
	if db == nil || lockPool == nil || lockPool == db {
		if logger != nil {
			logger.Error("iac reachability refresh not started: requires a dedicated lock pool distinct from shared database")
		}
		return func() {}
	}
	return startIaCReachabilityRefresher(ctx, newIaCReachabilityRefresher(cfg, db, lockPool, tracer, instruments, logger, gate))
}
