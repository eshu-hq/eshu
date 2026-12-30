// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/contract/clock"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/decode"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

type fakeLoader struct{ envelopes []facts.Envelope }

func (f fakeLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return f.envelopes, nil
}

func (f fakeLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	allowed := map[string]struct{}{}
	for _, kind := range kinds {
		allowed[kind] = struct{}{}
	}
	var out []facts.Envelope
	for _, env := range f.envelopes {
		if _, ok := allowed[env.FactKind]; ok {
			out = append(out, env)
		}
	}
	return out, nil
}

// recordingWriter records each call in order.
type recordingWriter struct {
	calls     []string
	nodeRows  map[string]int
	edgeRows  int
	sources   map[string][]string
	failEdges error
}

func (w *recordingWriter) WriteKubernetesTopologyNodes(_ context.Context, label string, rows []map[string]any, _, _, source string) error {
	w.calls = append(w.calls, "nodes:"+label)
	if w.nodeRows == nil {
		w.nodeRows = map[string]int{}
	}
	w.nodeRows[label] += len(rows)
	if source != EvidenceSource {
		return errors.New("wrong evidence source")
	}
	return nil
}

func (w *recordingWriter) WriteKubernetesTopologyEdges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	w.calls = append(w.calls, "edges")
	w.edgeRows += len(rows)
	return w.failEdges
}

func (w *recordingWriter) RetractStaleKubernetesTopologyEdges(_ context.Context, _, clusterID, _, _ string) error {
	w.calls = append(w.calls, "retract-edges:"+clusterID)
	return nil
}

func (w *recordingWriter) RetractStaleKubernetesTopologyEdgesBySources(_ context.Context, _ string, sources map[string][]string, _, _ string) error {
	w.calls = append(w.calls, "retract-edges-by-source")
	w.sources = sources
	return nil
}

func (w *recordingWriter) RetractStaleKubernetesTopologyNodes(_ context.Context, clusterID, _, _ string) error {
	w.calls = append(w.calls, "retract-nodes:"+clusterID)
	return nil
}

func topologyIntent(payload map[string]any) reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "i-1", ScopeID: "scope-1", GenerationID: "gen-2",
		Domain:     reducercontract.DomainKubernetesTopologyMaterialization,
		EntityKeys: []string{"kubernetes_workload_materialization:scope-1"},
		Payload:    payload,
	}
}

func clusterFacts(t *testing.T) []facts.Envelope {
	return []facts.Envelope{
		pod(t, "pod", "api-1", nil),
		kindFact(t, cloud.KubernetesServiceFactKind, "svc", "api", nil),
		rel(t, "r1", "selector_match", "svc", "pod"),
	}
}

func TestHandlerCompleteSnapshotWritesThenRetractsClusterWide(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	h := Handler{FactLoader: fakeLoader{clusterFacts(t)}, Writer: w}
	result, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"}))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	want := []string{"nodes:KubernetesService", "edges", "retract-edges:c1", "retract-nodes:c1"}
	if strings.Join(w.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", w.calls, want)
	}
	if result.CanonicalWrites != 2 || result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("result = %+v", result)
	}
}

func TestHandlerPartialSnapshotRetractsOnlyObservedSourcesAndKeepsNodes(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	h := Handler{FactLoader: fakeLoader{clusterFacts(t)}, Writer: w}
	if _, err := h.Handle(t.Context(), topologyIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	want := []string{"nodes:KubernetesService", "edges", "retract-edges-by-source"}
	if strings.Join(w.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v, want %v", w.calls, want)
	}
	if len(w.sources[workloadLabel]) != 1 || len(w.sources[serviceLabel]) != 1 {
		t.Fatalf("by-source retract sources = %v", w.sources)
	}
}

func TestHandlerQuarantinedFactSuppressesClusterWideRetract(t *testing.T) {
	t.Parallel()
	envs := append(clusterFacts(t), envelope(t, cloud.KubernetesServiceFactKind, "f-bad", map[string]any{"name": "x"}))
	w := &recordingWriter{}
	h := Handler{FactLoader: fakeLoader{envs}, Writer: w}
	if _, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"})); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	for _, call := range w.calls {
		if strings.HasPrefix(call, "retract-nodes") || call == "retract-edges:c1" {
			t.Fatalf("calls = %v: a quarantined fact must block the cluster-wide retract", w.calls)
		}
	}
}

func TestHandlerRejectsClusterMismatchBeforeWriting(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	h := Handler{FactLoader: fakeLoader{clusterFacts(t)}, Writer: w}
	_, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "other"}))
	if err == nil {
		t.Fatal("Handle() error = nil, want cluster mismatch")
	}
	if len(w.calls) != 0 {
		t.Fatalf("calls = %v, want nothing written", w.calls)
	}
}

func TestHandlerEdgeWriteFailureSkipsRetract(t *testing.T) {
	t.Parallel()
	boom := errors.New("graph down")
	w := &recordingWriter{failEdges: boom}
	h := Handler{FactLoader: fakeLoader{clusterFacts(t)}, Writer: w}
	_, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"}))
	if !errors.Is(err, boom) {
		t.Fatalf("Handle() error = %v, want wrapped %v", err, boom)
	}
	if last := w.calls[len(w.calls)-1]; last != "edges" {
		t.Fatalf("calls = %v, want no retract after a failed write", w.calls)
	}
}

