// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestOwnerScopeFillConfigDefaultsAndOverrides(t *testing.T) {
	t.Parallel()

	cfg := loadOwnerScopeFillConfig(func(string) string { return "" })
	if cfg.Enabled {
		t.Fatal("owner_scope_id fill must default Enabled=false")
	}
	if cfg.Pace.BytesPerRow != 16000 {
		t.Fatalf("default WAL estimate = %d bytes/row, want 16000", cfg.Pace.BytesPerRow)
	}
	if cfg.Pace.BytesPerHour != 8_000_000_000 {
		t.Fatalf("default WAL budget = %d bytes/hour, want 8000000000", cfg.Pace.BytesPerHour)
	}
	if cfg.Limits.MinFreeDiskBytes != 0 {
		t.Fatalf("default MinFreeDiskBytes = %d, want 0 (avoid disk_unreadable when disk is externally monitored)", cfg.Limits.MinFreeDiskBytes)
	}
	if cfg.Limits.MaxReplayLag != 60*time.Second {
		t.Fatalf("default MaxReplayLag = %v, want 60s", cfg.Limits.MaxReplayLag)
	}

	env := map[string]string{
		ownerScopeFillEnabledEnv:      "true",
		ownerScopeFillWALBytesHourEnv: "4000000000",
		ownerScopeFillWALBytesRowEnv:  "20000",
		ownerScopeFillMinFreeDiskEnv:  "50000000000",
		ownerScopeFillMaxReplayLagEnv: "30s",
	}
	cfg = loadOwnerScopeFillConfig(func(k string) string { return env[k] })
	if !cfg.Enabled || cfg.Pace.BytesPerHour != 4_000_000_000 || cfg.Pace.BytesPerRow != 20000 ||
		cfg.Limits.MinFreeDiskBytes != 50_000_000_000 || cfg.Limits.MaxReplayLag != 30*time.Second {
		t.Fatalf("parsed overrides = %+v", cfg)
	}

	if ownerScopeFillAdvisoryLockID == keyPresenceFillAdvisoryLockID ||
		ownerScopeFillAdvisoryLockID == stableKeyFillAdvisoryLockID ||
		ownerScopeFillAdvisoryLockID == supportsBackfillAdvisoryLockID {
		t.Fatalf("owner_scope_id fill lock id %d collides with existing 5319 lock", ownerScopeFillAdvisoryLockID)
	}
}

type ownerScopeFillScript struct {
	reports []postgres.SupplyChainImpactOwnerScopeFillReport
	steps   int
	err     error
	state   postgres.StableKeyFillPauseState
	probeEr error
	sleeps  []time.Duration
}

func (s *ownerScopeFillScript) deps(in *telemetry.Instruments) ownerScopeFillDeps {
	return ownerScopeFillDeps{
		step: func(context.Context) (postgres.SupplyChainImpactOwnerScopeFillReport, error) {
			s.steps++
			if s.err != nil {
				return postgres.SupplyChainImpactOwnerScopeFillReport{}, s.err
			}
			r := s.reports[0]
			if len(s.reports) > 1 {
				s.reports = s.reports[1:]
			}
			return r, nil
		},
		probe: func(context.Context) (postgres.StableKeyFillPauseState, error) { return s.state, s.probeEr },
		cfg: ownerScopeFillConfig{
			Enabled: true,
			Pace:    postgres.StableKeyFillPace{BytesPerHour: 8_000_000_000, BytesPerRow: 16000},
			Limits:  postgres.StableKeyFillLimits{MaxReplayLag: 60 * time.Second, MinFreeDiskBytes: 100_000_000_000},
		},
		instruments: in,
		sleep:       func(_ context.Context, d time.Duration) error { s.sleeps = append(s.sleeps, d); return nil },
	}
}

