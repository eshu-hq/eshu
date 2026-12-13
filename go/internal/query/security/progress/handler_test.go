// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package progress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/security/remediation"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubEvaluator struct {
	report  remediation.ProgressReport
	err     error
	lastReq remediation.ProgressRequest
	calls   int
}

func (s *stubEvaluator) Evaluate(_ context.Context, req remediation.ProgressRequest) (remediation.ProgressReport, error) {
	s.calls++
	s.lastReq = req
	return s.report, s.err
}

func TestRemediationProgressHandler(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	curr := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)

	t.Run("serves all four longitudinal buckets, verdicts, unticketed exposures, and truth omissions", func(t *testing.T) {
		t.Parallel()
		eval := &stubEvaluator{
			report: remediation.ProgressReport{
				BaselineDate: &base,
				CurrentDate:  &curr,
				Totals: remediation.DiffCounts{
					BaselineCount:                    10,
					CurrentCount:                     4,
					RemediatedCount:                  6,
					PatchedOnActiveCount:             4,
					ClosedReplacedOrRetiredCount:     2,
					ClosedScanStoppedUnverifiedCount: 1,
					NewlyIntroducedCount:             1,
					UnchangedCount:                   3,
					VerifiedRemediationRate:          60.0,
				},
				Deltas: []remediation.FindingDelta{{
					Classification: remediation.DeltaPatchedOnActive,
					Severity:       "CRITICAL",
				}},
				ScanLapseWarnings: []remediation.ScanLapseWarning{{
					AccountID: "123456789012",
					Scope:     "account",
					Reason:    "scan_inactive",
				}},
				TicketVerdicts: []remediation.TicketVerification{{
					WorkItemKey: "DEMO-101",
					Verdict:     remediation.VerdictVerifiedDone,
				}},
				UnticketedExposures: []remediation.UnticketedExposure{{
					AccountID:  "123456789012",
					ResourceID: "i-0abc",
					Verdict:    remediation.VerdictUnassigned,
				}},
				Truth: remediation.TruthMetadata{
					BaselineAvailable:    true,
					CurrentMode:          "snapshot",
					WorkItemsEvaluated:   true,
					RegressionsEvaluated: true,
					ScanLapseDetected:    true,
					EvaluatedAt:          curr,
				},
			},
		}
		h := &Handler{Service: eval, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?account_id=123456789012&baseline_date=2026-11-10&current_date=2026-12-10&project_key=DEMO&max_deltas=50&max_tickets=50", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data  Response                     `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.DeltaBuckets.PatchedOnActiveResource != 4 ||
			env.Data.DeltaBuckets.ClosedResourceReplacedOrRetired != 2 ||
			env.Data.DeltaBuckets.ClosedScanStoppedUnverified != 1 ||
			env.Data.DeltaBuckets.NewlyIntroduced != 1 {
			t.Fatalf("unexpected delta buckets: %+v", env.Data.DeltaBuckets)
		}
		if len(env.Data.TicketVerdicts) != 1 || len(env.Data.UnticketedExposures) != 1 || len(env.Data.ScanLapseWarnings) != 1 {
			t.Fatalf("missing verdicts/exposures/warnings: %+v", env.Data)
		}
		if env.Truth == nil || len(env.Truth.Omissions) == 0 {
			t.Fatalf("expected scan_coverage omission, got truth=%+v", env.Truth)
		}
	})

	t.Run("empty scoped grant short-circuits with zero service calls", func(t *testing.T) {
		t.Parallel()
		eval := &stubEvaluator{}
		h := &Handler{Service: eval, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || eval.calls != 0 {
			t.Fatalf("code=%d calls=%d", rec.Code, eval.calls)
		}
	})

	t.Run("validates bad params, unsupported profile, nil service, and errors", func(t *testing.T) {
		t.Parallel()
		hLW := &Handler{Service: &stubEvaluator{}, Profile: querycontract.ProfileLocalLightweight}
		muxLW := http.NewServeMux()
		hLW.Mount(muxLW)
		rLW := httptest.NewRecorder()
		muxLW.ServeHTTP(rLW, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil))
		if rLW.Code != http.StatusNotImplemented {
			t.Fatalf("lw status = %d, want 501", rLW.Code)
		}

		hProd := &Handler{Service: &stubEvaluator{}, Profile: querycontract.ProfileProduction}
		muxProd := http.NewServeMux()
		hProd.Mount(muxProd)
		for _, u := range []string{
			"/api/v0/security/remediation/progress?baseline_date=not-a-date",
			"/api/v0/security/remediation/progress?baseline_date=2026-12-10&current_date=2026-11-01",
			"/api/v0/security/remediation/progress?baseline_window_days=999",
			"/api/v0/security/remediation/progress?max_deltas=0",
			"/api/v0/security/remediation/progress?max_tickets=9999",
		} {
			r := httptest.NewRecorder()
			muxProd.ServeHTTP(r, httptest.NewRequest(http.MethodGet, u, nil))
			if r.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400", u, r.Code)
			}
		}

		hNil := &Handler{Service: NewPostgresEvaluator(nil, nil), Profile: querycontract.ProfileProduction}
		muxNil := http.NewServeMux()
		hNil.Mount(muxNil)
		rNil := httptest.NewRecorder()
		muxNil.ServeHTTP(rNil, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil))
		if rNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil handler status = %d, want 503", rNil.Code)
		}

		hErr := &Handler{Service: &stubEvaluator{err: errors.New("boom")}, Profile: querycontract.ProfileProduction}
		muxErr := http.NewServeMux()
		hErr.Mount(muxErr)
		rErr := httptest.NewRecorder()
		muxErr.ServeHTTP(rErr, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil))
		if rErr.Code != http.StatusInternalServerError {
			t.Fatalf("err status = %d, want 500", rErr.Code)
		}
	})

	t.Run("whitespace-only scoped grants fail closed and Allowed grants populate ScopeIDs", func(t *testing.T) {
		t.Parallel()
		eval := &stubEvaluator{}
		h := &Handler{Service: eval, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedScopeIDs:      []string{"  ", "\t"},
			AllowedRepositoryIDs: []string{" "},
		}))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || eval.calls != 0 {
			t.Fatalf("whitespace grant: code=%d calls=%d body=%s", rec.Code, eval.calls, rec.Body.String())
		}
		var env struct {
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
			t.Fatalf("expected TruthBasisNoBackendRead, got %+v err=%v", env.Truth, err)
		}

		allowedIDs := grantedScopeIDs(querycontract.RepositoryAccessFilter{
			Allowed: map[string]struct{}{"  scope-prog-1 ": {}, "   ": {}},
		})
		if len(allowedIDs) != 1 || allowedIDs[0] != "scope-prog-1" {
			t.Fatalf("grantedScopeIDs(Allowed) = %v, want [scope-prog-1]", allowedIDs)
		}

		reqOK := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil)
		reqOK = reqOK.WithContext(auth.ContextWithAuthContext(reqOK.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{"scope-prog-2"},
		}))
		recOK := httptest.NewRecorder()
		mux.ServeHTTP(recOK, reqOK)
		if recOK.Code != http.StatusOK || len(eval.lastReq.ScopeIDs) != 1 || eval.lastReq.ScopeIDs[0] != "scope-prog-2" {
			t.Fatalf("granted progress code=%d scopeIDs=%v", recOK.Code, eval.lastReq.ScopeIDs)
		}
	})

	t.Run("db.ErrReaderStale returns 503 with Retry-After", func(t *testing.T) {
		t.Parallel()
		h := &Handler{
			Service: &stubEvaluator{err: fmt.Errorf("replica stale: %w", db.ErrReaderStale)},
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("stale status = %d, want 503 body=%s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After header on 503")
		}
	})

	t.Run("fitResponseBudget trims unticketed_exposures, scan_lapse_warnings, and by_account via binary search", func(t *testing.T) {
		t.Parallel()
		big := strings.Repeat("z", 1200)
		unticketed := make([]remediation.UnticketedExposure, 240)
		for i := range unticketed {
			unticketed[i] = remediation.UnticketedExposure{
				AccountID:  "123456789012",
				ResourceID: fmt.Sprintf("i-%04d-%s", i, big),
				Verdict:    remediation.VerdictUnassigned,
			}
		}
		lapses := make([]remediation.ScanLapseWarning, 20)
		for i := range lapses {
			lapses[i] = remediation.ScanLapseWarning{AccountID: "123456789012", Reason: big}
		}
		accts := make([]remediation.AccountRollup, 20)
		for i := range accts {
			accts[i] = remediation.AccountRollup{AccountID: fmt.Sprintf("acct-%03d-%s", i, big)}
		}
		resp := Response{
			ByAccount:           accts,
			ByResourceType:      []remediation.ResourceTypeRollup{},
			BySeverity:          []remediation.SeverityRollup{},
			Deltas:              []remediation.FindingDelta{},
			ScanLapseWarnings:   lapses,
			TicketVerdicts:      []remediation.TicketVerification{},
			UnticketedExposures: unticketed,
		}
		truth := querycontract.BuildTruthEnvelope(querycontract.ProfileProduction, CapabilityRemediationProgress, querycontract.TruthBasisSemanticFacts, "test")
		got, gotTruth := fitResponseBudget(resp, truth)
		if estimatedBytes(got, gotTruth) >= MaxResponseBytes-2048 {
			t.Fatalf("fitted bytes = %d, want < %d", estimatedBytes(got, gotTruth), MaxResponseBytes-2048)
		}
		if !got.Truncated || gotTruth == nil || !gotTruth.Truncated || len(got.UnticketedExposures) >= len(unticketed) {
			t.Fatalf("expected unticketed_exposures trimmed: truncated=%v truth=%+v len=%d", got.Truncated, gotTruth, len(got.UnticketedExposures))
		}
	})

	t.Run("forwards offset and emits next_offset and pagination when slices truncate", func(t *testing.T) {
		t.Parallel()
		eval := &stubEvaluator{
			report: remediation.ProgressReport{
				Deltas: []remediation.FindingDelta{
					{Classification: remediation.DeltaPatchedOnActive, Severity: "HIGH"},
					{Classification: remediation.DeltaNewlyIntroduced, Severity: "MEDIUM"},
				},
				TotalDeltas: 5,
				Truncated:   true,
				Truth: remediation.TruthMetadata{
					BaselineAvailable:  true,
					PartialOrTruncated: true,
					TruncationReasons:  []string{"deltas_limit_reached"},
				},
			},
		}
		h := &Handler{Service: eval, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?max_deltas=2&offset=2", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if eval.lastReq.Offset != 2 {
			t.Fatalf("ProgressRequest.Offset = %d, want 2", eval.lastReq.Offset)
		}
		var env struct {
			Data Response `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Offset != 2 || env.Data.NextOffset == nil || *env.Data.NextOffset != 4 || !env.Data.Pagination.HasMore || env.Data.Pagination.TotalCount != 5 {
			t.Fatalf("progress pagination = %+v", env.Data)
		}
	})

	t.Run("mixed max_deltas and max_tickets continuation via section_pagination and section selector avoids repeating sibling tickets", func(t *testing.T) {
		t.Parallel()
		tickets := make([]remediation.TicketVerification, 10)
		for i := range tickets {
			tickets[i] = remediation.TicketVerification{WorkItemKey: fmt.Sprintf("SEC-%03d", i+1), Verdict: remediation.VerdictVerifiedDone}
		}
		allDeltas := []remediation.FindingDelta{
			{Classification: remediation.DeltaPatchedOnActive, Severity: "CRITICAL"},
			{Classification: remediation.DeltaPatchedOnActive, Severity: "HIGH"},
			{Classification: remediation.DeltaNewlyIntroduced, Severity: "MEDIUM"},
			{Classification: remediation.DeltaNewlyIntroduced, Severity: "LOW"},
		}
		eval := &stubEvaluator{
			report: remediation.ProgressReport{
				Deltas:              allDeltas[:2],
				TotalDeltas:         len(allDeltas),
				TicketVerdicts:      tickets,
				TotalTicketVerdicts: len(tickets),
				ByAccount:           []remediation.AccountRollup{{AccountID: "111111111111"}, {AccountID: "222222222222"}},
				TotalByAccount:      2,
				Truncated:           true,
				Truth: remediation.TruthMetadata{
					BaselineAvailable:  true,
					WorkItemsEvaluated: true,
					PartialOrTruncated: true,
					TruncationReasons:  []string{"deltas_limit_reached"},
				},
			},
		}
		h := &Handler{Service: eval, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req1 := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?max_deltas=2&max_tickets=100", nil)
		req1.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec1 := httptest.NewRecorder()
		mux.ServeHTTP(rec1, req1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("page 1 status=%d body=%s", rec1.Code, rec1.Body.String())
		}
		var env1 struct {
			Data Response `json:"data"`
		}
		if err := json.Unmarshal(rec1.Body.Bytes(), &env1); err != nil {
			t.Fatalf("unmarshal page 1: %v", err)
		}
		if env1.Data.NextOffset == nil || *env1.Data.NextOffset != 2 {
			t.Fatalf("page 1 next_offset = %v, want 2", env1.Data.NextOffset)
		}
		if env1.Data.Pagination.Limit != 2 || env1.Data.Pagination.TotalCount != 4 || env1.Data.Pagination.NextArgs["section"] != "deltas" {
			t.Fatalf("page 1 pagination must bind leading section deltas without contradictory limit/total: %+v", env1.Data.Pagination)
		}
		ticketsPage := env1.Data.SectionPagination["ticket_verdicts"]
		if ticketsPage.Truncated || ticketsPage.NextOffset != nil || ticketsPage.Pagination.HasMore || ticketsPage.Pagination.TotalCount != 10 {
			t.Fatalf("ticket_verdicts section_pagination should be complete on page 1: %+v", ticketsPage)
		}

		// Follow next_args with section=deltas&offset=2: returns remaining deltas without repeating ticket_verdicts.
		eval.report = remediation.ProgressReport{
			Deltas:              allDeltas[2:],
			TotalDeltas:         len(allDeltas),
			TotalTicketVerdicts: len(tickets),
			TotalByAccount:      2,
			Truncated:           false,
			Truth: remediation.TruthMetadata{
				BaselineAvailable:  true,
				WorkItemsEvaluated: true,
			},
		}
		req2 := httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?section=deltas&max_deltas=2&max_tickets=100&offset=2", nil)
		req2.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec2 := httptest.NewRecorder()
		mux.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("page 2 status=%d body=%s", rec2.Code, rec2.Body.String())
		}
		if eval.lastReq.Section != "deltas" || eval.lastReq.Offset != 2 {
			t.Fatalf("page 2 request = %+v", eval.lastReq)
		}
		var env2 struct {
			Data Response `json:"data"`
		}
		if err := json.Unmarshal(rec2.Body.Bytes(), &env2); err != nil {
			t.Fatalf("unmarshal page 2: %v", err)
		}
		if len(env2.Data.Deltas) != 2 || len(env2.Data.TicketVerdicts) != 0 || len(env2.Data.ByAccount) != 0 {
			t.Fatalf("page 2 should return only deltas without repeating tickets or accounts: deltas=%d tickets=%d accounts=%d", len(env2.Data.Deltas), len(env2.Data.TicketVerdicts), len(env2.Data.ByAccount))
		}
		if env2.Data.Truncated || env2.Data.NextOffset != nil || env2.Data.Pagination.HasMore {
			t.Fatalf("page 2 terminal continuation unexpected: %+v", env2.Data.Pagination)
		}
		if _, hasUnrequested := env2.Data.SectionPagination["ticket_verdicts"]; hasUnrequested {
			t.Fatalf("section=deltas must omit unrequested ticket_verdicts from section_pagination: %+v", env2.Data.SectionPagination)
		}

		// Invalid section returns 400.
		recBad := httptest.NewRecorder()
		mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v0/security/remediation/progress?section=bogus", nil))
		if recBad.Code != http.StatusBadRequest {
			t.Fatalf("invalid section status=%d, want 400", recBad.Code)
		}
	})
}
