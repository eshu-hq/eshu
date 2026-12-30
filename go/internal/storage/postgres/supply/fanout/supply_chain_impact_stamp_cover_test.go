// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout_test

import (
	"strconv"
	"strings"
	"testing"

	reducerqueue "github.com/eshu-hq/eshu/go/internal/storage/postgres/queue/reducer"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
	supplyfanout "github.com/eshu-hq/eshu/go/internal/storage/postgres/supply/fanout"
)

// TestFanOutCoverRuleIsSharedByThePrefilterAndTheReopen pins the #10972
// lockstep from the shipped constants: the prefilter and the reopen render the
// one cover rule, the attempt arm is the claim's own non-counting predicate,
// and the merge reads the Go stamp cap and byte order.
func TestFanOutCoverRuleIsSharedByThePrefilterAndTheReopen(t *testing.T) {
	t.Parallel()

	checks := []struct {
		name, text, want string
	}{
		{"prefilter cover rule", supplyfanout.FindQueuedSupplyChainImpactHoldersQuery(), "HAVING bool_and(" + supplyfanout.FanOutQueuedRowCoversSQL("$2::jsonb", "$3::boolean") + ")"},
		{"reopen queued widen", supplyfanout.ReopenSupplyChainImpactHolderQuery(), supplyfanout.FanOutQueuedRowCoversSQL("$5::jsonb", "$6::boolean")},
		{"reopen flagged widen", supplyfanout.ReopenSupplyChainImpactHolderQuery(), supplyfanout.FanOutStampCoversSQL(supplyfanout.FanOutStampSQL, "$5::jsonb", "$6::boolean")},
		{"reopen merge", supplyfanout.ReopenSupplyChainImpactHolderQuery(), supplyfanout.FanOutMergedStampSQL("$3::jsonb", "$5::jsonb", "$6::boolean")},
		{"claim attempt arithmetic", supplyfanout.FanOutQueuedRowCoversSQL("$2", "$3"), reducerqueue.ReducerNonCountingFailureClassPredicateSQL("work")},
		{"claim uses the same predicate", reducerqueue.ReducerClaimAttemptCountCaseSQL(), reducerqueue.ReducerNonCountingFailureClassPredicateSQL("work")},
		{"merge cap from the Go constant", supplyfanout.FanOutMergedStampSQL("$3", "$5", "$6"), "count(*) > " + strconv.Itoa(supplychaincore.FanOutOriginCVEIDCap) + " "},
		{"merge byte order", supplyfanout.FanOutMergedStampSQL("$3", "$5", "$6"), `ORDER BY merged.id COLLATE "C"`},
		{"merge reads the locked row", supplyfanout.FanOutMergedStampSQL("$3", "$5", "$6"), supplyfanout.FanOutStampSQL},
		// Amendment 1: one fragment carries the absent-stamp rule for both the
		// cover rule and the merge, so it flips with one edit.
		{"merge reads the absent rule", supplyfanout.FanOutMergedStampSQL("$3", "$5", "$6"), "WHEN " + supplyfanout.FanOutStampAbsentSQL(supplyfanout.FanOutStampSQL) + " THEN $3"},
		{"cover reads the absent rule", supplyfanout.FanOutStampUnboundedSQL(supplyfanout.FanOutStampSQL), "WHEN " + supplyfanout.FanOutStampAbsentSQL(supplyfanout.FanOutStampSQL) + " THEN TRUE"},
	}
	for _, check := range checks {
		if !strings.Contains(check.text, check.want) {
			t.Errorf("%s: shipped text does not contain %q", check.name, check.want)
		}
	}
	// Seeded violation: a prefilter whose attempt arm drops the claim's
	// non-counting predicate must fail the same containment check.
	drifted := strings.Replace(supplyfanout.FindQueuedSupplyChainImpactHoldersQuery(), reducerqueue.ReducerNonCountingFailureClassPredicateSQL("work"), "(FALSE)", 1)
	if drifted == supplyfanout.FindQueuedSupplyChainImpactHoldersQuery() ||
		strings.Contains(drifted, "HAVING bool_and("+supplyfanout.FanOutQueuedRowCoversSQL("$2::jsonb", "$3::boolean")+")") {
		t.Error("a drifted attempt arm still passes the cover-rule check: the guard is inert")
	}
	// The merge must never read the target CTE's snapshot.
	if strings.Contains(supplyfanout.FanOutMergedStampSQL("$3", "$5", "$6"), "target.") {
		t.Error("the stamp merge reads the target CTE snapshot instead of the locked row")
	}
	// The widen arms must not move the claim order: updated_at is written only
	// for rows returned to pending or newly flagged.
	if !strings.Contains(supplyfanout.ReopenSupplyChainImpactHolderQuery(), "WHEN "+supplyfanout.ReopenSupplyChainImpactToPending+" OR "+supplyfanout.ReopenSupplyChainImpactSetsFlag+" THEN $2\n            ELSE work.updated_at") {
		t.Error("the reopen no longer guards updated_at to reopened and newly flagged rows")
	}
}

