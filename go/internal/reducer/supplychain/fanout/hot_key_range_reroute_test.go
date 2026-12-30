// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestHotSingletonAboveRoutingMassGateReadsAsKeyRanges is the #10972 H2 A2 /
// #11974 routing pin: a probe-hot singleton whose routing mass sits above
// HolderKeyRangeMassGate routes through FindHolderScopesByKeyRange as a single
// coalesced open statement ([]HolderKeyRange{{}}, all 17 foreign-member token
// buckets + loose index scans under force_custom_plan), falling back to the
// 16-range split only on ErrFanOutReadTimeout (pinned in
// fanout_hot_key_range_coalesce_test.go).
func TestHotSingletonAboveRoutingMassGateReadsAsKeyRanges(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	coalesced := []fanout.HolderKeyRange{{}}
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			holders:       []string{"holder-a"},
			masses:        map[string]int64{"GHSA-7r86-cg39-jmmj": fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{"GHSA-7r86-cg39-jmmj": fanout.HolderKeyRangeMassGate + 1},
		},
		rangeHolders: map[fanout.HolderKeyRange][]string{{}: {"holder-a"}},
	}
	writer := &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"GHSA-7r86-cg39-jmmj"}}}
	result, err := fanOutHandler(port, writer, inst).Handle(context.Background(), fanOutIntent(1, nil))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !reflect.DeepEqual(port.rangeCalls, coalesced) {
		t.Fatalf("ranged statements = %v, want 1 coalesced open range %v", port.rangeCalls, coalesced)
	}
	if len(port.findCalls) != 0 {
		t.Fatalf("shipped statements = %v, want none: the above-gate singleton reads via key-range seam", port.findCalls)
	}
	if !reflect.DeepEqual(port.reopened, []string{"holder-a"}) {
		t.Fatalf("reopened = %v, want the key-range union [holder-a]", port.reopened)
	}
	if got := result.SubSignals["fanout_key_ranged_ids"]; got != 1 {
		t.Fatalf("fanout_key_ranged_ids = %v, want 1", got)
	}
	if got := result.SubSignals["fanout_holder_key_range_statements"]; got != 1 {
		t.Fatalf("fanout_holder_key_range_statements = %v, want 1", got)
	}
	if got := result.SubSignals["fanout_holder_statements"]; got != 1 {
		t.Fatalf("fanout_holder_statements = %v, want 1", got)
	}
	if got := result.SubSignals["fanout_max_id_mass_rows"]; got != float64(fanout.HolderMassProbeCap) {
		t.Fatalf("fanout_max_id_mass_rows = %v, want the probe cap %d (the retuned gate sits under the cap, so the probe report stays the max)", got, fanout.HolderMassProbeCap)
	}
	// Telemetry confirmation: one mass-planning sample per probe and exact
	// count, one whole-read sample, and one coalesced statement sample under
	// the holders_key_range kind.
	got := fanOutReadDurationCounts(t, reader)
	want := map[string]uint64{
		telemetry.FanOutReadKindMassProbe + "/ok":           2,
		telemetry.FanOutReadKindHoldersKeyRangeRead + "/ok": 1,
		telemetry.FanOutReadKindHoldersKeyRange + "/ok":     1,
		telemetry.FanOutReadKindHolderPrefilter + "/ok":     1,
		telemetry.FanOutReadKindInFlightEarly + "/ok":       1,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read-duration samples = %v, want %v", got, want)
	}
}

