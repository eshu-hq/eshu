// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package extensionhost

import (
	"errors"
	"maps"
	"testing"

	"github.com/eshu-hq/eshu-sdk/reducer"
)

func namespacedNodeWith(key string, identity map[string]string) reducer.NodeIntent {
	n := namespacedNode(key, "")
	n.Identity = identity
	return n
}

func namespacedEdgeWith(key string, from, to map[string]string) reducer.EdgeIntent {
	return reducer.EdgeIntent{
		Assertion: assertion(key, reducer.OpUpsert, 0.9),
		RelType:   "dev_acme_widgets_USES",
		From:      reducer.NodeRef{Label: "dev_acme_widgets_Widget", Identity: from},
		To:        reducer.NodeRef{Label: "dev_acme_widgets_Widget", Identity: to},
	}
}

// Identity values are plugin-supplied text and may hold any delimiter. Two
// different targets must never be reported as one.
func TestBuildPlanDistinctIdentitiesDoNotCollide(t *testing.T) {
	t.Parallel()
	tests := map[string][]reducer.Intent{
		"delimiters in a node value": {
			namespacedNodeWith("a", map[string]string{"a": "x|b=y", "c": "z"}),
			namespacedNodeWith("b", map[string]string{"a": "x", "b": "y", "c": "z"}),
		},
		"length-prefix text in a node value": {
			namespacedNodeWith("a", map[string]string{"a": "x1:b1:y"}),
			namespacedNodeWith("b", map[string]string{"a": "x", "b": "y"}),
		},
		"core edge value crosses the endpoint separator": {
			dependsEdge("a", "x|Workload|id=y", "z"),
			dependsEdge("b", "x", "y|Workload|id=z"),
		},
		"core edge retract and upsert cross the endpoint separator": {
			dependsRetract("a", "x|Workload|id=y", "z"),
			dependsEdge("b", "x", "y|Workload|id=z"),
		},
		"identity entry moves between endpoints": {
			namespacedEdgeWith("a", map[string]string{"a": "1", "b": "2"}, map[string]string{"c": "3"}),
			namespacedEdgeWith("b", map[string]string{"a": "1"}, map[string]string{"b": "2", "c": "3"}),
		},
		"reversed edge": {dependsEdge("a", "x", "y"), dependsEdge("b", "y", "x")},
	}
	for name, intents := range tests {
		plan, err := buildPlan(testPlanConfig(), intents)
		if err != nil {
			t.Errorf("%s: err = %v, want both intents admitted", name, err)
			continue
		}
		if plan.Admitted != len(intents) {
			t.Errorf("%s: admitted = %d, want %d", name, plan.Admitted, len(intents))
		}
	}
}

// The encoding must still report a real collision when the shared identity
// holds delimiters.
func TestBuildPlanEqualIdentitiesWithDelimitersStillCollide(t *testing.T) {
	t.Parallel()
	identity := map[string]string{"a": "x|b=y", "c": "1:z"}
	tests := map[string][]reducer.Intent{
		"node": {namespacedNodeWith("a", identity), namespacedNodeWith("b", maps.Clone(identity))},
		"edge": {dependsEdge("a", "x|Workload|id=y", "z"), dependsRetract("b", "x|Workload|id=y", "z")},
	}
	for name, intents := range tests {
		if _, err := buildPlan(testPlanConfig(), intents); !errors.Is(err, ErrIntentCollision) {
			t.Errorf("%s: err = %v, want ErrIntentCollision", name, err)
		}
	}
}

// Every token is length-prefixed and every identity carries its entry count, so
// two identities stay separable when an edge key joins them. Without the count,
// these two endpoint pairs would produce the same token sequence.
func TestIdentityKeyIsSelfDelimiting(t *testing.T) {
	t.Parallel()
	left := identityKey("A", map[string]string{"k1": "v1", "k2": "v2"}) + identityKey("B", nil)
	right := identityKey("A", nil) + identityKey("k1", map[string]string{"v1": "k2", "v2": "B"})
	if left == right {
		t.Fatalf("two endpoint pairs share the key %q", left)
	}
}
