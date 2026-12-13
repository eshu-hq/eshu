// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisor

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
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubStore struct {
	checks        []cloudposture.TrustedAdvisorCheckRow
	summary       cloudposture.TrustedAdvisorCheckSummary
	resources     []cloudposture.TrustedAdvisorResourceRow
	resCount      int64
	err           error
	lastCheckFilt cloudposture.TrustedAdvisorCheckFilter
	lastResFilt   cloudposture.TrustedAdvisorResourceFilter
	calls         int
}

func (s *stubStore) ListChecks(_ context.Context, f cloudposture.TrustedAdvisorCheckFilter) ([]cloudposture.TrustedAdvisorCheckRow, error) {
	s.calls++
	s.lastCheckFilt = f
	return s.checks, s.err
}

func (s *stubStore) CountChecks(_ context.Context, f cloudposture.TrustedAdvisorCheckFilter, _ string, _ int) (cloudposture.TrustedAdvisorCheckSummary, error) {
	s.calls++
	s.lastCheckFilt = f
	return s.summary, s.err
}

func (s *stubStore) ListResources(_ context.Context, f cloudposture.TrustedAdvisorResourceFilter) ([]cloudposture.TrustedAdvisorResourceRow, error) {
	s.calls++
	s.lastResFilt = f
	return s.resources, s.err
}

func (s *stubStore) CountResources(_ context.Context, _ cloudposture.TrustedAdvisorResourceFilter) (int64, error) {
	s.calls++
	return s.resCount, s.err
}