// TestHotSingletonRoutingMassGateBoundary pins both sides of the A2 gate: a
// probe-hot singleton reads the shipped single statement at or under the
// gate and the key-range read above it. Every routing mass here is a value
// production can return: unsaturated summed per-arm counts at or under
// the gate, saturating at gate+1 above it (the member-heavy and
// hottest-advisory classes saturate to the same report, so they share the
// row). The gate is the largest comfortably-passing shim singleton mass
// halved: 6006/2, rounded to 3000 (fanout-holder-read-cost lane retune;
// the old 78435 admitted a mid-band whose shipped statement breaches the
// 2 s bar).
func TestHotSingletonRoutingMassGateBoundary(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		routingMass int64
		wantRanged  bool
	}{
		{"small-hot direct-only stays single", 2500, false},
		{"near-bar mid-band mass ranges", 9000, true},
		{"old-gate mid-band now ranges", 42388, true},
		{"at the gate stays single", fanout.HolderKeyRangeMassGate, false},
		{"one row over the gate ranges", fanout.HolderKeyRangeMassGate + 1, true},
		{"member-heavy mix saturates to gate+1 and ranges", fanout.HolderKeyRangeMassGate + 1, true},
		{"hottest advisory saturates to gate+1 and ranges", fanout.HolderKeyRangeMassGate + 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			port := &rangeStubFanOut{
				stubFanOut: &stubFanOut{
					holders:       []string{"holder-a"},
					masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
					routingMasses: map[string]int64{"CVE-2026-hot": tc.routingMass},
				},
				rangeHolders: map[fanout.HolderKeyRange][]string{{}: {"holder-a"}},
			}
			writer := &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}
			result, err := fanOutHandler(port, writer, nil).Handle(context.Background(), fanOutIntent(1, nil))
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if tc.wantRanged {
				if !reflect.DeepEqual(port.rangeCalls, []fanout.HolderKeyRange{{}}) {
					t.Fatalf("ranged statements = %v, want 1 coalesced open range: routing mass %d is above the gate", port.rangeCalls, tc.routingMass)
				}
				if len(port.findCalls) != 0 {
					t.Fatalf("shipped statements = %v, want none", port.findCalls)
				}
				if got := result.SubSignals["fanout_key_ranged_ids"]; got != 1 {
					t.Fatalf("fanout_key_ranged_ids = %v, want 1", got)
				}
				return
			}
			if len(port.rangeCalls) != 0 {
				t.Fatalf("ranged statements = %v, want none: routing mass %d is at or under the gate", port.rangeCalls, tc.routingMass)
			}
			if !reflect.DeepEqual(port.findCalls, [][]string{{"CVE-2026-hot"}}) {
				t.Fatalf("shipped statements = %v, want the singleton alone", port.findCalls)
			}
			if got := result.SubSignals["fanout_key_ranged_ids"]; got != 0 {
				t.Fatalf("fanout_key_ranged_ids = %v, want 0", got)
			}
		})
	}
}

// TestMultiHotChunkCountsRoutingMassOnce is the #10972 H2 Lane-1b one-batch
// pin: a chunk holding two probe-hot singletons resolves both with a single
// batched routing-mass count carrying exactly the hot set (per-id splitting
// is a forbidden fallback). Both hot ids run coalesced single open key-range
// statements (#11974) while the cold ids share one shipped statement, so the
// statement totals are 2 key-range plus 1 shipped.
func TestMultiHotChunkCountsRoutingMassOnce(t *testing.T) {
	t.Parallel()

	hotA, hotB := "CVE-2026-hot-a", "CVE-2026-hot-b"
	cold := []string{"CVE-2026-c1", "CVE-2026-c2"}
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			holders: []string{"holder-a"},
			masses: map[string]int64{
				hotA:    fanout.HolderMassProbeCap,
				hotB:    fanout.HolderMassProbeCap,
				cold[0]: 10,
				cold[1]: 20,
			},
			routingMasses: map[string]int64{
				hotA: fanout.HolderKeyRangeMassGate + 1,
				hotB: fanout.HolderKeyRangeMassGate + 1,
			},
		},
		rangeHolders: map[fanout.HolderKeyRange][]string{{}: {"holder-a"}},
	}
	ids := append([]string{hotA, hotB}, cold...)
	writer := &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: ids}}
	result, err := fanOutHandler(port, writer, nil).Handle(context.Background(), fanOutIntent(1, nil))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !reflect.DeepEqual(port.routingMassCalls, [][]string{{hotA, hotB}}) {
		t.Fatalf("routing-mass calls = %v, want exactly one batched call with the hot set [%s %s]", port.routingMassCalls, hotA, hotB)
	}
	if len(port.rangeCalls) != 2 {
		t.Fatalf("ranged statements = %d, want 2 (1 coalesced statement per hot id)", len(port.rangeCalls))
	}
	if !reflect.DeepEqual(port.findCalls, [][]string{cold}) {
		t.Fatalf("shipped statements = %v, want the cold ids sharing one statement", port.findCalls)
	}
	if got := result.SubSignals["fanout_key_ranged_ids"]; got != 2 {
		t.Fatalf("fanout_key_ranged_ids = %v, want 2", got)
	}
	if got := result.SubSignals["fanout_holder_key_range_statements"]; got != 2 {
		t.Fatalf("fanout_holder_key_range_statements = %v, want 2", got)
	}
	if got := result.SubSignals["fanout_holder_statements"]; got != 3 {
		t.Fatalf("fanout_holder_statements = %v, want 3", got)
	}
	if got := result.SubSignals["fanout_max_id_mass_rows"]; got != float64(fanout.HolderMassProbeCap) {
		t.Fatalf("fanout_max_id_mass_rows = %v, want the probe cap %d (the retuned gate sits under the cap, so the probe report stays the max)", got, fanout.HolderMassProbeCap)
	}
}

