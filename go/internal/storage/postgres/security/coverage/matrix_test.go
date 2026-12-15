// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coverage

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/array"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubMatrixRow struct {
	rowKind        string
	scopeID        string
	accountID      string
	accountName    string
	region         string
	serviceKind    string
	attemptOutcome string
	observedAt     sql.NullTime
	warningKind    string
	effect         string
	errorCode      string
	operation      string
	stream         string
	message        string
	scopeTruncated bool
}

type stubMatrixQueryer struct {
	rows      *stubMatrixRows
	err       error
	calls     int
	lastQuery string
	lastArgs  []any
}

func (q *stubMatrixQueryer) QueryContext(_ context.Context, query string, args ...any) (db.Rows, error) {
	q.calls++
	q.lastQuery = query
	q.lastArgs = args
	if q.err != nil {
		return nil, q.err
	}
	if q.rows == nil {
		return &stubMatrixRows{}, nil
	}
	return q.rows, nil
}

type stubMatrixRows struct {
	data    []stubMatrixRow
	idx     int
	scanErr error
	rowsErr error
	closed  bool
}

func (r *stubMatrixRows) Next() bool {
	if r.idx >= len(r.data) {
		return false
	}
	r.idx++
	return true
}

func (r *stubMatrixRows) Scan(dest ...any) error {
	if r.scanErr != nil {
		return r.scanErr
	}
	row := r.data[r.idx-1]
	*dest[0].(*string) = row.rowKind
	*dest[1].(*string) = row.scopeID
	*dest[2].(*string) = row.accountID
	*dest[3].(*string) = row.accountName
	*dest[4].(*string) = row.region
	*dest[5].(*string) = row.serviceKind
	*dest[6].(*string) = row.attemptOutcome
	*dest[7].(*sql.NullTime) = row.observedAt
	*dest[8].(*string) = row.warningKind
	*dest[9].(*string) = row.effect
	*dest[10].(*string) = row.errorCode
	*dest[11].(*string) = row.operation
	*dest[12].(*string) = row.stream
	*dest[13].(*string) = row.message
	*dest[14].(*bool) = row.scopeTruncated
	return nil
}

func (r *stubMatrixRows) Err() error { return r.rowsErr }
func (r *stubMatrixRows) Close() error {
	r.closed = true
	return nil
}

