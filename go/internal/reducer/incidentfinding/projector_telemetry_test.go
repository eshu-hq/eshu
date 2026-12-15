// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incidentfinding

import (
	"context"
	"errors"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

// TestProjectorStaleFenceShortCircuitsAndRecordsTelemetry verifies that when
// all incidents fail ClaimIncidentFinding due to a stale generation fence,
// zero candidates are read, WriteIncidentFinding is skipped, zero false match
// outcomes are emitted, fence_rejected is recorded, and span attributes are
// stamped.
func TestProjectorStaleFenceShortCircuitsAndRecordsTelemetry(t *testing.T) {
	t.Parallel()
	inst, reader := newTestInstruments(t)
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	ctx, span := tp.Tracer("test").Start(context.Background(), "reconcile")

	p, _, findings, writer := newTestProjector()
	p.Instruments = inst
	inc := testIncident()
	writer.setNodeFence(inc.IncidentUID, inc.ScopeID, "gen-2") // newer than inc's gen-1

	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); err != nil {
		t.Fatal(err)
	}
	span.End()

	if findings.calls != 0 || writer.writeCalls != 0 {
		t.Fatalf("stale claim did not short-circuit: findings.calls=%d writeCalls=%d", findings.calls, writer.writeCalls)
	}
	counts := readBridgeCounters(t, reader)
	if counts[telemetry.SupplyChainGraphOutcomeFenceRejected] != 1 {
		t.Fatalf("counters = %v, want fence_rejected=1", counts)
	}
	for _, forbidden := range []string{
		telemetry.GraphBridgeOutcomeExact,
		telemetry.GraphBridgeOutcomeDerived,
		telemetry.SupplyChainGraphOutcomeAmbiguousSkipped,
		telemetry.GraphBridgeOutcomeUnlinked,
	} {
		if counts[forbidden] != 0 {
			t.Fatalf("stale claim emitted false outcome %s=%d", forbidden, counts[forbidden])
		}
	}
	spans := exporter.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("spans = %d, want 1", len(spans))
	}
	wantAttrs := map[string]int64{
		"incident_security_finding.exact":             0,
		"incident_security_finding.derived":           0,
		"incident_security_finding.ambiguous_skipped": 0,
		"incident_security_finding.unlinked":          0,
		"incident_security_finding.fence_rejected":    1,
	}
	assertSpanInt64Attrs(t, spans[0].Attributes, wantAttrs)
}

// TestProjectorTelemetryMetricsAndSpanAttributes verifies exact, derived,
// ambiguous_skipped, unlinked, and partial fence_rejected metrics + span attrs.
func TestProjectorTelemetryMetricsAndSpanAttributes(t *testing.T) {
	t.Parallel()
	inst, reader := newTestInstruments(t)
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	ctx, span := tp.Tracer("test").Start(context.Background(), "reconcile")

	p, _, findings, writer := newTestProjector()
	p.Instruments = inst

	fExact := testFinding()
	fDerived := testFinding()
	fDerived.FindingUID = "cloud-security-finding:drv1"
	fDerived.FindingARN = "arn:aws:guardduty:us-east-1:222233334444:detector/d2/finding/drv1"
	fDerived.FindingID = "11111111111111111111111111111111"
	fDerived.AccountID = "222233334444"
	fAmb1 := fDerived
	fAmb1.FindingUID = "cloud-security-finding:amb1"
	fAmb1.AccountID = "333344445555"
	fAmb1.FindingARN = ""
	fAmb1.FindingID = ""
	fAmb2 := fAmb1
	fAmb2.FindingUID = "cloud-security-finding:amb2"
	findings.add(fExact)
	findings.add(fDerived)
	findings.add(fAmb1)
	findings.add(fAmb2)

	incExact := testIncident()
	incDerived := testIncident()
	incDerived.IncidentUID = "incident:pagerduty:P2"
	incDerived.AlertKey = "Trojan:EC2/DNSDataExfiltration 222233334444"
	incDerived.Title = ""
	incAmb := testIncident()
	incAmb.IncidentUID = "incident:pagerduty:P3"
	incAmb.AlertKey = "Trojan:EC2/DNSDataExfiltration 333344445555"
	incAmb.Title = ""
	incUnlinked := testIncident()
	incUnlinked.IncidentUID = "incident:pagerduty:P4"
	incUnlinked.AlertKey = "checkout-5xx"
	incUnlinked.Title = "checkout"
	incStale := testIncident()
	incStale.IncidentUID = "incident:pagerduty:P5"

	for _, inc := range []IncidentEvidence{incExact, incDerived, incAmb, incUnlinked} {
		writer.setNodeFence(inc.IncidentUID, inc.ScopeID, inc.GenerationID)
	}
	writer.setNodeFence(incStale.IncidentUID, incStale.ScopeID, "gen-99") // stale

	if err := p.ReconcileIncidents(ctx, incExact.ScopeID, incExact.GenerationID, []IncidentEvidence{
		incExact, incDerived, incAmb, incUnlinked, incStale,
	}); err != nil {
		t.Fatal(err)
	}
	span.End()

	counts := readBridgeCounters(t, reader)
	if counts[telemetry.GraphBridgeOutcomeExact] != 2 ||
		counts[telemetry.GraphBridgeOutcomeDerived] != 1 ||
		counts[telemetry.SupplyChainGraphOutcomeAmbiguousSkipped] != 1 ||
		counts[telemetry.GraphBridgeOutcomeUnlinked] != 1 ||
		counts[telemetry.SupplyChainGraphOutcomeFenceRejected] != 1 {
		t.Fatalf("unexpected counters = %v", counts)
	}
	assertSpanInt64Attrs(t, exporter.GetSpans()[0].Attributes, map[string]int64{
		"incident_security_finding.exact":             counts[telemetry.GraphBridgeOutcomeExact],
		"incident_security_finding.derived":           1,
		"incident_security_finding.ambiguous_skipped": 1,
		"incident_security_finding.unlinked":          1,
		"incident_security_finding.fence_rejected":    1,
	})
}

