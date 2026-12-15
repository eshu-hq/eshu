// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

func decodeCoverageEnvelope(t *testing.T, rec *httptest.ResponseRecorder) (SecurityFindingsCoverageResponse, querycontract.TruthEnvelope) {
	t.Helper()
	var env struct {
		Data  SecurityFindingsCoverageResponse `json:"data"`
		Truth querycontract.TruthEnvelope      `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal coverage response: %v; body=%s", err, rec.Body.String())
	}
	return env.Data, env.Truth
}

func TestGetCloudSecurityFindingsCoverageStatesPaginationAndSummary(t *testing.T) {
	t.Parallel()

	allRows := []pgseccov.MatrixRow{
		{
			AccountID:       "111122223333",
			Region:          "us-east-1",
			SourceService:   "config",
			CoverageState:   pgseccov.CoverageStateCovered,
			AttemptOutcome:  pgseccov.AttemptOutcomeSucceeded,
			LastAttemptedAt: "2026-12-15T10:00:00Z",
		},
		{
			AccountID:       "111122223333",
			Region:          "us-west-2",
			SourceService:   "guardduty",
			CoverageState:   pgseccov.CoverageStateCovered,
			AttemptOutcome:  pgseccov.AttemptOutcomeSucceeded,
			LastAttemptedAt: "2026-12-15T10:05:00Z",
		},
		{
			AccountID:       "111122223333",
			Region:          "us-east-1",
			SourceService:   "securityhub",
			CoverageState:   pgseccov.CoverageStateCapped,
			AttemptOutcome:  pgseccov.AttemptOutcomeDegraded,
			LastAttemptedAt: "2026-12-15T10:10:00Z",
			WarningSummary:  "securityhub-findings-cap-truncated",
		},
		{
			AccountID:      "444455556666",
			Region:         "eu-west-1",
			SourceService:  "securityhub",
			CoverageState:  pgseccov.CoverageStateNotSubscribed,
			AttemptOutcome: pgseccov.AttemptOutcomeNotAttempted,
			WarningSummary: "securityhub-not-subscribed",
		},
		{
			AccountID:      "444455556666",
			Region:         "us-east-1",
			SourceService:  "inspector2",
			CoverageState:  pgseccov.CoverageStateUnread,
			AttemptOutcome: pgseccov.AttemptOutcomeNotAttempted,
			WarningSummary: "loader-failed (ClaimBudgetExhausted)",
		},
		{
			AccountID:       "777788889999",
			Region:          "us-east-1",
			SourceService:   "guardduty",
			CoverageState:   pgseccov.CoverageStateFailed,
			AttemptOutcome:  pgseccov.AttemptOutcomeFailed,
			LastAttemptedAt: "2026-12-15T10:15:00Z",
			WarningSummary:  "loader-failed (InternalFailure)",
		},
	}
	fullSummary := pgseccov.MatrixSummary{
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

	var gotFilter FindingsCoverageMatrixFilter
	cov := &stubFindingsCoverageStore{
		matFn: func(_ context.Context, f FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
			gotFilter = f
			return FindingsCoverageMatrix{Rows: allRows, Summary: fullSummary}, nil
		},
	}
	graph := &fakeCVEGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "aws_organizations_account") {
				return []map[string]any{
					{"account_id": "111122223333", "account_name": "prod-core", "priority": int64(0)},
				}, nil
			}
			return nil, nil
		},
	}

	h := &Handler{
		Neo4j:            graph,
		FindingsCoverage: cov,
		Profile:          querycontract.ProfileLocalAuthoritative,
	}

	// Page 2 (limit=2, offset=1): returns rows[1..3], while summary rolls up all 6 matched rows.
	rec, truth := callSecurityEnvelope(t, h, "/api/v0/security/findings/coverage?limit=2&offset=1", nil)
	data, _ := decodeCoverageEnvelope(t, rec)

	if data.Count != 2 || data.TotalCount != 6 || data.Limit != 2 || data.Offset != 1 {
		t.Fatalf("page metadata = count:%d total:%d limit:%d offset:%d", data.Count, data.TotalCount, data.Limit, data.Offset)
	}
	if !data.HasMore || !data.Truncated || data.NextOffset == nil || *data.NextOffset != 3 {
		t.Fatalf("next pagination = has_more:%v truncated:%v next_offset:%v", data.HasMore, data.Truncated, data.NextOffset)
	}
	if data.Pagination.Mode != pagination.ModeOffset || data.Pagination.TotalCount != 6 ||
		data.Pagination.TotalCountAccuracy != pagination.AccuracyExact || !data.Pagination.HasMore ||
		data.Pagination.NextArgs["offset"] != float64(3) {
		t.Fatalf("canonical pagination = %+v", data.Pagination)
	}
	if !reflect.DeepEqual(data.Summary, fullSummary) {
		t.Fatalf("summary = %+v, want full pre-pagination rollup %+v", data.Summary, fullSummary)
	}
	if data.Rows[0].CoverageState != pgseccov.CoverageStateCovered || data.Rows[0].AttemptOutcome != pgseccov.AttemptOutcomeSucceeded || data.Rows[0].AccountName != "prod-core" {
		t.Fatalf("first page row = %+v, want covered+succeeded+hydrated account_name", data.Rows[0])
	}
	if data.Rows[1].CoverageState != pgseccov.CoverageStateCapped {
		t.Fatalf("second page row = %+v, want capped", data.Rows[1])
	}
	if !truth.Truncated || !hasOmission(truth.Omissions, "rows", 6, "truncated") {
		t.Fatalf("truth omissions = %+v", truth.Omissions)
	}
	if gotFilter.Scoped {
		t.Fatalf("expected unscoped filter, got %+v", gotFilter)
	}

	// Past-end offset returns empty rows, has_more=false, next_offset=nil, while preserving total_count & summary.
	recPast, _ := callSecurityEnvelope(t, h, "/api/v0/security/findings/coverage?limit=2&offset=10", nil)
	pastData, _ := decodeCoverageEnvelope(t, recPast)
	if pastData.Count != 0 || pastData.TotalCount != 6 || pastData.HasMore || pastData.NextOffset != nil {
		t.Fatalf("past-end page = %+v", pastData)
	}
}

func TestGetCloudSecurityFindingsCoverageValidationScopedAndErrors(t *testing.T) {
	t.Parallel()

	var captured FindingsCoverageMatrixFilter
	calls := 0
	cov := &stubFindingsCoverageStore{
		matFn: func(_ context.Context, f FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
			calls++
			captured = f
			return FindingsCoverageMatrix{
				Rows: []pgseccov.MatrixRow{
					{
						AccountID: "111122223333", Region: "us-west-2", SourceService: "guardduty",
						CoverageState: pgseccov.CoverageStateCovered, AttemptOutcome: pgseccov.AttemptOutcomeSucceeded,
					},
				},
				Summary: pgseccov.MatrixSummary{
					AccountsObserved: 1, RegionsObserved: 1,
					CountsByState:   map[string]int{"covered": 1, "capped": 0, "not_subscribed": 0, "unread": 0, "failed": 0},
					CountsByService: map[string]int{"guardduty": 1},
				},
			}, nil
		},
	}
	h := &Handler{FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
	mux := http.NewServeMux()
	h.Mount(mux)

	// Invalid query params must return 400 Bad Request.
	for _, badURL := range []string{
		"/api/v0/security/findings/coverage?source_service=ec2",
		"/api/v0/security/findings/coverage?source_service=trustedadvisor",
		"/api/v0/security/findings/coverage?source_service=inspector",
		"/api/v0/security/findings/coverage?status=active",
		"/api/v0/security/findings/coverage?status=unknown",
		"/api/v0/security/findings/coverage?limit=0",
		"/api/v0/security/findings/coverage?limit=201",
		"/api/v0/security/findings/coverage?limit=abc",
		"/api/v0/security/findings/coverage?offset=-1",
		"/api/v0/security/findings/coverage?offset=10001",
		"/api/v0/security/findings/coverage?offset=abc",
		"/api/v0/security/findings/coverage?account_id=" + strings.Repeat("1", 129),
		"/api/v0/security/findings/coverage?region=" + strings.Repeat("a", 65),
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, badURL, nil))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400; body=%s", badURL, rec.Code, rec.Body.String())
		}
	}

	// Empty scoped grant short-circuits with zero store calls and TruthBasisNoBackendRead.
	emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
	recEmpty, truthEmpty := callSecurityEnvelope(t, h, "/api/v0/security/findings/coverage", emptyCtx)
	emptyData, _ := decodeCoverageEnvelope(t, recEmpty)
	if calls != 0 {
		t.Fatalf("empty grant invoked store %d times, want 0", calls)
	}
	if !emptyData.Scoped || emptyData.Count != 0 || emptyData.TotalCount != 0 || truthEmpty.Basis != querycontract.TruthBasisNoBackendRead {
		t.Fatalf("empty grant = (%+v, %+v)", emptyData, truthEmpty)
	}

	// Scoped caller forwards AllowedScopeIDs via ownership.GrantIDs and normalized filters.
	scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
		Mode:            auth.AuthModeScoped,
		AllowedScopeIDs: []string{"aws:111122223333:us-west-2:aws"},
	})
	recScoped, _ := callSecurityEnvelope(t, h, "/api/v0/security/findings/coverage?account_id=111122223333&region=us-west-2&source_service=GuardDuty&status=COVERED", scopedCtx)
	scopedData, _ := decodeCoverageEnvelope(t, recScoped)
	if !captured.Scoped || !reflect.DeepEqual(captured.AllowedScopeIDs, []string{"aws:111122223333:us-west-2:aws"}) ||
		captured.AccountID != "111122223333" || captured.Region != "us-west-2" ||
		captured.SourceService != "guardduty" || captured.Status != "covered" {
		t.Fatalf("forwarded scoped filter = %+v", captured)
	}
	if !scopedData.Scoped || scopedData.Filters.SourceService != "guardduty" || scopedData.Filters.Status != "covered" {
		t.Fatalf("scoped response = %+v", scopedData)
	}

	// Unsupported profile returns 501.
	hLight := &Handler{FindingsCoverage: cov, Profile: querycontract.ProfileLocalLightweight}
	muxLight := http.NewServeMux()
	hLight.Mount(muxLight)
	rec501 := httptest.NewRecorder()
	muxLight.ServeHTTP(rec501, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/coverage", nil))
	if rec501.Code != http.StatusNotImplemented {
		t.Fatalf("local_lightweight status = %d, want 501", rec501.Code)
	}

	// Missing FindingsCoverage store returns 503.
	hNoStore := &Handler{Profile: querycontract.ProfileLocalAuthoritative}
	muxNoStore := http.NewServeMux()
	hNoStore.Mount(muxNoStore)
	rec503 := httptest.NewRecorder()
	muxNoStore.ServeHTTP(rec503, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/coverage", nil))
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d, want 503", rec503.Code)
	}

	// Store error returns 500.
	hErr := &Handler{
		FindingsCoverage: &stubFindingsCoverageStore{
			matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
				return FindingsCoverageMatrix{}, errors.New("pg timeout")
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	muxErr := http.NewServeMux()
	hErr.Mount(muxErr)
	rec500 := httptest.NewRecorder()
	muxErr.ServeHTTP(rec500, httptest.NewRequest(http.MethodGet, "/api/v0/security/findings/coverage", nil))
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("store error status = %d, want 500", rec500.Code)
	}
}

func TestGetCloudSecurityFindingsCoverageTruncationOmissionsAndSpan(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	prevTP := otel.GetTracerProvider()
	prevTracer := queryHandlerTracer
	otel.SetTracerProvider(tp)
	queryHandlerTracer = tp.Tracer("test")
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		queryHandlerTracer = prevTracer
		_ = tp.Shutdown(context.Background())
	})

	cov := &stubFindingsCoverageStore{
		matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
			return FindingsCoverageMatrix{
				Rows:              []pgseccov.MatrixRow{},
				Summary:           pgseccov.EmptyMatrixSummary(),
				ScopesTruncated:   true,
				AttemptsTruncated: true,
				WarningsTruncated: true,
			}, nil
		},
	}
	h := &Handler{FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
	rec, truth := callSecurityEnvelope(t, h, "/api/v0/security/findings/coverage", nil)
	data, _ := decodeCoverageEnvelope(t, rec)

	if data.Pagination.TotalCountAccuracy != pagination.AccuracyLowerBound || !data.Truncated {
		t.Fatalf("expected lower_bound truncated pagination, got %+v", data.Pagination)
	}
	for _, section := range []string{"coverage.scopes_truncated", "coverage.attempts_truncated", "coverage.warnings_truncated"} {
		if !hasOmission(truth.Omissions, section, 0) {
			t.Fatalf("missing omission %q in %+v", section, truth.Omissions)
		}
	}

	foundSpan := false
	for _, s := range sr.Ended() {
		if s.Name() == telemetry.SpanQuerySecurityFindingsCoverage {
			foundSpan = true
			break
		}
	}
	if !foundSpan {
		t.Fatalf("expected span %q to be recorded", telemetry.SpanQuerySecurityFindingsCoverage)
	}
}

func TestGetCloudSecurityFindingsCoverageBudgetTrimLoop(t *testing.T) {
	t.Parallel()

	const (
		totalRows = 205
		limit     = 200
		offset    = 5
	)
	longWarning := strings.Repeat("w", 1600)
	rows := make([]pgseccov.MatrixRow, totalRows)
	for i := range rows {
		rows[i] = pgseccov.MatrixRow{
			AccountID:       fmt.Sprintf("%012d", i+1),
			Region:          "us-east-1",
			SourceService:   "securityhub",
			CoverageState:   pgseccov.CoverageStateCapped,
			AttemptOutcome:  pgseccov.AttemptOutcomeDegraded,
			LastAttemptedAt: "2026-12-15T10:10:00Z",
			WarningSummary:  longWarning,
		}
	}
	cov := &stubFindingsCoverageStore{
		matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
			return FindingsCoverageMatrix{
				Rows: rows,
				Summary: pgseccov.MatrixSummary{
					AccountsObserved: totalRows,
					RegionsObserved:  1,
					CountsByState:    map[string]int{"capped": totalRows},
					CountsByService:  map[string]int{"securityhub": totalRows},
				},
				ObservedData: true,
			}, nil
		},
	}
	h := &Handler{FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
	rec, truth := callSecurityEnvelope(t, h, fmt.Sprintf("/api/v0/security/findings/coverage?limit=%d&offset=%d", limit, offset), nil)
	data, _ := decodeCoverageEnvelope(t, rec)

	if rec.Body.Len() >= MaxResponseBytes {
		t.Fatalf("response size = %d bytes, want < %d", rec.Body.Len(), MaxResponseBytes)
	}
	if data.Count <= 0 || data.Count >= limit {
		t.Fatalf("trimmed count = %d, want 0 < count < %d", data.Count, limit)
	}
	if !data.HasMore || !data.Truncated || !truth.Truncated {
		t.Fatalf("expected has_more && truncated; data=(has_more:%v truncated:%v) truth.truncated=%v", data.HasMore, data.Truncated, truth.Truncated)
	}
	if data.NextOffset == nil || *data.NextOffset != offset+data.Count {
		t.Fatalf("next_offset = %v, want %d", data.NextOffset, offset+data.Count)
	}
	if !hasOmission(truth.Omissions, "rows", totalRows, "256 KiB") {
		t.Fatalf("expected rows omission with total=%d, got %+v", totalRows, truth.Omissions)
	}
}

func TestGetCloudSecurityFindingsCoverageHydrationErrorAndNotObserved(t *testing.T) {
	t.Parallel()

	// Neo4j error during account_name hydration degrades cleanly: HTTP 200 with account_name omitted.
	cov := &stubFindingsCoverageStore{
		matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
			return FindingsCoverageMatrix{
				Rows: []pgseccov.MatrixRow{{
					AccountID: "111122223333", Region: "us-east-1", SourceService: "guardduty",
					CoverageState: pgseccov.CoverageStateCovered, AttemptOutcome: pgseccov.AttemptOutcomeSucceeded,
				}},
				Summary: pgseccov.MatrixSummary{
					AccountsObserved: 1, RegionsObserved: 1,
					CountsByState: map[string]int{"covered": 1}, CountsByService: map[string]int{"guardduty": 1},
				},
				ObservedData: true,
			}, nil
		},
	}
	hHydrateErr := &Handler{
		Neo4j: &fakeCVEGraph{handler: func(string, map[string]any) ([]map[string]any, error) {
			return nil, errors.New("neo4j unavailable")
		}},
		FindingsCoverage: cov,
		Profile:          querycontract.ProfileLocalAuthoritative,
	}
	rec, _ := callSecurityEnvelope(t, hHydrateErr, "/api/v0/security/findings/coverage", nil)
	data, _ := decodeCoverageEnvelope(t, rec)
	if len(data.Rows) != 1 || data.Rows[0].AccountName != "" || strings.Contains(rec.Body.String(), `"account_name"`) {
		t.Fatalf("hydration error response = (%+v, body=%s), want HTTP 200 with account_name omitted", data.Rows, rec.Body.String())
	}

	// Active-generation data exists but status filter matches zero rows -> no NOT_OBSERVED omission.
	hFilteredZero := &Handler{
		FindingsCoverage: &stubFindingsCoverageStore{
			matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
				return FindingsCoverageMatrix{
					Rows:         []pgseccov.MatrixRow{},
					Summary:      pgseccov.EmptyMatrixSummary(),
					ObservedData: true,
				}, nil
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	_, truthFiltered := callSecurityEnvelope(t, hFilteredZero, "/api/v0/security/findings/coverage?status=failed", nil)
	if hasOmission(truthFiltered.Omissions, "coverage", 0) {
		t.Fatalf("unexpected NOT_OBSERVED omission when active data exists: %+v", truthFiltered.Omissions)
	}

	// Genuinely unobserved scopes emit NOT_OBSERVED, with filter detail when status/source_service set.
	hUnobserved := &Handler{
		FindingsCoverage: &stubFindingsCoverageStore{
			matFn: func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
				return FindingsCoverageMatrix{Rows: []pgseccov.MatrixRow{}, Summary: pgseccov.EmptyMatrixSummary()}, nil
			},
		},
		Profile: querycontract.ProfileLocalAuthoritative,
	}
	_, truthUnobs := callSecurityEnvelope(t, hUnobserved, "/api/v0/security/findings/coverage", nil)
	if !hasOmission(truthUnobs.Omissions, "coverage", 0, "NOT_OBSERVED: no active-generation AWS service attempts or warnings observed") {
		t.Fatalf("expected NOT_OBSERVED omission, got %+v", truthUnobs.Omissions)
	}
	_, truthUnobsFiltered := callSecurityEnvelope(t, hUnobserved, "/api/v0/security/findings/coverage?source_service=inspector2", nil)
	if !hasOmission(truthUnobsFiltered.Omissions, "coverage", 0, "status/source_service filters matched zero rows") {
		t.Fatalf("expected clarified NOT_OBSERVED omission for filtered empty read, got %+v", truthUnobsFiltered.Omissions)
	}
}
