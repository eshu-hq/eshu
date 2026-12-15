// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"
)

func TestCanonicalCoverageState(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want CoverageState
		ok   bool
	}{
		{"covered", CoverageStateCovered, true},
		{" COVERED ", CoverageStateCovered, true},
		{"capped", CoverageStateCapped, true},
		{" Capped ", CoverageStateCapped, true},
		{"not_subscribed", CoverageStateNotSubscribed, true},
		{" NOT_SUBSCRIBED ", CoverageStateNotSubscribed, true},
		{"unread", CoverageStateUnread, true},
		{" Unread ", CoverageStateUnread, true},
		{"failed", CoverageStateFailed, true},
		{" FAILED ", CoverageStateFailed, true},
		{"", "", false},
		{"unknown", "", false},
		{"degraded", "", false},
	} {
		got, ok := CanonicalCoverageState(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("CanonicalCoverageState(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestReadMatrixServiceFilterAndHelpers(t *testing.T) {
	t.Parallel()

	if _, err := (&Store{}).ReadMatrix(context.Background(), MatrixFilter{}); err == nil {
		t.Fatal("(&Store{}).ReadMatrix expected error when reader is nil")
	}

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC)
	rows := []stubMatrixRow{
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", accountName: "zeta",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", accountName: "alpha",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t2, Valid: true},
		},
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "securityhub", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		{
			rowKind: "warning", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "securityhub", warningKind: "loader_failed",
			effect: "loader-failed", errorCode: "InternalFailure",
		},
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "invalid_outcome",
		},
		{
			rowKind: "unknown_kind", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "guardduty",
		},
	}

	got, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: rows}}).ReadMatrix(
		context.Background(),
		MatrixFilter{SourceService: "guardduty", AccountID: "111111111111", Region: "us-east-1"},
	)
	if err != nil {
		t.Fatalf("ReadMatrix(service=guardduty): %v", err)
	}
	if !got.ObservedData || got.ScopesTruncated || got.AttemptsTruncated || got.WarningsTruncated {
		t.Fatalf("unexpected flags: %+v", got)
	}
	wantRows := []MatrixRow{{
		AccountID:       "111111111111",
		AccountName:     "alpha",
		Region:          "us-east-1",
		SourceService:   "guardduty",
		CoverageState:   CoverageStateCovered,
		AttemptOutcome:  AttemptOutcomeSucceeded,
		LastAttemptedAt: t2.Format(time.RFC3339),
	}}
	if !reflect.DeepEqual(got.Rows, wantRows) {
		t.Fatalf("Rows = %+v, want %+v", got.Rows, wantRows)
	}

	// Non-matching service on active attempt or warning still marks ObservedData=true.
	gotOtherAttempt, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: rows[2:3]}}).ReadMatrix(
		context.Background(),
		MatrixFilter{SourceService: "guardduty"},
	)
	if err != nil || len(gotOtherAttempt.Rows) != 0 || !gotOtherAttempt.ObservedData {
		t.Fatalf("ReadMatrix(other attempt) = (%+v, %v)", gotOtherAttempt, err)
	}
	gotOtherWarning, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: rows[3:4]}}).ReadMatrix(
		context.Background(),
		MatrixFilter{SourceService: "guardduty"},
	)
	if err != nil || len(gotOtherWarning.Rows) != 0 || !gotOtherWarning.ObservedData {
		t.Fatalf("ReadMatrix(other warning) = (%+v, %v)", gotOtherWarning, err)
	}

	// matchMatrixRowScope fallback and rejection paths.
	if _, _, _, ok := matchMatrixRowScope("ec2", "aws:111111111111:us-east-1:aws", "111111111111", "us-east-1", "", ""); ok {
		t.Fatal("expected unknown service rejection")
	}
	if _, _, _, ok := matchMatrixRowScope("guardduty", "unparsed", "", "us-east-1", "", ""); ok {
		t.Fatal("expected empty effective account rejection")
	}
	if _, _, _, ok := matchMatrixRowScope("guardduty", "unparsed", "111111111111", "", "", ""); ok {
		t.Fatal("expected empty effective region rejection")
	}
	if _, _, _, ok := matchMatrixRowScope("guardduty", "aws:111111111111:us-east-1:aws", "111111111111", "us-east-1", "222222222222", ""); ok {
		t.Fatal("expected mismatched filterAccount rejection")
	}
	if _, _, _, ok := matchMatrixRowScope("guardduty", "aws:111111111111:us-east-1:aws", "111111111111", "us-east-1", "", "us-west-2"); ok {
		t.Fatal("expected mismatched filterRegion rejection")
	}

	// formatWarningNote, formatCellWarningSummary, and truncateWarningText branches.
	if got := formatWarningNote("loader_failed", "", "InternalFailure", ""); got != "loader_failed (InternalFailure)" {
		t.Fatalf("formatWarningNote(wk+ec) = %q", got)
	}
	if got := formatWarningNote("loader_failed", "", "", "boom"); got != "loader_failed: boom" {
		t.Fatalf("formatWarningNote(wk+msg) = %q", got)
	}
	if got := formatWarningNote("loader_failed", "", "", ""); got != "loader_failed" {
		t.Fatalf("formatWarningNote(wk) = %q", got)
	}
	if got := formatWarningNote("", "", "", "plain msg"); got != "plain msg" {
		t.Fatalf("formatWarningNote(msg) = %q", got)
	}
	if got := truncateWarningText("abcdef", 0); got != "abcdef" {
		t.Fatalf("truncateWarningText(max=0) = %q", got)
	}
	if got := truncateWarningText("abcdef", 3); got != "abc" {
		t.Fatalf("truncateWarningText(max=3) = %q", got)
	}
	if got := truncateWarningText("abcdef", 5); got != "ab..." {
		t.Fatalf("truncateWarningText(max=5) = %q", got)
	}
	if got := formatCellWarningSummary(map[string]int{"b": 2, "a": 2, "top": 1}); got != "top; a; b" {
		t.Fatalf("formatCellWarningSummary() = %q", got)
	}
	if got := formatCellWarningSummary(nil); got != "" {
		t.Fatalf("formatCellWarningSummary(nil) = %q", got)
	}
}

