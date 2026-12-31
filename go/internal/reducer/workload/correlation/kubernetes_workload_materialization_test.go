// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package correlation

import (
	"context"
	"errors"
	"testing"
	"time"

	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/intents/readiness"
)

// recordingKubernetesWorkloadNodeWriter captures the rows handed to the node
// writer so tests can assert on the exact materialization request.
type recordedWorkloadRetract struct {
	clusterID         string
	scopeID           string
	generationID      string
	maxSourceOrderKey string
	evidenceSource    string
}

type recordingKubernetesWorkloadNodeWriter struct {
	calls          int
	rows           []map[string]any
	evidenceSource string
	err            error
	retractCalls   []recordedWorkloadRetract
	retractErr     error
	events         []string
}

func (w *recordingKubernetesWorkloadNodeWriter) WriteKubernetesWorkloadNodes(
	_ context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	w.calls++
	w.events = append(w.events, "write")
	w.rows = append(w.rows, rows...)
	w.evidenceSource = evidenceSource
	return w.err
}

func (w *recordingKubernetesWorkloadNodeWriter) RetractStaleKubernetesWorkloadNodes(
	_ context.Context,
	clusterID string,
	scopeID string,
	generationID string,
	maxSourceOrderKey string,
	evidenceSource string,
) error {
	w.events = append(w.events, "retract")
	w.retractCalls = append(w.retractCalls, recordedWorkloadRetract{
		clusterID:         clusterID,
		scopeID:           scopeID,
		generationID:      generationID,
		maxSourceOrderKey: maxSourceOrderKey,
		evidenceSource:    evidenceSource,
	})
	return w.retractErr
}

func kubernetesPodTemplateEnvelope(payload map[string]any) facts.Envelope {
	return facts.Envelope{
		FactKind: cloud.KubernetesPodTemplateFactKind,
		FactID:   "fact-" + payloadcore.AnyToString(payload["object_id"]),
		Payload:  payload,
	}
}

func samplePodTemplatePayload(objectID, name string) map[string]any {
	return map[string]any{
		"object_id":              objectID,
		"cluster_id":             "prod-eks",
		"namespace":              "payments",
		"name":                   name,
		"uid":                    "11111111-2222-3333-4444-555555555555",
		"group_version_resource": "apps/v1/deployments",
		"service_account":        "checkout-sa",
		"image_refs":             []any{"registry.example.com/checkout@sha256:abc"},
		"selector":               map[string]string{"app": "checkout"},
		"correlation_anchors":    []any{objectID, "registry.example.com/checkout@sha256:abc"},
	}
}

func TestKubernetesWorkloadMaterializationRejectsMismatchedDomain(t *testing.T) {
	t.Parallel()

	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader: &stubFactLoader{},
		NodeWriter: &recordingKubernetesWorkloadNodeWriter{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainSQLRelationshipMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error for mismatched domain")
	}
}

func TestKubernetesWorkloadMaterializationRequiresFactLoader(t *testing.T) {
	t.Parallel()

	handler := KubernetesWorkloadMaterializationHandler{
		NodeWriter: &recordingKubernetesWorkloadNodeWriter{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error when fact loader is nil")
	}
}

func TestKubernetesWorkloadMaterializationRequiresNodeWriter(t *testing.T) {
	t.Parallel()

	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader: &stubFactLoader{},
	}

	_, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err == nil {
		t.Fatal("expected error when node writer is nil")
	}
}

func TestExtractKubernetesWorkloadNodeRowsEmptyInputReturnsNil(t *testing.T) {
	t.Parallel()

	rows, quarantined, err := ExtractKubernetesWorkloadNodeRows(nil)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if rows != nil {
		t.Fatalf("rows = %v, want nil", rows)
	}
	if quarantined != nil {
		t.Fatalf("quarantined = %v, want nil", quarantined)
	}
}