func TestHandlerWaitsForWorkloadNodes(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	var asked readiness.PhaseKey
	h := Handler{
		FactLoader: fakeLoader{clusterFacts(t)}, Writer: w,
		ReadinessLookup: func(key readiness.PhaseKey, _ readiness.Phase) (bool, bool) {
			asked = key
			return false, false
		},
	}
	_, err := h.Handle(t.Context(), topologyIntent(nil))
	var classified interface{ FailureClass() string }
	if !errors.As(err, &classified) || classified.FailureClass() != NodesNotReadyFailureClass {
		t.Fatalf("Handle() error = %v, want %s", err, NodesNotReadyFailureClass)
	}
	if len(w.calls) != 0 {
		t.Fatalf("calls = %v, want nothing written before workload nodes commit", w.calls)
	}
	if asked.Keyspace != readiness.KeyspaceKubernetesWorkloadUID {
		t.Fatalf("readiness keyspace = %q, want %q", asked.Keyspace, readiness.KeyspaceKubernetesWorkloadUID)
	}

	h.ReadinessLookup = func(readiness.PhaseKey, readiness.Phase) (bool, bool) { return true, true }
	if _, err := h.Handle(t.Context(), topologyIntent(nil)); err != nil {
		t.Fatalf("Handle() after readiness error = %v", err)
	}
}

func TestHandlerRejectsForeignDomain(t *testing.T) {
	t.Parallel()
	intent := topologyIntent(nil)
	intent.Domain = reducercontract.DomainKubernetesWorkloadMaterialization
	if _, err := (Handler{FactLoader: fakeLoader{}, Writer: &recordingWriter{}}).Handle(t.Context(), intent); err == nil {
		t.Fatal("Handle() error = nil, want domain rejection")
	}
}

func TestHandlerUsesInjectedClock(t *testing.T) {
	t.Parallel()
	calls := 0
	base := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	clk := clock.NowFunc(func() time.Time {
		calls++
		return base.Add(time.Duration(calls) * time.Second)
	})
	h := Handler{FactLoader: fakeLoader{clusterFacts(t)}, Writer: &recordingWriter{}, Clock: clk}
	if _, err := h.Handle(t.Context(), topologyIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if calls != 2 {
		t.Fatalf("injected clock calls = %d, want 2 (start and completion)", calls)
	}
}

type failingAbsentRetractWriter struct {
	absentRetractingWriter
	failLabel string
	failErr   error
}

func (w *failingAbsentRetractWriter) RetractAbsentKubernetesTopologyNodesInLabel(
	ctx context.Context,
	clusterID, label string,
	keepUIDs []string,
	evidenceSource string,
) error {
	if label == w.failLabel {
		return w.failErr
	}
	return w.absentRetractingWriter.RetractAbsentKubernetesTopologyNodesInLabel(ctx, clusterID, label, keepUIDs, evidenceSource)
}

func TestHandlerAbsentRetractFailClosedDefaultAndErrorPath(t *testing.T) {
	t.Parallel()

	t.Run("unrecognized quarantined fact kind blocks all 9 labels fail-closed", func(t *testing.T) {
		t.Parallel()
		w := &absentRetractingWriter{}
		h := Handler{Writer: w}
		snap := Snapshot{
			Quarantined: []decode.QuarantinedFact{{FactID: "f-unknown", FactKind: "kubernetes_live.unknown_future_kind"}},
		}
		report, err := h.retractAbsentNodes(t.Context(), "hub-qa", snap)
		if err != nil {
			t.Fatalf("retractAbsentNodes() error = %v", err)
		}
		if len(w.absentKeep) != 0 {
			t.Fatalf("unrecognized quarantined kind must make zero absent-node calls, got %v", w.absentKeep)
		}
		if len(report.blockedLabels) != len(nodeLabels) {
			t.Fatalf("blockedLabels = %v (%d), want all %d labels blocked", report.blockedLabels, len(report.blockedLabels), len(nodeLabels))
		}
	})

	t.Run("absent node retract error propagates wrapped with label name", func(t *testing.T) {
		t.Parallel()
		cause := errors.New("neo4j transient write error")
		w := &failingAbsentRetractWriter{failLabel: gitOpsApplicationLabel, failErr: cause}
		concrete := argoAppInCluster(t, "hub-qa", "app-live", "argocd", "platform-ui",
			argoApplicationsGVR, "https://github.com/acme/gitops-config.git", nil)
		h := Handler{FactLoader: fakeLoader{[]facts.Envelope{concrete}}, Writer: w}
		_, err := h.Handle(t.Context(), topologyIntent(map[string]any{"reconcile_complete": true, "cluster_id": "hub-qa"}))
		if !errors.Is(err, cause) || !strings.Contains(err.Error(), gitOpsApplicationLabel) {
			t.Fatalf("Handle() error = %v, want wrapped cause %v with label %s", err, cause, gitOpsApplicationLabel)
		}
	})
}
