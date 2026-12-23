// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runner_test

import (
	"context"
	"errors"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	runner "github.com/eshu-hq/eshu/go/internal/reducer/retirement/runner"
)

func collectStageCounts(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_repository_retirement_runner_stages_total" {
				continue
			}
			for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
				stage, _ := dp.Attributes.Value("stage")
				outcome, _ := dp.Attributes.Value("outcome")
				got[stage.AsString()+"/"+outcome.AsString()] += dp.Value
			}
		}
	}
	return got
}

func TestStagesRecordStageOutcomeTelemetry(t *testing.T) {
	t.Parallel()
	inst, reader := newTestInstruments(t)
	ctx := context.Background()

	// Quiesce advanced.
	quiesce, _ := newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{}, nil)
	quiesce.Instruments = inst
	if err := quiesce.Run(ctx, quiesceRec("fenced")); err != nil {
		t.Fatalf("quiesce advance: %v", err)
	}
	// Quiesce parked.
	quiesce, _ = newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{LiveReducerLeases: 1}, nil)
	quiesce.Instruments = inst
	_ = quiesce.Run(ctx, quiesceRec("fenced"))
	// Quiesce failed.
	quiesce, _ = newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{LiveGenerations: 1}, nil)
	quiesce.Instruments = inst
	_ = quiesce.Run(ctx, quiesceRec("fenced"))
	// Barrier parked on a pre-barrier lease.
	barrier, _ := newBarrierStage(&barrierFake{stampAt: time.Now()}, 1, nil)
	barrier.Instruments = inst
	_ = barrier.Run(ctx, barrierRec())
	// Barrier error.
	barrier, _ = newBarrierStage(&barrierFake{batchErr: errors.New("boom")}, 0, nil)
	barrier.Instruments = inst
	_ = barrier.Run(ctx, barrierRec())
	// A skipped stage records nothing.
	before := collectStageCounts(t, reader)
	skipped, _ := newQuiesceStage(&phaseAdvancer{}, runner.QuiesceCounts{}, nil)
	skipped.Instruments = inst
	if err := skipped.Run(ctx, quiesceRec("barrier")); err != nil {
		t.Fatalf("skipped quiesce: %v", err)
	}
	after := collectStageCounts(t, reader)
	if len(after) != len(before) {
		t.Fatalf("skipped stage recorded telemetry: before=%v after=%v", before, after)
	}
	// Graph retract advanced, then census advanced on the same record.
	graphStage := &runner.GraphRetractStage{Store: &fakeGraphStore{}, Port: &fakeGraphPort{}, Instruments: inst}
	grec := graphRec()
	if err := graphStage.Run(ctx, grec); err != nil {
		t.Fatalf("graph retract advance: %v", err)
	}
	censusStage := &runner.CensusStage{Store: &fakeGraphStore{}, Port: &fakeGraphPort{}, Instruments: inst}
	if err := censusStage.Run(ctx, grec); err != nil {
		t.Fatalf("census advance: %v", err)
	}
	// Graph retract parked on a transient graph failure.
	boom := errors.New("graph down")
	parkedGraph := &runner.GraphRetractStage{
		Store: &fakeGraphStore{}, Instruments: inst,
		Port:               &fakeGraphPort{domainErr: map[string]error{"repo_dependency": boom}},
		IsGraphUnavailable: func(err error) bool { return errors.Is(err, boom) },
	}
	_ = parkedGraph.Run(ctx, graphRec())
	// Census failed on residue.
	failedCensus := &runner.CensusStage{
		Store: &fakeGraphStore{}, Instruments: inst,
		Port: &fakeGraphPort{censusCounts: map[string]int64{"file_residue": 1}},
	}
	crec := graphRec()
	crec.Phase = "census"
	_ = failedCensus.Run(ctx, crec)
	// Graph retract error.
	errorGraph := &runner.GraphRetractStage{
		Store: &fakeGraphStore{}, Instruments: inst,
		Port: &fakeGraphPort{domainErr: map[string]error{"repo_dependency": boom}},
	}
	_ = errorGraph.Run(ctx, graphRec())

	after = collectStageCounts(t, reader)
	want := map[string]int64{
		"quiesce/advanced": 1, "quiesce/parked": 1, "quiesce/failed": 1,
		"barrier/parked": 1, "barrier/error": 1,
		"graph_retract/advanced": 1, "graph_retract/parked": 1, "graph_retract/error": 1,
		"census/advanced": 1, "census/failed": 1,
	}
	for key, n := range want {
		if after[key] != n {
			t.Fatalf("stage counts = %v, want %s=%d", after, key, n)
		}
	}
}
