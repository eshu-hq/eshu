// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"testing"
)

// heldOutLockViolation reports the hold-out exemption problem for one
// declared set, or "" when the lock holds. Selected means chosen by a gate
// -run filter: proofs minus unselected. A declared held-out proof that is
// selected again was re-enrolled as must-pass without removing its
// exemption; one that is neither selected nor unselected is no longer
// declared (renamed or removed) and its exemption is stale.
func heldOutLockViolation(proofs, unselected []string, heldOut map[string]string) string {
	declared := map[string]bool{}
	for _, name := range proofs {
		declared[name] = true
	}
	inUnselected := map[string]bool{}
	for _, name := range unselected {
		inUnselected[name] = true
	}
	selected := map[string]bool{}
	for _, name := range proofs {
		if !inUnselected[name] {
			selected[name] = true
		}
	}
	for name, reason := range heldOut {
		if !declared[name] {
			return fmt.Sprintf("held-out proof %s (%s) is no longer declared: remove the exemption when the lever re-enrolls or renames it", name, reason)
		}
		if selected[name] {
			return fmt.Sprintf("held-out proof %s (%s) is selected by a gate filter again: remove the exemption when the lever re-enrolls it as must-pass", name, reason)
		}
	}
	return ""
}

// TestHeldOutLockRejectsReenrolledAndRenamed is the seeded RED/GREEN pair
// for the hold-out lock: the steady hold-out state (declared, still
// unselected) must pass, a re-enrolled held-out proof (declared AND
// selected by a filter again) must trip the lock, and a renamed one (no
// longer declared) must trip it too.
func TestHeldOutLockRejectsReenrolledAndRenamed(t *testing.T) {
	t.Parallel()

	heldOut := map[string]string{"TestHeldOutLive": "lever lands later"}

	if msg := heldOutLockViolation(
		[]string{"TestHeldOutLive", "TestOtherLive"},
		[]string{"TestHeldOutLive"},
		heldOut,
	); msg != "" {
		t.Fatalf("GREEN: steady hold-out tripped the lock: %s", msg)
	}
	if msg := heldOutLockViolation(
		[]string{"TestHeldOutLive", "TestOtherLive"},
		[]string{},
		heldOut,
	); msg == "" {
		t.Fatal("RED: a re-enrolled held-out proof (declared and selected by a filter again) did not trip the lock")
	}
	if msg := heldOutLockViolation(
		[]string{"TestOtherLive", "TestRenamedLive"},
		[]string{"TestOtherLive", "TestRenamedLive"},
		heldOut,
	); msg == "" {
		t.Fatal("RED: a renamed held-out proof (exemption names a proof nothing declares) did not trip the lock")
	}
}
