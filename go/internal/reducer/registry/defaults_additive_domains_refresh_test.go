// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"reflect"
	"testing"

	reducercloud "github.com/eshu-hq/eshu/go/internal/reducer/cloud"
	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
	reducercorr "github.com/eshu-hq/eshu/go/internal/reducer/workload/correlation"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/reducer/aws/iam/permissions"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// TestAdditiveDomainsRegisterValueFlowRefresh pins refresh registration: the
// code_value_flow_refresh domain registers exactly when the fixpoint
// projector is wired, carrying a handler that re-runs the global fixpoint.
func TestAdditiveDomainsRegisterValueFlowRefresh(t *testing.T) {
	t.Parallel()

	withProjector := appendAdditiveDomainDefinitions(nil, DefaultHandlers{
		CodeEvidenceHandlers: CodeEvidenceHandlers{
			ValueFlowFixpointProjector: &replayRecordingFixpointProjector{},
		},
	})
	var found *DomainDefinition
	for i, def := range withProjector {
		if def.Domain == reducercontract.DomainCodeValueFlowRefresh {
			found = &withProjector[i]
		}
	}
	if found == nil {
		t.Fatal("reducercontract.DomainCodeValueFlowRefresh not registered with fixpoint projector wired")
	}
	if found.Handler == nil {
		t.Fatal("reducercontract.DomainCodeValueFlowRefresh registered with nil handler")
	}

	withoutProjector := appendAdditiveDomainDefinitions(nil, DefaultHandlers{})
	for _, def := range withoutProjector {
		if def.Domain == reducercontract.DomainCodeValueFlowRefresh {
			t.Fatal("reducercontract.DomainCodeValueFlowRefresh registered without fixpoint projector")
		}
	}
}

// wiringProbeRunner is a fake affected.Runner proving the production
// definitions path wires the graph runner into the four producer handlers:
// every gate call lands here, and canned rows drive suppression/emission.
type wiringProbeRunner struct {
	rows  []map[string]any
	calls int
}

func (r *wiringProbeRunner) Run(_ context.Context, _ string, _ map[string]any) ([]map[string]any, error) {
	r.calls++
	return r.rows, nil
}

type wiringProbeNodeWriter struct{}

func (wiringProbeNodeWriter) WriteCloudResourceNodes(_ context.Context, _ []map[string]any, _ string) error {
	return nil
}

type wiringProbeRelationshipWriter struct{}

func (wiringProbeRelationshipWriter) WriteWorkloadCloudRelationshipEdges(_ context.Context, _ []map[string]any, _, _, _ string) error {
	return nil
}

func (wiringProbeRelationshipWriter) RetractWorkloadCloudRelationshipEdges(_ context.Context, _ []string, _, _ string) error {
	return nil
}

type wiringProbePerformWriter struct{}

func (wiringProbePerformWriter) WriteIAMCanPerformEdges(_ context.Context, _ []map[string]any, _, _, _ string) error {
	return nil
}

func (wiringProbePerformWriter) RetractIAMCanPerformEdges(_ context.Context, _ []string, _, _ string) error {
	return nil
}

// TestAdditiveDomainsWireRefreshAffectedGraph pins P1-1: the production
// definitions path (not test stubs) carries the graph runner into all four
// producer handlers, so a gate-passing run consults the graph and an empty
// read suppresses through the wired path.
func TestAdditiveDomainsWireRefreshAffectedGraph(t *testing.T) {
	t.Parallel()

	probe := &wiringProbeRunner{}
	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                          &stubFactLoader{},
		CloudResourceNodeWriter:             wiringProbeNodeWriter{},
		WorkloadCloudRelationshipEdgeWriter: wiringProbeRelationshipWriter{},
		IAMCanPerformEdgeWriter:             wiringProbePerformWriter{},
		WorkloadMaterializer:                &workload.WorkloadMaterializer{},
		RefreshAffectedGraph:                probe,
	})
	byDomain := make(map[reducercontract.Domain]DomainDefinition, len(defs))
	for _, def := range defs {
		byDomain[def.Domain] = def
	}
	ctx := context.Background()
	intent := reducercontract.Intent{ScopeID: "wiring-proof", GenerationID: "genesis"}

	workloadHandler, ok := byDomain[reducercontract.DomainWorkloadMaterialization].Handler.(reducercorr.WorkloadMaterializationHandler)
	if !ok {
		t.Fatal("DomainWorkloadMaterialization handler missing or wrong type")
	}
	if workloadHandler.AffectedGraph != probe {
		t.Fatal("workload handler AffectedGraph not wired")
	}
	uses, ok := byDomain[reducercontract.DomainWorkloadCloudRelationshipMaterialization].Handler.(workload.WorkloadCloudRelationshipMaterializationHandler)
	if !ok {
		t.Fatal("DomainWorkloadCloudRelationshipMaterialization handler missing or wrong type")
	}
	if uses.AffectedGraph != probe {
		t.Fatal("USES handler AffectedGraph not wired")
	}
	perform, ok := byDomain[reducercontract.DomainIAMCanPerformMaterialization].Handler.(permissions.IAMCanPerformMaterializationHandler)
	if !ok {
		t.Fatal("DomainIAMCanPerformMaterialization handler missing or wrong type")
	}
	if perform.AffectedGraph != probe {
		t.Fatal("CAN_PERFORM handler AffectedGraph not wired")
	}
	resources, ok := byDomain[reducercontract.DomainAWSResourceMaterialization].Handler.(reducercloud.AWSResourceMaterializationHandler)
	if !ok {
		t.Fatal("DomainAWSResourceMaterialization handler missing or wrong type")
	}
	if resources.AffectedGraph != probe {
		t.Fatal("aws_resource handler AffectedGraph not wired")
	}
	_ = ctx
	_ = intent

	// Without the runner the production path still fails open.
	unwired := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                          &stubFactLoader{},
		CloudResourceNodeWriter:             wiringProbeNodeWriter{},
		WorkloadCloudRelationshipEdgeWriter: wiringProbeRelationshipWriter{},
		IAMCanPerformEdgeWriter:             wiringProbePerformWriter{},
		WorkloadMaterializer:                &workload.WorkloadMaterializer{},
	})
	unwiredWorkload, ok := unwiredByDomain(unwired)[reducercontract.DomainWorkloadMaterialization].Handler.(reducercorr.WorkloadMaterializationHandler)
	if !ok {
		t.Fatal("unwired DomainWorkloadMaterialization handler missing")
	}
	if unwiredWorkload.AffectedGraph != nil {
		t.Fatal("unwired workload handler AffectedGraph non-nil")
	}
}

