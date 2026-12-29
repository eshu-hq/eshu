// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package projector

import (
	"context"
	"errors"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/scope"
)

func TestDeltaBaselineDecisionsAndIntentKey(t *testing.T) {
	if got := DecideDeltaBaseline(DeltaBaselineState{}); got != DeltaBaselineTargetMissing {
		t.Fatalf("missing target = %q", got)
	}
	if got := DecideDeltaBaseline(DeltaBaselineState{TargetFound: true, IsDelta: true, BaselineCommitSHA: "abc", ActiveGenerationID: "g1", ActiveCommitSHA: "abc"}); got != DeltaBaselineMatched {
		t.Fatalf("matched = %q", got)
	}
	if got := DecideDeltaBaseline(DeltaBaselineState{TargetFound: true, IsDelta: true, BaselineCommitSHA: "abc", ActiveGenerationID: "g1", ActiveCommitSHA: "def"}); !got.Refused() || !got.Counted() {
		t.Fatalf("differs = %q", got)
	}
	ref := DeltaBaselineRefusal{Phase: DeltaBaselinePhaseAck, Outcome: DeltaBaselineRefusedActiveDiffers}
	if ref.FailureClass() != DeltaBaselineMismatchAfterProjectionClass || ref.ActiveCommitForLog() != "none" {
		t.Fatalf("refusal = %+v", ref)
	}
	err := NewGenerationFetchTimeoutError(context.DeadlineExceeded)
	if !errors.Is(err, ErrGenerationFetchTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fetch timeout error unwrap failed: %v", err)
	}
	intent := ReducerIntent[string]{ScopeID: "s1", GenerationID: "g1", Domain: "d1"}
	if intent.ScopeGenerationKey() != "s1:g1" {
		t.Fatalf("ScopeGenerationKey = %q", intent.ScopeGenerationKey())
	}
	res := Result{ScopeID: "s1", GenerationID: "g1"}
	if res.ScopeGenerationKey() != "s1:g1" {
		t.Fatalf("Result.ScopeGenerationKey = %q", res.ScopeGenerationKey())
	}
	pf := ProjectionFacts[int]{FastPath: true, UnionOutcome: DeltaUnionFastPath}
	if pf.EffectiveProjectionMode() != "fast_path" {
		t.Fatalf("mode = %q", pf.EffectiveProjectionMode())
	}
	gen, err := pf.ProjectionGeneration(scope.ScopeGeneration{GenerationID: "g2"})
	if err != nil || !gen.IsDelta {
		t.Fatalf("ProjectionGeneration = (%+v, %v)", gen, err)
	}
}