func TestExtractKubernetesWorkloadNodeRowsBuildsObjectIDIdentity(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
	}

	rows, _, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1", len(rows))
	}
	if got := payloadcore.AnyToString(rows[0]["uid"]); got != "object-a" {
		t.Fatalf("uid = %q, want object-a (the collector-emitted object_id)", got)
	}
	if got := payloadcore.AnyToString(rows[0]["workload_uid"]); got != "11111111-2222-3333-4444-555555555555" {
		t.Fatalf("workload_uid = %q, want the raw k8s metadata.uid as a property only", got)
	}
	if got := payloadcore.AnyToString(rows[0]["cluster_id"]); got != "prod-eks" {
		t.Fatalf("cluster_id = %q", got)
	}
	if got := payloadcore.AnyToString(rows[0]["namespace"]); got != "payments" {
		t.Fatalf("namespace = %q", got)
	}
	images, ok := rows[0]["image_refs"].([]string)
	if !ok {
		t.Fatalf("image_refs type = %T, want []string", rows[0]["image_refs"])
	}
	if len(images) != 1 || images[0] != "registry.example.com/checkout@sha256:abc" {
		t.Fatalf("image_refs = %v", images)
	}
	selector, ok := rows[0]["selector"].([]string)
	if !ok {
		t.Fatalf("selector type = %T, want []string", rows[0]["selector"])
	}
	if len(selector) != 1 || selector[0] != "app=checkout" {
		t.Fatalf("selector = %v, want [app=checkout]", selector)
	}
}

func TestExtractKubernetesWorkloadNodeRowsSkipsNonPodTemplateFacts(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		{FactKind: cloud.KubernetesRelationshipFactKind, Payload: map[string]any{"from_object_id": "ignored"}},
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
	}

	rows, _, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (relationship facts must be skipped)", len(rows))
	}
}

func TestExtractKubernetesWorkloadNodeRowsRequiresObjectID(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		// Missing object_id: quarantined as an input_invalid dead-letter, not a
		// materializable node.
		kubernetesPodTemplateEnvelope(map[string]any{
			"cluster_id": "prod-eks",
			"namespace":  "payments",
			"name":       "checkout",
		}),
	}

	rows, quarantined, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 0 {
		t.Fatalf("len(rows) = %d, want 0 for missing object_id", len(rows))
	}
	if len(quarantined) != 1 {
		t.Fatalf("len(quarantined) = %d, want 1 for missing object_id", len(quarantined))
	}
	if quarantined[0].Field != "object_id" {
		t.Fatalf("quarantined[0].Field = %q, want %q", quarantined[0].Field, "object_id")
	}
}

func TestExtractKubernetesWorkloadNodeRowsDeduplicatesByObjectID(t *testing.T) {
	t.Parallel()

	payload := samplePodTemplatePayload("object-a", "checkout")
	envelopes := []facts.Envelope{
		kubernetesPodTemplateEnvelope(payload),
		kubernetesPodTemplateEnvelope(payload),
	}

	rows, _, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (duplicate facts must converge on one node)", len(rows))
	}
}

func TestExtractKubernetesWorkloadNodeRowsSkipsTombstone(t *testing.T) {
	t.Parallel()

	tombstone := kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-gone", "deleted"))
	tombstone.IsTombstone = true
	envelopes := []facts.Envelope{
		tombstone,
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
	}

	rows, _, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 1 {
		t.Fatalf("len(rows) = %d, want 1 (a tombstoned workload no longer runs and must not materialize)", len(rows))
	}
	if got := payloadcore.AnyToString(rows[0]["uid"]); got != "object-a" {
		t.Fatalf("uid = %q, want object-a", got)
	}
}

func TestExtractKubernetesWorkloadNodeRowsSortedByUID(t *testing.T) {
	t.Parallel()

	envelopes := []facts.Envelope{
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-c", "c")),
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "a")),
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-b", "b")),
	}

	rows, _, err := ExtractKubernetesWorkloadNodeRows(envelopes)
	if err != nil {
		t.Fatalf("ExtractKubernetesWorkloadNodeRows() error = %v, want nil", err)
	}
	if len(rows) != 3 {
		t.Fatalf("len(rows) = %d, want 3", len(rows))
	}
	want := []string{"object-a", "object-b", "object-c"}
	for i, uid := range want {
		if got := payloadcore.AnyToString(rows[i]["uid"]); got != uid {
			t.Fatalf("rows[%d].uid = %q, want %q (deterministic byte-stable order)", i, got, uid)
		}
	}
}

