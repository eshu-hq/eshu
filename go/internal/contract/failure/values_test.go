// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package failure

import (
	"errors"
	"testing"
	"time"
)

// TestMovedWorkErrorVocabulary pins the exact work-error sentences moved from
// go/internal/projector/failure so storage fences keep matching them.
func TestMovedWorkErrorVocabulary(t *testing.T) {
	t.Parallel()

	if ErrWorkSuperseded.Error() != "projector work superseded" {
		t.Fatalf("ErrWorkSuperseded = %q, want projector work superseded", ErrWorkSuperseded)
	}
	if ErrWorkClaimLost.Error() != "projector work claim lost" {
		t.Fatalf("ErrWorkClaimLost = %q, want projector work claim lost", ErrWorkClaimLost)
	}
	if ErrWorkAckDeferred.Error() != "projector work ack deferred: scope busy" {
		t.Fatalf("ErrWorkAckDeferred = %q, want projector work ack deferred: scope busy", ErrWorkAckDeferred)
	}
	if ErrWorkClaimConflict.Error() != "projector work claim conflict" {
		t.Fatalf("ErrWorkClaimConflict = %q, want projector work claim conflict", ErrWorkClaimConflict)
	}
	if ErrWorkWriteMarkerDeferred.Error() != "projector work write marker deferred: generation row busy" {
		t.Fatalf("ErrWorkWriteMarkerDeferred = %q, want the deferred sentence", ErrWorkWriteMarkerDeferred)
	}
	if !errors.Is(ErrWorkWriteMarkerFenceBusy, ErrWorkWriteMarkerDeferred) {
		t.Fatal("ErrWorkWriteMarkerFenceBusy must wrap ErrWorkWriteMarkerDeferred")
	}
	if ReplayGenerationSupersededClass != "projector_replay_generation_superseded" {
		t.Fatalf("ReplayGenerationSupersededClass = %q, want projector_replay_generation_superseded", ReplayGenerationSupersededClass)
	}
}

// TestMovedTriageClassVocabulary pins the exact triage class literals moved
// from go/internal/projector/failure.
func TestMovedTriageClassVocabulary(t *testing.T) {
	t.Parallel()

	if TriageClassRetrying != "retrying" {
		t.Fatalf("TriageClassRetrying = %q, want retrying", TriageClassRetrying)
	}
	if TriageClassRetryExhausted != "retry_exhausted" {
		t.Fatalf("TriageClassRetryExhausted = %q, want retry_exhausted", TriageClassRetryExhausted)
	}
	if TriageClassInputInvalid != "input_invalid" {
		t.Fatalf("TriageClassInputInvalid = %q, want input_invalid", TriageClassInputInvalid)
	}
	if TriageClassDependencyUnavailable != "dependency_unavailable" {
		t.Fatalf("TriageClassDependencyUnavailable = %q, want dependency_unavailable", TriageClassDependencyUnavailable)
	}
	if TriageClassResourceExhausted != "resource_exhausted" {
		t.Fatalf("TriageClassResourceExhausted = %q, want resource_exhausted", TriageClassResourceExhausted)
	}
	if TriageClassTimeout != "timeout" {
		t.Fatalf("TriageClassTimeout = %q, want timeout", TriageClassTimeout)
	}
	if TriageClassProjectionBug != "projection_bug" {
		t.Fatalf("TriageClassProjectionBug = %q, want projection_bug", TriageClassProjectionBug)
	}
	manual := ManualReviewTriageClasses()
	if len(manual) != 2 || manual[0] != "projection_bug" || manual[1] != "resource_exhausted" {
		t.Fatalf("ManualReviewTriageClasses = %v, want [projection_bug resource_exhausted]", manual)
	}
}

// TestMovedSourcePacedVocabulary pins the source-paced release moved from
// go/internal/projector/failure.
func TestMovedSourcePacedVocabulary(t *testing.T) {
	t.Parallel()

	release := SourcePacedRelease{Source: "git", RetryAfter: time.Minute, ResumeBound: 2 * time.Minute}
	if !release.Retryable() || !release.IsSourcePaced() {
		t.Fatal("SourcePacedRelease must be retryable and source-paced")
	}
	if RetryAfterHint(release) != time.Minute {
		t.Fatalf("RetryAfterHint = %v, want 1m", RetryAfterHint(release))
	}
	if ResumeBoundHint(release) != 2*time.Minute {
		t.Fatalf("ResumeBoundHint = %v, want 2m", ResumeBoundHint(release))
	}
	if RetryAfterHint(errors.New("plain")) != 0 || ResumeBoundHint(errors.New("plain")) != 0 {
		t.Fatal("hints for a plain error must be zero")
	}
}