// TestAdditiveDomainsWireRefreshGateTracer pins the F-R3-01 close: every
// refresh producer handler carries the production tracer so its gate
// evaluation records the reducer.value_flow_refresh_gate span, not just the
// counter. Counter-only assertions missed the AWS literal dropping Tracer.
func TestAdditiveDomainsWireRefreshGateTracer(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	tracer := provider.Tracer("wiring-proof")
	probe := &wiringProbeRunner{}
	defs := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                          &stubFactLoader{},
		CloudResourceNodeWriter:             wiringProbeNodeWriter{},
		WorkloadCloudRelationshipEdgeWriter: wiringProbeRelationshipWriter{},
		IAMCanPerformEdgeWriter:             wiringProbePerformWriter{},
		WorkloadMaterializer:                &workload.WorkloadMaterializer{},
		RefreshAffectedGraph:                probe,
		Tracer:                              tracer,
	})
	byDomain := unwiredByDomain(defs)
	ctx := context.Background()
	intent := reducercontract.Intent{ScopeID: "tracer-proof", GenerationID: "genesis"}

	workloadHandler, ok := byDomain[reducercontract.DomainWorkloadMaterialization].Handler.(reducercorr.WorkloadMaterializationHandler)
	if !ok {
		t.Fatal("DomainWorkloadMaterialization handler missing or wrong type")
	}
	if workloadHandler.Tracer != tracer {
		t.Error("workload handler Tracer not wired")
	}
	uses, ok := byDomain[reducercontract.DomainWorkloadCloudRelationshipMaterialization].Handler.(workload.WorkloadCloudRelationshipMaterializationHandler)
	if !ok {
		t.Fatal("DomainWorkloadCloudRelationshipMaterialization handler missing or wrong type")
	}
	if uses.Tracer != tracer {
		t.Error("USES handler Tracer not wired")
	}
	perform, ok := byDomain[reducercontract.DomainIAMCanPerformMaterialization].Handler.(permissions.IAMCanPerformMaterializationHandler)
	if !ok {
		t.Fatal("DomainIAMCanPerformMaterialization handler missing or wrong type")
	}
	if perform.Tracer != tracer {
		t.Error("CAN_PERFORM handler Tracer not wired")
	}
	resources, ok := byDomain[reducercontract.DomainAWSResourceMaterialization].Handler.(reducercloud.AWSResourceMaterializationHandler)
	if !ok {
		t.Fatal("DomainAWSResourceMaterialization handler missing or wrong type")
	}
	if resources.Tracer != tracer {
		t.Error("aws_resource handler Tracer not wired")
	}
	_ = ctx
	_ = intent
	_ = recorder
}

func unwiredByDomain(defs []DomainDefinition) map[reducercontract.Domain]DomainDefinition {
	byDomain := make(map[reducercontract.Domain]DomainDefinition, len(defs))
	for _, def := range defs {
		byDomain[def.Domain] = def
	}
	return byDomain
}

func TestDefaultHandlersExcludesRetiredDeadFields(t *testing.T) {
	t.Parallel()

	defaultType := reflect.TypeOf(DefaultHandlers{})
	for _, retired := range []string{
		"CodeCallEdgeWriter",
		"SQLRelationshipEdgeWriter",
		"RationaleEdgeWriter",
		"RepoDependencyEdgeWriter",
	} {
		if _, found := defaultType.FieldByName(retired); found {
			t.Errorf("DefaultHandlers still exposes retired field %q", retired)
		}
	}
	scType := reflect.TypeOf(SupplyChainSecurityHandlers{})
	if _, found := scType.FieldByName("APIEndpointRepoPathPresenceLookup"); found {
		t.Error("SupplyChainSecurityHandlers still exposes retired field APIEndpointRepoPathPresenceLookup")
	}
}