func TestKubernetesWorkloadMaterializationHandleWritesNodes(t *testing.T) {
	t.Parallel()

	writer := &recordingKubernetesWorkloadNodeWriter{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-b", "ledger")),
	}}

	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader: loader,
		NodeWriter: writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.calls != 1 {
		t.Fatalf("writer.calls = %d, want 1", writer.calls)
	}
	if len(writer.rows) != 2 {
		t.Fatalf("len(writer.rows) = %d, want 2", len(writer.rows))
	}
	if result.CanonicalWrites != 2 {
		t.Fatalf("CanonicalWrites = %d, want 2", result.CanonicalWrites)
	}
	if writer.evidenceSource != kubernetesWorkloadEvidenceSource {
		t.Fatalf("evidenceSource = %q, want %q", writer.evidenceSource, kubernetesWorkloadEvidenceSource)
	}
}

func TestKubernetesWorkloadMaterializationHandleNoFactsIsNoOp(t *testing.T) {
	t.Parallel()

	writer := &recordingKubernetesWorkloadNodeWriter{}
	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader: &stubFactLoader{},
		NodeWriter: writer,
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	})
	if err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("status = %q, want succeeded", result.Status)
	}
	if writer.calls != 0 {
		t.Fatalf("writer.calls = %d, want 0 (no facts must not write)", writer.calls)
	}
}

func TestKubernetesWorkloadMaterializationHandlePublishesCanonicalNodesCommittedPhase(t *testing.T) {
	t.Parallel()

	publisher := &recordingGraphProjectionPhasePublisher{}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
	}}
	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader:     loader,
		NodeWriter:     &recordingKubernetesWorkloadNodeWriter{},
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	if len(publisher.calls) != 1 {
		t.Fatalf("publisher.calls = %d, want 1 (the edge slice gates on this readiness phase)", len(publisher.calls))
	}
	rows := publisher.calls[0]
	if len(rows) != 1 {
		t.Fatalf("published rows = %d, want 1", len(rows))
	}
	if got, want := rows[0].Key.Keyspace, readiness.KeyspaceKubernetesWorkloadUID; got != want {
		t.Fatalf("keyspace = %q, want %q", got, want)
	}
	if got, want := rows[0].Phase, readiness.PhaseCanonicalNodesCommitted; got != want {
		t.Fatalf("phase = %q, want %q", got, want)
	}
	if got, want := rows[0].Key.ScopeID, "scope-1"; got != want {
		t.Fatalf("scope = %q, want %q", got, want)
	}
	if got, want := rows[0].Key.GenerationID, "gen-1"; got != want {
		t.Fatalf("generation = %q, want %q", got, want)
	}
}

func TestKubernetesWorkloadMaterializationHandlePublishesPhaseOnEmptyGeneration(t *testing.T) {
	t.Parallel()

	// A generation that observed zero materializable workloads must still publish
	// the canonical-nodes-committed phase, otherwise the later edge slice never
	// observes that the node stage completed and blocks forever on the gate.
	publisher := &recordingGraphProjectionPhasePublisher{}
	writer := &recordingKubernetesWorkloadNodeWriter{}
	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader:     &stubFactLoader{},
		NodeWriter:     writer,
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err != nil {
		t.Fatalf("Handle returned error: %v", err)
	}

	if writer.calls != 0 {
		t.Fatalf("writer.calls = %d, want 0 (no facts must not write)", writer.calls)
	}
	if len(publisher.calls) != 1 {
		t.Fatalf("publisher.calls = %d, want 1 (empty generation must still unblock the edge slice)", len(publisher.calls))
	}
	if got, want := publisher.calls[0][0].Phase, readiness.PhaseCanonicalNodesCommitted; got != want {
		t.Fatalf("phase = %q, want %q", got, want)
	}
	if got, want := publisher.calls[0][0].Key.Keyspace, readiness.KeyspaceKubernetesWorkloadUID; got != want {
		t.Fatalf("keyspace = %q, want %q", got, want)
	}
}