func TestReadMatrixClassificationPrecedenceAndSummary(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 15, 11, 30, 0, 0, time.UTC)

	seed := []stubMatrixRow{
		// Scanned-and-empty region: guardduty succeeded in us-west-2 (with non-gap metadata warning ignored).
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-west-2:aws",
			accountID: "111111111111", accountName: "prod-west", region: "us-west-2",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		{
			rowKind: "warning", scopeID: "aws:111111111111:us-west-2:aws",
			accountID: "111111111111", region: "us-west-2",
			serviceKind: "guardduty", warningKind: "permission_denied",
			effect: "guardduty-detector-details-unavailable", operation: "GetDetector",
		},
		// Capped with degraded attempt (capped must beat generic degraded fallback).
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "securityhub", attemptOutcome: "degraded",
			observedAt: sql.NullTime{Time: t2, Valid: true},
		},
		{
			rowKind: "warning", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "securityhub", warningKind: "loader_failed",
			effect: "securityhub-findings-cap-truncated", operation: "GetFindings",
		},
		// Not subscribed without an attempt (attempt_outcome = not_attempted).
		{
			rowKind: "warning", scopeID: "aws:222222222222:eu-west-1:aws",
			accountID: "222222222222", region: "eu-west-1",
			serviceKind: "securityhub", warningKind: "service_skipped",
			effect: "securityhub-not-subscribed", errorCode: "InvalidAccessException", operation: "DescribeHub",
		},
		// Unread via ClaimBudgetExhausted (takes precedence over loader-failed).
		{
			rowKind: "warning", scopeID: "aws:222222222222:us-east-1:aws",
			accountID: "222222222222", region: "us-east-1",
			serviceKind: "inspector", warningKind: "loader_failed",
			effect: "loader-failed", errorCode: "ClaimBudgetExhausted", operation: "Load",
		},
		// Failed via conflicting succeeded + failed attempts (fail closed, latest timestamp wins).
		{
			rowKind: "attempt", scopeID: "aws:333333333333:us-east-1:aws",
			accountID: "333333333333", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		{
			rowKind: "attempt", scopeID: "aws:333333333333:us-east-1:aws",
			accountID: "333333333333", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "failed",
			observedAt: sql.NullTime{Time: t2, Valid: true},
		},
		{
			rowKind: "warning", scopeID: "aws:333333333333:us-east-1:aws",
			accountID: "333333333333", region: "us-east-1",
			serviceKind: "guardduty", warningKind: "loader_failed",
			effect: "loader-failed", errorCode: "InternalFailure", operation: "ListFindings",
		},
		// Config on dedicated :config slice -> covered.
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:config",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "config", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		// Non-gap inspector2 posture-truncated alone must not fabricate a row.
		{
			rowKind: "warning", scopeID: "aws:444444444444:us-east-1:aws",
			accountID: "444444444444", region: "us-east-1",
			serviceKind: "inspector2", warningKind: "loader_failed",
			effect: "posture-truncated", operation: "ListFindings",
		},
		// Foreign-account payload on scope must be ignored.
		{
			rowKind: "attempt", scopeID: "aws:444444444444:us-east-1:aws",
			accountID: "999999999999", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		// Dedicated slice mismatch: guardduty slice ignores securityhub row.
		{
			rowKind: "attempt", scopeID: "aws:444444444444:us-east-1:guardduty",
			accountID: "444444444444", region: "us-east-1",
			serviceKind: "securityhub", attemptOutcome: "succeeded",
			observedAt: sql.NullTime{Time: t1, Valid: true},
		},
		// Scope truncation sentinel.
		{scopeTruncated: true},
	}

	rows := &stubMatrixRows{data: seed}
	q := &stubMatrixQueryer{rows: rows}
	got, err := NewStore(q).ReadMatrix(context.Background(), MatrixFilter{})
	if err != nil {
		t.Fatalf("ReadMatrix(all): %v", err)
	}
	if !rows.closed {
		t.Fatal("expected rows.Close()")
	}
	if q.lastQuery != ActiveMatrixAllSQL {
		t.Fatal("expected ActiveMatrixAllSQL for unfiltered unscoped call")
	}
	wantArgs := []any{"", MaxScopes + 1, MaxScopes, MaxAttemptsPerScope + 1, MaxWarningsPerScope + 1}
	if !reflect.DeepEqual(q.lastArgs, wantArgs) {
		t.Fatalf("ActiveMatrixAllSQL args = %v, want %v", q.lastArgs, wantArgs)
	}
	if !got.ScopesTruncated {
		t.Fatal("expected ScopesTruncated=true")
	}

	wantRows := []MatrixRow{
		{
			AccountID:       "111111111111",
			Region:          "us-east-1",
			SourceService:   "config",
			CoverageState:   CoverageStateCovered,
			AttemptOutcome:  AttemptOutcomeSucceeded,
			LastAttemptedAt: t1.Format(time.RFC3339),
		},
		{
			AccountID:       "111111111111",
			Region:          "us-east-1",
			SourceService:   "securityhub",
			CoverageState:   CoverageStateCapped,
			AttemptOutcome:  AttemptOutcomeDegraded,
			LastAttemptedAt: t2.Format(time.RFC3339),
			WarningSummary:  "securityhub-findings-cap-truncated",
		},
		{
			AccountID:       "111111111111",
			AccountName:     "prod-west",
			Region:          "us-west-2",
			SourceService:   "guardduty",
			CoverageState:   CoverageStateCovered,
			AttemptOutcome:  AttemptOutcomeSucceeded,
			LastAttemptedAt: t1.Format(time.RFC3339),
		},
		{
			AccountID:      "222222222222",
			Region:         "eu-west-1",
			SourceService:  "securityhub",
			CoverageState:  CoverageStateNotSubscribed,
			AttemptOutcome: AttemptOutcomeNotAttempted,
			WarningSummary: "securityhub-not-subscribed (InvalidAccessException)",
		},
		{
			AccountID:      "222222222222",
			Region:         "us-east-1",
			SourceService:  "inspector2",
			CoverageState:  CoverageStateUnread,
			AttemptOutcome: AttemptOutcomeNotAttempted,
			WarningSummary: "loader-failed (ClaimBudgetExhausted)",
		},
		{
			AccountID:       "333333333333",
			Region:          "us-east-1",
			SourceService:   "guardduty",
			CoverageState:   CoverageStateFailed,
			AttemptOutcome:  AttemptOutcomeFailed,
			LastAttemptedAt: t2.Format(time.RFC3339),
			WarningSummary:  "loader-failed (InternalFailure)",
		},
	}
	if !reflect.DeepEqual(got.Rows, wantRows) {
		t.Fatalf("Rows =\n%+v\nwant:\n%+v", got.Rows, wantRows)
	}

	wantSummary := MatrixSummary{
		AccountsObserved: 3,
		RegionsObserved:  3,
		CountsByState: map[string]int{
			"covered":        2,
			"capped":         1,
			"not_subscribed": 1,
			"unread":         1,
			"failed":         1,
		},
		CountsByService: map[string]int{
			"config":      1,
			"guardduty":   2,
			"inspector2":  1,
			"securityhub": 2,
		},
	}
	if !reflect.DeepEqual(got.Summary, wantSummary) {
		t.Fatalf("Summary = %+v, want %+v", got.Summary, wantSummary)
	}

	// Status filter returns only matching rows and summary reflects filtered rows.
	qStatus := &stubMatrixQueryer{rows: &stubMatrixRows{data: seed}}
	gotCovered, err := NewStore(qStatus).ReadMatrix(context.Background(), MatrixFilter{Status: "covered"})
	if err != nil {
		t.Fatalf("ReadMatrix(status=covered): %v", err)
	}
	if len(gotCovered.Rows) != 2 || !gotCovered.ObservedData || gotCovered.Summary.CountsByState["covered"] != 2 || gotCovered.Summary.CountsByState["failed"] != 0 {
		t.Fatalf("filtered covered = %+v", gotCovered)
	}
	// Active-generation data filtered out by status/source_service still marks ObservedData=true.
	gotZeroMatch, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: seed[:1]}}).ReadMatrix(context.Background(), MatrixFilter{Status: "failed"})
	if err != nil || len(gotZeroMatch.Rows) != 0 || !gotZeroMatch.ObservedData {
		t.Fatalf("zero-match with active data = (%+v, %v)", gotZeroMatch, err)
	}
}