// TestProjectorErrorAndReleasePaths kills every error-handling, guard, and
// cleanup branch in Projector.
func TestProjectorErrorAndReleasePaths(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	boom := errors.New("boom")
	inc := testIncident()

	// ReconcileFindings guards: nil Keys, empty findings, lookup error.
	if err := (&Projector{}).ReconcileFindings(ctx, []FindingCandidate{testFinding()}); err != nil {
		t.Fatalf("nil Keys ReconcileFindings err = %v, want nil", err)
	}
	if err := (&Projector{Keys: newFakeKeys()}).ReconcileFindings(ctx, nil); err != nil {
		t.Fatalf("empty findings ReconcileFindings err = %v, want nil", err)
	}
	badKeys := newFakeKeys()
	badKeys.lookupErr = boom
	if err := (&Projector{Keys: badKeys}).ReconcileFindings(ctx, []FindingCandidate{testFinding()}); !errors.Is(err, boom) {
		t.Fatalf("lookup err = %v, want %v", err, boom)
	}

	// ReconcileIncidents ReplaceIncidentKeys error.
	badKeys2 := newFakeKeys()
	badKeys2.replaceErr = boom
	if err := (&Projector{Keys: badKeys2}).ReconcileIncidents(ctx, "s", "g", []IncidentEvidence{inc}); !errors.Is(err, boom) {
		t.Fatalf("replace err = %v, want %v", err, boom)
	}

	// Missing writer or findings index.
	if err := (&Projector{}).ReconcileIncidents(ctx, "s", "g", []IncidentEvidence{inc}); err == nil {
		t.Fatal("missing Writer/Findings must error")
	}

	// Claim error -> calls ReleaseIncidentFinding + records failed metric.
	inst, reader := newTestInstruments(t)
	p, _, _, writer := newTestProjector()
	p.Instruments = inst
	writer.claimErr = boom
	writer.releaseErr = errors.New("release failed too")
	if err := p.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); !errors.Is(err, boom) {
		t.Fatalf("claim err = %v, want %v", err, boom)
	}
	if writer.releaseCalls != 1 {
		t.Fatalf("releaseCalls = %d, want 1", writer.releaseCalls)
	}
	if counts := readBridgeCounters(t, reader); counts[telemetry.SupplyChainGraphOutcomeFailed] != 1 {
		t.Fatalf("claim err counters = %v, want failed=1", counts)
	}

	// CandidatesForIncident error -> calls ReleaseIncidentFinding.
	p2, _, findings2, writer2 := newTestProjector()
	findings2.err = boom
	if err := p2.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); !errors.Is(err, boom) {
		t.Fatalf("candidates err = %v, want %v", err, boom)
	}
	if writer2.releaseCalls != 1 {
		t.Fatalf("candidates err releaseCalls = %d, want 1", writer2.releaseCalls)
	}

	// WriteIncidentFinding error -> calls ReleaseIncidentFinding + records failed.
	inst3, reader3 := newTestInstruments(t)
	p3, _, findings3, writer3 := newTestProjector()
	p3.Instruments = inst3
	findings3.add(testFinding())
	writer3.writeErr = boom
	if err := p3.ReconcileIncidents(ctx, inc.ScopeID, inc.GenerationID, []IncidentEvidence{inc}); !errors.Is(err, boom) {
		t.Fatalf("write err = %v, want %v", err, boom)
	}
	if writer3.releaseCalls != 1 {
		t.Fatalf("write err releaseCalls = %d, want 1", writer3.releaseCalls)
	}
	if counts := readBridgeCounters(t, reader3); counts[telemetry.SupplyChainGraphOutcomeFailed] != 1 {
		t.Fatalf("write err counters = %v, want failed=1", counts)
	}
}

func assertSpanInt64Attrs(t *testing.T, attrs []attribute.KeyValue, want map[string]int64) {
	t.Helper()
	got := map[string]int64{}
	for _, kv := range attrs {
		got[string(kv.Key)] = kv.Value.AsInt64()
	}
	for k, w := range want {
		v, ok := got[k]
		if !ok || v != w {
			t.Fatalf("span attr %q = %d (present=%v), want %d (all=%v)", k, v, ok, w, got)
		}
	}
}
