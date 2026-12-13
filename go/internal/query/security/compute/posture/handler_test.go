// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package posture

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
	"github.com/eshu-hq/eshu/go/internal/reducer/internetexposure"
	"github.com/eshu-hq/eshu/go/internal/security/exposure"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/cloudposture"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubPostureStore struct {
	rows       []cloudposture.PostureRow
	totals     cloudposture.PostureTotals
	groups     []cloudposture.PostureRollupGroup
	listErr    error
	countErr   error
	rollupErr  error
	lastFilter cloudposture.PostureFilter
	lastGroup  string
	calls      int
}

func (s *stubPostureStore) List(_ context.Context, filter cloudposture.PostureFilter) ([]cloudposture.PostureRow, error) {
	s.calls++
	s.lastFilter = filter
	return s.rows, s.listErr
}

func (s *stubPostureStore) Count(_ context.Context, filter cloudposture.PostureFilter) (cloudposture.PostureTotals, error) {
	s.calls++
	s.lastFilter = filter
	return s.totals, s.countErr
}

func (s *stubPostureStore) Rollup(_ context.Context, filter cloudposture.PostureFilter, groupBy string, _ int) ([]cloudposture.PostureRollupGroup, error) {
	s.calls++
	s.lastFilter = filter
	s.lastGroup = groupBy
	return s.groups, s.rollupErr
}

type stubAccountStore struct {
	rows       []cloudposture.AccountMetadataRow
	err        error
	lastFilter cloudposture.AccountMetadataFilter
}

func (s *stubAccountStore) List(_ context.Context, f cloudposture.AccountMetadataFilter) ([]cloudposture.AccountMetadataRow, error) {
	s.lastFilter = f
	return s.rows, s.err
}

type stubECRRefs struct {
	refs map[string][]exposure.ECRRuntimeReference
	err  error
}

func (s *stubECRRefs) ListECRRuntimeReferences(_ context.Context, _ []string, _ []string) (map[string][]exposure.ECRRuntimeReference, error) {
	return s.refs, s.err
}