func TestReadMatrixQuerySelectionShortCircuitAndTruncation(t *testing.T) {
	t.Parallel()

	if _, err := (*Store)(nil).ReadMatrix(context.Background(), MatrixFilter{}); err == nil {
		t.Fatal("nil Store expected error")
	}

	// Empty scoped grant and unknown service/status short-circuit without hitting DB.
	qShort := &stubMatrixQueryer{}
	storeShort := NewStore(qShort)
	if res, err := storeShort.ReadMatrix(context.Background(), MatrixFilter{Scoped: true}); err != nil || len(res.Rows) != 0 {
		t.Fatalf("empty scoped grant = (%+v, %v)", res, err)
	}
	if res, err := storeShort.ReadMatrix(context.Background(), MatrixFilter{SourceService: "unknown"}); err != nil || len(res.Rows) != 0 {
		t.Fatalf("unknown service = (%+v, %v)", res, err)
	}
	if res, err := storeShort.ReadMatrix(context.Background(), MatrixFilter{Status: "unknown"}); err != nil || len(res.Rows) != 0 {
		t.Fatalf("unknown status = (%+v, %v)", res, err)
	}
	if qShort.calls != 0 {
		t.Fatalf("short-circuit executed %d queries, want 0", qShort.calls)
	}

	// Scoped query selects ActiveMatrixScopedSQL.
	qScoped := &stubMatrixQueryer{rows: &stubMatrixRows{}}
	if res, err := NewStore(qScoped).ReadMatrix(context.Background(), MatrixFilter{
		Scoped:          true,
		AllowedScopeIDs: []string{"aws:111111111111:us-east-1:aws"},
		AccountID:       "111111111111",
		Region:          "us-east-1",
	}); err != nil || res.ObservedData {
		t.Fatalf("ReadMatrix(scoped empty) = (%+v, %v)", res, err)
	}
	if qScoped.lastQuery != ActiveMatrixScopedSQL {
		t.Fatal("expected ActiveMatrixScopedSQL")
	}
	wantScopedArgs := []any{
		array.StringArray([]string{"aws:111111111111:us-east-1:aws"}),
		"111111111111", "us-east-1", MaxScopes + 1, MaxScopes, MaxAttemptsPerScope + 1, MaxWarningsPerScope + 1,
	}
	if !reflect.DeepEqual(qScoped.lastArgs, wantScopedArgs) {
		t.Fatalf("scoped args = %v, want %v", qScoped.lastArgs, wantScopedArgs)
	}

	// Account-filtered unscoped selects ActiveMatrixByAccountSQL.
	qAcct := &stubMatrixQueryer{rows: &stubMatrixRows{}}
	if _, err := NewStore(qAcct).ReadMatrix(context.Background(), MatrixFilter{AccountID: "111111111111", Region: "us-west-2"}); err != nil {
		t.Fatalf("ReadMatrix(account): %v", err)
	}
	if qAcct.lastQuery != ActiveMatrixByAccountSQL {
		t.Fatal("expected ActiveMatrixByAccountSQL")
	}
	wantAcctArgs := []any{"111111111111", "us-west-2", MaxScopes + 1, MaxScopes, MaxAttemptsPerScope + 1, MaxWarningsPerScope + 1}
	if !reflect.DeepEqual(qAcct.lastArgs, wantAcctArgs) {
		t.Fatalf("account args = %v, want %v", qAcct.lastArgs, wantAcctArgs)
	}

	// Per-scope attempt & warning caps trigger truncation flags.
	var capRows []stubMatrixRow
	for i := 0; i < MaxAttemptsPerScope+1; i++ {
		capRows = append(capRows, stubMatrixRow{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "succeeded",
		})
	}
	for i := 0; i < MaxWarningsPerScope+1; i++ {
		capRows = append(capRows, stubMatrixRow{
			rowKind: "warning", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "guardduty", warningKind: "permission_denied",
			effect: "guardduty-detector-details-unavailable",
		})
	}
	gotCaps, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: capRows}}).ReadMatrix(context.Background(), MatrixFilter{})
	if err != nil {
		t.Fatalf("ReadMatrix(caps): %v", err)
	}
	if !gotCaps.AttemptsTruncated || !gotCaps.WarningsTruncated {
		t.Fatalf("expected AttemptsTruncated && WarningsTruncated; got %+v", gotCaps)
	}
}

