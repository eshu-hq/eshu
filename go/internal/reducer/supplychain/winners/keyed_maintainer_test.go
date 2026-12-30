// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package winners_test

import (
	"bytes"
	"context"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/winners"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type fakeKeyedRebuilder struct {
	fakeWinnersRebuilder
	mu     sync.Mutex
	keyed  int
	result winners.SupplyChainImpactWinnersResweep
}

func (f *fakeKeyedRebuilder) ResweepWinnersKeyed(context.Context) (winners.SupplyChainImpactWinnersResweep, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keyed++
	return f.result, nil
}

func (f *fakeKeyedRebuilder) keyedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keyed
}

type fakeDirtyStats struct {
	stats winners.SupplyChainImpactWinnersDirtyStats
}

func (f fakeDirtyStats) DirtyLogStats(context.Context) (winners.SupplyChainImpactWinnersDirtyStats, error) {
	return f.stats, nil
}

// TestWinnersMaintainerRunsOneFullResweepThenKeyedTicks proves the startup
// reconcile stays a full resweep and every later tick is keyed.
func TestWinnersMaintainerRunsOneFullResweepThenKeyedTicks(t *testing.T) {
	t.Parallel()

	rebuilder := &fakeKeyedRebuilder{}
	lease := &fakeWinnersLeaseManager{claim: true}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: lease,
		Interval: time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	deadline := time.After(5 * time.Second)
	for rebuilder.keyedCount() < 3 {
		select {
		case <-deadline:
			cancel()
			t.Fatalf("keyed ticks = %d, want at least 3", rebuilder.keyedCount())
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	<-done
	if got := rebuilder.count(); got != 1 {
		t.Fatalf("full resweeps = %d, want exactly the startup reconcile", got)
	}
}

type keyedMetrics struct {
	durationByPath map[string]uint64
	keys           uint64
	keySum         int64
	identifiers    int64
	chunked        int64
	captureBySrc   map[string]int64
	depth          []float64
	oldestAge      []float64
}

func collectKeyedMetrics(t *testing.T, reader *sdkmetric.ManualReader) keyedMetrics {
	t.Helper()
	var collected metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &collected); err != nil {
		t.Fatalf("Collect() error = %v", err)
	}
	out := keyedMetrics{durationByPath: map[string]uint64{}, captureBySrc: map[string]int64{}}
	for _, scope := range collected.ScopeMetrics {
		for _, m := range scope.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Histogram[float64]:
				if m.Name != "eshu_dp_supply_chain_impact_winners_resweep_duration_seconds" {
					continue
				}
				for _, dp := range data.DataPoints {
					path, _ := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionPath))
					out.durationByPath[path.AsString()] += dp.Count
				}
			case metricdata.Histogram[int64]:
				if m.Name != "eshu_dp_supply_chain_impact_winners_keys_per_sweep" {
					continue
				}
				for _, dp := range data.DataPoints {
					out.keys += dp.Count
					out.keySum += dp.Sum
				}
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					switch m.Name {
					case "eshu_dp_supply_chain_impact_winners_identifiers_consumed_total":
						out.identifiers += dp.Value
					case "eshu_dp_supply_chain_impact_winners_chunked_ticks_total":
						out.chunked += dp.Value
					case "eshu_dp_supply_chain_impact_winners_capture_rows_total":
						src, _ := dp.Attributes.Value(attribute.Key(telemetry.MetricDimensionSource))
						out.captureBySrc[src.AsString()] += dp.Value
					}
				}
			case metricdata.Gauge[float64]:
				for _, dp := range data.DataPoints {
					switch m.Name {
					case "eshu_dp_supply_chain_impact_winners_dirty_log_depth":
						out.depth = append(out.depth, dp.Value)
					case "eshu_dp_supply_chain_impact_winners_dirty_log_oldest_age_seconds":
						out.oldestAge = append(out.oldestAge, dp.Value)
					}
				}
			}
		}
	}
	return out
}

