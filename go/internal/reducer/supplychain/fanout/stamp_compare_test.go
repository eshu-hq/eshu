// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"

	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/fanout"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// The #11757 stamp-compare contract, from the handler side. One decision
// feeds the replay-flag clear and the stamp consume: a pass that proved
// itself disjoint from the stamped set compares the stamp without its fencing
// token in both; every other pass compares it exactly in both. The stub's
// consume honours the mode (stubStampSeen), so a token-only restamp of the
// stored stamp shows which compare ran.

// compareStamp is the stamp a pass saw at claim: one stamped CVE and the
// origin's fencing token as the claim decodes it.
func compareStamp() map[string]any {
	return map[string]any{
		"scope_id": "scope:src", "generation_id": "gen-src", "intent_id": "intent-src",
		"cves": []any{"CVE-2026-9001"}, fanout.FanOutStampFencingTokenKey: float64(6),
	}
}

// runStampComparePass runs one stamped pass whose stored stamp a same-origin
// arrival restamped with a newer token after the claim, and returns the port.
func runStampComparePass(t *testing.T, result writer.SupplyChainImpactWriteResult, extra map[string]any) *stubFanOut {
	t.Helper()
	seen := compareStamp()
	payload := map[string]any{evidence.PayloadKeyFanOutOrigin: seen}
	for key, value := range extra {
		payload[key] = value
	}
	intent := fanOutIntent(1, payload)
	stored := compareStamp()
	stored[fanout.FanOutStampFencingTokenKey] = float64(27)
	port := &stubFanOut{payload: map[string]any{evidence.PayloadKeyFanOutOrigin: stored}, clearResult: true}
	for key, value := range extra {
		port.payload[key] = value
	}
	handler := fanOutHandler(port, &changeWriter{result: result}, nil)
	if _, err := handler.Handle(context.Background(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	return port
}

// lastConsume returns the pass's last fan-out state write.
func lastConsume(t *testing.T, port *stubFanOut) fanout.FanOutState {
	t.Helper()
	if len(port.stateCalls) == 0 {
		t.Fatal("no fan-out state write: the pass never consumed its stamp")
	}
	state := port.stateCalls[len(port.stateCalls)-1]
	if !state.ConsumeOrigin {
		t.Fatalf("state = %+v, want a stamp consume", state)
	}
	return state
}

// TestScopedPassComparesTheStampExactly: a scoped pass clears by
// construction, so the token is the only witness of a same-origin change
// that landed while it ran. Both fences must compare exactly, and the
// restamped stamp survives the consume for the rerun.
func TestScopedPassComparesTheStampExactly(t *testing.T) {
	t.Parallel()

	port := runStampComparePass(t, writer.SupplyChainImpactWriteResult{
		ScopedCVEIDs: []string{"CVE-2026-9001"}, DerivedCVEIDs: []string{"CVE-2026-9001"}, EvidenceComplete: true,
	}, nil)
	if len(port.clearIgnoreTokens) != 1 || port.clearIgnoreTokens[0] {
		t.Fatalf("clear modes = %v, want one exact clear", port.clearIgnoreTokens)
	}
	if state := lastConsume(t, port); state.ExpectedOriginIgnoresToken {
		t.Fatalf("consume = %+v, want the exact compare the clear used", state)
	}
	if _, ok := port.payload[evidence.PayloadKeyFanOutOrigin]; !ok {
		t.Fatal("the token-only restamp was consumed: a scoped pass must keep it for the rerun")
	}
}

// TestDisjointPassIgnoresTheTokenInBothFences: a pass that derived none of
// the stamped CVEs may ignore the token. Both fences take that mode, so the
// token-only restamp is consumed and the long holder does not rerun.
func TestDisjointPassIgnoresTheTokenInBothFences(t *testing.T) {
	t.Parallel()

	port := runStampComparePass(t, writer.SupplyChainImpactWriteResult{
		DerivedCVEIDs: []string{"CVE-2026-9002"}, EvidenceComplete: true,
	}, nil)
	if len(port.clearIgnoreTokens) != 1 || !port.clearIgnoreTokens[0] {
		t.Fatalf("clear modes = %v, want one token-blind clear", port.clearIgnoreTokens)
	}
	if state := lastConsume(t, port); !state.ExpectedOriginIgnoresToken {
		t.Fatalf("consume = %+v, want the token-blind compare the clear used", state)
	}
	if stamp, ok := port.payload[evidence.PayloadKeyFanOutOrigin]; ok {
		t.Fatalf("stamp after the consume = %v, want the token-only restamp consumed", stamp)
	}
}

// TestOverlappingPassConsumesExactly: an overlap attempts no clear, and its
// consume stays exact, so the restamped stamp survives.
func TestOverlappingPassConsumesExactly(t *testing.T) {
	t.Parallel()

	port := runStampComparePass(t, writer.SupplyChainImpactWriteResult{
		DerivedCVEIDs: []string{"CVE-2026-9001", "CVE-2026-9002"}, EvidenceComplete: true,
	}, nil)
	if len(port.clearIgnoreTokens) != 0 {
		t.Fatalf("clear modes = %v, want no clear for an overlapping pass", port.clearIgnoreTokens)
	}
	if state := lastConsume(t, port); state.ExpectedOriginIgnoresToken {
		t.Fatalf("consume = %+v, want exact", state)
	}
	if _, ok := port.payload[evidence.PayloadKeyFanOutOrigin]; !ok {
		t.Fatal("the restamped stamp was consumed by an overlapping pass")
	}
}

// TestContinuationDebtConsumesExactly: a disjoint pass that still carries a
// continuation list attempts no clear, so its consume stays exact.
func TestContinuationDebtConsumesExactly(t *testing.T) {
	t.Parallel()

	port := runStampComparePass(t, writer.SupplyChainImpactWriteResult{
		DerivedCVEIDs: []string{"CVE-2026-9002"}, EvidenceComplete: true,
	}, map[string]any{finding.PayloadKeyFanOutRemaining: []any{"holder-a"}})
	if len(port.clearIgnoreTokens) != 0 {
		t.Fatalf("clear modes = %v, want no clear while continuation debt rides", port.clearIgnoreTokens)
	}
	if state := lastConsume(t, port); state.ExpectedOriginIgnoresToken {
		t.Fatalf("consume = %+v, want exact under continuation debt", state)
	}
}

// TestDecideReplayClearFailsClosed pins the decision table: no stamp set, the
// sentinel, a partial load, and an overlap attempt nothing and compare
// exactly; a scoped pass clears exactly; only a disjoint pass ignores the
// token.
func TestDecideReplayClearFailsClosed(t *testing.T) {
	t.Parallel()

	seen := compareStamp()
	complete := writer.SupplyChainImpactWriteResult{DerivedCVEIDs: []string{"CVE-2026-9002"}, EvidenceComplete: true}
	cases := []struct {
		name      string
		write     writer.SupplyChainImpactWriteResult
		stampCVEs []string
		seen      map[string]any
		want      fanout.ReplayClear
	}{
		{"no seen stamp", complete, []string{"CVE-2026-9001"}, nil, fanout.ReplayClear{}},
		{"no stamp set", complete, nil, seen, fanout.ReplayClear{}},
		{"sentinel", complete, []string{evidence.FanOutStampSentinel}, seen, fanout.ReplayClear{}},
		{"partial load", writer.SupplyChainImpactWriteResult{DerivedCVEIDs: []string{"CVE-2026-9002"}}, []string{"CVE-2026-9001"}, seen, fanout.ReplayClear{}},
		{"overlap", writer.SupplyChainImpactWriteResult{DerivedCVEIDs: []string{"CVE-2026-9001"}, EvidenceComplete: true}, []string{"CVE-2026-9001"}, seen, fanout.ReplayClear{}},
		{"suppression overlap", writer.SupplyChainImpactWriteResult{SuppressionCVEIDs: []string{"CVE-2026-9001"}, EvidenceComplete: true}, []string{"CVE-2026-9001"}, seen, fanout.ReplayClear{}},
		{"scoped", writer.SupplyChainImpactWriteResult{ScopedCVEIDs: []string{"CVE-2026-9001"}, EvidenceComplete: true}, []string{"CVE-2026-9001"}, seen, fanout.ReplayClear{Attempt: true}},
		{"disjoint", complete, []string{"CVE-2026-9001"}, seen, fanout.ReplayClear{Attempt: true, IgnoreToken: true}},
	}
	for _, tc := range cases {
		if got := fanout.DecideReplayClear(tc.write, tc.stampCVEs, tc.seen); got != tc.want {
			t.Errorf("%s: decideReplayClear = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestFanOutSpanRecordsTheStampCompare: the fan-out span names the compare
// both fences used, so an operator can tell a disjoint long holder's
// token-blind consume from a scoped pass's exact one.
func TestFanOutSpanRecordsTheStampCompare(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		result writer.SupplyChainImpactWriteResult
		want   string
	}{
		{"disjoint", writer.SupplyChainImpactWriteResult{
			DerivedCVEIDs: []string{"CVE-2026-9002"}, SuppressionCVEIDs: []string{"CVE-2026-9003"}, EvidenceComplete: true,
		}, "ignore_token"},
		{"scoped", writer.SupplyChainImpactWriteResult{
			ScopedCVEIDs: []string{"CVE-2026-9001"}, SuppressionCVEIDs: []string{"CVE-2026-9003"}, EvidenceComplete: true,
		}, "exact"},
	} {
		spans := tracetest.NewSpanRecorder()
		port := &stubFanOut{holders: []string{"holder-a"}, payload: map[string]any{evidence.PayloadKeyFanOutOrigin: compareStamp()}, clearResult: true}
		handler := fanOutHandler(port, &changeWriter{result: tc.result}, nil)
		handler.Tracer = sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)).Tracer("test")
		if _, err := handler.Handle(context.Background(), fanOutIntent(1, map[string]any{evidence.PayloadKeyFanOutOrigin: compareStamp()})); err != nil {
			t.Fatalf("%s: Handle() error = %v", tc.name, err)
		}
		got := ""
		for _, span := range spans.Ended() {
			if span.Name() != telemetry.SpanSupplyChainImpactFanOut {
				continue
			}
			for _, kv := range span.Attributes() {
				if kv.Key == "stamp_compare" {
					got = kv.Value.AsString()
				}
			}
		}
		if got != tc.want {
			t.Errorf("%s: fan-out span stamp_compare = %q, want %q", tc.name, got, tc.want)
		}
	}
}