func TestOwnerScopeFillPassPausesAndCountsReasons(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		state   postgres.StableKeyFillPauseState
		probeEr error
		reason  string
	}{
		"replay lag":      {postgres.StableKeyFillPauseState{ReplayLag: 61 * time.Second, FreeDiskBytes: 500e9, DiskKnown: true}, nil, telemetry.SupplyChainImpactOwnerScopeFillPauseReplayLag},
		"free disk":       {postgres.StableKeyFillPauseState{FreeDiskBytes: 50e9, DiskKnown: true}, nil, telemetry.SupplyChainImpactOwnerScopeFillPauseFreeDisk},
		"disk unreadable": {postgres.StableKeyFillPauseState{}, nil, telemetry.SupplyChainImpactOwnerScopeFillPauseDiskUnreadable},
		"index build":     {postgres.StableKeyFillPauseState{FreeDiskBytes: 500e9, DiskKnown: true, IndexBuilding: true}, nil, telemetry.SupplyChainImpactOwnerScopeFillPauseIndexBuild},
		"probe error":     {postgres.StableKeyFillPauseState{}, errors.New("permission denied"), telemetry.SupplyChainImpactOwnerScopeFillPauseProbeError},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			in, reader := fillTestInstruments(t)
			script := &ownerScopeFillScript{reports: []postgres.SupplyChainImpactOwnerScopeFillReport{{Filled: 500}}, state: tc.state, probeEr: tc.probeEr}
			outcome, err := runOwnerScopeFillPass(context.Background(), script.deps(in))
			if err != nil || outcome != ownerScopeFillPaused {
				t.Fatalf("pass = (%v, %v), want paused", outcome, err)
			}
			if script.steps != 0 {
				t.Fatalf("paused pass ran %d steps", script.steps)
			}
			if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total", tc.reason); got != 1 {
				t.Fatalf("pauses{%s} = %d, want 1", tc.reason, got)
			}
		})
	}
}

func TestOwnerScopeFillPassPacesStepsRecordsGapAndCompletesWithDefaultMinDiskZero(t *testing.T) {
	t.Parallel()

	in, reader := fillTestInstruments(t)
	script := &ownerScopeFillScript{
		reports: []postgres.SupplyChainImpactOwnerScopeFillReport{
			{Filled: 500},
			{Filled: 250, Skipped: 15},
			{Verified: true, Missing: 1},
			{Verified: true},
			{Verified: true, Complete: true},
		},
		// DiskKnown=false must NOT pause at shipped defaults (MinFreeDiskBytes=0).
		state: postgres.StableKeyFillPauseState{DiskKnown: false},
	}
	deps := script.deps(in)
	deps.cfg = loadOwnerScopeFillConfig(func(k string) string {
		if k == ownerScopeFillEnabledEnv {
			return "true"
		}
		return ""
	})
	outcome, err := runOwnerScopeFillPass(context.Background(), deps)
	if err != nil || outcome != ownerScopeFillComplete {
		t.Fatalf("pass = (%v, %v), want complete", outcome, err)
	}
	if script.steps != 5 {
		t.Fatalf("steps = %d, want 5", script.steps)
	}
	pace := deps.cfg.Pace
	if len(script.sleeps) != 2 || script.sleeps[0] != pace.Delay(500) || script.sleeps[1] != pace.Delay(250) {
		t.Fatalf("sleeps = %v, want [%v %v]", script.sleeps, pace.Delay(500), pace.Delay(250))
	}
	if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_rows_total", telemetry.SupplyChainImpactOwnerScopeFillRowsFilled); got != 750 {
		t.Fatalf("rows filled = %d, want 750", got)
	}
	if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_rows_total", telemetry.SupplyChainImpactOwnerScopeFillRowsSkipped); got != 15 {
		t.Fatalf("rows skipped = %d, want 15", got)
	}
	if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_steps_total", telemetry.SupplyChainImpactOwnerScopeFillStepGap); got != 1 {
		t.Fatalf("gap steps = %d, want 1", got)
	}
	if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_complete", ""); got != 1 {
		t.Fatalf("complete gauge = %d, want 1", got)
	}
}

