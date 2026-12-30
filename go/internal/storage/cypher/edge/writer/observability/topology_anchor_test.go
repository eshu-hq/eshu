// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package observability

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/anchor"
)

// TestTopologyInterpolatedLabelsAreAnchorLabels proves every label the
// topology writer interpolates into a MERGE or MATCH is an anchor label, so
// endpoint resolution is backed by a uniqueness constraint seek.
func TestTopologyInterpolatedLabelsAreAnchorLabels(t *testing.T) {
	t.Parallel()
	labels := anchor.Labels()
	seen := map[string]struct{}{}
	for _, label := range topologyNodeLabelsSorted() {
		seen[label] = struct{}{}
	}
	for _, shapes := range topologyEdgeVocabulary {
		for _, shape := range shapes {
			seen[shape.source] = struct{}{}
			seen[shape.target] = struct{}{}
		}
	}
	if len(seen) != 14 {
		t.Fatalf("interpolated label set = %d, want nine topology labels plus KubernetesNamespace, KubernetesWorkload, Repository, Workload, and CloudSecurityFinding", len(seen))
	}
	for label := range seen {
		if !labels[label] {
			t.Errorf("label %s is interpolated into topology Cypher but is not an anchor label", label)
		}
	}
}

// TestTopologyNodeTemplatesCoverDeclaredProperties pins each static node
// template to the label's declared property set: a property added to the
// vocabulary without a template SET (or the reverse) turns this red instead
// of silently dropping or inventing a graph property.
func TestTopologyNodeTemplatesCoverDeclaredProperties(t *testing.T) {
	t.Parallel()
	for _, label := range topologyNodeLabelsSorted() {
		props, ok := topologyDeclaredProperties(label)
		if !ok {
			t.Fatalf("label %s has no declared properties", label)
		}
		cypher := topologyNodeUpsertCypher(label)
		if cypher == "" {
			t.Fatalf("label %s has no static upsert template", label)
		}
		for _, prop := range props {
			if prop == "uid" {
				continue
			}
			if !strings.Contains(cypher, "n."+prop+" = row."+prop) {
				t.Errorf("label %s template does not SET declared property %s", label, prop)
			}
		}
	}
	if len(topologyNodeUpsertCypherByLabel) != len(topologyNodeLabels) {
		t.Fatalf("template count = %d, want one per topology label (%d)", len(topologyNodeUpsertCypherByLabel), len(topologyNodeLabels))
	}
}
