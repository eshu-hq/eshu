// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/graph/anchor"
)

// TestInterpolatedLabelsAreAnchorLabels proves every label the writer
// interpolates into a MERGE or MATCH (node labels and both edge endpoints) is
// an anchor label, so the uid seek is backed by a uniqueness constraint.
func TestInterpolatedLabelsAreAnchorLabels(t *testing.T) {
	t.Parallel()
	labels := anchor.Labels()
	seen := map[string]struct{}{}
	for _, label := range NodeLabels() {
		seen[label] = struct{}{}
	}
	for _, shapes := range edgeVocabulary {
		for _, shape := range shapes {
			seen[shape.source] = struct{}{}
			seen[shape.target] = struct{}{}
		}
	}
	for _, shapes := range bridgeVocabulary {
		for _, shape := range shapes {
			seen[shape.source] = struct{}{}
			seen[shape.target] = struct{}{}
		}
	}
	for target := range bridgeTargetKeys {
		seen[target] = struct{}{}
	}
	if len(seen) != 13 {
		t.Fatalf("interpolated label set = %d, want eight topology labels, KubernetesWorkload, and four bridge targets", len(seen))
	}
	for label := range seen {
		if !labels[label] {
			t.Errorf("label %s is interpolated into topology Cypher but is not an anchor label", label)
		}
	}
}