func TestAssetIndexBackfillPassRecordsPauseMetricAndStructuredLog(t *testing.T) {
	t.Parallel()

	in, reader := fillTestInstruments(t)
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	steps := 0
	cfg := ownerScopeFillConfig{
		Enabled: true,
		Pace:    postgres.StableKeyFillPace{BytesPerHour: 8_000_000_000, BytesPerRow: 16000},
		Limits:  postgres.StableKeyFillLimits{MaxReplayLag: 60 * time.Second},
	}
	outcome, err := runAssetIndexBackfillPass(
		context.Background(),
		cfg,
		func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{ReplayLag: 90 * time.Second}, nil
		},
		func(context.Context) (supplychainindex.BackfillStepReport, error) {
			steps++
			return supplychainindex.BackfillStepReport{Complete: true}, nil
		},
		in,
		logger,
	)
	if err != nil || outcome != ownerScopeFillPaused {
		t.Fatalf("runAssetIndexBackfillPass = (%v, %v), want (%v, nil)", outcome, err, ownerScopeFillPaused)
	}
	if steps != 0 {
		t.Fatalf("paused asset index backfill pass executed %d steps, want 0", steps)
	}
	if got := fillMetric(t, reader, "eshu_dp_supply_chain_impact_owner_scope_fill_pauses_total", telemetry.SupplyChainImpactOwnerScopeFillPauseReplayLag); got != 1 {
		t.Fatalf("pauses{%s} = %d, want 1", telemetry.SupplyChainImpactOwnerScopeFillPauseReplayLag, got)
	}
	if !strings.Contains(logBuf.String(), `"reason":"`+telemetry.SupplyChainImpactOwnerScopeFillPauseReplayLag+`"`) {
		t.Fatalf("structured pause log missing reason %q: %s", telemetry.SupplyChainImpactOwnerScopeFillPauseReplayLag, logBuf.String())
	}
}

func TestAssetIndexBackfillRunnerWiringAndPhase1Gate(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	in, _ := fillTestInstruments(t)

	defaultRunner := newAssetIndexBackfillRunner(nil, false, in, logger)
	if defaultRunner.AssetOwnedEvaluationEnabled {
		t.Fatal("default AssetOwnedEvaluationEnabled = true, want false when Phase 2 is not enabled")
	}
	if defaultRunner.Logger != logger {
		t.Fatal("newAssetIndexBackfillRunner did not propagate Logger")
	}

	phase2Runner := newAssetIndexBackfillRunner(nil, true, in, logger)
	if !phase2Runner.AssetOwnedEvaluationEnabled {
		t.Fatal("AssetOwnedEvaluationEnabled = false, want true when Phase 2 flag is enabled")
	}

	steps := 0
	cfg := ownerScopeFillConfig{
		Enabled: true,
		Pace:    postgres.StableKeyFillPace{BytesPerHour: 8_000_000_000, BytesPerRow: 16000},
		Limits:  postgres.StableKeyFillLimits{},
	}
	outcome, err := runAssetIndexBackfillPass(
		context.Background(),
		cfg,
		func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
		func(context.Context) (supplychainindex.BackfillStepReport, error) {
			steps++
			return supplychainindex.BackfillStepReport{
				Marker:                 supplychainindex.MarkerAssetOwnedEvalV1,
				AwaitingAssetOwnedEval: true,
				Complete:               false,
			}, nil
		},
		in,
		logger,
	)
	if err != nil || outcome != ownerScopeFillPaused {
		t.Fatalf("runAssetIndexBackfillPass(AwaitingAssetOwnedEval) = (%v, %v), want (%v, nil)", outcome, err, ownerScopeFillPaused)
	}
	if steps != 1 {
		t.Fatalf("runAssetIndexBackfillPass(AwaitingAssetOwnedEval) executed %d steps, want 1", steps)
	}
}
