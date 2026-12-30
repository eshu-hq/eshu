// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology_test

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetes/topology"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	cyphertopology "github.com/eshu-hq/eshu/go/internal/storage/cypher/kubernetes/topology"
)

// The production writer must satisfy this domain's port.
var (
	_ topology.Writer                 = (*cyphertopology.GraphWriter)(nil)
	_ topology.AbsentNodeRetractor    = (*cyphertopology.GraphWriter)(nil)
	_ topology.BridgeWriter           = (*cyphertopology.GraphWriter)(nil)
	_ topology.WorkloadInstanceLookup = (*cyphertopology.WorkloadInstanceReader)(nil)
)

func TestBridgeVocabularyMatchesWriter(t *testing.T) {
	t.Parallel()
	writerTypes := cyphertopology.BridgeRelationshipTypes()
	if len(writerTypes) != len(topology.BridgeTypesForTest) {
		t.Errorf("writer bridge vocabulary has %d types, this domain resolves %d", len(writerTypes), len(topology.BridgeTypesForTest))
	}
	for _, relType := range topology.BridgeTypesForTest {
		if _, ok := writerTypes[relType]; !ok {
			t.Errorf("bridge type %q is not in the writer bridge vocabulary", relType)
		}
	}
	for got, want := range map[string]string{
		topology.CloudResourceLabelForTest:    cyphertopology.CloudResourceLabel,
		topology.DNSRecordLabelForTest:        cyphertopology.DNSRecordLabel,
		topology.RepositoryLabelForTest:       cyphertopology.RepositoryLabel,
		topology.WorkloadInstanceLabelForTest: cyphertopology.WorkloadInstanceLabel,
	} {
		if got != want {
			t.Errorf("bridge target label %q, writer %q", got, want)
		}
	}
}

func TestEvidenceSourceMatchesWriter(t *testing.T) {
	t.Parallel()
	if topology.EvidenceSource != cyphertopology.EvidenceSource {
		t.Fatalf("EvidenceSource = %q, writer stamps %q", topology.EvidenceSource, cyphertopology.EvidenceSource)
	}
}

func TestLabelsMatchWriterVocabulary(t *testing.T) {
	t.Parallel()
	if !slices.Equal(topology.NodeLabelsForTest, cyphertopology.NodeLabels()) {
		t.Fatalf("nodeLabels = %v, writer vocabulary = %v", topology.NodeLabelsForTest, cyphertopology.NodeLabels())
	}
	if topology.WorkloadLabelForTest != cyphertopology.WorkloadLabel {
		t.Fatalf("workloadLabel = %q, writer = %q", topology.WorkloadLabelForTest, cyphertopology.WorkloadLabel)
	}
	writerTypes := cyphertopology.RelationshipTypes()
	for _, relType := range topology.EdgeTypesForTest {
		if _, ok := writerTypes[relType]; !ok {
			t.Errorf("edge type %q is not in the writer vocabulary", relType)
		}
	}
	if len(writerTypes) != len(topology.EdgeTypesForTest) {
		t.Errorf("writer vocabulary has %d types, this domain resolves %d", len(writerTypes), len(topology.EdgeTypesForTest))
	}
}

// TestBuiltRowsPassTheWriterValidation runs the full-fixture snapshot through
// the real writer's validation with a no-op executor, so a row shape the
// writer would reject fails here rather than at runtime.
func TestBuiltRowsPassTheWriterValidation(t *testing.T) {
	t.Parallel()
	snapshot, err := topology.Build(topology.FullFixtureForTest(t))
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	w := cyphertopology.NewClusterGraphWriter(noopExecutor{}, 100)
	for label, rows := range snapshot.Nodes {
		if err := w.WriteKubernetesTopologyNodes(t.Context(), label, rows, "scope-1", "gen-1", topology.EvidenceSource); err != nil {
			t.Fatalf("writer rejected %s rows: %v", label, err)
		}
	}
	if err := w.WriteKubernetesTopologyEdges(t.Context(), snapshot.Edges, "scope-1", "gen-1", topology.EvidenceSource); err != nil {
		t.Fatalf("writer rejected edge rows: %v", err)
	}
}

type noopExecutor struct{}

func (noopExecutor) Execute(context.Context, sourcecypher.Statement) error { return nil }
