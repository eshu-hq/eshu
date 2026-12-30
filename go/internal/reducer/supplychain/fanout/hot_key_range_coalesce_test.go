// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestHotKeyRangeCoalescedTimeoutFallsBackToSplitRanges proves #11974:
// an above-gate hot singleton runs a single coalesced open key-range statement
// first ([]HolderKeyRange{{}}), and automatically falls back to the 16-range
// HolderKeyRanges() split ONLY when the coalesced read returns
// ErrFanOutReadTimeout, preserving exact union, sub-signals, and telemetry.
func TestHotKeyRangeCoalescedTimeoutFallsBackToSplitRanges(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	var buf bytes.Buffer

	ranges := fanout.HolderKeyRanges()
	rangeHolders := make(map[fanout.HolderKeyRange][]string, len(ranges))
	rangeDuration := make(map[fanout.HolderKeyRange]time.Duration, len(ranges))
	for i, r := range ranges {
		if i == 0 {
			rangeHolders[r] = []string{"holder-a"}
		}
		if i == len(ranges)-1 {
			rangeHolders[r] = []string{"holder-b"}
		}
		if i == 4 {
			rangeDuration[r] = 3 * time.Second
		}
	}
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1},
		},
		rangeHolders:  rangeHolders,
		rangeDuration: rangeDuration,
		rangeErr: map[fanout.HolderKeyRange]error{
			{}: finding.ErrFanOutReadTimeout,
		},
	}
	handler := fanOutHandler(port, &changeWriter{result: writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}, inst)
	handler.Tracer = provider.Tracer("fanout")
	handler.Logger = slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	result, err := handler.Handle(context.Background(), fanOutIntent(1, nil))
	if err != nil {
		t.Fatalf("Handle() error = %v, want fallback to 16-range split to succeed", err)
	}
	wantCalls := append([]fanout.HolderKeyRange{{}}, ranges...)
	if !reflect.DeepEqual(port.rangeCalls, wantCalls) {
		t.Fatalf("rangeCalls len = %d, want 1 coalesced + %d split ranges", len(port.rangeCalls), len(ranges))
	}
	if !slices.Equal(port.reopened, []string{"holder-a", "holder-b"}) {
		t.Fatalf("reopened = %v, want [holder-a holder-b]", port.reopened)
	}
	wantStmts := float64(1 + len(ranges))
	if got := result.SubSignals["fanout_key_ranged_ids"]; got != 1 {
		t.Fatalf("fanout_key_ranged_ids = %v, want 1", got)
	}
	if got := result.SubSignals["fanout_holder_key_range_statements"]; got != wantStmts {
		t.Fatalf("fanout_holder_key_range_statements = %v, want %v (1 timed-out coalesced + %d split)", got, wantStmts, len(ranges))
	}
	if got := result.SubSignals["fanout_holder_statements"]; got != wantStmts {
		t.Fatalf("fanout_holder_statements = %v, want %v", got, wantStmts)
	}
	if got := result.SubSignals["fanout_holder_statements_hot"]; got != wantStmts {
		t.Fatalf("fanout_holder_statements_hot = %v, want %v", got, wantStmts)
	}
	gotDur := fanOutReadDurationCounts(t, reader)
	wantDur := map[string]uint64{
		telemetry.FanOutReadKindMassProbe + "/ok":                     2,
		telemetry.FanOutReadKindHoldersKeyRangeRead + "/read_timeout": 1,
		telemetry.FanOutReadKindHoldersKeyRange + "/read_timeout":     1,
		telemetry.FanOutReadKindHoldersKeyRangeRead + "/ok":           1,
		telemetry.FanOutReadKindHoldersKeyRange + "/ok":               uint64(len(ranges)),
		telemetry.FanOutReadKindHolderPrefilter + "/ok":               1,
		telemetry.FanOutReadKindInFlightEarly + "/ok":                 1,
	}
	if !reflect.DeepEqual(gotDur, wantDur) {
		t.Fatalf("read-duration samples = %v, want %v", gotDur, wantDur)
	}
	events := keyRangeSpanEvents(recorder)
	if len(events) != 2 {
		t.Fatalf("span events = %v, want 2 (coalesced timeout 1/1 + fallback slow 5/16)", events)
	}
	if events[0].Range != 1 || events[0].RangeCount != 1 || events[0].Outcome != "read_timeout" {
		t.Fatalf("events[0] = %+v, want coalesced timeout range 1/1", events[0])
	}
	if events[1].Range != 5 || events[1].RangeCount != int64(len(ranges)) || events[1].Outcome != "ok" {
		t.Fatalf("events[1] = %+v, want slow split range 5/%d", events[1], len(ranges))
	}
	if logs := keyRangeWarnLogs(t, &buf); len(logs) != 2 {
		t.Fatalf("warn logs = %v, want 2", logs)
	}
}

