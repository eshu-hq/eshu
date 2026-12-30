// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package writer

import (
	"testing"

	codeevidence "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/code/evidence"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/incident"
	k8scorr "github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/kubernetes/correlation"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/edge/writer/observability"
)

// TestDomainFamiliesLiveInEdgeWriterLeaf pins the domain edge/evidence
// writer constructors and relationship vocabularies under edge/writer/**.
func TestDomainFamiliesLiveInEdgeWriterLeaf(t *testing.T) {
	t.Parallel()

	if got := codeevidence.NewCodeInterprocEvidenceWriter(nil, 0); got == nil {
		t.Error("NewCodeInterprocEvidenceWriter returned nil")
	}
	if got := codeevidence.NewCodeTaintEvidenceWriter(nil, 0); got == nil {
		t.Error("NewCodeTaintEvidenceWriter returned nil")
	}
	if got := incident.NewIncidentRoutingEvidenceWriter(nil, 0); got == nil {
		t.Error("NewIncidentRoutingEvidenceWriter returned nil")
	}
	if got := k8scorr.NewKubernetesCorrelationEdgeWriter(nil, 0); got == nil {
		t.Error("NewKubernetesCorrelationEdgeWriter returned nil")
	}
	if got := observability.NewObservabilityCoverageEdgeWriter(nil, 0); got == nil {
		t.Error("NewObservabilityCoverageEdgeWriter returned nil")
	}
	if got := incident.IncidentRoutingEvidenceRelationshipTypes(); len(got) == 0 {
		t.Error("IncidentRoutingEvidenceRelationshipTypes is empty")
	}
	if got := incident.IncidentRoutingEvidenceSlotVocabulary(); len(got) == 0 {
		t.Error("IncidentRoutingEvidenceSlotVocabulary is empty")
	}
	if got := observability.ObservabilityCoverageRelationshipTypes(); len(got) == 0 {
		t.Error("ObservabilityCoverageRelationshipTypes is empty")
	}
}
