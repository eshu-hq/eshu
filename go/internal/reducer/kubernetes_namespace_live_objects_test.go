// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/factdecode"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/objects"
)

type kindRecordingFactLoader struct {
	envelopes []facts.Envelope
	kinds     []string
}

func (l *kindRecordingFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func (l *kindRecordingFactLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kinds = append([]string(nil), kinds...)
	return l.envelopes, nil
}

type recordingObjectsProjector struct {
	requests []objects.Request
	result   objects.Result
	err      error
}

func (p *recordingObjectsProjector) Project(_ context.Context, req objects.Request) (objects.Result, error) {
	p.requests = append(p.requests, req)
	return p.result, p.err
}

func namespaceIntentForTest() reducercontract.Intent {
	return reducercontract.Intent{
		IntentID: "intent-1", ScopeID: "scope-1", GenerationID: "gen-1",
		Domain: DomainKubernetesNamespaceMaterialization, EnqueuedAt: time.Now(), AvailableAt: time.Now(),
	}
}

func liveObjectsIntent(complete bool) map[string]any {
	payload := map[string]any{"cluster_id": "prod-eks"}
	if complete {
		payload["reconcile_complete"] = true
	}
	return payload
}

func TestKubernetesNamespaceMaterializationProjectsLiveObjectsWhenWired(t *testing.T) {
	envs := []facts.Envelope{
		kubernetesNamespaceEnvelope(sampleNamespacePayload("ns-1", "payments", map[string]string{"environment": "prod"})),
		kubernetesNamespaceEnvelope(sampleNamespacePayload("ns-2", "scratch", nil)),
	}
	loader := &kindRecordingFactLoader{envelopes: envs}
	projector := &recordingObjectsProjector{result: objects.Result{Quarantined: []factdecode.QuarantinedFact{
		{FactID: "svc-bad", FactKind: cloud.KubernetesServiceFactKind, Field: "object_id", Classification: "input_invalid"},
	}}}
	projector.result.PruneStatus = "applied"
	handler := KubernetesNamespaceMaterializationHandler{
		FactLoader: loader, NodeWriter: &recordingKubernetesNamespaceNodeWriter{}, ObjectsProjector: projector,
	}
	intent := namespaceIntentForTest()
	intent.Payload = liveObjectsIntent(true)

	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !slices.Equal(loader.kinds, objects.FactKinds()) {
		t.Fatalf("loaded kinds = %v, want objects.FactKinds()", loader.kinds)
	}
	if len(projector.requests) != 1 {
		t.Fatalf("projector calls = %d", len(projector.requests))
	}
	req := projector.requests[0]
	if req.ClusterID != "prod-eks" || !req.ReconcileComplete || len(req.Envelopes) != 2 {
		t.Fatalf("request = %+v", req)
	}
	if req.NamespaceEnvironments["payments"] != "prod" || len(req.NamespaceEnvironments) != 1 {
		t.Fatalf("namespace environments = %v", req.NamespaceEnvironments)
	}
	if result.SubSignals["input_invalid_facts"] != 1 || !strings.Contains(result.EvidenceSummary, "live_objects=applied") {
		t.Fatalf("result = %+v", result)
	}
}

func TestKubernetesNamespaceMaterializationLiveObjectsQuarantineNotDoubleRecorded(t *testing.T) {
	bad := kubernetesNamespaceEnvelope(map[string]any{"cluster_id": "prod-eks", "namespace": "x"})
	bad.FactID = "ns-bad"
	projector := &recordingObjectsProjector{result: objects.Result{Quarantined: []factdecode.QuarantinedFact{
		{FactID: "ns-bad", FactKind: cloud.KubernetesNamespaceFactKind, Field: "object_id", Classification: "input_invalid"},
	}}}
	handler := KubernetesNamespaceMaterializationHandler{
		FactLoader: &kindRecordingFactLoader{envelopes: []facts.Envelope{bad}}, NodeWriter: &recordingKubernetesNamespaceNodeWriter{}, ObjectsProjector: projector,
	}
	intent := namespaceIntentForTest()
	intent.Payload = liveObjectsIntent(false)
	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if result.SubSignals["input_invalid_facts"] != 1 {
		t.Fatalf("input_invalid = %v, want the namespace fact counted once", result.SubSignals["input_invalid_facts"])
	}
}

func TestKubernetesNamespaceMaterializationLiveObjectsErrorFailsIntent(t *testing.T) {
	sentinel := errors.New("store down")
	handler := KubernetesNamespaceMaterializationHandler{
		FactLoader: &kindRecordingFactLoader{}, NodeWriter: &recordingKubernetesNamespaceNodeWriter{},
		ObjectsProjector: &recordingObjectsProjector{err: sentinel},
	}
	intent := namespaceIntentForTest()
	intent.Payload = liveObjectsIntent(true)
	if _, err := handler.Handle(context.Background(), intent); !errors.Is(err, sentinel) {
		t.Fatalf("err = %v, want wrapped projector error", err)
	}
}

func TestKubernetesNamespaceMaterializationWithoutProjectorLoadsNamespaceOnly(t *testing.T) {
	loader := &kindRecordingFactLoader{}
	handler := KubernetesNamespaceMaterializationHandler{FactLoader: loader, NodeWriter: &recordingKubernetesNamespaceNodeWriter{}}
	if _, err := handler.Handle(context.Background(), namespaceIntentForTest()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !slices.Equal(loader.kinds, []string{cloud.KubernetesNamespaceFactKind}) {
		t.Fatalf("loaded kinds = %v", loader.kinds)
	}
}

func TestImplementedDefaultDomainDefinitionsWiresLiveObjectsProjector(t *testing.T) {
	projector := &recordingObjectsProjector{}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader: &stubFactLoader{},
		KubernetesHandlers: KubernetesHandlers{
			KubernetesNamespaceNodeWriter:  &recordingKubernetesNamespaceNodeWriter{},
			KubernetesLiveObjectsProjector: projector,
		},
	})
	for _, def := range definitions {
		if def.Domain != DomainKubernetesNamespaceMaterialization {
			continue
		}
		handler, ok := def.Handler.(KubernetesNamespaceMaterializationHandler)
		if !ok || handler.ObjectsProjector != projector {
			t.Fatalf("namespace handler = %T %+v, want ObjectsProjector wired", def.Handler, def.Handler)
		}
		return
	}
	t.Fatal("kubernetes_namespace_materialization not registered")
}
