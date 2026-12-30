// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package maintenance

import (
	"bytes"
	"context"
	"database/sql"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	supplyevidence "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/evidence"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestAssetIndexBackfillPassPausesAndLogsReason(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	steps := 0
	outcome, err := runAssetIndexBackfillPass(context.Background(),
		func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
			return supplyevidence.StableKeyFillPauseState{ReplayLag: 90 * time.Second}, nil
		},
		func(context.Context) (supplychainindex.BackfillStepReport, error) {
			steps++
			return supplychainindex.BackfillStepReport{Complete: true}, nil
		}, logger)
	if err != nil || outcome != assetIndexBackfillPaused {
		t.Fatalf("runAssetIndexBackfillPass = (%v, %v), want paused", outcome, err)
	}
	if steps != 0 {
		t.Fatalf("steps = %d, want 0", steps)
	}
	if !strings.Contains(logBuf.String(), `"reason":"`+telemetry.SupplyChainImpactStableKeyFillPauseReplayLag+`"`) {
		t.Fatalf("log missing reason: %s", logBuf.String())
	}
}

func TestAssetIndexBackfillRunnerWiringAndPhase1Gate(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	defaultRunner := newAssetIndexBackfillRunner(nil, false, nil, logger)
	if defaultRunner.AssetOwnedEvaluationEnabled {
		t.Fatal("default AssetOwnedEvaluationEnabled = true, want false")
	}
	if defaultRunner.Logger != logger {
		t.Fatal("runner did not propagate Logger")
	}
	if defaultRunner.ExtractVulnCatalogKeys == nil {
		t.Fatal("default ExtractVulnCatalogKeys = nil, want the evidence extractor wired")
	}
	if defaultRunner.ExtractAssetKeys == nil {
		t.Fatal("default ExtractAssetKeys = nil, want the evidence extractor wired")
	}
	// Smoke-check the wired extractors on empty input: a nil function value
	// would panic here, so this fails before the wiring fix and passes after.
	defaultRunner.ExtractVulnCatalogKeys(nil)
	defaultRunner.ExtractAssetKeys(nil)
	phase2Runner := newAssetIndexBackfillRunner(nil, true, nil, logger)
	if !phase2Runner.AssetOwnedEvaluationEnabled {
		t.Fatal("AssetOwnedEvaluationEnabled = false, want true")
	}
	steps := 0
	outcome, err := runAssetIndexBackfillPass(context.Background(),
		func(context.Context) (supplyevidence.StableKeyFillPauseState, error) {
			return supplyevidence.StableKeyFillPauseState{}, nil
		},
		func(context.Context) (supplychainindex.BackfillStepReport, error) {
			steps++
			return supplychainindex.BackfillStepReport{Marker: supplychainindex.MarkerAssetOwnedEvalV1, AwaitingAssetOwnedEval: true}, nil
		}, logger)
	if err != nil || outcome != assetIndexBackfillPaused || steps != 1 {
		t.Fatalf("outcome=%v err=%v steps=%d, want paused/1", outcome, err, steps)
	}
}

// TestStartAssetIndexBackfillIfEnabledDisabledIsNoop proves an explicit
// false opt-out, a non-maintenance worker lane (consumerAllowed=false), or a
// nil database costs zero work: no advisory-lock attempt reaches the DB.
func TestStartAssetIndexBackfillIfEnabledDisabledIsNoop(t *testing.T) {
	t.Parallel()
	probe := &supportsLockProbe{lock: lockReply(false), unlock: lockReply(true), attempted: make(chan struct{}, 1)}
	database := sql.OpenDB(probe)
	defer database.Close()
	wait := startAssetIndexBackfillIfEnabled(context.Background(), true, func(k string) string {
		if k == assetIndexBackfillEnabledEnv {
			return "false"
		}
		return ""
	}, database, nil, nil)
	wait()
	waitWorker := startAssetIndexBackfillIfEnabled(context.Background(), false, func(string) string { return "" }, database, nil, nil)
	waitWorker()
	waitNilDB := startAssetIndexBackfillIfEnabled(context.Background(), true, func(string) string { return "" }, nil, nil, nil)
	waitNilDB()
	waitNilConsumer := startAssetDirtyTriggerConsumerIfEnabled(context.Background(), true, func(string) string { return "" }, nil, nil, nil)
	waitNilConsumer()
	waitNilRetract := startLegacyVulnIntelRetractIfCutoverEnabled(context.Background(), true, func(string) string { return "" }, nil, nil, nil)
	waitNilRetract()
	select {
	case <-probe.attempted:
		t.Fatal("disabled or worker-lane backfill attempted the advisory lock, want no DB work")
	default:
	}
}

// TestStartAssetIndexBackfillIfEnabledStartsByDefaultWhenUnset proves the
// #12921 promotion at the starter: on a maintenance/winners lane with the flag
// unset the runner goroutine starts and attempts leader election, then stops on
// context cancel.
func TestStartAssetIndexBackfillIfEnabledStartsByDefaultWhenUnset(t *testing.T) {
	t.Parallel()
	probe := &supportsLockProbe{lock: lockReply(false), unlock: lockReply(true), attempted: make(chan struct{}, 1)}
	database := sql.OpenDB(probe)
	defer database.Close()
	ctx, cancel := context.WithCancel(context.Background())
	wait := startAssetIndexBackfillIfEnabled(ctx, true, func(string) string { return "" }, database, nil, nil)
	select {
	case <-probe.attempted:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("default-on backfill never attempted leader election")
	}
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		wait()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("default-on backfill waiter did not return after cancel")
	}
}

func TestAssetIndexBackfillDelayPaceValues(t *testing.T) {
	t.Parallel()
	cases := []struct {
		rows int64
		want time.Duration
	}{
		{rows: -1, want: 0},
		{rows: 0, want: 0},
		{rows: 161, want: 1159200 * time.Microsecond},
		{rows: 500, want: 3600 * time.Millisecond},
		{rows: 1000, want: 7200 * time.Millisecond},
		{rows: 100_000, want: 720 * time.Second},
		{rows: math.MaxInt64, want: time.Duration(math.MaxInt64)},
	}
	for _, tc := range cases {
		if got := assetIndexBackfillDelay(tc.rows); got != tc.want {
			t.Errorf("assetIndexBackfillDelay(%d) = %v, want %v", tc.rows, got, tc.want)
		}
	}
}
