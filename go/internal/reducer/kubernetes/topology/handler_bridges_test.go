// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// bridgeRecorder records bridge calls into the shared call log.
type bridgeRecorder struct {
	w        *recordingWriter
	rows     []map[string]any
	sources  map[string][]string
	writeErr error
}

func (b *bridgeRecorder) WriteKubernetesTopologyBridges(_ context.Context, rows []map[string]any, _, _, _ string) error {
	b.w.calls = append(b.w.calls, "bridges")
	b.rows = rows
	return b.writeErr
}

func (b *bridgeRecorder) RetractStaleKubernetesTopologyBridges(_ context.Context, _ []map[string]any, sources map[string][]string, _, _ string) error {
	b.w.calls = append(b.w.calls, "retract-bridges")
	b.sources = sources
	return nil
}

func (b *bridgeRecorder) RetractStaleKubernetesTopologyBridgesInCluster(_ context.Context, _, clusterID, _, _ string) error {
	b.w.calls = append(b.w.calls, "retract-bridges:"+clusterID)
	return nil
}

type epochProbe struct {
	w   *recordingWriter
	err error
}

func (p epochProbe) ProbeKubernetesTopologyReopenEpoch(context.Context) (reducercontract.KubernetesTopologyReopenEpoch, error) {
	p.w.calls = append(p.w.calls, "probe-epoch")
	return reducercontract.KubernetesTopologyReopenEpoch{EpochCount: 3, EpochFingerprint: "fp"}, p.err
}

type epochRecorder struct {
	w     *recordingWriter
	epoch reducercontract.KubernetesTopologyReopenEpoch
	id    string
}

func (r *epochRecorder) RecordKubernetesTopologyReopenEpoch(_ context.Context, id string, _ time.Time, epoch reducercontract.KubernetesTopologyReopenEpoch) error {
	r.w.calls = append(r.w.calls, "record-epoch")
	r.id, r.epoch = id, epoch
	return nil
}

// orderedLookup logs each lookup into the shared call log.
type orderedLookup struct {
	fakeLookup
	w *recordingWriter
}

func (o *orderedLookup) LookupAWSResources(ctx context.Context, keys, types []string) ([]facts.Envelope, error) {
	o.w.calls = append(o.w.calls, "lookup-aws")
	return o.fakeLookup.LookupAWSResources(ctx, keys, types)
}

func bridgeClusterFacts(t *testing.T) []facts.Envelope {
	return append(clusterFacts(t), envelope(t, cloud.KubernetesNodeFactKind, "f-node", map[string]any{
		"object_id": "node", "cluster_id": "c1", "name": "node-a", "provider_id": "aws:///us-east-1a/i-1",
	}))
}

func bridgeHandler(t *testing.T, lookup *fakeLookup) (Handler, *recordingWriter, *bridgeRecorder, *epochRecorder) {
	w := &recordingWriter{}
	b := &bridgeRecorder{w: w}
	rec := &epochRecorder{w: w}
	return Handler{
		FactLoader: fakeLoader{bridgeClusterFacts(t)}, Writer: w,
		BridgeDependencies: BridgeDependencies{
			CrossScope: &orderedLookup{fakeLookup: *lookup, w: w}, BridgeWriter: b,
			ReopenEpochProber: epochProbe{w: w}, ReopenEpochRecorder: rec,
		},
	}, w, b, rec
}

func claimedIntent(payload map[string]any) reducercontract.Intent {
	intent := topologyIntent(payload)
	at := time.Unix(100, 0).UTC()
	intent.ClaimedAt = &at
	return intent
}