func TestReadMatrixSQLGrantColumnsAndErrorWrapping(t *testing.T) {
	t.Parallel()

	for name, sqlText := range map[string]string{
		"scoped":     ActiveMatrixScopedSQL,
		"by_account": ActiveMatrixByAccountSQL,
		"all":        ActiveMatrixAllSQL,
	} {
		for _, want := range []string{
			"fact_kind = 'aws_service_attempt'",
			"fact_kind = 'aws_warning'",
			"is_tombstone = FALSE",
			"source_system = 'aws'",
			"active_generation_id IS NOT NULL",
			"JOIN LATERAL",
			"'config'",
			"'aws-global'",
		} {
			if !strings.Contains(sqlText, want) {
				t.Fatalf("%s SQL missing %q", name, want)
			}
		}
		if strings.Contains(sqlText, "aws_scan_status") {
			t.Fatalf("%s SQL must not read aws_scan_status (ungranted to eshu_api_impact_read)", name)
		}
		if strings.Contains(sqlText, "s.payload") {
			t.Fatalf("%s SQL must not read ingestion_scopes.payload (ungranted in SecurityFindingsCoverageReadGrants)", name)
		}
	}

	queryErr := errors.New("pg down")
	if _, err := NewStore(&stubMatrixQueryer{err: queryErr}).ReadMatrix(context.Background(), MatrixFilter{}); !errors.Is(err, queryErr) {
		t.Fatalf("query error = %v, want wrapped %v", err, queryErr)
	}
	scanErr := errors.New("scan fail")
	if _, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: []stubMatrixRow{{}}, scanErr: scanErr}}).ReadMatrix(context.Background(), MatrixFilter{}); !errors.Is(err, scanErr) {
		t.Fatalf("scan error = %v, want wrapped %v", err, scanErr)
	}
	iterErr := errors.New("iter fail")
	if _, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{rowsErr: iterErr}}).ReadMatrix(context.Background(), MatrixFilter{}); !errors.Is(err, iterErr) {
		t.Fatalf("iter error = %v, want wrapped %v", err, iterErr)
	}
}