// TestRoutingMassCountFailureFailsClosed proves the routing-mass count fails
// the way the probe does: a timed-out routing-mass count fails the pass with the
// retryable fan-out class, counts one holders-site read timeout, and reopens
// nothing.
func TestRoutingMassCountFailureFailsClosed(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			holders:        []string{"holder-a"},
			masses:         map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
			routingMassErr: finding.ErrFanOutReadTimeout,
		},
	}
	writer := &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}
	_, err = fanOutHandler(port, writer, inst).Handle(context.Background(), fanOutIntent(1, nil))
	if err == nil {
		t.Fatalf("Handle() error = nil, want the timed-out routing-mass count to fail the pass")
	}
	if !errors.Is(err, finding.ErrFanOutReadTimeout) {
		t.Fatalf("Handle() error = %v, want ErrFanOutReadTimeout", err)
	}
	if len(port.reopened) != 0 {
		t.Fatalf("reopened = %v after a failed routing-mass count, want none", port.reopened)
	}
	if len(port.rangeCalls) != 0 || len(port.findCalls) != 0 {
		t.Fatalf("statements ran after the failed count: ranges %v shipped %v, want none", port.rangeCalls, port.findCalls)
	}
	if got := fanOutCount(t, reader)["read_timeout"]; got != 1 {
		t.Fatalf("read_timeout count = %d, want 1", got)
	}
}

// TestSlowKeyRangeStatementReportsRangeEndToEnd proves the per-statement
// confirmation hooks fire through the routed read: a slow coalesced key-range
// statement at or over the 2s bar adds one holder_key_range_statement span
// event and one warn log line naming its kind, range (1 of 1), and duration.
func TestSlowKeyRangeStatementReportsRangeEndToEnd(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	var buf bytes.Buffer
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			holders:       []string{"holder-a"},
			masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1},
		},
		rangeHolders:  map[fanout.HolderKeyRange][]string{{}: {"holder-a"}},
		rangeDuration: map[fanout.HolderKeyRange]time.Duration{{}: 3 * time.Second},
	}
	handler := fanOutHandler(port, &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}, nil)
	handler.Tracer = provider.Tracer("fanout")
	handler.Logger = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if _, err := handler.Handle(context.Background(), fanOutIntent(1, nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	events := keyRangeSpanEvents(recorder)
	if len(events) != 1 || events[0].Kind != telemetry.FanOutReadKindHoldersKeyRange || events[0].Range != 1 || events[0].RangeCount != 1 {
		t.Fatalf("span events = %v, want one holders_key_range event at range 1/1", events)
	}
	if logs := keyRangeWarnLogs(t, &buf); len(logs) != 1 || logs[0].Range != 1 || logs[0].RangeCount != 1 {
		t.Fatalf("warn logs = %v, want one key-range line at range 1/1", logs)
	}
}

// TestAboveGateLongIDFallbackCountsOneStatement pins the long-id fallback
// accounting: a probe-hot lookup id over 1,024 bytes whose routing mass
// sits above the gate ranges, and the key-range read falls back to the
// single shipped holder statement (no member token covers it), so the pass
// counts exactly one holder statement and one key-range statement. Both
// counts come from the read's Statements at the execution site, never
// pre-added per range.
func TestAboveGateLongIDFallbackCountsOneStatement(t *testing.T) {
	t.Parallel()

	longID := strings.Repeat("G", 2000)
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			holders:       []string{"holder-a"},
			masses:        map[string]int64{longID: fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{longID: fanout.HolderKeyRangeMassGate + 1},
		},
		rangeHolders: map[fanout.HolderKeyRange][]string{{}: {"holder-a"}},
		fallback:     true,
	}
	writer := &changeWriter{result: scwriter.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{longID}}}
	result, err := fanOutHandler(port, writer, nil).Handle(context.Background(), fanOutIntent(1, nil))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if len(port.findCalls) != 0 {
		t.Fatalf("shipped statements = %v, want none: the fallback runs inside the key-range read", port.findCalls)
	}
	if !reflect.DeepEqual(port.reopened, []string{"holder-a"}) {
		t.Fatalf("reopened = %v, want the fallback read's union [holder-a]", port.reopened)
	}
	if got := result.SubSignals["fanout_key_ranged_ids"]; got != 1 {
		t.Fatalf("fanout_key_ranged_ids = %v, want 1", got)
	}
	if got := result.SubSignals["fanout_holder_key_range_statements"]; got != 1 {
		t.Fatalf("fanout_holder_key_range_statements = %v, want 1 (the fallback statement), not 16 pre-added ranges", got)
	}
	if got := result.SubSignals["fanout_holder_statements"]; got != 1 {
		t.Fatalf("fanout_holder_statements = %v, want 1 (the fallback statement)", got)
	}
}
