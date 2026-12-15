// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The quiescent vuln-intel:// legacy support retraction sweep (#11943 Stage
// 2B-3 PR1). One elected maintenance replica drains remaining active
// supply_chain_impact_finding_supports rows whose scope_id carries the
// vuln-intel:// prefix in bounded WAL-paced batches, staging each retracted
// winners key for the keyed resweep. The sweep starts only when the
// maintenance runner allows consumers
// (startSupplyChainImpactStage2Loops consumerAllowed) and
// ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED is true, and every step
// is fail-closed on Store.IsCutoverReady, so with cutover disabled (or not yet
// converged) it costs zero work and deletes nothing. The batch sizes and idle
// poll are fixed WAL-paced package defaults matching the owner_scope_fill
// tuning; they are not operator-tuned environment variables so the sweep
// cannot drift from envregistry coverage.

const (
	legacyVulnIntelRetractAdvisoryLockID = 10885

	defaultLegacyVulnIntelRetractScopes = 50
	defaultLegacyVulnIntelRetractRows   = 1000
	defaultLegacyVulnIntelRetractPoll   = 30 * time.Second
)

// legacyVulnIntelRetractConfig is the retraction sweep's pacing.
type legacyVulnIntelRetractConfig struct {
	Scopes int
	Rows   int
	Poll   time.Duration
}

// defaultLegacyVulnIntelRetractConfig returns the WAL-paced sweep pacing:
// bounded batches with an idle poll between elected steps.
func defaultLegacyVulnIntelRetractConfig() legacyVulnIntelRetractConfig {
	return legacyVulnIntelRetractConfig{
		Scopes: defaultLegacyVulnIntelRetractScopes,
		Rows:   defaultLegacyVulnIntelRetractRows,
		Poll:   defaultLegacyVulnIntelRetractPoll,
	}
}

// retractStepLimits returns the pause limits for the retraction sweep: the
// same replica-lag and free-disk floors as the sibling owner_scope_fill, so a
// lagging replica or a running CREATE INDEX CONCURRENTLY holds the sweep back.
func retractStepLimits() postgres.StableKeyFillLimits {
	return postgres.StableKeyFillLimits{
		MaxReplayLag:     defaultOwnerScopeFillMaxLag,
		MinFreeDiskBytes: defaultOwnerScopeFillMinDisk,
	}
}

// legacyVulnIntelRetractEnabled reports whether the sweep may run: only the
// maintenance consumer runs it, and only with vuln-intel cutover enabled, so
// non-maintenance reducers never elect or delete.
func legacyVulnIntelRetractEnabled(consumerAllowed bool, getenv func(string) string) bool {
	return consumerAllowed && loadSupplyChainImpactStage2BConfig(getenv).VulnIntelCutoverEnabled
}

// startLegacyVulnIntelRetractIfCutoverEnabled starts the retraction sweep loop
// only when the maintenance consumer allows it and vuln-intel cutover is
// enabled. Otherwise it returns a no-op waiter, so the sweep costs zero work
// and deletes nothing.
func startLegacyVulnIntelRetractIfCutoverEnabled(
	ctx context.Context,
	consumerAllowed bool,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	if !legacyVulnIntelRetractEnabled(consumerAllowed, getenv) {
		return func() {}
	}
	cfg := defaultLegacyVulnIntelRetractConfig()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runLegacyVulnIntelRetractLoop(ctx, database, cfg, instruments, logger); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact legacy vuln-intel retract stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// legacyVulnIntelRetractWaitAfterStep is the loop's pacing decision, split
// out so tests pin it: a step error, a lost advisory-lock election (!ran),
// and a completed (or not-ready, or paused) sweep all idle on cfg.Poll. Only
// an elected leader with remaining work fast-polls for the next chunk.
func legacyVulnIntelRetractWaitAfterStep(cfg legacyVulnIntelRetractConfig, ran, completed bool, err error) time.Duration {
	if err != nil || !ran || completed {
		return cfg.Poll
	}
	return supportsBackfillFastPoll
}

// runLegacyVulnIntelRetractLoop paces elected retraction steps until ctx ends.
// A step that finds the cutover not yet ready logs and retries on the next
// idle poll; a completed sweep idles on the same poll so late legacy rows (a
// pre-cutover pass draining after the sweep) still converge. A lost election
// idles too: every non-leader replica hammering the fast poll would load
// Postgres for no work.
func runLegacyVulnIntelRetractLoop(
	ctx context.Context,
	database *sql.DB,
	cfg legacyVulnIntelRetractConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	store := supplychainindex.NewStore(postgres.SQLDB{DB: database}).WithInstruments(instruments)
	probe := postgres.StableKeyFillProbe{DB: postgres.SQLDB{DB: database}}
	limits := retractStepLimits()
	for {
		var completed bool
		ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, legacyVulnIntelRetractAdvisoryLockID,
			func(passCtx context.Context) error {
				done, stepErr := runLegacyVulnIntelRetractStep(passCtx, store, probe, limits, cfg, logger)
				completed = done
				return stepErr
			})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil && logger != nil {
			logger.Error("supply chain impact legacy vuln-intel retract step failed", "error", err)
		}
		timer := time.NewTimer(legacyVulnIntelRetractWaitAfterStep(cfg, ran, completed, err))
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// runLegacyVulnIntelRetractStep runs one bounded retraction step and reports
// it as one structured log line. It returns completed=true for every idle
// state — completed sweep, cutover not yet ready, or a replica-lag /
// index-build pause — so the loop idles instead of fast-polling. Only a
// sweep with remaining work returns completed=false.
// Cutover-not-ready is a waiting state, not a failure: the sweep logs and
// returns nil so the loop retries on the next idle poll without tripping the
// step-failed error path.
func runLegacyVulnIntelRetractStep(
	ctx context.Context,
	store supplychainindex.Store,
	probe postgres.StableKeyFillProbe,
	limits postgres.StableKeyFillLimits,
	cfg legacyVulnIntelRetractConfig,
	logger *slog.Logger,
) (bool, error) {
	state, probeErr := probe.Read(ctx)
	reason := telemetry.SupplyChainImpactOwnerScopeFillPauseProbeError
	if probeErr == nil {
		reason = limits.PauseReason(state)
	}
	if reason != "" {
		if logger != nil {
			logger.Warn("supply chain impact legacy vuln-intel retract paused", "reason", reason, "error", probeErr)
		}
		return true, nil
	}
	res, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, cfg.Scopes, cfg.Rows)
	if err != nil {
		if errors.Is(err, supplychainindex.ErrLegacyVulnIntelRetractNotReady) {
			if logger != nil {
				logger.Warn("supply chain impact legacy vuln-intel retract waiting for cutover readiness")
			}
			return true, nil
		}
		return false, err
	}
	if logger != nil {
		logger.Info("supply chain impact legacy vuln-intel retract step",
			"scopes_drained", res.ScopesDrained,
			"rows_deleted", res.RowsDeleted,
			"keys_marked", res.KeysMarked,
			"complete", res.Complete,
		)
	}
	return res.Complete, nil
}