func TestClassifyMatrixWarningGapAndDegradedFallback(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		svc      string
		wk       string
		eff      string
		ec       string
		op       string
		stream   string
		expected MatrixWarningClass
	}{
		{"config_cap", "config", "loader_failed", "config-cap-truncated", "", "DescribeConfigRules", "", MatrixWarningCapped},
		{"config_pagination_cap", "config", "loader_failed", "pagination-cap-truncated", "", "DescribeConfigRules", "", MatrixWarningCapped},
		{"config_permission_denied", "config", "permission_denied", "config-rules-unavailable", "AccessDeniedException", "DescribeConfigRules", "", MatrixWarningUnread},
		{"config_not_subscribed", "config", "service_skipped", "config-not-subscribed", "", "DescribeConfigurationRecorders", "", MatrixWarningNotSubscribed},
		{"inspector2_emission_pagination_cap", "inspector2", "loader_failed", "pagination-cap-truncated", "", "ListFindings", "emission", MatrixWarningCapped},
		{"inspector2_non_emission_pagination_ignored", "inspector2", "loader_failed", "pagination-cap-truncated", "", "ListFindings", "", MatrixWarningNone},
		{"loader_failed_empty_effect_is_failed", "guardduty", "loader_failed", "", "InternalFailure", "ListFindings", "", MatrixWarningFailed},
		{"unknown_service_ignored", "ec2", "loader_failed", "loader-failed", "", "DescribeInstances", "", MatrixWarningNone},
	}
	for _, tc := range cases {
		if got := ClassifyMatrixWarningGap(tc.svc, tc.wk, tc.eff, tc.ec, tc.op, tc.stream); got != tc.expected {
			t.Errorf("%s: ClassifyMatrixWarningGap() = %q, want %q", tc.name, got, tc.expected)
		}
	}

	// Degraded attempt with no gap warnings falls back fail-closed to unread, and
	// long warning summaries are bounded to maxWarningSummaryBytes.
	longMsg := strings.Repeat("x", maxWarningSummaryBytes+80)
	got, err := NewStore(&stubMatrixQueryer{rows: &stubMatrixRows{data: []stubMatrixRow{
		{
			rowKind: "attempt", scopeID: "aws:111111111111:us-east-1:aws",
			accountID: "111111111111", region: "us-east-1",
			serviceKind: "guardduty", attemptOutcome: "degraded",
		},
		{
			rowKind: "warning", scopeID: "aws:222222222222:us-east-1:aws",
			accountID: "222222222222", region: "us-east-1",
			serviceKind: "securityhub", warningKind: "loader_failed",
			message: longMsg,
		},
	}}}).ReadMatrix(context.Background(), MatrixFilter{})
	if err != nil {
		t.Fatalf("ReadMatrix(): %v", err)
	}
	if len(got.Rows) != 2 || got.Rows[0].CoverageState != CoverageStateUnread || got.Rows[0].AttemptOutcome != AttemptOutcomeDegraded {
		t.Fatalf("degraded row = %+v", got.Rows)
	}
	if len(got.Rows[1].WarningSummary) > maxWarningSummaryBytes || !strings.HasSuffix(got.Rows[1].WarningSummary, "...") {
		t.Fatalf("warning_summary not bounded: len=%d val=%q", len(got.Rows[1].WarningSummary), got.Rows[1].WarningSummary)
	}
}
