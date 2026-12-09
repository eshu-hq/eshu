// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scan

import (
	"testing"
)

// TestEvaluateReadinessReportsUnhealthyDrainedPipeline pins the final
// fallthrough: a drained pipeline with a completed generation is still not
// ready while health reports a non-healthy state — and it waits rather than
// failing terminally.
func TestEvaluateReadinessReportsUnhealthyDrainedPipeline(t *testing.T) {
	t.Parallel()

	status := PipelineStatus{
		Health:            Health{State: "starting"},
		Queue:             Queue{Succeeded: 3},
		GenerationHistory: GenerationHistory{Completed: 1},
	}

	verdict := EvaluateReadiness(status)

	if verdict.Ready {
		t.Fatal("verdict.Ready = true, want false while health is starting")
	}
	if verdict.Terminal {
		t.Fatal("verdict.Terminal = true, want a retryable not-healthy verdict")
	}
	if verdict.Reason != "pipeline is not healthy yet" {
		t.Fatalf("verdict.Reason = %q, want %q", verdict.Reason, "pipeline is not healthy yet")
	}
}

// TestEvaluateReadinessTerminalFailureBeatsPendingGeneration pins the check
// order: failed queue work is terminal even when a generation is also still
// pending, so a genuinely stuck pipeline never reads as merely waiting.
func TestEvaluateReadinessTerminalFailureBeatsPendingGeneration(t *testing.T) {
	t.Parallel()

	status := PipelineStatus{
		Queue:             Queue{Failed: 1},
		GenerationHistory: GenerationHistory{Pending: 2},
	}

	verdict := EvaluateReadiness(status)

	if !verdict.Terminal {
		t.Fatalf("verdict.Terminal = false, want true; reason=%q", verdict.Reason)
	}
	if verdict.Reason != "queue has failed work" {
		t.Fatalf("verdict.Reason = %q, want %q", verdict.Reason, "queue has failed work")
	}
}
