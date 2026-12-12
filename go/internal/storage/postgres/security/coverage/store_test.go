// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubWarningRow struct {
	scopeID         string
	accountID       string
	region          string
	serviceKind     string
	warningKind     string
	effect          string
	errorCode       string
	operation       string
	stream          string
	scopesTruncated bool
}

type stubQueryer struct {
	rows      *stubRows
	err       error
	calls     int
	lastQuery string
	lastArgs  []any
}

func (q *stubQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.calls++
	q.lastQuery = query
	q.lastArgs = args
	if q.err != nil {
		return nil, q.err
	}
	if q.rows == nil {
		return &stubRows{}, nil
	}
	return q.rows, nil
}

type stubRows struct {
	data    []stubWarningRow
	idx     int
	scanErr error
	rowsErr error
	closed  bool
}

func (r *stubRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *stubRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	*(dest[0].(*string)) = row.scopeID
	*(dest[1].(*string)) = row.accountID
	*(dest[2].(*string)) = row.region
	*(dest[3].(*string)) = row.serviceKind
	*(dest[4].(*string)) = row.warningKind
	*(dest[5].(*string)) = row.effect
	*(dest[6].(*string)) = row.errorCode
	*(dest[7].(*string)) = row.operation
	*(dest[8].(*string)) = row.stream
	*(dest[9].(*bool)) = row.scopesTruncated
	return nil
}

func (r *stubRows) Err() error { return r.rowsErr }
func (r *stubRows) Close() error {
	r.closed = true
	return nil
}

