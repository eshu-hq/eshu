// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgclouddns "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/dns"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/db"
)

type stubDNSReader struct {
	calls        int
	lastFilter   pgclouddns.Filter
	querySummary string
	page         pgclouddns.Page
	err          error
}

func (s *stubDNSReader) ReadDNSRecords(ctx context.Context, filter pgclouddns.Filter) (pgclouddns.Page, error) {
	s.calls++
	s.lastFilter = filter
	s.querySummary = db.QuerySummaryFromContext(ctx)
	if s.err != nil {
		return pgclouddns.Page{}, s.err
	}
	return s.page, nil
}

func TestListDNSRecordsForwardsFiltersAndReturnsPagedEnvelope(t *testing.T) {
	t.Parallel()

	cursor, err := (pgclouddns.Cursor{
		NormalizedRecordName: "api.example.com",
		RecordType:           "A",
		HostedZoneID:         "Z111",
		RecordUID:            "dns:aws:111122223333:Z111:api.example.com:A:",
	}).Encode()
	if err != nil {
		t.Fatalf("Encode cursor error = %v", err)
	}
	ttl := int64(300)
	store := &stubDNSReader{
		page: pgclouddns.Page{
			Records: []pgclouddns.Record{
				{
					RecordUID:               "dns:aws:111122223333:Z111:app.example.com:A:",
					Provider:                "aws",
					ScopeID:                 "aws:111122223333:us-east-1:route53",
					GenerationID:            "gen-1",
					AccountID:               "111122223333",
					Region:                  "us-east-1",
					HostedZoneID:            "Z111",
					HostedZoneName:          "example.com.",
					RecordName:              "app.example.com.",
					NormalizedRecordName:    "app.example.com",
					RecordType:              "A",
					TTL:                     &ttl,
					Targets:                 []string{"alb-1.us-east-1.elb.amazonaws.com"},
					AliasTargetDNSName:      "dualstack.alb-1.us-east-1.elb.amazonaws.com.",
					AliasTargetHostedZoneID: "ZALB",
					TargetCloudResourceUID:  "aws:111122223333:us-east-1:aws_elbv2_load_balancer:alb-1",
					ZoneCloudResourceUID:    "aws:111122223333:global:aws_route53_hosted_zone:Z111",
					IsFingerprinted:         false,
					OwningRepoID:            "repo-infra",
					UpdatedAt:               time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC),
				},
			},
			Count:      1,
			Limit:      25,
			Truncated:  true,
			NextCursor: cursor,
		},
	}

	mux := http.NewServeMux()
	(&Handler{Store: store, Profile: querycontract.ProfileProduction}).Mount(mux)

	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/cloud/dns-records?provider=AWS&account_id=111122223333&hosted_zone_id=Z111&hosted_zone_name=example.com&record_name=app.example.com&record_type=a&target=alb-1&owning_repo_id=repo-infra&limit=25&cursor="+cursor,
		nil,
	)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.calls != 1 {
		t.Fatalf("store.calls = %d, want 1", store.calls)
	}
	if store.querySummary != "query.cloud_dns_records" {
		t.Fatalf("query summary = %q, want query.cloud_dns_records", store.querySummary)
	}
	if store.lastFilter.Provider != "aws" ||
		store.lastFilter.AccountID != "111122223333" ||
		store.lastFilter.HostedZoneID != "Z111" ||
		store.lastFilter.HostedZoneName != "example.com" ||
		store.lastFilter.RecordName != "app.example.com" ||
		store.lastFilter.RecordType != "A" ||
		store.lastFilter.Target != "alb-1" ||
		store.lastFilter.OwningRepoID != "repo-infra" ||
		store.lastFilter.Limit != 25 ||
		store.lastFilter.Cursor != cursor ||
		!store.lastFilter.AllScopes {
		t.Fatalf("forwarded filter = %+v", store.lastFilter)
	}

	var envelope struct {
		Data  ListResponse                 `json:"data"`
		Truth *querycontract.TruthEnvelope `json:"truth"`
		Error *querycontract.ErrorEnvelope `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if envelope.Error != nil {
		t.Fatalf("unexpected error envelope: %+v", envelope.Error)
	}
	if envelope.Truth == nil || envelope.Truth.Capability != Capability || envelope.Truth.Basis != querycontract.TruthBasisSemanticFacts || envelope.Truth.Level != querycontract.TruthLevelDerived {
		t.Fatalf("truth = %+v", envelope.Truth)
	}
	if len(envelope.Data.Records) != 1 || envelope.Data.Count != 1 || envelope.Data.Limit != 25 || !envelope.Data.Truncated || envelope.Data.NextCursor != cursor {
		t.Fatalf("data = %+v", envelope.Data)
	}
	if envelope.Data.Pagination.Mode != "cursor" || !envelope.Data.Pagination.HasMore || envelope.Data.Pagination.TotalCountAccuracy != "lower_bound" || envelope.Data.Pagination.NextArgs["cursor"] != cursor {
		t.Fatalf("pagination = %+v", envelope.Data.Pagination)
	}
}

func TestHandlerScopedGrantEnforcement(t *testing.T) {
	t.Parallel()

	t.Run("empty grant returns empty page with no backend read", func(t *testing.T) {
		t.Parallel()
		store := &stubDNSReader{}
		mux := http.NewServeMux()
		(&Handler{Store: store, Profile: querycontract.ProfileLocalFullStack}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/dns-records", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode: auth.AuthModeScoped,
		})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if store.calls != 0 {
			t.Fatalf("store.calls = %d, want 0", store.calls)
		}
		var envelope struct {
			Data  ListResponse                 `json:"data"`
			Truth *querycontract.TruthEnvelope `json:"truth"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(envelope.Data.Records) != 0 || envelope.Data.Count != 0 || envelope.Data.Truncated {
			t.Fatalf("data = %+v, want empty page", envelope.Data)
		}
		if envelope.Data.Pagination.Mode != "cursor" || envelope.Data.Pagination.TotalCount != 0 || envelope.Data.Pagination.TotalCountAccuracy != "exact" {
			t.Fatalf("empty grant pagination = %+v", envelope.Data.Pagination)
		}
		if envelope.Truth == nil || envelope.Truth.Basis != querycontract.TruthBasisNoBackendRead || envelope.Truth.Level != querycontract.TruthLevelFallback {
			t.Fatalf("truth = %+v, want TruthBasisNoBackendRead/fallback", envelope.Truth)
		}
	})

	t.Run("non-empty grant propagates allowed scope and repo ids", func(t *testing.T) {
		t.Parallel()
		store := &stubDNSReader{}
		mux := http.NewServeMux()
		(&Handler{Store: store, Profile: querycontract.ProfileLocalFullStack}).Mount(mux)

		req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/dns-records", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
			Mode:                 auth.AuthModeScoped,
			AllowedRepositoryIDs: []string{"repo-1"},
			AllowedScopeIDs:      []string{"aws:111122223333:us-east-1:route53"},
		})
		req = req.WithContext(ctx)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if store.calls != 1 || store.lastFilter.AllScopes {
			t.Fatalf("store.calls=%d AllScopes=%t, want 1 and false", store.calls, store.lastFilter.AllScopes)
		}
		if !slices.Equal(store.lastFilter.AllowedRepoIDs, []string{"repo-1"}) {
			t.Fatalf("AllowedRepoIDs = %v", store.lastFilter.AllowedRepoIDs)
		}
		if !slices.Equal(store.lastFilter.AllowedScopeIDs, []string{"aws:111122223333:us-east-1:route53"}) {
			t.Fatalf("AllowedScopeIDs = %v", store.lastFilter.AllowedScopeIDs)
		}
	})
}

func TestHandlerValidationAndErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		profile    querycontract.QueryProfile
		store      DNSRecordReader
		target     string
		wantStatus int
		wantCode   querycontract.ErrorCode
	}{
		{
			name:       "local lightweight unsupported",
			profile:    querycontract.ProfileLocalLightweight,
			store:      &stubDNSReader{},
			target:     "/api/v0/cloud/dns-records",
			wantStatus: http.StatusNotImplemented,
			wantCode:   querycontract.ErrorCodeUnsupportedCapability,
		},
		{
			name:       "invalid provider",
			profile:    querycontract.ProfileProduction,
			store:      &stubDNSReader{},
			target:     "/api/v0/cloud/dns-records?provider=oracle",
			wantStatus: http.StatusBadRequest,
			wantCode:   querycontract.ErrorCodeInvalidArgument,
		},
		{
			name:       "invalid limit",
			profile:    querycontract.ProfileProduction,
			store:      &stubDNSReader{},
			target:     "/api/v0/cloud/dns-records?limit=500",
			wantStatus: http.StatusBadRequest,
			wantCode:   querycontract.ErrorCodeInvalidArgument,
		},
		{
			name:       "invalid cursor",
			profile:    querycontract.ProfileProduction,
			store:      &stubDNSReader{},
			target:     "/api/v0/cloud/dns-records?cursor=not-valid-base64!",
			wantStatus: http.StatusBadRequest,
			wantCode:   querycontract.ErrorCodeInvalidArgument,
		},
		{
			name:       "nil store unavailable",
			profile:    querycontract.ProfileProduction,
			store:      nil,
			target:     "/api/v0/cloud/dns-records",
			wantStatus: http.StatusServiceUnavailable,
			wantCode:   querycontract.ErrorCodeBackendUnavailable,
		},
		{
			name:       "backend error redacted",
			profile:    querycontract.ProfileProduction,
			store:      &stubDNSReader{err: errors.New("pq: secret host 10.0.0.4 failed")},
			target:     "/api/v0/cloud/dns-records",
			wantStatus: http.StatusInternalServerError,
			wantCode:   querycontract.ErrorCodeInternalError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := http.NewServeMux()
			(&Handler{Store: tc.store, Profile: tc.profile}).Mount(mux)

			req := httptest.NewRequest(http.MethodGet, tc.target, nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			var envelope struct {
				Error *querycontract.ErrorEnvelope `json:"error"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
				t.Fatalf("decode error envelope: %v", err)
			}
			if envelope.Error == nil || envelope.Error.Code != tc.wantCode {
				t.Fatalf("error envelope = %+v, want code %s", envelope.Error, tc.wantCode)
			}
			if strings.Contains(rec.Body.String(), "10.0.0.4") {
				t.Fatalf("500 response leaked backend error details: %s", rec.Body.String())
			}
			if tc.name == "invalid provider" && !strings.Contains(rec.Body.String(), "cloudflare") {
				t.Fatalf("invalid provider error must name cloudflare: %s", rec.Body.String())
			}
		})
	}
}

func TestListDNSRecordsCloudflareProviderFilter(t *testing.T) {
	t.Parallel()

	store := &stubDNSReader{}
	mux := http.NewServeMux()
	(&Handler{Store: store, Profile: querycontract.ProfileProduction}).Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/cloud/dns-records?provider=CLOUDFLARE", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.lastFilter.Provider != "cloudflare" {
		t.Fatalf("Provider filter = %q, want cloudflare", store.lastFilter.Provider)
	}
}
