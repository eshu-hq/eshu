// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workload

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/aws/endpoint/join"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// kindFilteringFactLoader serves only the requested fact kinds, like the
// Postgres fact store, so a handler that forgets a kind sees no facts of it.
type kindFilteringFactLoader struct {
	envelopes []facts.Envelope
	kinds     []string
}

func (l *kindFilteringFactLoader) ListFacts(context.Context, string, string) ([]facts.Envelope, error) {
	return l.envelopes, nil
}

func (l *kindFilteringFactLoader) ListFactsByKind(_ context.Context, _, _ string, kinds []string) ([]facts.Envelope, error) {
	l.kinds = kinds
	var out []facts.Envelope
	for _, env := range l.envelopes {
		if slices.Contains(kinds, env.FactKind) {
			out = append(out, env)
		}
	}
	return out, nil
}

func gcpWorkloadResource(id string, labels map[string]any) facts.Envelope {
	return facts.Envelope{
		FactID: id, FactKind: cloud.GCPCloudResourceFactKind, SchemaVersion: "1.0.0", ObservedAt: time.Now(),
		Payload: map[string]any{
			"full_resource_name": "//run.googleapis.com/projects/p1/locations/us-central1/services/checkout",
			"asset_type":         "run.googleapis.com/Service",
			"project_id":         "p1",
			"location":           "us-central1",
			"labels":             labels,
		},
	}
}

func TestWorkloadCloudRelationshipMaterializationProjectsGCPLabelAnchors(t *testing.T) {
	t.Parallel()
	loader := &kindFilteringFactLoader{envelopes: []facts.Envelope{
		gcpWorkloadResource("g1", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
	}}
	writer := &recordingWorkloadCloudRelationshipWriter{}
	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader:           loader,
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	intent := reducercontract.Intent{
		IntentID: "intent-gcp", ScopeID: "gcp:p1", GenerationID: "gen-1",
		Domain:     reducercontract.DomainWorkloadCloudRelationshipMaterialization,
		EntityKeys: []string{"gcp_resource_materialization:gcp:p1"},
	}
	result, err := handler.Handle(context.Background(), intent)
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if !slices.Contains(loader.kinds, cloud.GCPCloudResourceFactKind) {
		t.Fatalf("loaded kinds = %v, want gcp_cloud_resource", loader.kinds)
	}
	if result.CanonicalWrites != 1 || len(writer.writtenRows) != 1 {
		t.Fatalf("writes = %d rows = %v, want one GCP USES row", result.CanonicalWrites, writer.writtenRows)
	}
	row := writer.writtenRows[0]
	wantUID := join.CloudResourceUID("p1", "us-central1", "run.googleapis.com/Service",
		"//run.googleapis.com/projects/p1/locations/us-central1/services/checkout")
	if row["cloud_resource_uid"] != wantUID || row["relationship_basis"] != "gcp_resource_label_anchor" || row["environment"] != "prod" {
		t.Fatalf("row = %v", row)
	}
}

func TestWorkloadCloudRelationshipMaterializationSkipsAmbiguousGCPAnchors(t *testing.T) {
	t.Parallel()
	loader := &kindFilteringFactLoader{envelopes: []facts.Envelope{
		gcpWorkloadResource("g1", map[string]any{"eshu-workload": "checkout", "eshu-environment": "prod"}),
		gcpWorkloadResource("g2", map[string]any{"eshu-workload": "payments", "eshu-environment": "prod"}),
	}}
	writer := &recordingWorkloadCloudRelationshipWriter{}
	handler := WorkloadCloudRelationshipMaterializationHandler{
		FactLoader:           loader,
		EdgeWriter:           writer,
		ReadinessLookup:      readyLookup(true, true),
		PriorGenerationCheck: func(context.Context, string, string) (bool, error) { return true, nil },
	}
	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID: "intent-gcp", ScopeID: "gcp:p1", GenerationID: "gen-1",
		Domain: reducercontract.DomainWorkloadCloudRelationshipMaterialization, EntityKeys: []string{"gcp_resource_materialization:gcp:p1"},
	})
	if err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if result.CanonicalWrites != 0 || len(writer.writtenRows) != 0 {
		t.Fatalf("writes = %d rows = %v, want none for two workloads on one resource", result.CanonicalWrites, writer.writtenRows)
	}
}