func TestCanonicalFindingServiceAndClassifyWarningGap(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		raw  string
		want string
		ok   bool
	}{
		{"guardduty", "guardduty", true},
		{"SecurityHub", "securityhub", true},
		{"inspector2", "inspector2", true},
		{"inspector", "inspector2", true},
		{"trustedadvisor", "", false},
		{"trusted_advisor", "", false},
		{"ec2", "", false},
		{"gcp_scc", "", false},
	} {
		got, ok := CanonicalFindingService(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Fatalf("CanonicalFindingService(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}

	classifyCases := []struct {
		name        string
		service     string
		warningKind string
		effect      string
		errorCode   string
		operation   string
		stream      string
		want        GapKind
	}{
		{
			name:        "non_finding_service_ignored",
			service:     "ec2",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			want:        GapNone,
		},
		{
			name:        "claim_budget_exhausted_loader_failed_is_unread",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_alone_empty_effect_is_unread",
			service:     "guardduty",
			warningKind: "",
			effect:      "",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_load_op_without_loader_failed_effect_is_unread",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "claim-timeout",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "benign_standards_unavailable_with_claim_budget_exhausted_ignored",
			service:     "securityhub",
			warningKind: "permission_denied",
			effect:      "securityhub-standards-unavailable",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "throttled_loader_failed_is_unread",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "loader-failed",
			errorCode:   "ThrottlingException",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "loader_failed_empty_effect_is_unread",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "",
			errorCode:   "InternalError",
			operation:   "ListFindings",
			want:        GapUnread,
		},
		{
			name:        "findings_unavailable_permission_denied_is_unread",
			service:     "guardduty",
			warningKind: "permission_denied",
			effect:      "guardduty-findings-unavailable",
			errorCode:   "AccessDeniedException",
			operation:   "ListFindings",
			want:        GapUnread,
		},
		{
			name:        "account_status_unavailable_is_unread",
			service:     "inspector2",
			warningKind: "permission_denied",
			effect:      "inspector2-account-status-unavailable",
			errorCode:   "AccessDeniedException",
			operation:   "BatchGetAccountStatus",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_empty_effect_is_unread",
			service:     "guardduty",
			warningKind: "service_skipped",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_service_skipped_effect_is_unread",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "service-skipped",
			want:        GapUnread,
		},
		{
			name:        "service_skipped_unavailable_effect_is_unread",
			service:     "guardduty",
			warningKind: "service_skipped",
			effect:      "guardduty-service-unavailable",
			want:        GapUnread,
		},
		{
			name:        "benign_service_skipped_unknown_effect_ignored",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub-optional-standards-skipped",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "generic_findings_cap_truncated_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "findings-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "inspector2_cap_truncated_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "inspector2-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "securityhub_cap_truncated_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "securityhub-findings-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "guardduty_cap_truncated_is_capped",
			service:     "guardduty",
			warningKind: "loader_failed",
			effect:      "guardduty-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "findings_pagination_cap_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "findings_pagination_token_cycle_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "guardduty_list_detectors_pagination_cap_is_capped",
			service:     "guardduty",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListDetectors",
			want:        GapCapped,
		},
		{
			name:        "inspector2_posture_listfindings_pagination_cap_without_emission_stream_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListFindings",
			stream:      "",
			want:        GapNone,
		},
		{
			name:        "inspector2_posture_listfindings_pagination_token_cycle_without_emission_stream_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "ListFindings",
			stream:      "posture",
			want:        GapNone,
		},
		{
			name:        "inspector2_emission_listfindings_pagination_cap_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "ListFindings",
			stream:      "emission",
			want:        GapCapped,
		},
		{
			name:        "inspector2_emission_listfindings_pagination_token_cycle_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   "ListFindings",
			stream:      "Emission",
			want:        GapCapped,
		},
		{
			name:        "non_findings_pagination_cap_ignored",
			service:     "securityhub",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "inspector2_posture_truncated_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "posture-truncated",
			operation:   "ListFindings",
			want:        GapNone,
		},
		{
			name:        "inspector2_finding_aggregations_unavailable_ignored",
			service:     "inspector2",
			warningKind: "permission_denied",
			effect:      "inspector2-finding-aggregations-unavailable",
			operation:   "ListFindingAggregations",
			want:        GapNone,
		},
		{
			name:        "securityhub_not_subscribed_is_not_subscribed",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub-not-subscribed",
			errorCode:   "InvalidAccessException",
			operation:   "DescribeHub",
			want:        GapNotSubscribed,
		},
		{
			name:        "inspector2_not_subscribed_is_not_subscribed",
			service:     "inspector2",
			warningKind: "service_skipped",
			effect:      "inspector2-not-subscribed",
			operation:   "BatchGetAccountStatus",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_exact_hyphen_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "not-subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_exact_underscore_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "not_subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "not_subscribed_prefixed_underscore_form",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      "securityhub_not_subscribed",
			want:        GapNotSubscribed,
		},
		{
			name:        "benign_metadata_denial_ignored",
			service:     "guardduty",
			warningKind: "permission_denied",
			effect:      "guardduty-detector-details-unavailable",
			operation:   "GetDetector",
			want:        GapNone,
		},
		{
			name:        "mixed_case_whitespace_effect_not_subscribed",
			service:     "securityhub",
			warningKind: "service_skipped",
			effect:      " SECURITYHUB-NOT-SUBSCRIBED ",
			want:        GapNotSubscribed,
		},
		{
			name:        "mixed_case_whitespace_effect_loader_failed",
			service:     "securityhub",
			warningKind: "",
			effect:      " LOADER-FAILED ",
			want:        GapUnread,
		},
		{
			name:        "mixed_case_whitespace_warning_kind_service_skipped",
			service:     "guardduty",
			warningKind: " SERVICE_SKIPPED ",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "mixed_case_whitespace_warning_kind_loader_failed",
			service:     "inspector2",
			warningKind: " LOADER_FAILED ",
			effect:      "",
			want:        GapUnread,
		},
		{
			name:        "whitespace_padded_emission_stream_and_uppercase_pagination_op",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-cap-truncated",
			operation:   " LISTFINDINGS ",
			stream:      " emission ",
			want:        GapCapped,
		},
		{
			name:        "whitespace_padded_uppercase_emission_stream_and_lowercase_op",
			service:     "inspector2",
			warningKind: "loader_failed",
			effect:      "pagination-token-cycle",
			operation:   " listfindings ",
			stream:      " EMISSION ",
			want:        GapCapped,
		},
		{
			name:        "claim_budget_exhausted_lowercase_trimmed_load_op",
			service:     "securityhub",
			warningKind: "",
			effect:      "claim-timeout",
			errorCode:   " ClaimBudgetExhausted ",
			operation:   " load ",
			want:        GapUnread,
		},
		{
			name:        "claim_budget_exhausted_uppercase_trimmed_load_op",
			service:     "securityhub",
			warningKind: "",
			effect:      "claim-timeout",
			errorCode:   " CLAIMBUDGETEXHAUSTED ",
			operation:   " LOAD ",
			want:        GapUnread,
		},
	}

	for _, tc := range classifyCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyWarningGap(tc.service, tc.warningKind, tc.effect, tc.errorCode, tc.operation, tc.stream)
			if got != tc.want {
				t.Fatalf("ClassifyWarningGap() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestStoreSummarizeGapsAggregationIsolationAndDeduplication(t *testing.T) {
	t.Parallel()

	if NewStore(nil) != nil {
		t.Fatal("NewStore(nil) != nil")
	}
	if _, err := (*Store)(nil).SummarizeGaps(context.Background(), Filter{}); err == nil {
		t.Fatal("nil Store expected error")
	}

	// Empty scoped grant and non-AWS source_service short-circuit with zero queries.
	qShort := &stubQueryer{}
	storeShort := NewStore(qShort)
	if _, err := storeShort.SummarizeGaps(context.Background(), Filter{Scoped: true}); err != nil {
		t.Fatalf("empty scoped grant error: %v", err)
	}
	if _, err := storeShort.SummarizeGaps(context.Background(), Filter{SourceService: "gcp_scc"}); err != nil {
		t.Fatalf("non-aws source_service error: %v", err)
	}
	if qShort.calls != 0 {
		t.Fatalf("short-circuit paths ran %d queries, want 0", qShort.calls)
	}

	seedRows := func() []stubWarningRow {
		return []stubWarningRow{
			// Unread (ClaimBudgetExhausted) on scope-1 securityhub.
			{
				scopeID: "aws:111111111111:us-east-1:aws", accountID: "111111111111", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "loader_failed",
				effect: "loader-failed", errorCode: "ClaimBudgetExhausted", operation: "Load",
			},
			// Duplicate capped warnings for two products on same scope-2 securityhub -> counts as 1 scope.
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "loader_failed",
				effect: "securityhub-findings-cap-truncated", operation: "GetFindings",
			},
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "loader_failed",
				effect: "securityhub-findings-cap-truncated", operation: "GetFindings",
			},
			// Inspector2 capped on scope-2 and scope-3 (legacy "inspector" token normalized to inspector2).
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "inspector2", warningKind: "loader_failed",
				effect: "inspector2-findings-cap-truncated", operation: "ListFindings",
			},
			{
				scopeID: "aws:333333333333:us-west-2:aws", accountID: "333333333333", region: "us-west-2",
				serviceKind: "inspector", warningKind: "loader_failed",
				effect: "pagination-cap-truncated", operation: "ListFindings", stream: "emission",
			},
			// Inspector2 posture pagination cap (no emission stream) must be ignored.
			{
				scopeID: "aws:888888888888:us-east-1:aws", accountID: "888888888888", region: "us-east-1",
				serviceKind: "inspector2", warningKind: "loader_failed",
				effect: "pagination-cap-truncated", operation: "ListFindings",
			},
			// Not subscribed on scope-4 securityhub.
			{
				scopeID: "aws:444444444444:us-east-1:aws", accountID: "444444444444", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "service_skipped",
				effect: "securityhub-not-subscribed", operation: "DescribeHub",
			},
			// Dedicated slice mismatch: guardduty slice must ignore securityhub warning.
			{
				scopeID: "aws:555555555555:us-east-1:guardduty", accountID: "555555555555", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "service_skipped",
				effect: "securityhub-not-subscribed", operation: "DescribeHub",
			},
			// Account mismatch: foreign account warning on scope-6 must be ignored.
			{
				scopeID: "aws:666666666666:us-east-1:aws", accountID: "999999999999", region: "us-east-1",
				serviceKind: "guardduty", warningKind: "loader_failed",
				effect: "loader-failed", errorCode: "ClaimBudgetExhausted", operation: "Load",
			},
			// Posture-truncated on inspector2 must be ignored.
			{
				scopeID: "aws:777777777777:us-east-1:aws", accountID: "777777777777", region: "us-east-1",
				serviceKind: "inspector2", warningKind: "loader_failed",
				effect: "posture-truncated", operation: "ListFindings",
			},
			// Non-finding service trustedadvisor must be ignored.
			{
				scopeID: "aws:777777777777:us-east-1:aws", accountID: "777777777777", region: "us-east-1",
				serviceKind: "trustedadvisor", warningKind: "service_skipped",
				effect: "trustedadvisor-not-subscribed",
			},
			// Truncation sentinel row.
			{scopesTruncated: true},
		}
	}

	// Unfiltered query aggregates all valid finding-service gaps.
	rowsAll := &stubRows{data: seedRows()}
	qAll := &stubQueryer{rows: rowsAll}
	got, err := NewStore(qAll).SummarizeGaps(context.Background(), Filter{})
	if err != nil {
		t.Fatalf("SummarizeGaps(all): %v", err)
	}
	if !rowsAll.closed {
		t.Fatal("expected rows.Close() to be called")
	}
	if qAll.lastQuery != ActiveWarningsAllSQL {
		t.Fatal("expected ActiveWarningsAllSQL for unfiltered unscoped call")
	}
	if gotLimit := qAll.lastArgs[len(qAll.lastArgs)-1]; gotLimit != MaxWarningsPerScope+1 {
		t.Fatalf("ActiveWarningsAllSQL warning limit arg = %v, want %d", gotLimit, MaxWarningsPerScope+1)
	}
	want := GapSummary{
		UnreadByService:        map[string]int{"securityhub": 1},
		CappedByService:        map[string]int{"inspector2": 2, "securityhub": 1},
		NotSubscribedByService: map[string]int{"securityhub": 1},
		ScopesTruncated:        true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SummarizeGaps(all) = %+v, want %+v", got, want)
	}

	// Source-service isolation: guardduty sees zero securityhub/inspector2 gaps.
	qGD := &stubQueryer{rows: &stubRows{data: seedRows()}}
	gotGD, err := NewStore(qGD).SummarizeGaps(context.Background(), Filter{SourceService: "guardduty"})
	if err != nil {
		t.Fatalf("SummarizeGaps(guardduty): %v", err)
	}
	if len(gotGD.UnreadByService) != 0 || len(gotGD.CappedByService) != 0 || len(gotGD.NotSubscribedByService) != 0 {
		t.Fatalf("guardduty filter leaked unrelated warnings: %+v", gotGD)
	}

	// Account-filtered unscoped query selects ActiveWarningsByAccountSQL.
	qAcct := &stubQueryer{rows: &stubRows{data: seedRows()}}
	gotAcct, err := NewStore(qAcct).SummarizeGaps(context.Background(), Filter{AccountID: "222222222222"})
	if err != nil {
		t.Fatalf("SummarizeGaps(account): %v", err)
	}
	if qAcct.lastQuery != ActiveWarningsByAccountSQL {
		t.Fatal("expected ActiveWarningsByAccountSQL for account-filtered unscoped call")
	}
	if gotLimit := qAcct.lastArgs[len(qAcct.lastArgs)-1]; gotLimit != MaxWarningsPerScope+1 {
		t.Fatalf("ActiveWarningsByAccountSQL warning limit arg = %v, want %d", gotLimit, MaxWarningsPerScope+1)
	}
	if !reflect.DeepEqual(gotAcct.CappedByService, map[string]int{"inspector2": 1, "securityhub": 1}) {
		t.Fatalf("account filter CappedByService = %+v", gotAcct.CappedByService)
	}

	// Scoped query selects ActiveWarningsScopedSQL.
	qScoped := &stubQueryer{rows: &stubRows{}}
	if _, err := NewStore(qScoped).SummarizeGaps(context.Background(), Filter{
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:111111111111:us-east-1:aws"},
	}); err != nil {
		t.Fatalf("SummarizeGaps(scoped): %v", err)
	}
	if qScoped.lastQuery != ActiveWarningsScopedSQL {
		t.Fatal("expected ActiveWarningsScopedSQL for scoped call")
	}
	if gotLimit := qScoped.lastArgs[len(qScoped.lastArgs)-1]; gotLimit != MaxWarningsPerScope+1 {
		t.Fatalf("ActiveWarningsScopedSQL warning limit arg = %v, want %d", gotLimit, MaxWarningsPerScope+1)
	}
}

func TestStoreSummarizeGapsRegionPostFilterAndAWSGlobal(t *testing.T) {
	t.Parallel()

	rows := []stubWarningRow{
		// Matching payload region on regional scope -> included.
		{
			scopeID: "aws:111111111111:us-east-1:aws", accountID: "111111111111", region: "us-east-1",
			serviceKind: "securityhub", warningKind: "loader_failed", effect: "loader-failed",
		},
		// Empty payload region falls back to matching scope region -> included.
		{
			scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "",
			serviceKind: "guardduty", warningKind: "loader_failed", effect: "loader-failed",
		},
		// aws-global scope with matching payload region -> included.
		{
			scopeID: "aws:333333333333:aws-global:aws", accountID: "333333333333", region: "us-east-1",
			serviceKind: "inspector2", warningKind: "loader_failed", effect: "inspector2-findings-cap-truncated",
		},
		// aws-global scope with non-matching payload region -> excluded.
		{
			scopeID: "aws:444444444444:aws-global:aws", accountID: "444444444444", region: "eu-west-1",
			serviceKind: "inspector2", warningKind: "loader_failed", effect: "inspector2-findings-cap-truncated",
		},
		// aws-global scope with empty payload region falls back to aws-global != us-east-1 -> excluded.
		{
			scopeID: "aws:555555555555:aws-global:aws", accountID: "555555555555", region: "",
			serviceKind: "securityhub", warningKind: "loader_failed", effect: "loader-failed",
		},
		// Non-matching payload region on regional scope -> excluded.
		{
			scopeID: "aws:666666666666:us-west-2:aws", accountID: "666666666666", region: "us-west-2",
			serviceKind: "guardduty", warningKind: "loader_failed", effect: "loader-failed",
		},
		// Empty payload region on non-matching regional scope -> excluded.
		{
			scopeID: "aws:777777777777:us-west-2:aws", accountID: "777777777777", region: "",
			serviceKind: "guardduty", warningKind: "loader_failed", effect: "loader-failed",
		},
	}

	got, err := NewStore(&stubQueryer{rows: &stubRows{data: rows}}).SummarizeGaps(context.Background(), Filter{Region: "us-east-1"})
	if err != nil {
		t.Fatalf("SummarizeGaps(region=us-east-1): %v", err)
	}
	want := GapSummary{
		UnreadByService: map[string]int{"guardduty": 1, "securityhub": 1},
		CappedByService: map[string]int{"inspector2": 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("SummarizeGaps(region=us-east-1) = %+v, want %+v", got, want)
	}
}

func TestStoreSummarizeGapsPerScopeWarningsTruncation(t *testing.T) {
	t.Parallel()

	makeRows := func(n int) []stubWarningRow {
		out := make([]stubWarningRow, 0, n)
		for i := 0; i < n; i++ {
			row := stubWarningRow{
				scopeID:     "aws:111111111111:us-east-1:aws",
				accountID:   "111111111111",
				region:      "us-east-1",
				serviceKind: "guardduty",
				warningKind: "permission_denied",
				effect:      "guardduty-detector-details-unavailable",
				operation:   "GetDetector",
			}
			// Put a real gap on the 65th probe row to verify only the first
			// MaxWarningsPerScope rows are processed while WarningsTruncated flips true.
			if i == MaxWarningsPerScope {
				row.serviceKind = "securityhub"
				row.warningKind = "loader_failed"
				row.effect = "loader-failed"
			}
			out = append(out, row)
		}
		return out
	}

	gotExact, err := NewStore(&stubQueryer{rows: &stubRows{data: makeRows(MaxWarningsPerScope)}}).SummarizeGaps(context.Background(), Filter{})
	if err != nil {
		t.Fatalf("SummarizeGaps(64 rows): %v", err)
	}
	if gotExact.WarningsTruncated {
		t.Fatalf("WarningsTruncated = true at exact cap (%d), want false", MaxWarningsPerScope)
	}

	gotOver, err := NewStore(&stubQueryer{rows: &stubRows{data: makeRows(MaxWarningsPerScope + 1)}}).SummarizeGaps(context.Background(), Filter{})
	if err != nil {
		t.Fatalf("SummarizeGaps(65 rows): %v", err)
	}
	if !gotOver.WarningsTruncated {
		t.Fatalf("WarningsTruncated = false at cap+1 (%d), want true", MaxWarningsPerScope+1)
	}
	if len(gotOver.UnreadByService) != 0 {
		t.Fatalf("probe row beyond MaxWarningsPerScope should not be classified; got UnreadByService=%+v", gotOver.UnreadByService)
	}
}

func TestStoreSQLIndexAndErrorWrappingPins(t *testing.T) {
	t.Parallel()

	for name, sqlText := range map[string]string{
		"scoped":     ActiveWarningsScopedSQL,
		"by_account": ActiveWarningsByAccountSQL,
		"all":        ActiveWarningsAllSQL,
	} {
		for _, want := range []string{
			"fact_kind = 'aws_warning'",
			"is_tombstone = FALSE",
			"source_system = 'aws'",
			"active_generation_id IS NOT NULL",
			"JOIN LATERAL",
			"LOWER(split_part(s.scope_id, ':', 4)) NOT IN ('config', 'health', 'trustedadvisor', 'trusted_advisor', 'organizations', 'org')",
			"'aws-global'",
			"fr.payload->'attributes'->>'stream'",
		} {
			if !strings.Contains(sqlText, want) {
				t.Fatalf("%s SQL missing %q:\n%s", name, want, sqlText)
			}
		}
		if strings.Contains(sqlText, "error_class") {
			t.Fatalf("%s SQL still selects unused error_class:\n%s", name, sqlText)
		}
	}
	if !strings.Contains(ActiveWarningsScopedSQL, "s.scope_id = ANY($1::text[])") {
		t.Fatalf("ActiveWarningsScopedSQL missing scope_id = ANY($1::text[])")
	}
	if !strings.Contains(ActiveWarningsScopedSQL, "split_part(s.scope_id, ':', 3) IN ($3, 'aws-global')") {
		t.Fatalf("ActiveWarningsScopedSQL missing aws-global region pre-filter")
	}
	if !strings.Contains(ActiveWarningsByAccountSQL, "split_part(s.scope_id, ':', 2) = $1") {
		t.Fatalf("ActiveWarningsByAccountSQL missing split_part account anchor")
	}
	if !strings.Contains(ActiveWarningsByAccountSQL, "split_part(s.scope_id, ':', 3) IN ($2, 'aws-global')") {
		t.Fatalf("ActiveWarningsByAccountSQL missing aws-global region pre-filter")
	}
	if !strings.Contains(ActiveWarningsAllSQL, "split_part(s.scope_id, ':', 3) IN ($1, 'aws-global')") {
		t.Fatalf("ActiveWarningsAllSQL missing aws-global region pre-filter")
	}

	queryErr := errors.New("pg down")
	if _, err := NewStore(&stubQueryer{err: queryErr}).SummarizeGaps(context.Background(), Filter{}); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryErr)
	}
	scanErr := errors.New("scan mismatch")
	if _, err := NewStore(&stubQueryer{rows: &stubRows{data: []stubWarningRow{{}}, scanErr: scanErr}}).SummarizeGaps(context.Background(), Filter{}); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}
	iterErr := errors.New("iter reset")
	if _, err := NewStore(&stubQueryer{rows: &stubRows{rowsErr: iterErr}}).SummarizeGaps(context.Background(), Filter{}); !errors.Is(err, iterErr) {
		t.Fatalf("rows.Err = %v, want wrapped %v", err, iterErr)
	}
}