// TestFanOutReopenPinsWatermarkJoinAndShadowSelect is the hermetic guard for
// the #11613 holder watermark: the reopen must read the scope pass state
// through the watermark LEFT JOIN and report the shadow predicate, while the
// row lock stays on the work row only. A future edit that drops the join or
// the select fails here without needing a live database.
func TestFanOutReopenPinsWatermarkJoinAndShadowSelect(t *testing.T) {
	t.Parallel()

	const watermarkJoin = "LEFT JOIN supply_chain_impact_scope_pass_state AS wm"
	if !strings.Contains(supplyfanout.ReopenSupplyChainImpactHolderQuery(), watermarkJoin) {
		t.Errorf("the reopen no longer probes the holder watermark: %q missing", watermarkJoin)
	}
	if !strings.Contains(supplyfanout.ReopenSupplyChainImpactHolderQuery(), supplyfanout.ReopenShadowedSQL+" AS shadowed") {
		t.Error("the reopen no longer reports the shadow predicate: reopenShadowedSQL AS shadowed missing")
	}
	if !strings.Contains(supplyfanout.ReopenSupplyChainImpactHolderQuery(), "FOR NO KEY UPDATE OF work") {
		t.Error("the reopen lost its work-row lock")
	}
	if strings.Contains(supplyfanout.ReopenSupplyChainImpactHolderQuery(), "FOR NO KEY UPDATE OF wm") {
		t.Error("the reopen locks the watermark row: the probe must stay lock-free")
	}
	// Seeded violation: a reopen whose watermark join was dropped must fail
	// the same containment check, so the guard is not inert.
	drifted := strings.Replace(supplyfanout.ReopenSupplyChainImpactHolderQuery(), watermarkJoin, "", 1)
	if drifted == supplyfanout.ReopenSupplyChainImpactHolderQuery() || strings.Contains(drifted, watermarkJoin) {
		t.Error("a reopen without the watermark join still passes the guard: the guard is inert")
	}
}

// TestFanOutChangeArgs pins the bind values for a fan-out's stamp set: a
// bounded set binds as its jsonb array, and an empty or sentinel set binds as
// unbounded with an empty array, so no cover arm reads NULL.
func TestFanOutChangeArgs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		in          []string
		wantCVEs    string
		wantBounded bool
	}{
		{"nil", nil, "[]", false},
		{"empty", []string{}, "[]", false},
		{"sentinel", []string{supplychaincore.FanOutStampSentinel}, "[]", false},
		{"bounded", []string{"CVE-1", "CVE-2"}, `["CVE-1","CVE-2"]`, true},
	}
	for _, tc := range cases {
		cves, bounded, err := supplyfanout.FanOutChangeArgs(tc.in)
		if err != nil || cves != tc.wantCVEs || bounded != tc.wantBounded {
			t.Errorf("%s: fanOutChangeArgs = %q %v %v, want %q %v", tc.name, cves, bounded, err, tc.wantCVEs, tc.wantBounded)
		}
	}
}

