// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	postgresdb "github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

const (
	// DefaultMaxReplayLag is the default replica replay lag ceiling above which
	// maintenance backfill passes pause.
	DefaultMaxReplayLag = 60 * time.Second

	// DefaultMaxConcurrent is the default cap on how many maintenance backfill
	// loops may execute concurrently on one reducer process.
	DefaultMaxConcurrent = 2

	// PauseReasonConcurrencyLimit indicates all concurrency slots are held by
	// sibling maintenance loops.
	PauseReasonConcurrencyLimit = "concurrency_limit"
	// PauseReasonIndexBuild indicates pg_stat_progress_create_index reported an
	// active index build or reindex.
	PauseReasonIndexBuild = telemetry.SupplyChainImpactStableKeyFillPauseIndexBuild
	// PauseReasonReplayLag indicates max pg_stat_replication replay_lag exceeded
	// MaxReplayLag.
	PauseReasonReplayLag = telemetry.SupplyChainImpactStableKeyFillPauseReplayLag
	// PauseReasonProbeError indicates the health probe failed; the gate fails
	// closed so maintenance never runs unwatched on a broken probe.
	PauseReasonProbeError = telemetry.SupplyChainImpactStableKeyFillPauseProbeError

	pauseEventName = "reducer.maintenance_gate.paused"
)

// ProbeFunc reads PostgreSQL replica replay lag and index-build progress.
type ProbeFunc func(ctx context.Context) (supplyevidence.StableKeyFillPauseState, error)

// Config configures a Gate constructed with New.
type Config struct {
	// MaxReplayLag pauses maintenance passes when replica replay lag exceeds it.
	// Zero defaults to DefaultMaxReplayLag (60s); a negative duration disables
	// the replay-lag check while keeping index-build pausing active.
	MaxReplayLag time.Duration

	// MaxConcurrent bounds how many maintenance loops may hold a gate slot
	// concurrently. Zero or negative defaults to DefaultMaxConcurrent (2).
	MaxConcurrent int

	// Probe reads replication lag and active index builds. When nil, New builds
	// a supplyevidence.StableKeyFillProbe backed by DB.
	Probe ProbeFunc

	// DB backs the default supplyevidence.StableKeyFillProbe when Probe is nil. If
	// both Probe and DB are nil, Acquire fails closed with PauseReasonProbeError.
	DB postgresdb.Queryer

	// Logger receives structured pause diagnostics. Nil disables logging.
	Logger *slog.Logger

	// Instruments records eshu_dp_reducer_maintenance_gate_pauses_total on
	// every pause return. Nil disables the counter.
	Instruments *telemetry.Instruments
}

// Gate coordinates bounded concurrency and PostgreSQL health pausing across
// periodic reducer maintenance loops.
type Gate struct {
	slots       chan struct{}
	limits      supplyevidence.StableKeyFillLimits
	probe       ProbeFunc
	logger      *slog.Logger
	instruments *telemetry.Instruments
}

// New creates a Gate from cfg with safe production defaults.
func New(cfg Config) *Gate {
	maxConcurrent := cfg.MaxConcurrent
	if maxConcurrent <= 0 {
		maxConcurrent = DefaultMaxConcurrent
	}
	maxReplayLag := cfg.MaxReplayLag
	switch {
	case maxReplayLag == 0:
		maxReplayLag = DefaultMaxReplayLag
	case maxReplayLag < 0:
		maxReplayLag = 0
	}
	probe := cfg.Probe
	if probe == nil {
		probe = supplyevidence.StableKeyFillProbe{DB: cfg.DB}.Read
	}
	return &Gate{
		slots: make(chan struct{}, maxConcurrent),
		limits: supplyevidence.StableKeyFillLimits{
			MaxReplayLag:     maxReplayLag,
			MinFreeDiskBytes: 0,
		},
		probe:       probe,
		logger:      cfg.Logger,
		instruments: cfg.Instruments,
	}
}

func (g *Gate) recordPause(ctx context.Context, loopName, reason string) {
	g.instruments.RecordMaintenanceGatePause(ctx, loopName, reason)
}

// Acquire checks concurrency and PostgreSQL health for one maintenance pass of
// loopName.
//
// On a nil receiver, Acquire is a pass-through returning a no-op release (or
// ctx.Err() if ctx is already done) so isolated tests without a gate keep
// working. On any non-nil Gate, Acquire first attempts a non-blocking
// concurrency-slot acquisition; if all slots are busy it returns
// (nil, PauseReasonConcurrencyLimit, nil). Otherwise it runs the probe and
// releases the slot on any pause condition or error. Probe errors fail closed
// with (nil, PauseReasonProbeError, wrappedErr).
func (g *Gate) Acquire(ctx context.Context, loopName string) (release func(), pausedReason string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if g == nil {
		return func() {}, "", nil
	}
	if g.slots == nil || g.probe == nil {
		err := errors.New("maintenance gate is not initialized; construct with maintgate.New")
		if g.logger != nil {
			g.logger.Warn("maintenance gate probe failed; pausing pass",
				telemetry.EventAttr(pauseEventName),
				"loop", loopName,
				"reason", PauseReasonProbeError,
				"error", err,
			)
		}
		g.recordPause(ctx, loopName, PauseReasonProbeError)
		return nil, PauseReasonProbeError, err
	}

	select {
	case g.slots <- struct{}{}:
	default:
		if g.logger != nil {
			g.logger.Debug("maintenance gate paused pass",
				telemetry.EventAttr(pauseEventName),
				"loop", loopName,
				"reason", PauseReasonConcurrencyLimit,
				"max_concurrent", cap(g.slots),
			)
		}
		g.recordPause(ctx, loopName, PauseReasonConcurrencyLimit)
		return nil, PauseReasonConcurrencyLimit, nil
	}

	var once sync.Once
	releaseFn := func() {
		once.Do(func() {
			<-g.slots
		})
	}
	keepSlot := false
	defer func() {
		if !keepSlot {
			releaseFn()
		}
	}()

	state, probeErr := g.probe(ctx)
	if probeErr != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		wrapped := fmt.Errorf("maintenance gate probe (%s): %w", loopName, probeErr)
		if g.logger != nil {
			g.logger.Warn("maintenance gate probe failed; pausing pass",
				telemetry.EventAttr(pauseEventName),
				"loop", loopName,
				"reason", PauseReasonProbeError,
				"error", probeErr,
			)
		}
		g.recordPause(ctx, loopName, PauseReasonProbeError)
		return nil, PauseReasonProbeError, wrapped
	}

	if reason := g.limits.PauseReason(state); reason != "" {
		if g.logger != nil {
			g.logger.Warn("maintenance gate paused pass",
				telemetry.EventAttr(pauseEventName),
				"loop", loopName,
				"reason", reason,
				"replay_lag_seconds", state.ReplayLag.Seconds(),
				"index_building", state.IndexBuilding,
			)
		}
		g.recordPause(ctx, loopName, reason)
		return nil, reason, nil
	}

	keepSlot = true
	return releaseFn, "", nil
}
