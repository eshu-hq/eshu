// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres"
	supplychainindex "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/chain/index"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestAssetIndexBackfillPassPausesAndLogsReason(t *testing.T) {
	t.Parallel()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	steps := 0
	outcome, err := runAssetIndexBackfillPass(context.Background(),
		func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{ReplayLag: 90 * time.Second}, nil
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
	phase2Runner := newAssetIndexBackfillRunner(nil, true, nil, logger)
	if !phase2Runner.AssetOwnedEvaluationEnabled {
		t.Fatal("AssetOwnedEvaluationEnabled = false, want true")
	}
	steps := 0
	outcome, err := runAssetIndexBackfillPass(context.Background(),
		func(context.Context) (postgres.StableKeyFillPauseState, error) {
			return postgres.StableKeyFillPauseState{}, nil
		},
		func(context.Context) (supplychainindex.BackfillStepReport, error) {
			steps++
			return supplychainindex.BackfillStepReport{Marker: supplychainindex.MarkerAssetOwnedEvalV1, AwaitingAssetOwnedEval: true}, nil
		}, logger)
	if err != nil || outcome != assetIndexBackfillPaused || steps != 1 {
		t.Fatalf("outcome=%v err=%v steps=%d, want paused/1", outcome, err, steps)
	}
}

func TestStartAssetIndexBackfillIfEnabledDisabledIsNoop(t *testing.T) {
	t.Parallel()
	wait := startAssetIndexBackfillIfEnabled(context.Background(), func(string) string { return "" }, nil, nil, nil)
	wait()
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