// TestClassifyHolderReopenNamesAStampWiden pins the outcome mapping: a
// rewritten queued row, or a rewritten in-flight row whose flag was already
// on, is stamp_widened; a rewritten in-flight row whose flag was off is
// replay_flagged; and stamp_widened ranks above pending_noop.
func TestClassifyHolderReopenNamesAStampWiden(t *testing.T) {
	t.Parallel()

	cases := []struct {
		prior      string
		postStatus string
		rewritten  bool
		priorFlag  bool
		want       supplychaincore.FanOutOutcome
	}{
		{"pending", "pending", true, false, supplychaincore.FanOutStampWidened},
		{"retrying", "retrying", true, false, supplychaincore.FanOutStampWidened},
		{"pending", "pending", false, false, supplychaincore.FanOutPendingNoop},
		{"claimed", "claimed", true, true, supplychaincore.FanOutStampWidened},
		{"running", "running", true, true, supplychaincore.FanOutStampWidened},
		{"claimed", "claimed", true, false, supplychaincore.FanOutReplayFlagged},
		{"claimed", "claimed", false, true, supplychaincore.FanOutPendingNoop},
		{"succeeded", "pending", true, false, supplychaincore.FanOutReopened},
		{"dead_letter", "pending", true, false, supplychaincore.FanOutDeadLetterReopened},
		{"dead_letter", "dead_letter", true, false, supplychaincore.FanOutDeadLetterSkipped},
		{"dead_letter", "dead_letter", false, false, supplychaincore.FanOutDeadLetterSkipped},
	}
	for _, tc := range cases {
		if got := supplyfanout.ClassifyHolderReopen(tc.prior, tc.postStatus, tc.rewritten, tc.priorFlag, "", false).Outcome; got != tc.want {
			t.Errorf("classify(%s->%s, rewritten=%v, flag=%v) = %q, want %q", tc.prior, tc.postStatus, tc.rewritten, tc.priorFlag, got, tc.want)
		}
	}
	if got := supplyfanout.ClassifyHolderReopen("succeeded", "pending", true, false, "", true).Outcome; got != supplychaincore.FanOutShadowWouldSkip {
		t.Errorf("classify(succeeded->pending, rewritten, shadowed) = %q, want shadow_would_skip", got)
	}
	if got := supplyfanout.ClassifyHolderReopen("pending", "pending", true, false, "", true).Outcome; got != supplychaincore.FanOutStampWidened {
		t.Errorf("classify(pending->pending, rewritten, shadowed) = %q, want stamp_widened: the shadow flag never fires off the succeeded arm", got)
	}
	if supplyfanout.ReopenRank(supplychaincore.FanOutShadowWouldSkip) <= supplyfanout.ReopenRank(supplychaincore.FanOutDeadLetterReopened) {
		t.Error("shadow_would_skip must rank above dead_letter_reopened")
	}
	if supplyfanout.ReopenRank(supplychaincore.FanOutShadowWouldSkip) >= supplyfanout.ReopenRank(supplychaincore.FanOutReopened) {
		t.Error("a genuine reopen must outrank a would-skip shadow")
	}
	if supplyfanout.ReopenRank(supplychaincore.FanOutStampWidened) <= supplyfanout.ReopenRank(supplychaincore.FanOutPendingNoop) {
		t.Error("stamp_widened must rank above pending_noop")
	}
	if supplyfanout.ReopenRank(supplychaincore.FanOutStampWidened) >= supplyfanout.ReopenRank(supplychaincore.FanOutReplayFlagged) {
		t.Error("a flag must outrank a stamp widen")
	}
}
