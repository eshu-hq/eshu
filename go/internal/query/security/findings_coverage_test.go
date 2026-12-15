// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
	pgseccov "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/coverage"
)

type stubFindingsCoverageStore struct {
	fn      func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error)
	matFn   func(context.Context, FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error)
	calls   int
	lastReq FindingsCoverageFilter
}

func (s *stubFindingsCoverageStore) SummarizeFindingsCoverage(ctx context.Context, filter FindingsCoverageFilter) (FindingsCoverageSummary, error) {
	s.calls++
	s.lastReq = filter
	if s.fn != nil {
		return s.fn(ctx, filter)
	}
	return FindingsCoverageSummary{}, nil
}

func (s *stubFindingsCoverageStore) ReadCoverageMatrix(ctx context.Context, filter FindingsCoverageMatrixFilter) (FindingsCoverageMatrix, error) {
	if s.matFn != nil {
		return s.matFn(ctx, filter)
	}
	return FindingsCoverageMatrix{Rows: []pgseccov.MatrixRow{}, Summary: pgseccov.EmptyMatrixSummary()}, nil
}

func makeSummaryGraphWithTotal(total int64) *fakeCVEGraph {
	return &fakeCVEGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "AS total_findings") {
				if total == 0 {
					return []map[string]any{{"total_findings": int64(0)}}, nil
				}
				return []map[string]any{{
					"total_findings": total, "exploit_populated_count": total,
					"fix_populated_count": total, "total_groups": int64(1),
				}}, nil
			}
			if total == 0 {
				return nil, nil
			}
			return []map[string]any{{"key": "111122223333", "count": total, "high_count": total}}, nil
		},
	}
}

func makeListGraphWithCount(count int) *fakeCVEGraph {
	return &fakeCVEGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "-[:AFFECTS]->") || strings.Contains(cypher, "CloudAccount") || count == 0 {
				return nil, nil
			}
			rows := make([]map[string]any, 0, count)
			for i := 0; i < count; i++ {
				rows = append(rows, map[string]any{
					"uid": fmt.Sprintf("finding-%d", i), "provider": "aws",
					"source_service": "inspector2", "account_id": "111122223333",
					"region": "us-east-1", "finding_id": fmt.Sprintf("fid-%d", i),
					"dedup_key": fmt.Sprintf("dk-%d", i), "finding_type": "PACKAGE_VULNERABILITY",
					"severity_label": "HIGH", "severity_rank": int64(4), "record_state": "ACTIVE",
				})
			}
			return rows, nil
		},
	}
}

