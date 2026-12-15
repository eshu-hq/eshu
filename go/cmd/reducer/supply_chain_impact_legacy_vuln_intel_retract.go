// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// The quiescent vuln-intel:// legacy support retraction sweep (#11943 Stage
// 2B-3 PR1). One elected maintenance replica drains remaining active
// supply_chain_impact_finding_supports rows whose scope_id carries the
// vuln-intel:// prefix in bounded WAL-paced batches, staging each retracted
// winners key for the keyed resweep. The sweep starts only when
// ESHU_SUPPLY_CHAIN_IMPACT_VULN_INTEL_CUTOVER_ENABLED is true and every step
// is fail-closed on Store.IsCutoverReady, so with cutover disabled (or not yet
// converged) it costs zero work and deletes nothing.

const (
	legacyVulnIntelRetractScopesEnv      = "ESHU_SUPPLY_CHAIN_IMPACT_LEGACY_VULN_INTEL_RETRACT_SCOPES"
	legacyVulnIntelRetractRowsEnv        = "ESHU_SUPPLY_CHAIN_IMPACT_LEGACY_VULN_INTEL_RETRACT_ROWS"
	legacyVulnIntelRetractPollEnv        = "ESHU_SUPPLY_CHAIN_IMPACT_LEGACY_VULN_INTEL_RETRACT_POLL_INTERVAL"
	legacyVulnIntelRetractAdvisoryLockID = 10885

	defaultLegacyVulnIntelRetractScopes = 50
	defaultLegacyVulnIntelRetractRows   = 1000
	defaultLegacyVulnIntelRetractPoll   = 30 * time.Second
)

// legacyVulnIntelRetractConfig is the retraction sweep's operator tuning.
type legacyVulnIntelRetractConfig struct {
	Scopes int
	Rows   int
	Poll   time.Duration
}

// loadLegacyVulnIntelRetractConfig reads the retraction sweep tuning. An
// unset, unparsable, or non-positive value keeps the WAL-paced default.
func loadLegacyVulnIntelRetractConfig(getenv func(string) string) legacyVulnIntelRetractConfig {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	cfg := legacyVulnIntelRetractConfig{
		Scopes: defaultLegacyVulnIntelRetractScopes,
		Rows:   defaultLegacyVulnIntelRetractRows,
		Poll:   defaultLegacyVulnIntelRetractPoll,
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getenv(legacyVulnIntelRetractScopesEnv))); err == nil && v > 0 {
		cfg.Scopes = v
	}
	if v, err := strconv.Atoi(strings.TrimSpace(getenv(legacyVulnIntelRetractRowsEnv))); err == nil && v > 0 {
		cfg.Rows = v
	}
	if v, err := time.ParseDuration(strings.TrimSpace(getenv(legacyVulnIntelRetractPollEnv))); err == nil && v > 0 {
		cfg.Poll = v
	}
	return cfg
}

// startLegacyVulnIntelRetractIfCutoverEnabled starts the retraction sweep loop
// only when vuln-intel cutover is enabled. With cutover disabled it returns a
// no-op waiter, so the sweep costs zero work and deletes nothing.
func startLegacyVulnIntelRetractIfCutoverEnabled(
	ctx context.Context,
	getenv func(string) string,
	database *sql.DB,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) func() {
	if !loadSupplyChainImpactStage2BConfig(getenv).VulnIntelCutoverEnabled {
		return func() {}
	}
	cfg := loadLegacyVulnIntelRetractConfig(getenv)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := runLegacyVulnIntelRetractLoop(ctx, database, cfg, instruments, logger); err != nil && ctx.Err() == nil && logger != nil {
			logger.Error("supply chain impact legacy vuln-intel retract stopped", "error", err)
		}
	}()
	return func() { <-done }
}

// runLegacyVulnIntelRetractLoop paces elected retraction steps until ctx ends.
// A step that finds the cutover not yet ready logs and retries on the next
// poll; a completed sweep idles on the same poll so late legacy rows (a
// pre-cutover pass draining after the sweep) still converge.
func runLegacyVulnIntelRetractLoop(
	ctx context.Context,
	database *sql.DB,
	cfg legacyVulnIntelRetractConfig,
	instruments *telemetry.Instruments,
	logger *slog.Logger,
) error {
	store := supplychainindex.NewStore(postgres.SQLDB{DB: database}).WithInstruments(instruments)
	for {
		ran, err := withAdvisoryLeadership(ctx, database, supportsBackfillAdvisoryLockClass, legacyVulnIntelRetractAdvisoryLockID,
			func(passCtx context.Context) error {
				return runLegacyVulnIntelRetractStep(passCtx, store, cfg, logger)
			})
		if ctx.Err() != nil {
			return ctx.Err()
		}
		wait := cfg.Poll
		switch {
		case err != nil:
			if logger != nil {
				logger.Error("supply chain impact legacy vuln-intel retract step failed", "error", err)
			}
		case !ran:
			wait = supportsBackfillFastPoll
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// runLegacyVulnIntelRetractStep runs one bounded retraction step and reports
// it as one structured log line. Cutover-not-ready is a waiting state, not a
// failure: the sweep logs and returns nil so the loop retries on the next
// poll without tripping the step-failed error path.
func runLegacyVulnIntelRetractStep(
	ctx context.Context,
	store supplychainindex.Store,
	cfg legacyVulnIntelRetractConfig,
	logger *slog.Logger,
) error {
	res, err := store.RetractLegacyVulnIntelSupportsBatch(ctx, cfg.Scopes, cfg.Rows)
	if err != nil {
		if errors.Is(err, supplychainindex.ErrLegacyVulnIntelRetractNotReady) {
			if logger != nil {
				logger.Warn("supply chain impact legacy vuln-intel retract waiting for cutover readiness")
			}
			return nil
		}
		return err
	}
	if logger != nil {
		logger.Info("supply chain impact legacy vuln-intel retract step",
			"scopes_drained", res.ScopesDrained,
			"rows_deleted", res.RowsDeleted,
			"keys_marked", res.KeysMarked,
			"complete", res.Complete,
		)
	}
	return nil
}
