// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	k8sstore "github.com/eshu-hq/eshu/go/internal/storage/postgres/kubernetes"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type ownershipRecorder struct {
	w      *recordingWriter
	writes []k8sstore.OwnershipGenerationWrite
	result k8sstore.OwnershipWriteResult
	err    error
}

func (o *ownershipRecorder) ReplaceClusterOwnership(_ context.Context, write k8sstore.OwnershipGenerationWrite) (k8sstore.OwnershipWriteResult, error) {
	o.w.calls = append(o.w.calls, "ownership")
	o.writes = append(o.writes, write)
	return o.result, o.err
}

func ownershipFacts(t *testing.T) []facts.Envelope {
	t.Helper()
	return []facts.Envelope{
		argoApp(t, "app-1", "argocd", "payments", argoApplicationsGVR, "https://github.com/acme/payments.git"),
		trackedPod(t, "w-api", "api", map[string]any{"argocd.argoproj.io/tracking-id": "payments:apps/Deployment:payments/api"}, nil),
		envelope(t, cloud.KubernetesServiceFactKind, "f-svc", object("svc", "api", nil)),
	}
}

func ownershipHandler(t *testing.T, ow *ownershipRecorder) (Handler, *recordingWriter) {
	t.Helper()
	w := &recordingWriter{}
	ow.w = w
	b := &bridgeRecorder{w: w}
	rec := &epochRecorder{w: w}
	lookup := &fakeLookup{repos: []facts.Envelope{repoFact("repo-payments", "https://github.com/acme/payments")}}
	return Handler{
		FactLoader: fakeLoader{ownershipFacts(t)}, Writer: w,
		BridgeDependencies: BridgeDependencies{
			CrossScope: lookup, BridgeWriter: b,
			ReopenEpochProber: epochProbe{w: w}, ReopenEpochRecorder: rec,
			OwnershipWriter: ow,
		},
	}, w
}

func TestHandlerOwnershipCompleteRunsAfterBridgeRetractBeforeEpoch(t *testing.T) {
	t.Parallel()
	ow := &ownershipRecorder{result: k8sstore.OwnershipWriteResult{Written: 2}}
	h, w := ownershipHandler(t, ow)
	if _, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	joined := strings.Join(w.calls, ",")
	iRetract, iOwn, iEpoch := strings.Index(joined, "retract-bridges"), strings.Index(joined, "ownership"), strings.Index(joined, "record-epoch")
	if iOwn < 0 || iRetract >= iOwn || iOwn >= iEpoch {
		t.Fatalf("calls = %v, want ownership after retract-bridges and before record-epoch", w.calls)
	}
	if len(ow.writes) != 1 {
		t.Fatalf("ownership writes = %d, want 1", len(ow.writes))
	}
	write := ow.writes[0]
	if write.ScopeID != "scope-1" || write.GenerationID != "gen-2" || write.ClusterID != "c1" || !write.Complete {
		t.Fatalf("write identity = %+v", write)
	}
	if len(write.Rows) != 2 {
		t.Fatalf("rows = %+v, want app + workload", write.Rows)
	}
	observed := strings.Join(write.ObservedObjectIDs, ",")
	if !strings.Contains(observed, "w-api") || !strings.Contains(observed, "app-1") {
		t.Fatalf("observed = %v, want workload + app uids", write.ObservedObjectIDs)
	}
	// Idempotent replay: a second identical Handle writes the same rows again.
	if _, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("replay Handle() error = %v", err)
	}
	if len(ow.writes) != 2 || ow.writes[1].ClusterID != "c1" || len(ow.writes[1].Rows) != 2 {
		t.Fatalf("replay writes = %+v", ow.writes)
	}
}

func TestHandlerOwnershipNonCompleteDerivesClusterAndSupersededIsClean(t *testing.T) {
	t.Parallel()
	ow := &ownershipRecorder{result: k8sstore.OwnershipWriteResult{Superseded: true}}
	h, _ := ownershipHandler(t, ow)
	if _, err := h.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v (superseded must be a clean no-op)", err)
	}
	if len(ow.writes) != 1 {
		t.Fatalf("writes = %d, want 1", len(ow.writes))
	}
	write := ow.writes[0]
	if write.ClusterID != "c1" || write.Complete {
		t.Fatalf("write = %+v, want cluster c1 derived from snapshot, non-complete", write)
	}
}