func callSecurityEnvelope(t *testing.T, h *Handler, url string, ctx context.Context) (*httptest.ResponseRecorder, querycontract.TruthEnvelope) {
	t.Helper()
	mux := http.NewServeMux()
	h.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, url, nil)
	if ctx != nil {
		req = req.WithContext(ctx)
	}
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status = %d, want 200; body=%s", url, rec.Code, rec.Body.String())
	}
	var env struct {
		Truth querycontract.TruthEnvelope `json:"truth"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal %s: %v", url, err)
	}
	return rec, env.Truth
}

func hasOmission(omissions []querycontract.TruthOmission, section string, wantTotal int, wantSubstrs ...string) bool {
	for _, om := range omissions {
		if om.Section != section || (wantTotal >= 0 && om.Total != wantTotal) {
			continue
		}
		allMatch := true
		for _, sub := range wantSubstrs {
			if !strings.Contains(om.Detail, sub) {
				allMatch = false
				break
			}
		}
		if allMatch {
			return true
		}
	}
	return false
}

func TestSecurityFindingsCoverageGapsSummaryAndList(t *testing.T) {
	t.Parallel()

	endpoints := []struct {
		name string
		path string
		make func(total int64) querycontract.GraphQuery
	}{
		{"summary", "/api/v0/security/findings/summary", func(n int64) querycontract.GraphQuery { return makeSummaryGraphWithTotal(n) }},
		{"list", "/api/v0/security/findings", func(n int64) querycontract.GraphQuery { return makeListGraphWithCount(int(n)) }},
	}

	for _, ep := range endpoints {
		ep := ep
		t.Run(ep.name+"/unread_degrades_freshness_and_emits_omission_on_zero_findings", func(t *testing.T) {
			t.Parallel()
			cov := &stubFindingsCoverageStore{
				fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					return FindingsCoverageSummary{UnreadByService: map[string]int{"securityhub": 1}}, nil
				},
			}
			h := &Handler{Neo4j: ep.make(0), FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
			_, truth := callSecurityEnvelope(t, h, ep.path+"?source_service=securityhub", nil)
			if truth.Freshness.State != querycontract.FreshnessStale ||
				truth.Freshness.Cause != querycontract.FreshnessCauseMissingCollectorCompletion ||
				truth.Freshness.Detail != "one or more active scopes did not complete security findings collection" ||
				truth.Freshness.NextCheck == nil || truth.Freshness.NextCheck.Tool != "list_collectors" {
				t.Fatalf("freshness = %+v, want stale + missing_collector_completion + detail + list_collectors", truth.Freshness)
			}
			if !hasOmission(truth.Omissions, "coverage.unread", 1, "securityhub (1 scope)") {
				t.Fatalf("missing coverage.unread omission; got %+v", truth.Omissions)
			}
		})

		t.Run(ep.name+"/capped_emits_lower_bound_omission", func(t *testing.T) {
			t.Parallel()
			cov := &stubFindingsCoverageStore{
				fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					return FindingsCoverageSummary{CappedByService: map[string]int{"inspector2": 7, "securityhub": 9}}, nil
				},
			}
			h := &Handler{Neo4j: ep.make(2), FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
			_, truth := callSecurityEnvelope(t, h, ep.path, nil)
			if truth.Freshness.State != querycontract.FreshnessFresh {
				t.Fatalf("freshness.state = %q, want fresh", truth.Freshness.State)
			}
			if !hasOmission(truth.Omissions, "coverage.capped", 16, "inspector2 (7 scopes), securityhub (9 scopes)", "lower bound") {
				t.Fatalf("missing coverage.capped omission; got %+v", truth.Omissions)
			}
		})

		t.Run(ep.name+"/not_subscribed_emits_omission_on_zero_findings", func(t *testing.T) {
			t.Parallel()
			cov := &stubFindingsCoverageStore{
				fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					return FindingsCoverageSummary{NotSubscribedByService: map[string]int{"securityhub": 6}}, nil
				},
			}
			h := &Handler{Neo4j: ep.make(0), FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
			_, truth := callSecurityEnvelope(t, h, ep.path+"?source_service=securityhub", nil)
			if truth.Freshness.State != querycontract.FreshnessFresh {
				t.Fatalf("freshness.state = %q, want fresh", truth.Freshness.State)
			}
			if !hasOmission(truth.Omissions, "coverage.not_subscribed", 6, "securityhub (6 scopes)") {
				t.Fatalf("missing coverage.not_subscribed omission; got %+v", truth.Omissions)
			}
		})

		t.Run(ep.name+"/complete_scope_has_no_coverage_omission_and_stays_fresh", func(t *testing.T) {
			t.Parallel()
			h := &Handler{Neo4j: ep.make(2), FindingsCoverage: &stubFindingsCoverageStore{}, Profile: querycontract.ProfileLocalAuthoritative}
			_, truth := callSecurityEnvelope(t, h, ep.path, nil)
			if truth.Freshness.State != querycontract.FreshnessFresh || truth.Freshness.Cause != "" {
				t.Fatalf("freshness = %+v, want fresh with empty cause", truth.Freshness)
			}
			for _, om := range truth.Omissions {
				if strings.HasPrefix(om.Section, "coverage") {
					t.Fatalf("unexpected coverage omission on complete scope: %+v", om)
				}
			}
		})

		t.Run(ep.name+"/source_service_isolation_and_scoped_grant_forwarding", func(t *testing.T) {
			t.Parallel()
			cov := &stubFindingsCoverageStore{
				fn: func(_ context.Context, f FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					if f.SourceService == "guardduty" {
						return FindingsCoverageSummary{}, nil
					}
					return FindingsCoverageSummary{NotSubscribedByService: map[string]int{"securityhub": 2}}, nil
				},
			}
			h := &Handler{Neo4j: ep.make(1), FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
			scopedCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
				Mode:            auth.AuthModeScoped,
				AllowedScopeIDs: []string{"aws:111122223333:us-east-1:aws"},
			})
			_, truth := callSecurityEnvelope(t, h, ep.path+"?source_service=guardduty&account_id=111122223333&region=us-east-1", scopedCtx)
			if !cov.lastReq.Scoped || !reflect.DeepEqual(cov.lastReq.AllowedScopeIDs, []string{"aws:111122223333:us-east-1:aws"}) ||
				cov.lastReq.SourceService != "guardduty" || cov.lastReq.AccountID != "111122223333" || cov.lastReq.Region != "us-east-1" {
				t.Fatalf("forwarded filter = %+v", cov.lastReq)
			}
			for _, om := range truth.Omissions {
				if strings.HasPrefix(om.Section, "coverage") {
					t.Fatalf("guardduty query polluted with coverage omission: %+v", om)
				}
			}

			callsBefore := cov.calls
			emptyCtx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeScoped})
			callSecurityEnvelope(t, h, ep.path, emptyCtx)
			if cov.calls != callsBefore {
				t.Fatalf("empty grant invoked FindingsCoverage (%d -> %d)", callsBefore, cov.calls)
			}
		})

		t.Run(ep.name+"/warnings_truncated_emits_omission", func(t *testing.T) {
			t.Parallel()
			cov := &stubFindingsCoverageStore{
				fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					return FindingsCoverageSummary{WarningsTruncated: true}, nil
				},
			}
			h := &Handler{Neo4j: ep.make(1), FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
			rec, truth := callSecurityEnvelope(t, h, ep.path, nil)
			if rec.Body.Len() > MaxResponseBytes {
				t.Fatalf("response = %d bytes, want <= %d", rec.Body.Len(), MaxResponseBytes)
			}
			if truth.Freshness.State != querycontract.FreshnessFresh {
				t.Fatalf("freshness.state = %q, want fresh", truth.Freshness.State)
			}
			if !hasOmission(truth.Omissions, "coverage.warnings_truncated", 0, "64") {
				t.Fatalf("missing coverage.warnings_truncated omission; got %+v", truth.Omissions)
			}
		})

		t.Run(ep.name+"/coverage_store_error_degrades_gracefully", func(t *testing.T) {
			t.Parallel()
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn}))
			cov := &stubFindingsCoverageStore{
				fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
					return FindingsCoverageSummary{}, errors.New("postgres timeout")
				},
			}
			h := &Handler{Neo4j: ep.make(1), FindingsCoverage: cov, Logger: logger, Profile: querycontract.ProfileLocalAuthoritative}
			_, truth := callSecurityEnvelope(t, h, ep.path, nil)
			if truth.Freshness.State != querycontract.FreshnessStale ||
				truth.Freshness.Cause != "" ||
				truth.Freshness.Detail != "collector coverage warnings read failed; security findings coverage could not be verified" {
				t.Fatalf("coverage error freshness = %+v, want stale with empty cause and failure detail", truth.Freshness)
			}
			if !hasOmission(truth.Omissions, "coverage", 0, "failed") {
				t.Fatalf("missing coverage error omission; got %+v", truth.Omissions)
			}
			if !strings.Contains(logBuf.String(), `"level":"WARN"`) {
				t.Fatalf("expected WARN log on coverage error, got: %s", logBuf.String())
			}
		})
	}
}

func TestSecurityFindingsSummary4KiBBudgetWithAllCoverageGapsAndDeterministicOrder(t *testing.T) {
	t.Parallel()

	manyGroups := make([]map[string]any, 0, maxSummaryGroups+1)
	for i := 0; i < maxSummaryGroups+1; i++ {
		manyGroups = append(manyGroups, map[string]any{
			"key": fmt.Sprintf("CVE-2026-%05d", i), "count": int64(10), "high_count": int64(10),
		})
	}
	fg := &fakeCVEGraph{
		handler: func(cypher string, _ map[string]any) ([]map[string]any, error) {
			if strings.Contains(cypher, "AS total_findings") {
				return []map[string]any{{
					"total_findings": int64(2500), "exploit_populated_count": int64(2500),
					"fix_populated_count": int64(2500), "total_groups": int64(250),
				}}, nil
			}
			return manyGroups, nil
		},
	}
	cov := &stubFindingsCoverageStore{
		fn: func(context.Context, FindingsCoverageFilter) (FindingsCoverageSummary, error) {
			return FindingsCoverageSummary{
				UnreadByService:        map[string]int{"securityhub": 1, "guardduty": 2},
				CappedByService:        map[string]int{"inspector2": 7, "securityhub": 9},
				NotSubscribedByService: map[string]int{"securityhub": 6},
				ScopesTruncated:        true,
				WarningsTruncated:      true,
			}, nil
		},
	}
	h := &Handler{Neo4j: fg, FindingsCoverage: cov, Profile: querycontract.ProfileLocalAuthoritative}
	rec, truth := callSecurityEnvelope(t, h, "/api/v0/security/findings/summary?group_by=finding_type", nil)
	if rec.Body.Len() > maxSummaryResponseBytes {
		t.Fatalf("summary response = %d bytes, want <= %d", rec.Body.Len(), maxSummaryResponseBytes)
	}
	var covSections []string
	for _, om := range truth.Omissions {
		if strings.HasPrefix(om.Section, "coverage") {
			covSections = append(covSections, om.Section)
		}
	}
	wantSections := []string{
		"coverage.capped",
		"coverage.not_subscribed",
		"coverage.scopes_truncated",
		"coverage.warnings_truncated",
		"coverage.unread",
	}
	if !reflect.DeepEqual(covSections, wantSections) {
		t.Fatalf("coverage omission order = %v, want %v", covSections, wantSections)
	}
	if !hasOmission(truth.Omissions, "coverage.scopes_truncated", 0, "2000") {
		t.Fatalf("coverage.scopes_truncated must have Total=0 and mention cap 2000; got %+v", truth.Omissions)
	}
	if !hasOmission(truth.Omissions, "coverage.warnings_truncated", 0, "64") {
		t.Fatalf("coverage.warnings_truncated must have Total=0 and mention cap 64; got %+v", truth.Omissions)
	}
}

func TestApplyFindingsCoverageTruthNeverUpgradesWorseFreshness(t *testing.T) {
	t.Parallel()

	// Nil truth envelope must never panic on direct downgrade or coverage application.
	downgradeFreshnessFromFresh(nil, "detail", querycontract.FreshnessCauseMissingCollectorCompletion)
	if oms := applyFindingsCoverageTruth(nil, FindingsCoverageSummary{UnreadByService: map[string]int{"securityhub": 1}}, nil); !hasOmission(oms, "coverage.unread", 1, "securityhub (1 scope)") {
		t.Fatalf("nil truth unread omissions = %+v", oms)
	}
	if oms := applyFindingsCoverageTruth(nil, FindingsCoverageSummary{}, errors.New("pg timeout")); !hasOmission(oms, "coverage", 0, "failed") {
		t.Fatalf("nil truth error omissions = %+v", oms)
	}

	for _, tc := range []struct {
		name  string
		state querycontract.FreshnessState
		cause querycontract.FreshnessCause
	}{
		{"unavailable", querycontract.FreshnessUnavailable, querycontract.FreshnessCauseDeadLetteredDomain},
		{"building", querycontract.FreshnessBuilding, querycontract.FreshnessCausePendingRepoGeneration},
		{"unknown", querycontract.FreshnessState("unknown"), ""},
		{"stale_existing_cause", querycontract.FreshnessStale, querycontract.FreshnessCauseReducerBacklog},
	} {
		tc := tc
		t.Run(tc.name+"/unread", func(t *testing.T) {
			t.Parallel()
			truth := &querycontract.TruthEnvelope{
				Freshness: querycontract.TruthFreshness{
					State:  tc.state,
					Detail: "existing detail",
					Cause:  tc.cause,
				},
			}
			omissions := applyFindingsCoverageTruth(truth, FindingsCoverageSummary{
				UnreadByService: map[string]int{"securityhub": 2},
			}, nil)
			if truth.Freshness.State != tc.state || truth.Freshness.Cause != tc.cause || truth.Freshness.Detail != "existing detail" {
				t.Fatalf("freshness overwritten: got %+v, want state=%q cause=%q", truth.Freshness, tc.state, tc.cause)
			}
			if !hasOmission(omissions, "coverage.unread", 2, "securityhub (2 scopes)") {
				t.Fatalf("missing coverage.unread omission: %+v", omissions)
			}
		})
		t.Run(tc.name+"/coverage_err", func(t *testing.T) {
			t.Parallel()
			truth := &querycontract.TruthEnvelope{
				Freshness: querycontract.TruthFreshness{
					State:  tc.state,
					Detail: "existing detail",
					Cause:  tc.cause,
				},
			}
			omissions := applyFindingsCoverageTruth(truth, FindingsCoverageSummary{}, errors.New("pg timeout"))
			if truth.Freshness.State != tc.state || truth.Freshness.Cause != tc.cause || truth.Freshness.Detail != "existing detail" {
				t.Fatalf("freshness overwritten on error: got %+v, want state=%q cause=%q", truth.Freshness, tc.state, tc.cause)
			}
			if !hasOmission(omissions, "coverage", 0, "failed") {
				t.Fatalf("missing coverage omission on error: %+v", omissions)
			}
		})
	}
}

type stubCovQueryer struct {
	rows      db.Rows
	err       error
	lastQuery string
}

func (q *stubCovQueryer) QueryContext(_ context.Context, query string, _ ...any) (db.Rows, error) {
	q.lastQuery = query
	if q.err != nil {
		return nil, q.err
	}
	return q.rows, nil
}

type stubCovRows struct {
	idx    int
	closed bool
}

func (r *stubCovRows) Next() bool {
	if r.idx > 0 {
		return false
	}
	r.idx++
	return true
}

func (r *stubCovRows) Scan(dest ...any) error {
	*dest[0].(*string) = "aws:111122223333:us-east-1:aws"
	*dest[1].(*string) = "111122223333"
	*dest[2].(*string) = "us-east-1"
	*dest[3].(*string) = "securityhub"
	*dest[4].(*string) = "service_skipped"
	*dest[5].(*string) = "securityhub-not-subscribed"
	*dest[6].(*string) = "InvalidAccessException"
	*dest[7].(*string) = "DescribeHub"
	*dest[8].(*string) = ""
	*dest[9].(*bool) = false
	return nil
}

func (r *stubCovRows) Err() error { return nil }
func (r *stubCovRows) Close() error {
	r.closed = true
	return nil
}

func TestPostgresFindingsCoverageStoreAdapter(t *testing.T) {
	t.Parallel()

	if NewPostgresFindingsCoverageStoreWithReadStore(nil) != nil {
		t.Fatal("NewPostgresFindingsCoverageStoreWithReadStore(nil) != nil")
	}
	if _, err := (PostgresFindingsCoverageStore{}).SummarizeFindingsCoverage(context.Background(), FindingsCoverageFilter{}); err == nil {
		t.Fatal("zero-value adapter expected error")
	}

	rows := &stubCovRows{}
	q := &stubCovQueryer{rows: rows}
	got, err := NewPostgresFindingsCoverageStoreWithReadStore(q).SummarizeFindingsCoverage(context.Background(), FindingsCoverageFilter{
		SourceService: "securityhub",
	})
	if err != nil {
		t.Fatalf("SummarizeFindingsCoverage: %v", err)
	}
	if !rows.closed {
		t.Fatal("expected rows.Close()")
	}
	if q.lastQuery != pgseccov.ActiveWarningsAllSQL {
		t.Fatal("expected shipped ActiveWarningsAllSQL")
	}
	if !reflect.DeepEqual(got.NotSubscribedByService, map[string]int{"securityhub": 1}) {
		t.Fatalf("NotSubscribedByService = %+v, want securityhub=1", got.NotSubscribedByService)
	}

	sentinel := errors.New("db unreachable")
	if _, err := NewPostgresFindingsCoverageStoreWithReadStore(&stubCovQueryer{err: sentinel}).SummarizeFindingsCoverage(context.Background(), FindingsCoverageFilter{}); !errors.Is(err, sentinel) {
		t.Fatalf("error = %v, want wrapped %v", err, sentinel)
	}
}