func TestHandlerBridgesProbeFirstWriteAfterNodesAndRetractLast(t *testing.T) {
	t.Parallel()
	h, w, b, rec := bridgeHandler(t, &fakeLookup{aws: []facts.Envelope{
		awsResource(testAccount, testRegion, awsEC2Instance, "i-1", "", "i-1"),
	}})
	result, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"}))
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	want := []string{
		"probe-epoch", "lookup-aws",
		"nodes:KubernetesNode", "nodes:KubernetesService", "edges", "bridges",
		"retract-edges:c1", "retract-nodes:c1", "retract-bridges", "retract-bridges:c1", "record-epoch",
	}
	if strings.Join(w.calls, ",") != strings.Join(want, ",") {
		t.Fatalf("calls = %v\nwant    %v", w.calls, want)
	}
	if len(b.rows) != 1 || rowString(b.rows[0], "relationship_type") != relBackedBy {
		t.Fatalf("bridge rows = %v, want the node BACKED_BY bridge", b.rows)
	}
	if got := b.sources[nodeLabel]; len(got) != 1 || got[0] != "node" {
		t.Fatalf("retract sources = %v, want the observed node", b.sources)
	}
	if rec.id != "i-1" || rec.epoch.EpochFingerprint != "fp" {
		t.Fatalf("recorded epoch = %q %+v, want the probed epoch on the intent id", rec.id, rec.epoch)
	}
	if result.CanonicalWrites != 4 {
		t.Fatalf("CanonicalWrites = %d, want 2 nodes + 1 edge + 1 bridge", result.CanonicalWrites)
	}
}

func TestHandlerPartialSnapshotSkipsTheBridgeClusterSweep(t *testing.T) {
	t.Parallel()
	h, w, _, _ := bridgeHandler(t, &fakeLookup{})
	if _, err := h.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	for _, call := range w.calls {
		if strings.HasPrefix(call, "retract-bridges:") {
			t.Fatalf("partial snapshot ran a cluster sweep: %v", w.calls)
		}
	}
	if !strings.Contains(strings.Join(w.calls, ","), "retract-bridges") {
		t.Fatalf("partial snapshot skipped the desired-set retract: %v", w.calls)
	}
}

func TestHandlerLookupOrProbeFailureWritesNothing(t *testing.T) {
	t.Parallel()
	cause := errors.New("postgres down")
	for name, mutate := range map[string]func(*Handler, *recordingWriter){
		"lookup": func(h *Handler, w *recordingWriter) {
			h.CrossScope = &orderedLookup{fakeLookup: fakeLookup{err: cause}, w: w}
		},
		"probe": func(h *Handler, w *recordingWriter) { h.ReopenEpochProber = epochProbe{w: w, err: cause} },
	} {
		h, w, _, _ := bridgeHandler(t, &fakeLookup{})
		mutate(&h, w)
		_, err := h.Handle(t.Context(), claimedIntent(map[string]any{"reconcile_complete": true, "cluster_id": "c1"}))
		if !errors.Is(err, cause) {
			t.Fatalf("%s: Handle() error = %v, want wrapped cause", name, err)
		}
		for _, call := range w.calls {
			if strings.HasPrefix(call, "nodes:") || strings.HasPrefix(call, "retract") || call == "record-epoch" {
				t.Fatalf("%s: a failed read still wrote or retracted: %v", name, w.calls)
			}
		}
	}
}

func TestHandlerWithoutCrossScopeWritesNoBridges(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	b := &bridgeRecorder{w: w}
	h := Handler{FactLoader: fakeLoader{bridgeClusterFacts(t)}, Writer: w, BridgeDependencies: BridgeDependencies{BridgeWriter: b}}
	if _, err := h.Handle(t.Context(), claimedIntent(nil)); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if strings.Contains(strings.Join(w.calls, ","), "bridges") {
		t.Fatalf("calls = %v, want no bridge work without a cross-scope lookup", w.calls)
	}
}

// TestHandlerRecordsReopenEpochEvenWithBridgesOff proves an intra-only
// handler still records the reopen epoch; without it the gated maintenance
// pass would treat every topology item as changed and reopen it every pass.
func TestHandlerRecordsReopenEpochEvenWithBridgesOff(t *testing.T) {
	t.Parallel()
	w := &recordingWriter{}
	rec := &epochRecorder{w: w}
	h := Handler{FactLoader: fakeLoader{bridgeClusterFacts(t)}, Writer: w, BridgeDependencies: BridgeDependencies{
		ReopenEpochProber: epochProbe{w: w}, ReopenEpochRecorder: rec,
	}}
	intent := claimedIntent(nil)
	if _, err := h.Handle(t.Context(), intent); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if rec.id != intent.IntentID || rec.epoch.EpochFingerprint != "fp" {
		t.Fatalf("recorded (%q, %+v), want the probed epoch for %q", rec.id, rec.epoch, intent.IntentID)
	}
	if strings.Contains(strings.Join(w.calls, ","), "bridges") {
		t.Fatalf("calls = %v, want no bridge work with bridges off", w.calls)
	}
}
