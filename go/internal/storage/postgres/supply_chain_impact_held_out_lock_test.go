// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"fmt"
	"strings"
	"testing"
)

// partitionHeldOutProofs splits gate-unselected proofs into the declared
// held-out REDs and the unexpected gaps that fail the gate.
func partitionHeldOutProofs(unselected []string, heldOut map[string]string) (held, unexpected []string) {
	for _, name := range unselected {
		if _, ok := heldOut[name]; ok {
			held = append(held, name)
		} else {
			unexpected = append(unexpected, name)
		}
	}
	return held, unexpected
}

// assertHeldOutProofsLocked locks the hold-out exemption against silent
// drift: every declared held-out proof must still be declared in a proof
// file (so a lever-time rename cannot silently leave a stale exemption),
// and it must still match no gate filter (so a re-enrollment without an
// exemption removal fails loudly here instead of running RED as
// must-pass).
func assertHeldOutProofsLocked(t *testing.T, proofs, unselected []string) {
	t.Helper()
	if msg := heldOutLockViolation(proofs, unselected, supplyChainImpactHeldOutProofs); msg != "" {
		t.Fatalf("%s", msg)
	}
}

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

// TestHeldOutProofPartitionKeepsDeclaredRedsOut is the seeded RED/GREEN
// pair for the hold-out partition: a declared held-out RED must land in
// held (never in unexpected), an undeclared gap must land in unexpected,
// and an empty unselected set must partition empty.
func TestHeldOutProofPartitionKeepsDeclaredRedsOut(t *testing.T) {
	t.Parallel()

	heldOut := map[string]string{"TestHeldOutLive": "lever lands later"}
	held, unexpected := partitionHeldOutProofs([]string{"TestHeldOutLive"}, heldOut)
	if len(held) != 1 || held[0] != "TestHeldOutLive" || len(unexpected) != 0 {
		t.Fatalf("RED: a declared held-out proof partitioned as held=%v unexpected=%v, want held=[TestHeldOutLive] unexpected=[]", held, unexpected)
	}
	held, unexpected = partitionHeldOutProofs([]string{"TestGapLive"}, heldOut)
	if len(held) != 0 || len(unexpected) != 1 || unexpected[0] != "TestGapLive" {
		t.Fatalf("RED: an undeclared gap partitioned as held=%v unexpected=%v, want held=[] unexpected=[TestGapLive]", held, unexpected)
	}
	if held, unexpected := partitionHeldOutProofs(nil, heldOut); len(held) != 0 || len(unexpected) != 0 {
		t.Fatalf("GREEN: an empty unselected set partitioned as held=%v unexpected=%v, want both empty", held, unexpected)
	}
}

// TestProofStepScopesTheEnvChecksToTheProofStep is the seeded RED/GREEN pair
// for the step-scoped env check: the keys appearing in another step must not
// count for the step that runs the proofs.
func TestProofStepScopesTheEnvChecksToTheProofStep(t *testing.T) {
	t.Parallel()

	red := "jobs:\n    steps:\n      - name: Other\n        env:\n          ESHU_POSTGRES_TEST_DSN: x\n          " +
		supplyChainImpactProofRequiredEnv + ": \"1\"\n      - name: Run\n        run: go test ./internal/storage/postgres/ -run 'X'\n"
	step := proofStep(t, red)
	if strings.Contains(step, "ESHU_POSTGRES_TEST_DSN:") || strings.Contains(step, supplyChainImpactProofRequiredEnv) {
		t.Fatalf("RED: keys in another step leaked into the proof step: %q", step)
	}
	green := "jobs:\n    steps:\n      - name: Run\n        env:\n          ESHU_POSTGRES_TEST_DSN: x\n          " +
		supplyChainImpactProofRequiredEnv + ": \"1\"\n        run: go test ./internal/storage/postgres/ -run 'X'\n"
	step = proofStep(t, green)
	if !strings.Contains(step, "ESHU_POSTGRES_TEST_DSN:") || !strings.Contains(step, supplyChainImpactProofRequiredEnv+": \"1\"") {
		t.Fatalf("GREEN: the proof step lost its own env keys: %q", step)
	}
}

// TestHelperFailsOnRequiredPinsTheOutcomeAction is the seeded pair: a helper that
// maps the fail outcome to t.Skipf must be rejected.
func TestHelperFailsOnRequiredPinsTheOutcomeAction(t *testing.T) {
	t.Parallel()

	good := []byte("case supplyChainImpactLiveFail:\n\t\tt.Fatalf(\"x\")\n\tcase supplyChainImpactLiveSkip:\n\t\tt.Skip(\"y\")\n")
	if !helperFailsOnRequired(good) {
		t.Fatal("GREEN: the real outcome mapping was not recognized")
	}
	bad := []byte("case supplyChainImpactLiveFail:\n\t\tt.Skipf(\"x\")\n\tcase supplyChainImpactLiveSkip:\n\t\tt.Skip(\"y\")\n")
	if helperFailsOnRequired(bad) {
		t.Fatal("RED: a helper that skips on the fail outcome was accepted")
	}
}

// TestProofStepsScopeTheEnvChecksToEveryProofStep is the seeded RED/GREEN pair
// for the multi-step env check (#10148 S5): keys missing from any Postgres
// proof step must be visible to the loop, and steps that each carry the keys
// must pass; a proof selected by no step must be reported, and proofs each
// selected by one step must not.
func TestProofStepsScopeTheEnvChecksToEveryProofStep(t *testing.T) {
	t.Parallel()

	const keys = "          ESHU_POSTGRES_TEST_DSN: x\n" +
		"          ESHU_REQUIRE_SUPPLY_CHAIN_IMPACT_PROOF: \"1\"\n" +
		"          ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DSN: x\n" +
		"          ESHU_SUPPLY_CHAIN_IMPACT_PROOF_DISPOSABLE: \"1\"\n"
	two := "jobs:\n    steps:\n" +
		"      - name: Main\n        env:\n" + keys + "        run: go test ./internal/storage/postgres/ -run 'A'\n" +
		"      - name: Stress\n        env:\n" + keys + "        run: go test ./internal/storage/postgres/ -run 'B'\n"
	if got := proofSteps(t, two); len(got) != 2 {
		t.Fatalf("GREEN: two Postgres proof steps read back as %d", len(got))
	}
	leak := "jobs:\n    steps:\n" +
		"      - name: Main\n        env:\n" + keys + "        run: go test ./internal/storage/postgres/ -run 'A'\n" +
		"      - name: Stress\n        run: go test ./internal/storage/postgres/ -run 'B'\n"
	bare := 0
	for _, step := range proofSteps(t, leak) {
		if !strings.Contains(step, "ESHU_POSTGRES_TEST_DSN:") {
			bare++
		}
	}
	if bare != 1 {
		t.Fatalf("RED: a Postgres proof step without the DSN keys was not visible (bare=%d)", bare)
	}
	filters := []string{"^(TestMainLive)$", "^(TestStressLive)$"}
	proofs := []string{"TestMainLive", "TestStressLive"}
	if missing := proofsMissingFromFilters(t, filters, proofs); len(missing) != 0 {
		t.Fatalf("GREEN: proofs each selected by one step reported %v", missing)
	}
	if missing := proofsMissingFromFilters(t, filters[:1], proofs); len(missing) != 1 || missing[0] != "TestStressLive" {
		t.Fatalf("RED: a proof selected by no step reported %v, want only the stress proof", missing)
	}
}