// TestWinnersMaintainerRecordsKeyedSignals proves the ruling's 3 AM signals:
// duration with a path label, keys per sweep, identifiers consumed, capture
// rows by source, and the dirty-log gauges sampled every tick.
func TestWinnersMaintainerRecordsKeyedSignals(t *testing.T) {
	t.Parallel()

	inst, reader := winnersSignalsHarness(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rebuilder := &fakeKeyedRebuilder{result: winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed, Identifiers: 12, Keys: 15,
		Updated: 3, Unchanged: 12,
		TriggerCaptured: winners.WinnersTriggerCaptured{Activation: 4, Operator: 1, Scanner: 2},
	}}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		DirtyLogReader: fakeDirtyStats{stats: winners.SupplyChainImpactWinnersDirtyStats{Depth: 40, OldestAge: 17 * time.Second}},
		Instruments:    inst, Logger: logger,
	}

	if _, err := m.RunOnce(context.Background()); err != nil {
		t.Fatalf("RunOnce() error = %v", err)
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}

	got := collectKeyedMetrics(t, reader)
	if got.durationByPath[telemetry.SupplyChainImpactWinnersPathFull] != 1 || got.durationByPath[telemetry.SupplyChainImpactWinnersPathKeyed] != 1 {
		t.Errorf("duration samples by path = %v, want one full and one keyed", got.durationByPath)
	}
	if got.keys != 1 || got.keySum != 15 {
		t.Errorf("keys_per_sweep count=%d sum=%d, want one sample of 15", got.keys, got.keySum)
	}
	if got.identifiers != 12 {
		t.Errorf("identifiers consumed = %d, want 12", got.identifiers)
	}
	want := map[string]int64{
		telemetry.SupplyChainImpactWinnersSourceActivation: 4,
		telemetry.SupplyChainImpactWinnersSourceOperator:   1,
		telemetry.SupplyChainImpactWinnersSourceScanner:    2,
	}
	if !reflect.DeepEqual(got.captureBySrc, want) {
		t.Errorf("capture rows by source = %v, want %v: the maintainer counts the trigger sources it consumed; fact_upsert and fact_retract are the writers' to count", got.captureBySrc, want)
	}
	if len(got.depth) == 0 || got.depth[len(got.depth)-1] != 40 || len(got.oldestAge) == 0 || got.oldestAge[len(got.oldestAge)-1] != 17 {
		t.Errorf("dirty-log gauges depth=%v oldest=%v, want 40 and 17", got.depth, got.oldestAge)
	}
	// The #11836 scope-budget field names carry the word, never a scope id.
	scrubbed := strings.NewReplacer("scope_pairs_expanded", "", "scope_pairs_deferred", "", "scope_rows_expanded", "").Replace(logs.String())
	if strings.Contains(scrubbed, "CVE-") || strings.Contains(scrubbed, "scope") {
		t.Errorf("log carries a key, scope or CVE:\n%s", logs.String())
	}
}

// TestWinnersMaintainerCountsTriggerSourcesOnAFullFallback pins that a keyed
// tick that fell back to the full rebuild past the cap still consumed its
// dirty-log rows, so the trigger sources are counted on that path too, while the
// keyed-only signals (keys per sweep, identifiers) are not.
func TestWinnersMaintainerCountsTriggerSourcesOnAFullFallback(t *testing.T) {
	t.Parallel()

	inst, reader := winnersSignalsHarness(t)
	rebuilder := &fakeKeyedRebuilder{result: winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathFull, Keys: 99, Identifiers: 99,
		TriggerCaptured: winners.WinnersTriggerCaptured{Activation: 7},
	}}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		Instruments: inst,
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}
	got := collectKeyedMetrics(t, reader)
	if got.captureBySrc[telemetry.SupplyChainImpactWinnersSourceActivation] != 7 {
		t.Errorf("activation capture rows = %v, want 7 counted on the full fallback", got.captureBySrc)
	}
	if got.keys != 0 || got.identifiers != 0 {
		t.Errorf("keys_per_sweep count=%d identifiers=%d, want none on the full path", got.keys, got.identifiers)
	}
}

// TestWinnersMaintainerCountsABoundedTick pins the chunked-ticks counter: a
// keyed tick that stopped at the chunk bound counts one, alongside the other
// keyed signals, while an unbounded keyed tick counts none.
func TestWinnersMaintainerCountsABoundedTick(t *testing.T) {
	t.Parallel()

	boundedResult := winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed, Identifiers: 10, Keys: 12,
		Bounded: true, Remaining: 7, ChunkIdentifiers: 10, ChunkKeptRows: 130,
	}
	inst, reader := winnersSignalsHarness(t)
	rebuilder := &fakeKeyedRebuilder{result: boundedResult}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		Instruments: inst,
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}
	got := collectKeyedMetrics(t, reader)
	if got.chunked != 1 {
		t.Errorf("chunked_ticks_total = %d, want 1 for a bounded tick", got.chunked)
	}
	if got.identifiers != 10 || got.keys != 1 || got.keySum != 12 {
		t.Errorf("identifiers = %d keys samples = %d sum = %d, want 10, 1 and 12: a bounded tick still counts its keyed signals", got.identifiers, got.keys, got.keySum)
	}

	inst, reader = winnersSignalsHarness(t)
	rebuilder = &fakeKeyedRebuilder{result: winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed, Identifiers: 10, Keys: 12,
	}}
	m = winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		Instruments: inst,
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}
	if got := collectKeyedMetrics(t, reader); got.chunked != 0 {
		t.Errorf("chunked_ticks_total = %d, want 0 for an unbounded tick", got.chunked)
	}
}

