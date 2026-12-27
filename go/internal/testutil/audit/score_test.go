// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit

import (
	"strings"
	"testing"
)

func TestScoreAccuracyExactAndWrongTarget(t *testing.T) {
	t.Parallel()

	golden := Graph{Edges: []Edge{{SourceID: "a", TargetID: "b", Type: "CALLS"}}}
	exact := ScoreAccuracy(golden, golden)
	if ok, msg := exact.MeetsThreshold(1.0, 1.0); !ok {
		t.Fatalf("exact match failed threshold: %s (%s)", exact.Summary(), msg)
	}

	wrong := ScoreAccuracy(golden, Graph{Edges: []Edge{{SourceID: "a", TargetID: "c", Type: "CALLS"}}})
	ok, msg := wrong.MeetsThreshold(1.0, 1.0)
	if ok {
		t.Fatalf("wrong target unexpectedly passed: %s", wrong.Summary())
	}
	if !strings.Contains(msg, "wrong_target") || !strings.Contains(msg, "missing") {
		t.Fatalf("threshold message missing mismatch categories: %s", msg)
	}
}
