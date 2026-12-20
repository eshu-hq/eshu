// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// The #12366 symmetric pick pins for the storage statements: every source
// pick ranks priority_score DESC, known_exploited DESC,
// has_payload_finding_id DESC, fact_id ASC exactly once, and every operator
// pick keeps priority_score DESC, has_payload_finding_id DESC, fact_id ASC
// exactly once. Removing KEV from a source pick or adding it to an operator
// pick fails here.

func kevFold(stmt string) string { return strings.Join(strings.Fields(stmt), " ") }

// TestMaintainerBodySourcePickIsKEVFirstOperatorFrozen covers pick site 1
// (maintainer source_winners; the keyed streamed body derives from it).
func TestMaintainerBodySourcePickIsKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()

	folded := kevFold(supplyChainImpactWinnerBodySQL)
	if got := strings.Count(folded, "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("maintainer source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(folded, "priority_score DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("maintainer operator picks with the frozen order = %d, want 1", got)
	}
	if !strings.Contains(folded, "(COALESCE(d.known_exploited, 'false') = 'true') AS known_exploited") {
		t.Fatal("maintainer source candidates do not derive known_exploited from detoast field 23")
	}
	streamed := kevFold(winnersKeyedStreamBodySQL)
	if got := strings.Count(streamed, "priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("streamed source picks with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(streamed, "priority_score DESC, has_payload_finding_id DESC, fact_id ASC"); got != 1 {
		t.Fatalf("streamed operator picks with the frozen order = %d, want 1", got)
	}
}

// TestTop1PickIsKEVFirstOperatorFrozen covers pick site 2 (keyed TOP-1
// lateral, narrow temp, temp winner index; operator temp and lateral frozen).
func TestTop1PickIsKEVFirstOperatorFrozen(t *testing.T) {
	t.Parallel()

	folded := kevFold(winnersKeyedTop1SelectSQL)
	if got := strings.Count(folded, "a.priority_score DESC, a.known_exploited DESC, a.has_payload_finding_id DESC, a.fact_id ASC"); got != 1 {
		t.Fatalf("TOP-1 source laterals with the KEV-first order = %d, want 1", got)
	}
	if got := strings.Count(folded, "a.priority_score DESC, a.has_payload_finding_id DESC, a.fact_id ASC"); got != 1 {
		t.Fatalf("TOP-1 operator laterals with the frozen order = %d, want 1", got)
	}
	if !strings.Contains(indexWinnersKeyedTop1ActiveSQL, "(canonical_key, priority_score DESC, known_exploited DESC, has_payload_finding_id DESC, fact_id ASC)") {
		t.Fatal("TOP-1 temp winner index lost the KEV-first key order")
	}
	if !strings.Contains(indexWinnersKeyedTop1OpSQL, "(canonical_key, priority_score DESC, has_payload_finding_id DESC, fact_id ASC)") {
		t.Fatal("TOP-1 operator temp index changed: operator picks stay frozen")
	}
	if strings.Contains(buildWinnersKeyedTop1OpSQL, "known_exploited") {
		t.Fatal("TOP-1 operator temp carries known_exploited: operator picks stay frozen")
	}
}

// TestOnlyTop1ProbeReadsTypedKnownExploited is the Option C closed-set
// scan: across the TOP-1 statement set exactly the narrow probe selects
// s.known_exploited, and no wide winners statement reads the typed column
// from the supports table (wide paths derive it from the payload).
func TestOnlyTop1ProbeReadsTypedKnownExploited(t *testing.T) {
	t.Parallel()

	typedReads := 0
	for _, stmt := range winnersKeyedTop1Statements() {
		typedReads += strings.Count(stmt, "s.known_exploited")
	}
	if typedReads != 1 {
		t.Fatalf("typed s.known_exploited reads across the TOP-1 closed set = %d, want exactly the probe's 1", typedReads)
	}
	if !strings.Contains(insertWinnersKeyedTop1NarrowBatchSQL, "s.known_exploited") {
		t.Fatal("the TOP-1 probe no longer reads the typed column")
	}
	for name, stmt := range map[string]string{
		"winner select":          supplyChainImpactWinnerSelectSQL,
		"winner select supports": supplyChainImpactWinnerSelectFromSupportsSQL,
		"keyed streamed select":  winnersKeyedSelectSQL,
		"staged source batch":    stagedWinnersSourceBatchSQL,
		"staged operator batch":  stagedWinnersOperatorBatchSQL,
	} {
		if strings.Contains(stmt, "s.known_exploited") {
			t.Errorf("%s reads the typed known_exploited column: wide paths must derive it from the payload", name)
		}
	}
	if !strings.Contains(stagedWinnersSourceBatchSQL, supplyChainImpactKnownExploitedFillExpr("fact")+" AS known_exploited") {
		t.Fatal("the staged source batch does not derive known_exploited from the payload")
	}
}

// TestStagedBetterSourceKEVTierAndOperatorFrozen covers pick site 3.
func TestStagedBetterSourceKEVTierAndOperatorFrozen(t *testing.T) {
	t.Parallel()

	incumbent := StagedWinner{WinnerFactID: "fact-b", PriorityScore: 100, KnownExploited: false, HasPayloadFindingID: true}
	kev := StagedCandidateRow{FactID: "fact-z", PriorityScore: 100, KnownExploited: true, HasPayloadFindingID: false}
	if !stagedBetterSource(kev, incumbent) {
		t.Fatal("score-tied KEV candidate did not beat the non-KEV incumbent")
	}
	nonKEV := StagedCandidateRow{FactID: "fact-a", PriorityScore: 100, KnownExploited: false, HasPayloadFindingID: true}
	kevIncumbent := StagedWinner{WinnerFactID: "fact-b", PriorityScore: 100, KnownExploited: true, HasPayloadFindingID: false}
	if stagedBetterSource(nonKEV, kevIncumbent) {
		t.Fatal("non-KEV candidate displaced a KEV incumbent on the finding-id flag: KEV ranks first")
	}
	higherScore := StagedCandidateRow{FactID: "fact-z", PriorityScore: 101, KnownExploited: false}
	if !stagedBetterSource(higherScore, kevIncumbent) {
		t.Fatal("higher priority_score did not win: score ranks above KEV")
	}
	// Operator overrides differing only in known_exploited keep fact_id order.
	opIncumbent := StagedOverride{FactID: "fact-a", PriorityScore: 100, HasPayloadFindingID: false}
	opKEV := StagedCandidateRow{FactID: "fact-z", PriorityScore: 100, KnownExploited: true, HasPayloadFindingID: false}
	if stagedBetterOverride(opKEV, opIncumbent) {
		t.Fatal("operator override ranked by KEV: operator picks stay frozen")
	}
	opLower := StagedCandidateRow{FactID: "fact-0", PriorityScore: 100, KnownExploited: false, HasPayloadFindingID: false}
	if !stagedBetterOverride(opLower, StagedOverride{FactID: "fact-a", PriorityScore: 100}) {
		t.Fatal("operator fact_id ASC tiebreak changed")
	}
}