func TestHandlerOwnershipNonCompletePayloadClusterWinsAndMixedClustersSkip(t *testing.T) {
	t.Parallel()
	// Payload cluster_id takes precedence on non-complete snapshots.
	owPayload := &ownershipRecorder{result: k8sstore.OwnershipWriteResult{Written: 2}}
	hPayload, _ := ownershipHandler(t, owPayload)
	if _, err := hPayload.Handle(t.Context(), claimedIntent(map[string]any{"cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle(payload cluster_id) error = %v", err)
	}
	if len(owPayload.writes) != 1 || owPayload.writes[0].ClusterID != "c1" || owPayload.writes[0].Complete {
		t.Fatalf("payload cluster writes = %+v, want 1 non-complete write for c1", owPayload.writes)
	}

	// Non-complete snapshot with two distinct clusters and no payload cluster_id
	// must skip ownership write cleanly (zero writer calls).
	mixed := append(
		ownershipFacts(t),
		argoAppInCluster(t, "c2", "app-2", "argocd", "billing", argoApplicationsGVR, "https://github.com/acme/payments.git", nil),
	)
	owMixed := &ownershipRecorder{}
	hMixed, wMixed := ownershipHandler(t, owMixed)
	hMixed.FactLoader = fakeLoader{mixed}
	if _, err := hMixed.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle(mixed clusters) error = %v", err)
	}
	if len(owMixed.writes) != 0 || strings.Contains(strings.Join(wMixed.calls, ","), "ownership") {
		t.Fatalf("mixed non-complete snapshot wrote ownership: writes=%v calls=%v", owMixed.writes, wMixed.calls)
	}

	// Non-complete snapshot with zero cluster_ids also skips cleanly.
	owEmpty := &ownershipRecorder{}
	hEmpty, wEmpty := ownershipHandler(t, owEmpty)
	hEmpty.FactLoader = fakeLoader{nil}
	if _, err := hEmpty.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle(empty non-complete) error = %v", err)
	}
	if len(owEmpty.writes) != 0 || strings.Contains(strings.Join(wEmpty.calls, ","), "ownership") {
		t.Fatalf("empty non-complete snapshot wrote ownership: writes=%v calls=%v", owEmpty.writes, wEmpty.calls)
	}

	// Blank cluster_id on an observed object must not pollute the cluster set.
	withBlank := append(
		ownershipFacts(t),
		argoAppInCluster(t, "", "app-blank", "argocd", "blank", argoApplicationsGVR, "https://github.com/acme/payments.git", nil),
	)
	owBlank := &ownershipRecorder{}
	hBlank, _ := ownershipHandler(t, owBlank)
	hBlank.FactLoader = fakeLoader{withBlank}
	if _, err := hBlank.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle(blank+c1 non-complete) error = %v", err)
	}
	if len(owBlank.writes) != 1 || owBlank.writes[0].ClusterID != "c1" {
		t.Fatalf("blank+c1 writes = %+v, want single c1 write", owBlank.writes)
	}
}

func TestHandlerOwnershipSkippedWhenBridgesOffOrWriterNil(t *testing.T) {
	t.Parallel()
	ow := &ownershipRecorder{}
	h, w := ownershipHandler(t, ow)
	h.CrossScope = nil // bridges off: writer present but never called
	if _, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle() bridges-off error = %v", err)
	}
	if len(ow.writes) != 0 || strings.Contains(strings.Join(w.calls, ","), "ownership") {
		t.Fatalf("bridges-off still wrote ownership: writes=%v calls=%v", ow.writes, w.calls)
	}

	h2, _ := ownershipHandler(t, &ownershipRecorder{})
	h2.OwnershipWriter = nil
	if _, err := h2.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle() nil-writer error = %v", err)
	}
}

func TestHandlerOwnershipErrorFailsBeforeEpochRecord(t *testing.T) {
	t.Parallel()
	boom := errors.New("postgres down")
	ow := &ownershipRecorder{err: boom}
	h, w := ownershipHandler(t, ow)
	_, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"}))
	if !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped boom", err)
	}
	if strings.Contains(strings.Join(w.calls, ","), "record-epoch") {
		t.Fatalf("calls = %v, want no epoch record after ownership failure (item must reopen)", w.calls)
	}
}

func TestHandlerOwnershipTelemetryCounter(t *testing.T) {
	t.Parallel()
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	inst, err := telemetry.NewInstruments(provider.Meter("test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ow := &ownershipRecorder{result: k8sstore.OwnershipWriteResult{Written: 2, Pruned: 1}}
	h, _ := ownershipHandler(t, ow)
	h.Instruments = inst
	if _, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_kubernetes_topology_ownership_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("metric data = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				if v, ok := dp.Attributes.Value("outcome"); ok {
					got[v.AsString()] = dp.Value
				}
			}
		}
	}
	if got["written"] != 2 || got["pruned"] != 1 {
		t.Fatalf("ownership counter = %v, want written=2 pruned=1", got)
	}
}