func TestMatrixAggregateRankingAndFallbacks(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		outcome AttemptOutcome
		want    int
	}{
		{AttemptOutcomeFailed, 3},
		{AttemptOutcomeDegraded, 2},
		{AttemptOutcomeSucceeded, 1},
		{AttemptOutcomeNotAttempted, 0},
	} {
		if got := attemptSeverityRank(tc.outcome); got != tc.want {
			t.Fatalf("attemptSeverityRank(%q) = %d, want %d", tc.outcome, got, tc.want)
		}
	}

	for _, tc := range []struct {
		class MatrixWarningClass
		want  int
	}{
		{MatrixWarningNotSubscribed, 1},
		{MatrixWarningFailed, 2},
		{MatrixWarningUnread, 3},
		{MatrixWarningCapped, 4},
		{MatrixWarningNone, 5},
	} {
		if got := warningClassRank(tc.class); got != tc.want {
			t.Fatalf("warningClassRank(%q) = %d, want %d", tc.class, got, tc.want)
		}
	}

	acc := &matrixCellAcc{}
	if state, outcome := resolveCellCoverageState(acc); state != CoverageStateUnread || outcome != AttemptOutcomeNotAttempted {
		t.Fatalf("resolveCellCoverageState(empty) = (%q, %q), want (%q, %q)", state, outcome, CoverageStateUnread, AttemptOutcomeNotAttempted)
	}
	acc.recordWarning(MatrixWarningNone, "ignored")
	acc.recordWarning(MatrixWarningCapped, "")
	acc.recordWarning(MatrixWarningCapped, "shared")
	acc.recordWarning(MatrixWarningFailed, "shared")
	if acc.hasNotSub || !acc.hasCapped || !acc.hasFailed {
		t.Fatalf("unexpected flags on acc: %+v", acc)
	}
	if rank := acc.warningNotes["shared"]; rank != warningClassRank(MatrixWarningFailed) {
		t.Fatalf("warningNotes[shared] = %d, want %d", rank, warningClassRank(MatrixWarningFailed))
	}
}
