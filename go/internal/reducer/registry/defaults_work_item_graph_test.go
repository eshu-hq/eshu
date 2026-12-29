// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package registry

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/codedep"

	docgraph "github.com/eshu-hq/eshu/go/internal/reducer/documentation/graphmodel"
	"github.com/eshu-hq/eshu/go/internal/reducer/incident"
	"github.com/eshu-hq/eshu/go/internal/reducer/incidentfinding"
	cloudsecurityfinding "github.com/eshu-hq/eshu/go/internal/reducer/security/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/workitem"
	workitemgraph "github.com/eshu-hq/eshu/go/internal/reducer/workitem/graphmodel"
)

// TestDefaultDomainsWireWorkItemGraphProjector proves the #12263 projector
// reaches the work item read model and incident routing handlers, and that a
// nil projector leaves both hooks nil rather than a typed-nil interface.
func TestDefaultDomainsWireWorkItemGraphProjector(t *testing.T) {
	t.Parallel()
	base := DefaultHandlers{
		FactLoader:              &stubFactLoader{},
		WorkItemReadModelWriter: nopWorkItemWriter{},
		IncidentRoutingHandlers: IncidentRoutingHandlers{
			IncidentRoutingEvidenceLoader: stubIncidentRoutingEvidenceLoader{},
			IncidentRoutingEvidenceWriter: recordingIncidentRoutingEvidenceWriter{},
		},
	}
	projector := &workitemgraph.Projector{}
	for _, tc := range []struct {
		name      string
		projector *workitemgraph.Projector
	}{{"wired", projector}, {"nil", nil}} {
		handlers := base
		handlers.WorkItemGraphProjector = tc.projector
		seen := 0
		for _, def := range implementedDefaultDomainDefinitions(handlers) {
			var hook any
			switch h := def.Handler.(type) {
			case workitem.Handler:
				hook = h.GraphProjector
			case incident.IncidentRoutingMaterializationHandler:
				hook = h.WorkItemTracking
			default:
				continue
			}
			seen++
			if tc.projector == nil && hook != nil {
				t.Fatalf("%s: %s hook = %#v, want nil", tc.name, def.Domain, hook)
			}
			if tc.projector != nil && hook != tc.projector {
				t.Fatalf("%s: %s hook = %#v, want the wired projector", tc.name, def.Domain, hook)
			}
		}
		if seen != 2 {
			t.Fatalf("%s: saw %d host handlers, want 2", tc.name, seen)
		}
	}
}

// TestDefaultDomainsWireDocumentGraphProjector proves the #12263 document
// graph projector reaches the documentation materialization handler.
func TestDefaultDomainsWireDocumentGraphProjector(t *testing.T) {
	t.Parallel()
	projector := &docgraph.Projector{}
	handlers := DefaultHandlers{
		FactLoader:              &stubFactLoader{},
		DocumentationEdgeWriter: &recordingDocumentationEdgeWriter{},
		DocumentGraphProjector:  projector,
	}
	for _, def := range implementedDefaultDomainDefinitions(handlers) {
		if h, ok := def.Handler.(codedep.DocumentationEdgeMaterializationHandler); ok {
			if h.DocumentGraph != projector {
				t.Fatalf("documentation handler DocumentGraph = %#v, want the wired projector", h.DocumentGraph)
			}
			return
		}
	}
	t.Fatal("no documentation materialization handler registered")
}

// TestDefaultDomainsWireIncidentFindingProjector proves the #12857 projector
// reaches both incident_routing_materialization and
// cloud_security_finding_materialization, and that a nil projector leaves
// both hooks nil rather than a typed-nil interface.
func TestDefaultDomainsWireIncidentFindingProjector(t *testing.T) {
	t.Parallel()
	base := DefaultHandlers{
		FactLoader:                      &stubFactLoader{},
		CloudSecurityFindingGraphWriter: stubCloudSecurityFindingGraphWriter{},
		IncidentRoutingHandlers: IncidentRoutingHandlers{
			IncidentRoutingEvidenceLoader: stubIncidentRoutingEvidenceLoader{},
			IncidentRoutingEvidenceWriter: recordingIncidentRoutingEvidenceWriter{},
		},
	}
	projector := &incidentfinding.Projector{}
	for _, tc := range []struct {
		name      string
		projector *incidentfinding.Projector
	}{{"wired", projector}, {"nil", nil}} {
		handlers := base
		handlers.IncidentFindingProjector = tc.projector
		seen := 0
		for _, def := range implementedDefaultDomainDefinitions(handlers) {
			var hook any
			switch h := def.Handler.(type) {
			case incident.IncidentRoutingMaterializationHandler:
				hook = h.FindingCorrelation
			case cloudsecurityfinding.Handler:
				hook = h.IncidentCorrelation
			default:
				continue
			}
			seen++
			if tc.projector == nil && hook != nil {
				t.Fatalf("%s: %s hook = %#v, want nil", tc.name, def.Domain, hook)
			}
			if tc.projector != nil && hook != tc.projector {
				t.Fatalf("%s: %s hook = %#v, want the wired projector", tc.name, def.Domain, hook)
			}
		}
		if seen != 2 {
			t.Fatalf("%s: saw %d host handlers, want 2", tc.name, seen)
		}
	}
}
