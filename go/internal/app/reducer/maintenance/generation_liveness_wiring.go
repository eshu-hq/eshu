// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"context"
	"log/slog"
	"time"

	pgliveness "github.com/eshu-hq/eshu/go/internal/storage/postgres/liveness"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"

	"github.com/eshu-hq/eshu/go/internal/reducer/maintenance/liveness"
)

// LoadGenerationLivenessConfig reads the ESHU_GENERATION_LIVENESS_* settings.
// It is pure so both the sweep and the age-bucket gauge can load it; the one
// startup warning for a clamped progress window is emitted by
// WarnGenerationLivenessProgressWindowClamp.
//
// The progress window is clamped to at least the poll interval: a window
// shorter than the sweep cadence would let a domain queue look quiet between
// two polls even while it completes work every poll, re-opening the #7265
// false-replay class.
func LoadGenerationLivenessConfig(getenv func(string) string) GenerationLivenessConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	pollInterval := LoadDurationOrDefault(getenv, generationLivenessPollIntervalEnv, defaultGenerationLivenessPollInterval)
	progressWindow := LoadDurationOrDefault(getenv, generationLivenessProgressWindowEnv, defaultGenerationLivenessProgressWindow)
	var clampedFrom time.Duration
	if progressWindow < pollInterval {
		clampedFrom = progressWindow
		progressWindow = pollInterval
	}
	return GenerationLivenessConfig{
		Enabled: LoadBoolOrDefault(getenv, generationLivenessEnabledEnv, true),
		Runner: liveness.Config{
			PollInterval: pollInterval,
			Policy: liveness.Policy{
				ActivationDeadline: LoadDurationOrDefault(getenv, generationLivenessActivationDeadlineEnv, defaultGenerationLivenessActivationDeadline),
				MaxRecoverAttempts: LoadPositiveIntOrDefault(getenv, generationLivenessMaxRecoverAttemptsEnv, defaultGenerationLivenessMaxRecoverAttempts),
				BatchLimit:         LoadPositiveIntOrDefault(getenv, generationLivenessBatchLimitEnv, defaultGenerationLivenessBatchLimit),
				ProgressWindow:     progressWindow,
			},
		},
		ProgressWindowClampedFrom: clampedFrom,
	}
}

// WarnGenerationLivenessProgressWindowClamp logs once, at reducer startup,
// when the configured progress window was raised to the poll interval.
func WarnGenerationLivenessProgressWindowClamp(ctx context.Context, logger *slog.Logger, cfg GenerationLivenessConfig) {
	if logger == nil || cfg.ProgressWindowClampedFrom <= 0 {
		return
	}
	logger.WarnContext(
		ctx,
		"generation liveness progress window raised to the poll interval",
		slog.String("env", generationLivenessProgressWindowEnv),
		slog.String("configured_progress_window", cfg.ProgressWindowClampedFrom.String()),
		slog.String("effective_progress_window", cfg.Runner.Policy.ProgressWindow.String()),
		slog.String("poll_interval", cfg.Runner.PollInterval.String()),
	)
}

// postgresGenerationLivenessRecoverer adapts the Postgres liveness store to the
// liveness.Recoverer contract, translating the reducer-side
// policy into the storage-side policy.
type postgresGenerationLivenessRecoverer struct {
	store pgliveness.GenerationLivenessStore
}

// GenerationLivenessRunnerFor constructs the generation liveness recovery
// runner when enabled by cfg, or returns nil when disabled.
func GenerationLivenessRunnerFor(
	database db.ExecQueryer,
	cfg GenerationLivenessConfig,
) *liveness.Runner {
	if !cfg.Enabled {
		return nil
	}
	return &liveness.Runner{
		Recoverer: postgresGenerationLivenessRecoverer{
			store: pgliveness.NewGenerationLivenessStore(database),
		},
		Config: cfg.Runner,
	}
}

func (r postgresGenerationLivenessRecoverer) RecoverWedgedGenerations(
	ctx context.Context,
	policy liveness.Policy,
	now time.Time,
) (liveness.Result, error) {
	result, err := r.store.RecoverWedgedGenerations(ctx, pgliveness.GenerationLivenessPolicy{
		ActivationDeadline: policy.ActivationDeadline,
		MaxRecoverAttempts: policy.MaxRecoverAttempts,
		BatchLimit:         policy.BatchLimit,
		ProgressWindow:     policy.ProgressWindow,
	}, now)
	if err != nil {
		return liveness.Result{}, err
	}
	recoveries := make([]liveness.Recovery, 0, len(result.Recoveries))
	for _, recovery := range result.Recoveries {
		recoveries = append(recoveries, liveness.Recovery{
			ScopeID:                  recovery.ScopeID,
			GenerationID:             recovery.GenerationID,
			LivenessRecoveryAttempts: recovery.LivenessRecoveryAttempts,
		})
	}
	return liveness.Result{
		Superseded: result.Superseded,
		Recovered:  result.Recovered,
		Recoveries: recoveries,
	}, nil
}

// activeGenerationAgeObserver adapts the Postgres liveness store to the
// telemetry observer contract for the active-generation age-bucket gauge.
type activeGenerationAgeObserver struct {
	store  pgliveness.GenerationLivenessStore
	policy pgliveness.GenerationLivenessPolicy
}

// ActiveGenerationAgeObserverFor builds the Postgres-backed observer that
// reports active generation counts by age bucket.
func ActiveGenerationAgeObserverFor(
	database db.ExecQueryer,
	cfg GenerationLivenessConfig,
) activeGenerationAgeObserver {
	return activeGenerationAgeObserver{
		store: pgliveness.NewGenerationLivenessStore(database),
		policy: pgliveness.GenerationLivenessPolicy{
			ActivationDeadline: cfg.Runner.Policy.ActivationDeadline,
			MaxRecoverAttempts: cfg.Runner.Policy.MaxRecoverAttempts,
			BatchLimit:         cfg.Runner.Policy.BatchLimit,
			ProgressWindow:     cfg.Runner.Policy.ProgressWindow,
		},
	}
}

// ActiveGenerationsByAge returns active generation counts keyed by the closed
// fresh/aging/draining/stuck age buckets for the observable gauge callback.
func (o activeGenerationAgeObserver) ActiveGenerationsByAge(ctx context.Context) (map[string]int64, error) {
	return o.store.CountActiveGenerationsByAge(ctx, o.policy, time.Now().UTC())
}
