// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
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
	*dest[0].(*string) = row.scopeID
	*dest[1].(*string) = row.accountID
	*dest[2].(*string) = row.region
	*dest[3].(*string) = row.serviceKind
	*dest[4].(*string) = row.warningKind
	*dest[5].(*string) = row.effect
	*dest[6].(*string) = row.errorCode
	*dest[7].(*string) = row.operation
	*dest[8].(*string) = row.stream
	*dest[9].(*bool) = row.scopesTruncated
	return nil
}

func (r *stubRows) Err() error { return r.rowsErr }
func (r *stubRows) Close() error {
	r.closed = true
	return nil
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
	wantAllArgs := []any{"", MaxScopes + 1, MaxScopes, MaxWarningsPerScope + 1}
	if !reflect.DeepEqual(qAll.lastArgs, wantAllArgs) {
		t.Fatalf("ActiveWarningsAllSQL args = %v, want %v", qAll.lastArgs, wantAllArgs)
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
	wantAcctArgs := []any{"222222222222", "", MaxScopes + 1, MaxScopes, MaxWarningsPerScope + 1}
	if !reflect.DeepEqual(qAcct.lastArgs, wantAcctArgs) {
		t.Fatalf("ActiveWarningsByAccountSQL args = %v, want %v", qAcct.lastArgs, wantAcctArgs)
	}
	if !reflect.DeepEqual(gotAcct.CappedByService, map[string]int{"inspector2": 1, "securityhub": 1}) {
		t.Fatalf("account filter CappedByService = %+v", gotAcct.CappedByService)
	}

	// Scoped query selects ActiveWarningsScopedSQL.
	qScoped := &stubQueryer{rows: &stubRows{}}
	if _, err := NewStore(qScoped).SummarizeGaps(context.Background(), Filter{
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:111111111111:us-east-1:aws"},
		AccountID:       "111111111111",
		Region:          "us-east-1",
	}); err != nil {
		t.Fatalf("SummarizeGaps(scoped): %v", err)
	}
	if qScoped.lastQuery != ActiveWarningsScopedSQL {
		t.Fatal("expected ActiveWarningsScopedSQL for scoped call")
	}
	wantScopedArgs := []any{
		array.StringArray([]string{"aws:111111111111:us-east-1:aws"}),
		"111111111111", "us-east-1", MaxScopes + 1, MaxScopes, MaxWarningsPerScope + 1,
	}
	if !reflect.DeepEqual(qScoped.lastArgs, wantScopedArgs) {
		t.Fatalf("ActiveWarningsScopedSQL args = %v, want %v", qScoped.lastArgs, wantScopedArgs)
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
