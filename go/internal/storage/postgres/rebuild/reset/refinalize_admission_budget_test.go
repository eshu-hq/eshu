// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reset

import (
	"strings"
	"testing"
)

// TestRefinalizeResetsAdmissionCounterWithAttemptCount pins the #10671
// paired-budget invariant on the refinalize re-enqueue: a rebuild restart
// starts both budgets fresh, the projection budget through the replay
// baseline (#11185) and the admission budget through the counter reset, so a
// spent admission budget is never carried into the fresh cycle (dead-letter
// on the first new wait).
func TestRefinalizeResetsAdmissionCounterWithAttemptCount(t *testing.T) {
	t.Parallel()

	if !strings.Contains(refinalizeScopeProjectionsQuery, "admission_wait_attempts = 0") {
		t.Fatalf("refinalize query must reset admission_wait_attempts:\n%s", refinalizeScopeProjectionsQuery)
	}
	insert, _, _ := strings.Cut(refinalizeScopeProjectionsQuery, "ON CONFLICT")
	for _, want := range []string{"attempt_count,", "admission_wait_attempts,"} {
		if !strings.Contains(insert, want) {
			t.Fatalf("refinalize INSERT column list missing %q", want)
		}
	}
}

// TestRefinalizeRebasesReplayBaselineOnKeptAttempts pins the refinalize
// re-enqueue (#11182 decision 5 as amended by #11185): it never assigns
// attempt_count, the claim fence, and sets replay_attempt_baseline to the kept
// count, so the re-enqueued row gets exactly MaxAttempts projection claims. A
// lowered count would let the holder of an earlier claim match the next one.
func TestRefinalizeRebasesReplayBaselineOnKeptAttempts(t *testing.T) {
	t.Parallel()

	_, update, ok := strings.Cut(refinalizeScopeProjectionsQuery, "ON CONFLICT")
	if !ok {
		t.Fatalf("refinalize query has no ON CONFLICT branch:\n%s", refinalizeScopeProjectionsQuery)
	}
	if strings.Contains(update, "    attempt_count =") {
		t.Fatalf("refinalize upsert must not assign attempt_count, the claim fence:\n%s", update)
	}
	if !strings.Contains(update, "replay_attempt_baseline = fact_work_items.attempt_count,") {
		t.Fatalf("refinalize upsert must rebase replay_attempt_baseline on the kept attempt_count:\n%s", update)
	}
}
