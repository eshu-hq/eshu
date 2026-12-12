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
	errorClass      string
	effect          string
	errorCode       string
	operation       string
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
	*(dest[5].(*string)) = row.errorClass
	*(dest[6].(*string)) = row.effect
	*(dest[7].(*string)) = row.errorCode
	*(dest[8].(*string)) = row.operation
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
		errorClass  string
		effect      string
		errorCode   string
		operation   string
		want        GapKind
	}{
		{
			name:        "claim_budget_exhausted_is_unread",
			service:     "securityhub",
			warningKind: "loader_failed",
			errorClass:  "network_timeout",
			effect:      "loader-failed",
			errorCode:   "ClaimBudgetExhausted",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "throttled_loader_failed_is_unread",
			service:     "inspector2",
			warningKind: "loader_failed",
			errorClass:  "throttled",
			effect:      "loader-failed",
			errorCode:   "ThrottlingException",
			operation:   "Load",
			want:        GapUnread,
		},
		{
			name:        "findings_unavailable_permission_denied_is_unread",
			service:     "guardduty",
			warningKind: "permission_denied",
			errorClass:  "access_denied",
			effect:      "guardduty-findings-unavailable",
			errorCode:   "AccessDeniedException",
			operation:   "ListFindings",
			want:        GapUnread,
		},
		{
			name:        "inspector2_cap_truncated_is_capped",
			service:     "inspector2",
			warningKind: "loader_failed",
			errorClass:  "loader_error",
			effect:      "inspector2-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "securityhub_cap_truncated_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			errorClass:  "loader_error",
			effect:      "securityhub-findings-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "guardduty_cap_truncated_is_capped",
			service:     "guardduty",
			warningKind: "loader_failed",
			errorClass:  "loader_error",
			effect:      "guardduty-findings-cap-truncated",
			operation:   "ListFindings",
			want:        GapCapped,
		},
		{
			name:        "findings_pagination_cap_is_capped",
			service:     "securityhub",
			warningKind: "loader_failed",
			errorClass:  "loader_error",
			effect:      "pagination-cap-truncated",
			operation:   "GetFindings",
			want:        GapCapped,
		},
		{
			name:        "non_findings_pagination_cap_ignored",
			service:     "securityhub",
			warningKind: "loader_failed",
			errorClass:  "loader_error",
			effect:      "pagination-cap-truncated",
			operation:   "GetEnabledStandards",
			want:        GapNone,
		},
		{
			name:        "inspector2_posture_truncated_ignored",
			service:     "inspector2",
			warningKind: "loader_failed",
			errorClass:  "network_timeout",
			effect:      "posture-truncated",
			operation:   "ListFindings",
			want:        GapNone,
		},
		{
			name:        "securityhub_not_subscribed_is_not_subscribed",
			service:     "securityhub",
			warningKind: "service_skipped",
			errorClass:  "not_found",
			effect:      "securityhub-not-subscribed",
			errorCode:   "InvalidAccessException",
			operation:   "DescribeHub",
			want:        GapNotSubscribed,
		},
		{
			name:        "inspector2_not_subscribed_is_not_subscribed",
			service:     "inspector2",
			warningKind: "service_skipped",
			errorClass:  "not_found",
			effect:      "inspector2-not-subscribed",
			operation:   "BatchGetAccountStatus",
			want:        GapNotSubscribed,
		},
		{
			name:        "benign_metadata_denial_ignored",
			service:     "guardduty",
			warningKind: "permission_denied",
			errorClass:  "access_denied",
			effect:      "guardduty-detector-details-unavailable",
			operation:   "GetDetector",
			want:        GapNone,
		},
	}

	for _, tc := range classifyCases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := ClassifyWarningGap(tc.service, tc.warningKind, tc.errorClass, tc.effect, tc.errorCode, tc.operation)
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
				serviceKind: "securityhub", warningKind: "loader_failed", errorClass: "network_timeout",
				effect: "loader-failed", errorCode: "ClaimBudgetExhausted", operation: "Load",
			},
			// Duplicate capped warnings for two products on same scope-2 securityhub -> counts as 1 scope.
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "loader_failed", errorClass: "loader_error",
				effect: "securityhub-findings-cap-truncated", operation: "GetFindings",
			},
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "loader_failed", errorClass: "loader_error",
				effect: "securityhub-findings-cap-truncated", operation: "GetFindings",
			},
			// Inspector2 capped on scope-2 and scope-3 (legacy "inspector" token normalized to inspector2).
			{
				scopeID: "aws:222222222222:us-east-1:aws", accountID: "222222222222", region: "us-east-1",
				serviceKind: "inspector2", warningKind: "loader_failed", errorClass: "loader_error",
				effect: "inspector2-findings-cap-truncated", operation: "ListFindings",
			},
			{
				scopeID: "aws:333333333333:us-west-2:aws", accountID: "333333333333", region: "us-west-2",
				serviceKind: "inspector", warningKind: "loader_failed", errorClass: "loader_error",
				effect: "inspector2-findings-cap-truncated", operation: "ListFindings",
			},
			// Not subscribed on scope-4 securityhub.
			{
				scopeID: "aws:444444444444:us-east-1:aws", accountID: "444444444444", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "service_skipped", errorClass: "not_found",
				effect: "securityhub-not-subscribed", operation: "DescribeHub",
			},
			// Dedicated slice mismatch: guardduty slice must ignore securityhub warning.
			{
				scopeID: "aws:555555555555:us-east-1:guardduty", accountID: "555555555555", region: "us-east-1",
				serviceKind: "securityhub", warningKind: "service_skipped", errorClass: "not_found",
				effect: "securityhub-not-subscribed", operation: "DescribeHub",
			},
			// Account mismatch: foreign account warning on scope-6 must be ignored.
			{
				scopeID: "aws:666666666666:us-east-1:aws", accountID: "999999999999", region: "us-east-1",
				serviceKind: "guardduty", warningKind: "loader_failed", errorClass: "network_timeout",
				effect: "loader-failed", errorCode: "ClaimBudgetExhausted", operation: "Load",
			},
			// Posture-truncated on inspector2 must be ignored.
			{
				scopeID: "aws:777777777777:us-east-1:aws", accountID: "777777777777", region: "us-east-1",
				serviceKind: "inspector2", warningKind: "loader_failed", errorClass: "network_timeout",
				effect: "posture-truncated", operation: "ListFindings",
			},
			// Non-finding service trustedadvisor must be ignored.
			{
				scopeID: "aws:777777777777:us-east-1:aws", accountID: "777777777777", region: "us-east-1",
				serviceKind: "trustedadvisor", warningKind: "service_skipped", errorClass: "not_found",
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
		} {
			if !strings.Contains(sqlText, want) {
				t.Fatalf("%s SQL missing %q:\n%s", name, want, sqlText)
			}
		}
	}
	if !strings.Contains(ActiveWarningsScopedSQL, "s.scope_id = ANY($1::text[])") {
		t.Fatalf("ActiveWarningsScopedSQL missing scope_id = ANY($1::text[])")
	}
	if !strings.Contains(ActiveWarningsByAccountSQL, "split_part(s.scope_id, ':', 2) = $1") {
		t.Fatalf("ActiveWarningsByAccountSQL missing split_part account anchor")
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