// TestHotKeyRangeCoalescedNonTimeoutErrorDoesNotRetrySplit proves non-timeout
// errors (including typed non-counting supports-not-ready refusals) fail
// closed immediately without invoking the 16-range split.
func TestHotKeyRangeCoalescedNonTimeoutErrorDoesNotRetrySplit(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
	}{
		{"supports not ready", &finding.SupplyChainImpactSupportsNotReadyError{Reader: telemetry.SupplyChainImpactSupportsReaderFanoutHoldersKeyRange}},
		{"transient db error", errors.New("connection reset")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			port := &rangeStubFanOut{
				stubFanOut: &stubFanOut{
					masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
					routingMasses: map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1},
				},
				rangeErr: map[fanout.HolderKeyRange]error{{}: tc.err},
			}
			_, err := fanOutHandler(port, &changeWriter{result: writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}, nil).Handle(context.Background(), fanOutIntent(1, nil))
			if !errors.Is(err, tc.err) {
				t.Fatalf("Handle() error = %v, want wrapping %v", err, tc.err)
			}
			if !reflect.DeepEqual(port.rangeCalls, []fanout.HolderKeyRange{{}}) {
				t.Fatalf("rangeCalls = %v, want only the 1 coalesced attempt (no 16-range fallback on non-timeout error)", port.rangeCalls)
			}
		})
	}
}

// TestHotKeyRangeCoalescedLongIDFallbackTimeoutDoesNotRetrySplit proves that
// when a >1024B lookup id already ran as the shipped-query fallback and timed
// out, the handler does not retry it with 16 ranges (which would only re-run
// the exact same fallback statement).
func TestHotKeyRangeCoalescedLongIDFallbackTimeoutDoesNotRetrySplit(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	longID := "GHSA-" + string(make([]byte, 1200))
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			masses:        map[string]int64{longID: fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{longID: fanout.HolderKeyRangeMassGate + 1},
		},
		rangeErr: map[fanout.HolderKeyRange]error{{}: finding.ErrFanOutReadTimeout},
		fallback: true,
	}
	_, err = fanOutHandler(port, &changeWriter{result: writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{longID}}}, inst).Handle(context.Background(), fanOutIntent(1, nil))
	if !errors.Is(err, finding.ErrFanOutReadTimeout) {
		t.Fatalf("Handle() error = %v, want ErrFanOutReadTimeout", err)
	}
	gotDur := fanOutReadDurationCounts(t, reader)
	if got := gotDur[telemetry.FanOutReadKindHoldersKeyRangeRead+"/read_timeout"]; got != 1 {
		t.Fatalf("holders_key_range_read/read_timeout = %d, want 1 (must not retry fallback with 16 ranges)", got)
	}
	if got := gotDur[telemetry.FanOutReadKindHolders+"/read_timeout"]; got != 1 {
		t.Fatalf("holders/read_timeout = %d, want 1", got)
	}
}

// TestHotKeyRangeCoalescedCanceledContextDoesNotRetrySplit proves a canceled
// parent context stops after the coalesced read instead of issuing 16 doomed
// fallback statements.
func TestHotKeyRangeCoalescedCanceledContextDoesNotRetrySplit(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1},
		},
		rangeErr: map[fanout.HolderKeyRange]error{{}: finding.ErrFanOutReadTimeout},
	}
	_, err := fanOutHandler(port, &changeWriter{result: writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}, nil).Handle(ctx, fanOutIntent(1, nil))
	if !errors.Is(err, finding.ErrFanOutReadTimeout) {
		t.Fatalf("Handle() error = %v, want ErrFanOutReadTimeout", err)
	}
	if !reflect.DeepEqual(port.rangeCalls, []fanout.HolderKeyRange{{}}) {
		t.Fatalf("rangeCalls = %v, want only 1 coalesced attempt when parent ctx is canceled", port.rangeCalls)
	}
}

// TestHotKeyRangeCoalescedBothTimeoutFailsClosed proves that if both the
// coalesced open statement and the 16-range split fail with timeout, the pass
// fails closed, reopens nothing, and records read_timeout once.
func TestHotKeyRangeCoalescedBothTimeoutFailsClosed(t *testing.T) {
	t.Parallel()

	reader := sdkmetric.NewManualReader()
	inst, err := telemetry.NewInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments() error = %v", err)
	}
	ranges := fanout.HolderKeyRanges()
	port := &rangeStubFanOut{
		stubFanOut: &stubFanOut{
			masses:        map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap},
			routingMasses: map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1},
		},
		rangeErr: map[fanout.HolderKeyRange]error{
			{}:        finding.ErrFanOutReadTimeout,
			ranges[2]: finding.ErrFanOutReadTimeout,
		},
	}
	_, err = fanOutHandler(port, &changeWriter{result: writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}}}, inst).Handle(context.Background(), fanOutIntent(1, nil))
	if !errors.Is(err, finding.ErrFanOutReadTimeout) {
		t.Fatalf("Handle() error = %v, want ErrFanOutReadTimeout", err)
	}
	if len(port.reopened) != 0 {
		t.Fatalf("reopened = %v, want none on fail-closed timeout", port.reopened)
	}
	wantCalls := append([]fanout.HolderKeyRange{{}}, ranges[:3]...)
	if !reflect.DeepEqual(port.rangeCalls, wantCalls) {
		t.Fatalf("rangeCalls = %d, want 1 coalesced + 3 split attempts", len(port.rangeCalls))
	}
	if got := fanOutCount(t, reader)["read_timeout"]; got != 1 {
		t.Fatalf("read_timeout count = %d, want 1", got)
	}
}