func TestSummarizeComputePostureAndListComputePosture(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	digest := "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	t.Run("list filters, enriches account alias and ECR runtime exposure, and sets pagination", func(t *testing.T) {
		t.Parallel()
		store := &stubPostureStore{
			rows: []cloudposture.PostureRow{
				{
					Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
					Region: "us-east-1", ResourceType: "AWS_ECR_CONTAINER_IMAGE", ResourceID: "img-1",
					ImageDigest: digest, Platform: "UBUNTU_20_04", EOLStatus: "EOL",
					ScanStatus: "ACTIVE", CriticalCount: 3, HighCount: 4, PublicExploitCount: 1,
					FixOSUpdate: 2, ObservedAt: now,
				},
			},
			totals: cloudposture.PostureTotals{TotalResources: 1},
		}
		h := &Handler{
			Posture: store,
			Accounts: &stubAccountStore{rows: []cloudposture.AccountMetadataRow{
				{Provider: "aws", AccountID: "123456789012", Alias: "demo-prod", Environment: "PROD"},
			}},
			ECRReferences: &stubECRRefs{refs: map[string][]exposure.ECRRuntimeReference{
				digest: {{
					Kind:              exposure.ECRRuntimeRefECSTask,
					WorkloadUID:       "ecs:task:1",
					ImageDigest:       digest,
					Active:            true,
					ExposureTier:      internetexposure.ExposureTierPublicViaLB,
					OpenInternetPorts: []int{443},
				}},
			}},
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture?account_id=123456789012&env=prod&eol_only=true&has_public_exploit=true&fix_available=true&limit=10", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data  ListResponse                 `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Count != 1 || env.Data.Items[0].AccountAlias != "demo-prod" || env.Data.Items[0].Environment != "PROD" {
			t.Fatalf("unexpected items: %+v", env.Data.Items)
		}
		if env.Data.Items[0].ExposureTier != string(internetexposure.ExposureTierPublicViaLB) || len(env.Data.Items[0].OpenInternetPorts) != 1 {
			t.Fatalf("expected ECR exposure enrichment, got %+v", env.Data.Items[0])
		}
		if env.Data.Pagination.SuggestedRollupTool != SuggestedRollupTool || env.Data.Pagination.TotalCount != 1 {
			t.Fatalf("unexpected pagination: %+v", env.Data.Pagination)
		}
		if !store.lastFilter.EOLOnly || store.lastFilter.Environment != "PROD" {
			t.Fatalf("unexpected filter forwarded: %+v", store.lastFilter)
		}
	})

	t.Run("empty scoped grant short-circuits with zero backend calls", func(t *testing.T) {
		t.Parallel()
		store := &stubPostureStore{}
		h := &Handler{Posture: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		for _, path := range []string{"/api/v0/security/compute-posture", "/api/v0/security/compute-posture/summary?group_by=platform"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeScoped}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s status = %d, body = %s", path, rec.Code, rec.Body.String())
			}
			if store.calls != 0 {
				t.Fatalf("%s issued %d backend calls on empty grant", path, store.calls)
			}
		}
	})

	t.Run("summary rollup returns totals and groups", func(t *testing.T) {
		t.Parallel()
		store := &stubPostureStore{
			totals: cloudposture.PostureTotals{TotalResources: 10, EOLResources: 3, WithFixAvailable: 7},
			groups: []cloudposture.PostureRollupGroup{{Key: "CENTOS_7", ResourceCount: 3, EOLResourceCount: 3, CriticalCount: 12}},
		}
		h := &Handler{Posture: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture/summary?group_by=platform&eol_only=true", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data SummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Totals.TotalResources != 10 || len(env.Data.Groups) != 1 || env.Data.Groups[0].Key != "CENTOS_7" {
			t.Fatalf("unexpected summary: %+v", env.Data)
		}
	})

	t.Run("rejects invalid params, unsupported profile, nil store, and backend errors", func(t *testing.T) {
		t.Parallel()
		h := &Handler{Posture: &stubPostureStore{}, Profile: querycontract.ProfileLocalLightweight}
		mux := http.NewServeMux()
		h.Mount(mux)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture", nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("lightweight status = %d, want 501", rec.Code)
		}

		hProd := &Handler{Posture: &stubPostureStore{}, Profile: querycontract.ProfileProduction}
		muxProd := http.NewServeMux()
		hProd.Mount(muxProd)
		for _, badURL := range []string{
			"/api/v0/security/compute-posture?env=staging",
			"/api/v0/security/compute-posture?eol_only=maybe",
			"/api/v0/security/compute-posture?limit=999",
			"/api/v0/security/compute-posture?offset=-1",
			"/api/v0/security/compute-posture?offset=100001",
			"/api/v0/security/compute-posture/summary?group_by=bogus",
		} {
			r := httptest.NewRecorder()
			muxProd.ServeHTTP(r, httptest.NewRequest(http.MethodGet, badURL, nil))
			if r.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400", badURL, r.Code)
			}
		}

		hNil := &Handler{Profile: querycontract.ProfileProduction}
		muxNil := http.NewServeMux()
		hNil.Mount(muxNil)
		rNil := httptest.NewRecorder()
		muxNil.ServeHTTP(rNil, httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture", nil))
		if rNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil store status = %d, want 503", rNil.Code)
		}

		hErr := &Handler{Posture: &stubPostureStore{listErr: errors.New("db down")}, Profile: querycontract.ProfileProduction}
		muxErr := http.NewServeMux()
		hErr.Mount(muxErr)
		rErr := httptest.NewRecorder()
		muxErr.ServeHTTP(rErr, httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture", nil))
		if rErr.Code != http.StatusInternalServerError {
			t.Fatalf("error store status = %d, want 500", rErr.Code)
		}
	})

	t.Run("whitespace-only scoped grants fail closed and Allowed grants populate ScopeIDs", func(t *testing.T) {
		t.Parallel()
		store := &stubPostureStore{}
		h := &Handler{Posture: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)

		for _, path := range []string{"/api/v0/security/compute-posture", "/api/v0/security/compute-posture/summary?group_by=platform"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
				Mode:                 auth.AuthModeScoped,
				AllowedScopeIDs:      []string{"  ", "\t"},
				AllowedRepositoryIDs: []string{" "},
			}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK || store.calls != 0 {
				t.Fatalf("%s whitespace grant: status=%d calls=%d body=%s", path, rec.Code, store.calls, rec.Body.String())
			}
			var env struct {
				Truth *querycontract.TruthEnvelope `json:"truth"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || env.Truth == nil || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
				t.Fatalf("%s expected TruthBasisNoBackendRead, got %+v err=%v", path, env.Truth, err)
			}
		}

		// Allowed map populated directly must also populate filter.ScopeIDs via RepositorySearchIDs.
		allowedScopeIDs := grantedScopeIDs(querycontract.RepositoryAccessFilter{
			Allowed: map[string]struct{}{"  scope-allowed-1 ": {}, "   ": {}},
		})
		if len(allowedScopeIDs) != 1 || allowedScopeIDs[0] != "scope-allowed-1" {
			t.Fatalf("grantedScopeIDs(Allowed) = %v, want [scope-allowed-1]", allowedScopeIDs)
		}
		reqGranted := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture?group_by=ignored_on_list", nil)
		reqGranted.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		reqGranted = reqGranted.WithContext(auth.ContextWithAuthContext(reqGranted.Context(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{"scope-a"},
		}))
		recGranted := httptest.NewRecorder()
		mux.ServeHTTP(recGranted, reqGranted)
		if recGranted.Code != http.StatusOK {
			t.Fatalf("granted status=%d body=%s", recGranted.Code, recGranted.Body.String())
		}
		if len(store.lastFilter.ScopeIDs) != 1 || store.lastFilter.ScopeIDs[0] != "scope-a" {
			t.Fatalf("expected ScopeIDs=[scope-a], got %v", store.lastFilter.ScopeIDs)
		}
		var listEnv struct {
			Data ListResponse `json:"data"`
		}
		if err := json.Unmarshal(recGranted.Body.Bytes(), &listEnv); err != nil || listEnv.Data.Filters.GroupBy != "" {
			t.Fatalf("list route must not echo group_by, got %+v err=%v", listEnv.Data.Filters, err)
		}
	})

	t.Run("db.ErrReaderStale returns 503 with Retry-After on list and summary", func(t *testing.T) {
		t.Parallel()
		staleErr := fmt.Errorf("read replica behind: %w", db.ErrReaderStale)
		h := &Handler{
			Posture: &stubPostureStore{listErr: staleErr, countErr: staleErr, rollupErr: staleErr},
			Profile: querycontract.ProfileProduction,
		}
		mux := http.NewServeMux()
		h.Mount(mux)
		for _, path := range []string{"/api/v0/security/compute-posture", "/api/v0/security/compute-posture/summary?group_by=platform"} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusServiceUnavailable {
				t.Fatalf("%s stale status = %d, want 503 (body=%s)", path, rec.Code, rec.Body.String())
			}
			if rec.Header().Get("Retry-After") == "" {
				t.Fatalf("%s missing Retry-After header on 503", path)
			}
		}
	})

	t.Run("enrichItems uses fencing_token freshness tiebreak and forwards AccountID", func(t *testing.T) {
		t.Parallel()
		acctStore := &stubAccountStore{
			rows: []cloudposture.AccountMetadataRow{
				{ScopeID: "scope-a", Provider: "aws", AccountID: "123456789012", Alias: "prod-fresh", Environment: "PROD", FencingToken: 20, ObservedAt: now},
				{ScopeID: "scope-z", Provider: "aws", AccountID: "123456789012", Alias: "stale-nonprod", Environment: "NON-PROD", FencingToken: 10, ObservedAt: now.Add(time.Hour)},
			},
		}
		store := &stubPostureStore{
			rows: []cloudposture.PostureRow{{
				Provider: "aws", SourceService: "inspector2", AccountID: "123456789012",
				Region: "us-east-1", ResourceType: "aws_ec2_instance", ResourceID: "i-1",
				ScanStatus: "ACTIVE", ObservedAt: now,
			}},
		}
		h := &Handler{Posture: store, Accounts: acctStore, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture?account_id=123456789012", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var env struct {
			Data ListResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Items[0].AccountAlias != "prod-fresh" || env.Data.Items[0].Environment != "PROD" {
			t.Fatalf("expected scope-a (higher fencing_token) to win, got alias=%q env=%q", env.Data.Items[0].AccountAlias, env.Data.Items[0].Environment)
		}
		if acctStore.lastFilter.AccountID != "123456789012" {
			t.Fatalf("AccountID not forwarded to AccountMetadataFilter: %+v", acctStore.lastFilter)
		}
	})

	t.Run("summary enforces 4 KiB byte budget via binary search with truth.truncated", func(t *testing.T) {
		t.Parallel()
		groups := make([]cloudposture.PostureRollupGroup, 80)
		for i := range groups {
			groups[i] = cloudposture.PostureRollupGroup{
				Key:           fmt.Sprintf("platform-%03d-%s", i, strings.Repeat("x", 48)),
				ResourceCount: int64(100 - i),
				CriticalCount: int64(i + 1),
			}
		}
		h := &Handler{Posture: &stubPostureStore{groups: groups}, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture/summary?group_by=platform&limit=100", nil)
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
			Data  SummaryResponse              `json:"data"`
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
		store := &stubPostureStore{
			totals: cloudposture.PostureTotals{TotalResources: 10},
			groups: []cloudposture.PostureRollupGroup{
				{Key: "UBUNTU", ResourceCount: 4},
				{Key: "DEBIAN", ResourceCount: 3},
				{Key: "AL2023", ResourceCount: 2},
			},
		}
		h := &Handler{Posture: store, Profile: querycontract.ProfileProduction}
		mux := http.NewServeMux()
		h.Mount(mux)
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/compute-posture/summary?group_by=platform&limit=2&offset=5", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if store.lastFilter.Offset != 5 {
			t.Fatalf("Rollup filter.Offset = %d, want 5", store.lastFilter.Offset)
		}
		var env struct {
			Data SummaryResponse `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Offset != 5 || env.Data.NextOffset == nil || *env.Data.NextOffset != 7 || !env.Data.Pagination.HasMore {
			t.Fatalf("summary offset pagination = %+v", env.Data)
		}
	})
}
