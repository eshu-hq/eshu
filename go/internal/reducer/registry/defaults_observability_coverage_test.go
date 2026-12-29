// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"context"
	"testing"

	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"

	"github.com/eshu-hq/eshu/go/internal/reducer/obscoverage"
)

// recordingObservabilityCoverageCorrelationWriter is a minimal
// [ObservabilityCoverageCorrelationWriter] double for wiring tests: it only
// needs to satisfy the interface for a pointer-identity check, never called
// here. Package-local copy of the obscoverage test package's fuller recorder
// of the same name (issue #6061) -- that one is unexported and cannot cross
// the package boundary.
type recordingObservabilityCoverageCorrelationWriter struct{}

func (*recordingObservabilityCoverageCorrelationWriter) WriteObservabilityCoverageCorrelations(
	context.Context, obscoverage.ObservabilityCoverageCorrelationWrite,
) (obscoverage.ObservabilityCoverageCorrelationWriteResult, error) {
	return obscoverage.ObservabilityCoverageCorrelationWriteResult{}, nil
}

// recordingObservabilityTopologyWriter is a minimal
// [obscoverage.ObservabilityTopologyWriter] double for wiring tests: it only
// needs to satisfy the interface for a pointer-identity check, never called
// here (#12236).
type recordingObservabilityTopologyWriter struct{}

func (*recordingObservabilityTopologyWriter) WriteObservabilityTopology(
	context.Context, []map[string]any, []map[string]any, string, string, string, bool,
) error {
	return nil
}

func TestImplementedDefaultDomainDefinitionsOmitsObservabilityCoverageWithoutAdapters(t *testing.T) {
	t.Parallel()

	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{})
	for _, def := range definitions {
		if def.Domain == reducercontract.DomainObservabilityCoverageCorrelation {
			t.Fatalf("observability_coverage_correlation registered without adapters; want omitted to avoid silent intent drops")
		}
	}
}

func TestImplementedDefaultDomainDefinitionsIncludesObservabilityCoverageWhenAdaptersPresent(t *testing.T) {
	t.Parallel()

	loader := &stubFactLoader{}
	writer := &recordingObservabilityCoverageCorrelationWriter{}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                             loader,
		ObservabilityCoverageCorrelationWriter: writer,
	})
	found := false
	for _, def := range definitions {
		if def.Domain == reducercontract.DomainObservabilityCoverageCorrelation {
			found = true
			handler, ok := def.Handler.(obscoverage.ObservabilityCoverageCorrelationHandler)
			if !ok {
				t.Fatalf("observability_coverage_correlation handler type = %T, want obscoverage.ObservabilityCoverageCorrelationHandler", def.Handler)
			}
			if handler.FactLoader != loader {
				t.Fatal("observability_coverage_correlation handler FactLoader was not wired")
			}
			if handler.Writer != writer {
				t.Fatal("observability_coverage_correlation handler Writer was not wired")
			}
		}
	}
	if !found {
		t.Fatal("observability_coverage_correlation not registered after wiring loader+writer")
	}
}

// TestImplementedDefaultDomainDefinitionsCarriesObservabilityTopologyWriter
// proves the #12236 Neo4j topology writer flows from DefaultHandlers into the
// registered correlation handler. Without this line the handler keeps a nil
// TopologyWriter and observability-only scopes (which never pass the
// materialization domain's claim gate) would silently skip graph
// materialization while every handler unit test stays green.
func TestImplementedDefaultDomainDefinitionsCarriesObservabilityTopologyWriter(t *testing.T) {
	t.Parallel()

	topologyWriter := &recordingObservabilityTopologyWriter{}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                             &stubFactLoader{},
		ObservabilityCoverageCorrelationWriter: &recordingObservabilityCoverageCorrelationWriter{},
		ObservabilityTopologyWriter:            topologyWriter,
	})
	found := false
	for _, def := range definitions {
		if def.Domain == reducercontract.DomainObservabilityCoverageCorrelation {
			found = true
			handler, ok := def.Handler.(obscoverage.ObservabilityCoverageCorrelationHandler)
			if !ok {
				t.Fatalf("observability_coverage_correlation handler type = %T, want obscoverage.ObservabilityCoverageCorrelationHandler", def.Handler)
			}
			if handler.TopologyWriter != topologyWriter {
				t.Fatal("observability_coverage_correlation handler TopologyWriter was not wired")
			}
		}
	}
	if !found {
		t.Fatal("observability_coverage_correlation not registered after wiring loader+writer+topology writer")
	}
}

// TestImplementedDefaultDomainDefinitionsCarriesObservabilityCoverageCrossScopeTargets
// proves the #12977 sibling-scope target loader flows from DefaultHandlers
// into the registered correlation handler. Without this line the handler keeps
// a nil CrossScopeTargets and cloudwatch-slice alarms never resolve
// cross-service targets while every handler unit test stays green.
func TestImplementedDefaultDomainDefinitionsCarriesObservabilityCoverageCrossScopeTargets(t *testing.T) {
	t.Parallel()

	targets := &stubAWSSiblingTargetLoader{}
	definitions := implementedDefaultDomainDefinitions(DefaultHandlers{
		FactLoader:                             &stubFactLoader{},
		ObservabilityCoverageCorrelationWriter: &recordingObservabilityCoverageCorrelationWriter{},
		CrossScopeHandlers: CrossScopeHandlers{
			ObservabilityCoverageCrossScopeTargets: targets,
		},
	})
	found := false
	for _, def := range definitions {
		if def.Domain == reducercontract.DomainObservabilityCoverageCorrelation {
			found = true
			handler, ok := def.Handler.(obscoverage.ObservabilityCoverageCorrelationHandler)
			if !ok {
				t.Fatalf("observability_coverage_correlation handler type = %T, want obscoverage.ObservabilityCoverageCorrelationHandler", def.Handler)
			}
			if handler.CrossScopeTargets != targets {
				t.Fatal("observability_coverage_correlation handler CrossScopeTargets was not wired")
			}
		}
	}
	if !found {
		t.Fatal("observability_coverage_correlation not registered after wiring loader+writer+sibling targets")
	}
}
