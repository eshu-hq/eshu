// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projection

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	metricnoop "go.opentelemetry.io/otel/metric/noop"

	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/model"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/shared/worker"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func TestCodeCallProjectionRunnerRecordCycleUsesAcceptanceLogKeys(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	bootstrap, err := telemetry.NewBootstrap("test-reducer")
	if err != nil {
		t.Fatalf("NewBootstrap() error = %v", err)
	}
	logger := telemetry.NewLoggerWithWriter(bootstrap, "reducer", "reducer", &buf)
	instruments, err := telemetry.NewInstruments(metricnoop.NewMeterProvider().Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	runner := Runner{
		Logger:      logger,
		Instruments: instruments,
	}

	err = runner.recordCodeCallCycle(
		context.Background(),
		model.AcceptanceKey{
			ScopeID:          "scope-a",
			AcceptanceUnitID: "repo-a",
			SourceRunID:      "run-1",
		},
		"gen-1",
		2,
		1,
		time.Now().Add(-250*time.Millisecond),
		worker.PartitionProcessResult{
			MaxIntentWaitSeconds:         12.5,
			ProcessingDurationSeconds:    0.25,
			RetractDurationSeconds:       0.10,
			WriteDurationSeconds:         0.12,
			MarkCompletedDurationSeconds: 0.03,
			SelectionDurationSeconds:     0.05,
			SelectionPhases: worker.SelectionPhaseDurations{
				CandidateLoadSeconds:      0.01,
				AcceptancePrefetchSeconds: 0.02,
				ReadinessPrefetchSeconds:  0.03,
				RefreshFenceCheckSeconds:  0.04,
			},
			LeaseClaimDurationSeconds:   0.01,
			MaxBlockedIntentWaitSeconds: 0,
		},
	)
	if err != nil {
		t.Fatalf("recordCodeCallCycle() error = %v", err)
	}

	var entry map[string]any
	if err := json.Unmarshal(buf.Bytes(), &entry); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if got, want := entry[telemetry.LogKeyAcceptanceScopeID], "scope-a"; got != want {
		t.Fatalf("%s = %v, want %v", telemetry.LogKeyAcceptanceScopeID, got, want)
	}
	if got, want := entry[telemetry.LogKeyAcceptanceUnitID], "repo-a"; got != want {
		t.Fatalf("%s = %v, want %v", telemetry.LogKeyAcceptanceUnitID, got, want)
	}
	if got, want := entry[telemetry.LogKeyAcceptanceSourceRunID], "run-1"; got != want {
		t.Fatalf("%s = %v, want %v", telemetry.LogKeyAcceptanceSourceRunID, got, want)
	}
	if got, want := entry[telemetry.LogKeyAcceptanceGenerationID], "gen-1"; got != want {
		t.Fatalf("%s = %v, want %v", telemetry.LogKeyAcceptanceGenerationID, got, want)
	}
	if _, ok := entry["acceptance_unit_id"]; ok {
		t.Fatalf("unexpected legacy acceptance_unit_id key in log entry: %v", entry["acceptance_unit_id"])
	}
	if got, want := entry["intent_wait_seconds"], 12.5; got != want {
		t.Fatalf("intent_wait_seconds = %v, want %v", got, want)
	}
	if got, want := entry["processing_duration_seconds"], 0.25; got != want {
		t.Fatalf("processing_duration_seconds = %v, want %v", got, want)
	}
	if got, want := entry["retract_duration_seconds"], 0.10; got != want {
		t.Fatalf("retract_duration_seconds = %v, want %v", got, want)
	}
	if got, want := entry["write_duration_seconds"], 0.12; got != want {
		t.Fatalf("write_duration_seconds = %v, want %v", got, want)
	}
	if got, want := entry["mark_completed_duration_seconds"], 0.03; got != want {
		t.Fatalf("mark_completed_duration_seconds = %v, want %v", got, want)
	}
	assertFloatLogValue(t, entry, "selection_candidate_load_duration_seconds", 0.01)
	assertFloatLogValue(t, entry, "selection_acceptance_prefetch_duration_seconds", 0.02)
	assertFloatLogValue(t, entry, "selection_readiness_prefetch_duration_seconds", 0.03)
	assertFloatLogValue(t, entry, "selection_refresh_fence_duration_seconds", 0.04)
}

// assertFloatLogValue is a local copy of the reducer root's own test helper
// (repo_dependency_projection_replay_test.go). Go test files cannot share
// unexported symbols across a package boundary (issue #6061).
func assertFloatLogValue(t *testing.T, entry map[string]any, key string, want float64) {
	t.Helper()

	got, ok := entry[key]
	if !ok {
		t.Fatalf("missing log key %q in entry %v", key, entry)
	}
	if got != want {
		t.Fatalf("%s = %v, want %v", key, got, want)
	}
}