// coalescedOutcomeFanOut combines chunkHolderFanOut's stateful reopen outcomes
// (reopened, pending_noop, stamp_widened) with HolderKeyRangeReader so we can
// prove coalesced hot reads and 16-range fallbacks preserve reopen semantics.
type coalescedOutcomeFanOut struct {
	*chunkHolderFanOut
	coalescedErr error
	rangeCalls   []fanout.HolderKeyRange
}

func (s *coalescedOutcomeFanOut) FindHolderScopesByKeyRange(_ context.Context, _ string, lookupIDs []string, ranges []fanout.HolderKeyRange) (fanout.HolderKeyRangeRead, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var read fanout.HolderKeyRangeRead
	for i, r := range ranges {
		s.rangeCalls = append(s.rangeCalls, r)
		if r == (fanout.HolderKeyRange{}) && s.coalescedErr != nil {
			read.Statements = append(read.Statements, fanout.HolderReadStatement{Kind: telemetry.FanOutReadKindHoldersKeyRange, Range: i + 1, Err: s.coalescedErr})
			return read, s.coalescedErr
		}
		read.Statements = append(read.Statements, fanout.HolderReadStatement{Kind: telemetry.FanOutReadKindHoldersKeyRange, Range: i + 1})
	}
	seen := map[string]struct{}{}
	for _, id := range lookupIDs {
		for _, h := range s.byID[id] {
			if _, ok := seen[h]; !ok {
				seen[h] = struct{}{}
				read.Scopes = append(read.Scopes, h)
			}
		}
	}
	slices.Sort(read.Scopes)
	return read, nil
}

// TestHotKeyRangeCoalescedPreservesReopenOutcomes proves reopened,
// pending_noop, and stamp_widened outcomes are identical under coalesced hot
// reads and under timeout-triggered 16-range fallback.
func TestHotKeyRangeCoalescedPreservesReopenOutcomes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		coalescedErr error
		wantCalls    int
	}{
		{"coalesced single statement", nil, 1},
		{"timeout falls back to 16 ranges", finding.ErrFanOutReadTimeout, 1 + len(fanout.HolderKeyRanges())},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := newChunkHolderFanOut(map[string][]string{
				"CVE-2026-hot": {"holder-fresh", "holder-noop", "holder-widen"},
			})
			base.masses = map[string]int64{"CVE-2026-hot": fanout.HolderMassProbeCap}
			base.routingMasses = map[string]int64{"CVE-2026-hot": fanout.HolderKeyRangeMassGate + 1}
			base.pending["holder-noop"] = true
			base.stored["holder-noop"] = []string{"CVE-2026-hot"}
			base.pending["holder-widen"] = true
			base.stored["holder-widen"] = []string{"CVE-2026-old"}

			port := &coalescedOutcomeFanOut{chunkHolderFanOut: base, coalescedErr: tc.coalescedErr}
			result := runFanOutDirect(t, port, fanOutIntent(1, port.payload),
				writer.SupplyChainImpactWriteResult{ChangedCVEIDs: []string{"CVE-2026-hot"}})
			if len(port.rangeCalls) != tc.wantCalls {
				t.Fatalf("rangeCalls = %d, want %d", len(port.rangeCalls), tc.wantCalls)
			}
			if result.Reopened != 1 || result.PendingNoop != 1 || result.StampWidened != 1 {
				t.Fatalf("outcomes reopened=%d pending_noop=%d stamp_widened=%d, want 1/1/1",
					result.Reopened, result.PendingNoop, result.StampWidened)
			}
			if got := port.outcomes["holder-fresh"]; got != fanout.FanOutReopened {
				t.Fatalf("holder-fresh outcome = %v, want reopened", got)
			}
			if got := port.outcomes["holder-noop"]; got != fanout.FanOutPendingNoop {
				t.Fatalf("holder-noop outcome = %v, want pending_noop", got)
			}
			if got := port.outcomes["holder-widen"]; got != fanout.FanOutStampWidened {
				t.Fatalf("holder-widen outcome = %v, want stamp_widened", got)
			}
			if !slices.Equal(port.stored["holder-widen"], []string{"CVE-2026-hot", "CVE-2026-old"}) {
				t.Fatalf("holder-widen stored stamp = %v, want widened union", port.stored["holder-widen"])
			}
		})
	}
}