// TestWinnersMaintainerBoundedTickSpanAndLogFields pins the bounded fields on
// the resweep span and the commit log line: bounded, remaining, and the chunk
// volume the tick probed and kept.
func TestWinnersMaintainerBoundedTickSpanAndLogFields(t *testing.T) {
	t.Parallel()

	inst, _ := winnersSignalsHarness(t)
	var logs bytes.Buffer
	spans := tracetest.NewSpanRecorder()
	rebuilder := &fakeKeyedRebuilder{result: winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed, Identifiers: 10, Keys: 12,
		Bounded: true, Remaining: 7, ChunkIdentifiers: 10, ChunkKeptRows: 130, ScopeRemainderConverted: 5,
	}}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		Instruments: inst,
		Tracer:      sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test"),
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d, want one bounded resweep span", len(ended))
	}
	var bounded bool
	attrs := map[string]int64{}
	for _, kv := range ended[0].Attributes() {
		if string(kv.Key) == "bounded" {
			bounded = kv.Value.AsBool()
			continue
		}
		attrs[string(kv.Key)] = kv.Value.AsInt64()
	}
	if !bounded {
		t.Errorf("span attributes = %v, want bounded=true", ended[0].Attributes())
	}
	for key, want := range map[string]int64{"remaining": 7, "chunk_identifiers": 10, "chunk_kept_rows": 130} {
		if attrs[key] != want {
			t.Errorf("span attribute %s = %d, want %d (all: %v)", key, attrs[key], want, attrs)
		}
	}
	line := logs.String()
	for _, want := range []string{
		`"bounded":true`, `"remaining":7`, `"chunk_identifiers":10`, `"chunk_kept_rows":130`, `"remainder_rows_converted":5`,
	} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q is missing %s", line, want)
		}
	}
}

// TestWinnersMaintainerScannedCopiesSpanAndLogFields pins #11308: the resweep
// span and the commit log line carry the pre-filter copies the chunk's probe
// scanned, so the tick log alone attributes cost-per-copy against
// kept-rows-per-identifier.
func TestWinnersMaintainerScannedCopiesSpanAndLogFields(t *testing.T) {
	t.Parallel()

	inst, _ := winnersSignalsHarness(t)
	var logs bytes.Buffer
	spans := tracetest.NewSpanRecorder()
	rebuilder := &fakeKeyedRebuilder{result: winners.SupplyChainImpactWinnersResweep{
		Path: telemetry.SupplyChainImpactWinnersPathKeyed, Identifiers: 10, Keys: 12,
		Bounded: true, Remaining: 7, ChunkIdentifiers: 10, ChunkKeptRows: 130, ChunkScannedCopies: 1870,
		ChunkTruncatedBy: winners.WinnersChunkTruncatedByScannedCopies,
	}}
	m := winners.SupplyChainImpactWinnersMaintainer{
		Rebuilder: rebuilder, Contract: &fakeFullContract{full: rebuilder}, KeyedRebuilder: rebuilder, LeaseManager: &fakeWinnersLeaseManager{claim: true},
		Instruments: inst,
		Tracer:      sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test"),
		Logger:      slog.New(slog.NewJSONHandler(&logs, nil)),
	}
	if _, err := m.RunKeyedTick(context.Background()); err != nil {
		t.Fatalf("runKeyedTick() error = %v", err)
	}

	ended := spans.Ended()
	if len(ended) != 1 {
		t.Fatalf("spans = %d, want one bounded resweep span", len(ended))
	}
	var found bool
	for _, kv := range ended[0].Attributes() {
		if string(kv.Key) == "chunk_scanned_copies" {
			found = true
			if got := kv.Value.AsInt64(); got != 1870 {
				t.Errorf("span attribute chunk_scanned_copies = %d, want 1870", got)
			}
		}
	}
	if !found {
		t.Errorf("span attributes = %v, want chunk_scanned_copies", ended[0].Attributes())
	}
	var foundReason bool
	for _, kv := range ended[0].Attributes() {
		if string(kv.Key) == "chunk_truncated_by" {
			foundReason = true
			if got := kv.Value.AsString(); got != winners.WinnersChunkTruncatedByScannedCopies {
				t.Errorf("span attribute chunk_truncated_by = %q, want %q", got, winners.WinnersChunkTruncatedByScannedCopies)
			}
		}
	}
	if !foundReason {
		t.Errorf("span attributes = %v, want chunk_truncated_by (budget vs identifier-bound trips must be distinguishable)", ended[0].Attributes())
	}
	if line := logs.String(); !strings.Contains(line, `"chunk_scanned_copies":1870`) {
		t.Errorf("log line %q is missing \"chunk_scanned_copies\":1870", line)
	}
	if line := logs.String(); !strings.Contains(line, `"chunk_truncated_by":"scanned_copies"`) {
		t.Errorf("log line %q is missing \"chunk_truncated_by\":\"scanned_copies\"", line)
	}
}