func TestKubernetesWorkloadMaterializationHandleDoesNotPublishPhaseOnWriteFailure(t *testing.T) {
	t.Parallel()

	// Publishing the readiness gate after a failed node write would let the edge
	// slice resolve edges against nodes that never committed. The phase must only
	// be published once the canonical node write succeeds.
	publisher := &recordingGraphProjectionPhasePublisher{}
	writer := &recordingKubernetesWorkloadNodeWriter{err: errors.New("graph backend unavailable")}
	loader := &stubFactLoader{envelopes: []facts.Envelope{
		kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
	}}
	handler := KubernetesWorkloadMaterializationHandler{
		FactLoader:     loader,
		NodeWriter:     writer,
		PhasePublisher: publisher,
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-1",
		ScopeID:      "scope-1",
		GenerationID: "gen-1",
		Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
		EnqueuedAt:   time.Now(),
		AvailableAt:  time.Now(),
	}); err == nil {
		t.Fatal("expected error when node write fails")
	}

	if len(publisher.calls) != 0 {
		t.Fatalf("publisher.calls = %d, want 0 (no readiness gate after a failed write)", len(publisher.calls))
	}
}

func TestKubernetesWorkloadMaterializationReconcilesCompleteSnapshotsAndFencesReplays(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

	t.Run("complete_snapshot_stamps_scope_and_generation_and_retracts_after_write", func(t *testing.T) {
		t.Parallel()
		env := kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))
		env.ObservedAt = t2
		writer := &recordingKubernetesWorkloadNodeWriter{}
		publisher := &recordingGraphProjectionPhasePublisher{}
		loader := &kindFilteringFactLoader{envelopes: []facts.Envelope{env}}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader:     loader,
			NodeWriter:     writer,
			PhasePublisher: publisher,
		}
		res, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-complete",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks", "reconcile_complete": true},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		})
		if err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(loader.loadedKinds) != 1 || loader.loadedKinds[0] != cloud.KubernetesPodTemplateFactKind {
			t.Fatalf("complete snapshot loadedKinds = %v, want [%s]", loader.loadedKinds, cloud.KubernetesPodTemplateFactKind)
		}
		if len(writer.rows) != 1 {
			t.Fatalf("rows = %d, want 1", len(writer.rows))
		}
		if writer.rows[0]["scope_id"] != "k8s://prod-eks" || writer.rows[0]["generation_id"] != "gen-2" {
			t.Fatalf("stamped scope/gen = (%v, %v), want (k8s://prod-eks, gen-2)", writer.rows[0]["scope_id"], writer.rows[0]["generation_id"])
		}
		if len(writer.events) != 2 || writer.events[0] != "write" || writer.events[1] != "retract" {
			t.Fatalf("events = %v, want [write retract]", writer.events)
		}
		retract := writer.retractCalls[0]
		if retract.clusterID != "prod-eks" || retract.scopeID != "k8s://prod-eks" || retract.generationID != "gen-2" || retract.evidenceSource != kubernetesWorkloadEvidenceSource {
			t.Fatalf("retract call = %+v", retract)
		}
		// Order-key fence at t1 must be strictly less than a newer t2 node's source_order_key.
		olderFence := workloadRetractOrderKeyFence([]facts.Envelope{{FactKind: cloud.KubernetesPodTemplateFactKind, ObservedAt: t1}}, t1)
		newerRowKey, _ := writer.rows[0][payloadcore.SourceOrderKeyField].(string)
		if olderFence >= newerRowKey {
			t.Fatalf("olderFence %q is not < newerRowKey %q: stale replay would not be fenced", olderFence, newerRowKey)
		}
		if newerRowKey > retract.maxSourceOrderKey {
			t.Fatalf("newerRowKey %q is not <= current fence %q", newerRowKey, retract.maxSourceOrderKey)
		}
		if res.CanonicalWrites != 1 || len(publisher.calls) != 1 {
			t.Fatalf("writes=%d publisher=%d, want 1 and 1", res.CanonicalWrites, len(publisher.calls))
		}
	})

	t.Run("partial_snapshot_without_warnings_never_retracts", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))}},
			NodeWriter: writer,
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-partial",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks"},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 0 {
			t.Fatalf("retractCalls = %d, want 0 for partial snapshot", len(writer.retractCalls))
		}
	})

	t.Run("empty_complete_snapshot_retracts_with_enqueued_fence_and_publishes_phase", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		publisher := &recordingGraphProjectionPhasePublisher{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader:     &stubFactLoader{},
			NodeWriter:     writer,
			PhasePublisher: publisher,
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-empty-complete",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-empty",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks", "reconcile_complete": true},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if writer.calls != 0 || len(writer.retractCalls) != 1 || len(publisher.calls) != 1 {
			t.Fatalf("calls=%d retracts=%d phase=%d, want 0/1/1", writer.calls, len(writer.retractCalls), len(publisher.calls))
		}
		wantFence := t2.UTC().Format(payloadcore.SourceOrderKeyTimestampLayout) + "}"
		if got := writer.retractCalls[0].maxSourceOrderKey; got != wantFence {
			t.Fatalf("empty snapshot fence = %q, want %q", got, wantFence)
		}
	})

	t.Run("complete_snapshot_with_quarantined_fact_suppresses_retract", func(t *testing.T) {
		t.Parallel()
		bad := facts.Envelope{
			FactKind: cloud.KubernetesPodTemplateFactKind,
			FactID:   "fact-bad",
			Payload:  map[string]any{"cluster_id": "prod-eks"}, // missing required object_id
		}
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{
				kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout")),
				bad,
			}},
			NodeWriter: writer,
		}
		if _, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-quarantined",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks", "reconcile_complete": true},
			EnqueuedAt:   t2,
			AvailableAt:  t2,
		}); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(writer.retractCalls) != 0 {
			t.Fatalf("retractCalls = %d, want 0 when input_invalid facts were quarantined", len(writer.retractCalls))
		}
	})

	t.Run("complete_snapshot_rejects_missing_or_mismatched_cluster_id", func(t *testing.T) {
		t.Parallel()
		writer := &recordingKubernetesWorkloadNodeWriter{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader: &stubFactLoader{envelopes: []facts.Envelope{kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))}},
			NodeWriter: writer,
		}
		for _, pl := range []map[string]any{
			{"reconcile_complete": true},
			{"cluster_id": "other-cluster", "reconcile_complete": true},
		} {
			if _, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-bad-cluster",
				ScopeID:      "k8s://prod-eks",
				GenerationID: "gen-2",
				Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
				Payload:      pl,
			}); err == nil {
				t.Fatalf("payload %v: error = nil, want fail-closed error", pl)
			}
		}
		if writer.calls != 0 || len(writer.retractCalls) != 0 {
			t.Fatalf("writes=%d retracts=%d, want 0/0 on fail-closed cluster mismatch", writer.calls, len(writer.retractCalls))
		}
	})

	t.Run("retract_error_wraps_cause_and_withholds_phase", func(t *testing.T) {
		t.Parallel()
		sentinel := errors.New("neo4j retract failed")
		writer := &recordingKubernetesWorkloadNodeWriter{retractErr: sentinel}
		publisher := &recordingGraphProjectionPhasePublisher{}
		handler := KubernetesWorkloadMaterializationHandler{
			FactLoader:     &stubFactLoader{envelopes: []facts.Envelope{kubernetesPodTemplateEnvelope(samplePodTemplatePayload("object-a", "checkout"))}},
			NodeWriter:     writer,
			PhasePublisher: publisher,
		}
		_, err := handler.Handle(context.Background(), reducercontract.Intent{
			IntentID:     "intent-retract-err",
			ScopeID:      "k8s://prod-eks",
			GenerationID: "gen-2",
			Domain:       reducercontract.DomainKubernetesWorkloadMaterialization,
			Payload:      map[string]any{"cluster_id": "prod-eks", "reconcile_complete": true},
			EnqueuedAt:   t2,
		})
		if !errors.Is(err, sentinel) {
			t.Fatalf("err = %v, want errors.Is(_, sentinel)", err)
		}
		if len(publisher.calls) != 0 {
			t.Fatalf("publisher.calls = %d, want 0 after failed retract", len(publisher.calls))
		}
	})

	t.Run("order_key_fence_ignores_tombstones_and_non_pod_template_facts", func(t *testing.T) {
		t.Parallel()
		t3 := t2.Add(time.Hour)
		got := workloadRetractOrderKeyFence([]facts.Envelope{
			{FactKind: cloud.KubernetesPodTemplateFactKind, ObservedAt: t1},
			{FactKind: cloud.KubernetesPodTemplateFactKind, IsTombstone: true, ObservedAt: t3},
			{FactKind: cloud.KubernetesNamespaceFactKind, ObservedAt: t3},
		}, t3)
		want := t1.UTC().Format(payloadcore.SourceOrderKeyTimestampLayout) + "}"
		if got != want {
			t.Fatalf("fence = %q, want %q (tombstones and non-pod-template facts must not advance fence)", got, want)
		}
	})
}
