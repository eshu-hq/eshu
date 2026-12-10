// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// topologyCapableWriter is a routing-evidence writer that also accepts
// PagerDuty topology batches, like the production cypher writer.
type topologyCapableWriter struct {
	recordingIncidentRoutingEvidenceWriter
	topologyCalls    int
	topologyNodes    []map[string]any
	topologyEdges    []map[string]any
	topologyComplete bool
}

func (w *topologyCapableWriter) WritePagerDutyTopology(_ context.Context, nodes, edges []map[string]any, _, _, _ string, complete bool) error {
	w.topologyCalls++
	w.topologyNodes = nodes
	w.topologyEdges = edges
	w.topologyComplete = complete
	return nil
}

func TestRoutingHandlerProjectsPagerDutyTopology(t *testing.T) {
	t.Parallel()

	writer := &topologyCapableWriter{}
	handler := IncidentRoutingMaterializationHandler{
		Loader: stubIncidentRoutingEvidenceLoader{raw: IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdServiceEnvelope(), pdPolicyEnvelope(), pdIncidentEnvelope()},
		}},
		Writer: writer,
	}
	if _, err := handler.Handle(context.Background(), incidentRoutingMaterializationIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	if writer.topologyCalls != 1 {
		t.Fatalf("topology calls = %d, want 1", writer.topologyCalls)
	}
	if !writer.topologyComplete {
		t.Fatal("non-delta generation must allow stale topology retraction")
	}
	if got := pdFindNodes(writer.topologyNodes, "PagerDutyService"); len(got) != 1 {
		t.Fatalf("topology nodes = %v", writer.topologyNodes)
	}
	if got := pdFindEdges(writer.topologyEdges, "ESCALATES_VIA"); len(got) != 1 {
		t.Fatalf("topology edges = %v", writer.topologyEdges)
	}
}

func TestRoutingHandlerWithoutTopologyWriterUnchanged(t *testing.T) {
	t.Parallel()

	writer := &recordingIncidentRoutingEvidenceWriter{}
	handler := IncidentRoutingMaterializationHandler{
		Loader: stubIncidentRoutingEvidenceLoader{raw: IncidentRoutingRawEvidence{
			Facts: []facts.Envelope{pdServiceEnvelope()},
		}},
		Writer: writer,
	}
	if _, err := handler.Handle(context.Background(), incidentRoutingMaterializationIntent()); err != nil {
		t.Fatalf("Handle: %v", err)
	}
}