func TestSummarizeChecksListChecksAndListResources(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

	t.Run("summary, checks, and resources serve canonical envelopes", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{
			summary: cloudposture.TrustedAdvisorCheckSummary{
				TotalChecks:         3,
				ErrorChecks:         2,
				WarningChecks:       1,
				TotalErrorResources: 7,
				Groups:              []cloudposture.TrustedAdvisorCheckGroup{{Key: "ERROR", CheckCount: 2, TotalErrorResources: 7}},
			},
			checks: []cloudposture.TrustedAdvisorCheckRow{{
				Provider: "aws", AccountID: "123456789012", CheckID: "chk-sg-open",
				Name: "Security Groups - Unrestricted Access", Status: "ERROR", Source: "ta_check",
				AWSService: "ec2", Category: "security", ErrorCount: 4, ObservedAt: now,
			}},
			resources: []cloudposture.TrustedAdvisorResourceRow{{
				Provider: "aws", AccountID: "123456789012", Region: "us-east-1",
				CheckID: "chk-sg-open", ResourceID: "res-1", TargetResourceID: "sg-0123",
				Status: "ERROR", IsExcluded: true, ObservedAt: now,
			}},
			resCount: 1,
		}
		h := &Handler{Store: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		reqSum := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks/summary?group_by=status&status=ERROR", nil)
		reqSum.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		recSum := httptest.NewRecorder()
		mux.ServeHTTP(recSum, reqSum)
		if recSum.Code != http.StatusOK {
			t.Fatalf("summary status=%d body=%s", recSum.Code, recSum.Body.String())
		}
		var sumEnv struct {
			Data CheckSummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(recSum.Body.Bytes(), &sumEnv); err != nil || sumEnv.Data.Summary.TotalChecks != 3 || len(sumEnv.Data.Groups) != 1 {
			t.Fatalf("unexpected summary: %+v err=%v", sumEnv.Data, err)
		}
		if store.calls != 1 {
			t.Fatalf("summarizeChecks issued %d CountChecks calls, want 1", store.calls)
		}

		reqChk := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks?account_id=123456789012&limit=10", nil)
		reqChk.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		recChk := httptest.NewRecorder()
		mux.ServeHTTP(recChk, reqChk)
		if recChk.Code != http.StatusOK {
			t.Fatalf("checks status=%d body=%s", recChk.Code, recChk.Body.String())
		}
		var chkEnv struct {
			Data CheckListResponse `json:"data"`
		}
		if err := json.Unmarshal(recChk.Body.Bytes(), &chkEnv); err != nil || chkEnv.Data.Count != 1 || chkEnv.Data.Pagination.SuggestedRollupTool != SuggestedRollupTool {
			t.Fatalf("unexpected checks: %+v err=%v", chkEnv.Data, err)
		}

		reqRes := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/resources?check_id=chk-sg-open&include_excluded=true&limit=10", nil)
		reqRes.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		recRes := httptest.NewRecorder()
		mux.ServeHTTP(recRes, reqRes)
		if recRes.Code != http.StatusOK {
			t.Fatalf("resources status=%d body=%s", recRes.Code, recRes.Body.String())
		}
		if !store.lastResFilt.IncludeExcluded {
			t.Fatal("expected include_excluded=true forwarded to store")
		}
	})

	t.Run("empty scoped grant short-circuits across all three routes", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{}
		h := &Handler{Store: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		for _, path := range []string{
			"/api/v0/security/trusted-advisor/checks/summary?group_by=status",
			"/api/v0/security/trusted-advisor/checks",
			"/api/v0/security/trusted-advisor/resources",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || store.calls != 0 {
				t.Fatalf("%s code=%d calls=%d", path, rec.Code, store.calls)
			}
		}
	})

	t.Run("validates invalid params, lightweight profile, nil store, and errors", func(t *testing.T) {
		t.Parallel()
		hLW := &Handler{Store: &stubStore{}, Profile: querycontract.ProfileLocalLightweight}
		muxLW := http.NewServeMux()
		hLW.Mount(muxLW)
		for _, p := range []string{
			"/api/v0/security/trusted-advisor/checks/summary",
			"/api/v0/security/trusted-advisor/checks",
			"/api/v0/security/trusted-advisor/resources",
		} {
			r := httptest.NewRecorder()
			muxLW.ServeHTTP(r, httptest.NewRequest(http.MethodGet, p, nil))
			if r.Code != http.StatusNotImplemented {
				t.Fatalf("%s lw status=%d want 501", p, r.Code)
			}
		}

		hProd := &Handler{Store: &stubStore{}, Profile: querycontract.ProfileProduction}
		muxProd := http.NewServeMux()
		hProd.Mount(muxProd)
		for _, bad := range []string{
			"/api/v0/security/trusted-advisor/checks/summary?group_by=bogus",
			"/api/v0/security/trusted-advisor/checks?status=BAD",
			"/api/v0/security/trusted-advisor/checks?source=bad_src",
			"/api/v0/security/trusted-advisor/checks?limit=999",
			"/api/v0/security/trusted-advisor/checks?offset=100001",
			"/api/v0/security/trusted-advisor/resources?include_excluded=nope",
			"/api/v0/security/trusted-advisor/resources?offset=-1",
			"/api/v0/security/trusted-advisor/resources?offset=100001",
		} {
			r := httptest.NewRecorder()
			muxProd.ServeHTTP(r, httptest.NewRequest(http.MethodGet, bad, nil))
			if r.Code != http.StatusBadRequest {
				t.Fatalf("%s status=%d want 400", bad, r.Code)
			}
		}

		hNil := &Handler{Profile: querycontract.ProfileProduction}
		muxNil := http.NewServeMux()
		hNil.Mount(muxNil)
		rNil := httptest.NewRecorder()
		muxNil.ServeHTTP(rNil, httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks", nil))
		if rNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil store status=%d want 503", rNil.Code)
		}

		hErr := &Handler{Store: &stubStore{err: errors.New("boom")}, Profile: querycontract.ProfileProduction}
		muxErr := http.NewServeMux()
		hErr.Mount(muxErr)
		rErr := httptest.NewRecorder()
		muxErr.ServeHTTP(rErr, httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/resources", nil))
		if rErr.Code != http.StatusInternalServerError {
			t.Fatalf("err status=%d want 500", rErr.Code)
		}
	})

	t.Run("whitespace-only scoped grants fail closed, Allowed grants populate ScopeIDs, and list omits group_by", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{}
		h := &Handler{Store: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		for _, path := range []string{
			"/api/v0/security/trusted-advisor/checks/summary?group_by=status",
			"/api/v0/security/trusted-advisor/checks",
			"/api/v0/security/trusted-advisor/resources",
		} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
				Mode:                 auth.AuthModeScoped,
				AllowedScopeIDs:      []string{"  ", "\n"},
				AllowedRepositoryIDs: []string{"\t"},
			}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || store.calls != 0 {
				t.Fatalf("%s whitespace grant: code=%d calls=%d body=%s", path, rec.Code, store.calls, rec.Body.String())
			}
			var env struct {
				Truth *querycontract.TruthEnvelope `json:"truth"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
				t.Fatalf("%s expected TruthBasisNoBackendRead, got %+v err=%v", path, env.Truth, err)
			}
		}

		allowedIDs := grantedScopeIDs(querycontract.RepositoryAccessFilter{
			Allowed: map[string]struct{}{"  scope-ta-1 ": {}, "   ": {}},
		})
		if len(allowedIDs) != 1 || allowedIDs[0] != "scope-ta-1" {
			t.Fatalf("grantedScopeIDs(Allowed) = %v, want [scope-ta-1]", allowedIDs)
		}

		reqList := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks?group_by=ignored_on_list", nil)
		reqList.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		reqList = reqList.WithContext(auth.ContextWithAuthContext(reqList.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{"scope-ta-2"},
		}))
		recList := httptest.NewRecorder()
		mux.ServeHTTP(recList, reqList)
		if recList.Code != http.StatusOK {
			t.Fatalf("checks granted status=%d body=%s", recList.Code, recList.Body.String())
		}
		if len(store.lastCheckFilt.ScopeIDs) != 1 || store.lastCheckFilt.ScopeIDs[0] != "scope-ta-2" {
			t.Fatalf("ScopeIDs = %v, want [scope-ta-2]", store.lastCheckFilt.ScopeIDs)
		}
		var chkEnv struct {
			Data CheckListResponse `json:"data"`
		}
		if err := json.Unmarshal(recList.Body.Bytes(), &chkEnv); err != nil || chkEnv.Data.Filters.GroupBy != "" {
			t.Fatalf("checks list must not echo group_by, got %+v err=%v", chkEnv.Data.Filters, err)
		}
	})

	t.Run("db.ErrReaderStale returns 503 with Retry-After across all three routes", func(t *testing.T) {
		t.Parallel()
		staleErr := fmt.Errorf("replica stale: %w", db.ErrReaderStale)
		h := &Handler{Store: &stubStore{err: staleErr}, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		for _, path := range []string{
			"/api/v0/security/trusted-advisor/checks/summary?group_by=status",
			"/api/v0/security/trusted-advisor/checks",
			"/api/v0/security/trusted-advisor/resources",
		} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s stale status=%d want 503 body=%s", path, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("%s missing Retry-After on 503", path)
			}
		}
	})

	t.Run("summary enforces 4 KiB byte budget via binary search with truth.truncated", func(t *testing.T) {
		t.Parallel()
		groups := make([]cloudposture.TrustedAdvisorCheckGroup, 80)
		for i := range groups {
			groups[i] = cloudposture.TrustedAdvisorCheckGroup{
				Key:                 fmt.Sprintf("service-%03d-%s", i, strings.Repeat("y", 48)),
				CheckCount:          int64(100 - i),
				TotalErrorResources: int64(i + 1),
			}
		}
		h := &Handler{
			Store: &stubStore{summary: cloudposture.TrustedAdvisorCheckSummary{
				TotalChecks: 500,
				ErrorChecks: 100,
				Groups:      groups,
			}},
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks/summary?group_by=aws_service&limit=100", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if rec.Body.Len() > MaxSummaryResponseBytes {
			t.Fatalf("summary response %d bytes exceeds %d ceiling", rec.Body.Len(), MaxSummaryResponseBytes)
		}
		var env struct {
			Data  CheckSummaryResponse         `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !env.Data.Truncated || env.Truth == nil || !env.Truth.Truncated || len(env.Data.Groups) >= len(groups) {
			t.Fatalf("expected truncated summary, got data.truncated=%v truth=%+v groups=%d", env.Data.Truncated, env.Truth, len(env.Data.Groups))
		}
		if env.Data.NextOffset == nil || *env.Data.NextOffset != len(env.Data.Groups) || !env.Data.Pagination.HasMore {
			t.Fatalf("expected advancing next_offset and pagination after summary budget trim: next_offset=%v pagination=%+v", env.Data.NextOffset, env.Data.Pagination)
		}
	})

	t.Run("summary forwards offset and emits next_offset and pagination", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{
			summary: cloudposture.TrustedAdvisorCheckSummary{
				TotalChecks: 10,
				Truncated:   true,
				Groups: []cloudposture.TrustedAdvisorCheckGroup{
					{Key: "ec2", CheckCount: 4},
					{Key: "rds", CheckCount: 3},
				},
			},
		}
		h := &Handler{Store: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/trusted-advisor/checks/summary?group_by=aws_service&limit=2&offset=4", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if store.lastCheckFilt.Offset != 4 {
			t.Fatalf("CountChecks filter.Offset = %d, want 4", store.lastCheckFilt.Offset)
		}
		var env struct {
			Data CheckSummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Offset != 4 || env.Data.NextOffset == nil || *env.Data.NextOffset != 6 || !env.Data.Pagination.HasMore {
			t.Fatalf("advisor summary pagination = %+v", env.Data)
		}
	})
}
