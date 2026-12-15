// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudtrail

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-sdk/factschema"
	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/pagination"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	pgct "github.com/eshu-hq/eshu/go/internal/storage/postgres/security/cloudtrail"
)

type stubStore struct {
	page             pgct.ActiveSummaryPage
	permissionDenied bool
	listCalls        int
	denyCalls        int
	lastFilter       pgct.Filter
}

func (s *stubStore) ListActiveSummaries(_ context.Context, filter pgct.Filter) (pgct.ActiveSummaryPage, error) {
	s.listCalls++
	s.lastFilter = filter
	return s.page, nil
}

func (s *stubStore) HasLookupPermissionDenied(_ context.Context, filter pgct.Filter) (bool, error) {
	s.denyCalls++
	s.lastFilter = filter
	return s.permissionDenied, nil
}

type apiEnvelope struct {
	Data  ListResponse                 `json:"data"`
	Truth *querycontract.TruthEnvelope `json:"truth"`
}

func samplePayload(t *testing.T, findingUID, accountID, region, anchorKind, anchorValue string) map[string]any {
	t.Helper()
	src := "guardduty"
	p, err := factschema.EncodeAWSCloudTrailActivitySummary(awsv1.CloudTrailActivitySummary{
		AccountID:              accountID,
		Region:                 region,
		AnchorFindingUID:       findingUID,
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             anchorKind,
		AnchorValue:            anchorValue,
		WindowStart:            "2026-12-15T10:00:00Z",
		WindowEnd:              "2026-12-15T12:00:00Z",
		Events: []awsv1.CloudTrailActivityEvent{{
			EventID:     "evt-1",
			EventTime:   "2026-12-15T11:00:00Z",
			EventSource: "s3.amazonaws.com",
			EventName:   "GetObject",
			AWSRegion:   region,
		}},
		Truncated:     false,
		SourceService: &src,
	})
	if err != nil {
		t.Fatalf("EncodeAWSCloudTrailActivitySummary: %v", err)
	}
	return p
}

func TestHandleListObservedAndFiltered(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	store := &stubStore{
		page: pgct.ActiveSummaryPage{
			Rows: []pgct.RawSummaryRow{
				{
					ScopeID:      "aws:123456789012:us-east-1:cloudtrail",
					GenerationID: "gen-2",
					FactID:       "fact-1",
					ObservedAt:   now,
					Payload:      samplePayload(t, "gd-1", "123456789012", "us-east-1", awsv1.CloudTrailAnchorKindAccessKeyID, "ASIA1"),
				},
				{
					ScopeID:      "aws:123456789012:us-west-2:cloudtrail",
					GenerationID: "gen-2",
					FactID:       "fact-2",
					ObservedAt:   now.Add(-time.Minute),
					Payload:      samplePayload(t, "gd-2", "123456789012", "us-west-2", awsv1.CloudTrailAnchorKindPrincipalARN, "arn:aws:iam::123456789012:role/r"),
				},
			},
		},
	}

	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?finding_uid=gd-1&account_id=123456789012&region=us-east-1&anchor_kind=access_key_id&anchor_value=ASIA1&limit=10&offset=0", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var env apiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if env.Data.Status != StatusObserved || env.Data.Reason != "" {
		t.Fatalf("status=%q reason=%q, want observed/empty", env.Data.Status, env.Data.Reason)
	}
	if env.Data.Count != 1 || len(env.Data.Summaries) != 1 || env.Data.Summaries[0].AnchorFindingUID != "gd-1" {
		t.Fatalf("summaries = %+v, want 1 gd-1 item", env.Data.Summaries)
	}
	if store.denyCalls != 0 {
		t.Fatalf("denyCalls = %d, want 0 when summaries are observed", store.denyCalls)
	}
}

func TestHandleListNotObservedPermissionDeniedVsUncollected(t *testing.T) {
	t.Parallel()

	t.Run("permission_denied", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{permissionDenied: true}
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?account_id=123456789012", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var env apiEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Status != StatusNotObserved || env.Data.Reason != ReasonPermissionDenied {
			t.Fatalf("status=%q reason=%q, want NOT_OBSERVED/permission_denied", env.Data.Status, env.Data.Reason)
		}
		if env.Truth == nil || len(env.Truth.Omissions) == 0 {
			t.Fatalf("expected NOT_OBSERVED omission in truth envelope, got %+v", env.Truth)
		}
	})

	t.Run("uncollected", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{permissionDenied: false}
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity", nil)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var env apiEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if env.Data.Status != StatusNotObserved || env.Data.Reason != ReasonUncollected {
			t.Fatalf("status=%q reason=%q, want NOT_OBSERVED/uncollected", env.Data.Status, env.Data.Reason)
		}
	})
}

func TestHandleListScopedTokenIsolationAndEmptyGrantShortCircuit(t *testing.T) {
	t.Parallel()

	t.Run("empty scoped grant executes zero backend reads", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{}
		ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode: auth.AuthModeScoped,
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity", nil).WithContext(ctx)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if store.listCalls != 0 || store.denyCalls != 0 {
			t.Fatalf("empty grant hit store: list=%d deny=%d", store.listCalls, store.denyCalls)
		}
		var env apiEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if !env.Data.Scoped || env.Data.Status != StatusNotObserved || env.Truth.Basis != querycontract.TruthBasisNoBackendRead {
			t.Fatalf("unexpected empty-grant response: data=%+v truth=%+v", env.Data, env.Truth)
		}
	})

	t.Run("scoped grant passes AllowedScopeIDs to store", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{}
		granted := "aws:123456789012:us-east-1:cloudtrail"
		ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{
			Mode:            auth.AuthModeScoped,
			AllowedScopeIDs: []string{granted},
		})
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity", nil).WithContext(ctx)
		req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
		rec := httptest.NewRecorder()
		HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !store.lastFilter.Scoped || !slices.Contains(store.lastFilter.AllowedScopeIDs, granted) {
			t.Fatalf("store filter did not carry scoped grant: %+v", store.lastFilter)
		}
	})

	t.Run("invalid anchor_kind returns 400", func(t *testing.T) {
		t.Parallel()
		store := &stubStore{}
		req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?anchor_kind=invalid", nil)
		rec := httptest.NewRecorder()
		HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

func makeLargeSummaryPayload(t *testing.T, findingUID string, eventCount int) map[string]any {
	t.Helper()
	ua := strings.Repeat("Mozilla/5.0-agent-", 12)
	srcIP := "198.51.100.42"
	userType := "AssumedRole"
	userARN := "arn:aws:sts::123456789012:assumed-role/application-role/session-" + findingUID
	principalID := "AROAEXAMPLE123456789:session-" + findingUID
	keyID := "ASIAEXAMPLE123456789"
	errCode := "AccessDenied"
	readOnly := false
	events := make([]awsv1.CloudTrailActivityEvent, 0, eventCount)
	for i := 0; i < eventCount; i++ {
		arns := make([]string, 0, 10)
		for j := 0; j < 10; j++ {
			arns = append(arns, fmt.Sprintf("arn:aws:s3:::example-bucket-%s-%02d-%02d-long-resource-identifier", findingUID, i, j))
		}
		events = append(events, awsv1.CloudTrailActivityEvent{
			EventID:          fmt.Sprintf("evt-%s-%02d", findingUID, i),
			EventTime:        "2026-12-15T11:00:00Z",
			EventSource:      "s3.amazonaws.com",
			EventName:        "GetObject",
			AWSRegion:        "us-east-1",
			SourceIPAddress:  &srcIP,
			UserAgent:        &ua,
			ErrorCode:        &errCode,
			ReadOnly:         &readOnly,
			UserIdentityType: &userType,
			UserIdentityARN:  &userARN,
			PrincipalID:      &principalID,
			AccessKeyID:      &keyID,
			ResourceARNs:     arns,
		})
	}
	src := "guardduty"
	p, err := factschema.EncodeAWSCloudTrailActivitySummary(awsv1.CloudTrailActivitySummary{
		AccountID:              "123456789012",
		Region:                 "us-east-1",
		AnchorFindingUID:       findingUID,
		AnchorFindingUpdatedAt: "2026-12-15T11:30:00Z",
		AnchorKind:             awsv1.CloudTrailAnchorKindAccessKeyID,
		AnchorValue:            keyID,
		WindowStart:            "2026-12-15T10:00:00Z",
		WindowEnd:              "2026-12-15T12:00:00Z",
		Events:                 events,
		Truncated:              false,
		SourceService:          &src,
	})
	if err != nil {
		t.Fatalf("EncodeAWSCloudTrailActivitySummary: %v", err)
	}
	return p
}

func TestHandleListEnforcesMaxResponseBytesBudget(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	rows := make([]pgct.RawSummaryRow, 0, 12)
	for i := 0; i < 12; i++ {
		rows = append(rows, pgct.RawSummaryRow{
			ScopeID:      "aws:123456789012:us-east-1:cloudtrail",
			GenerationID: "gen-2",
			FactID:       fmt.Sprintf("fact-%02d", i),
			ObservedAt:   now.Add(-time.Duration(i) * time.Minute),
			Payload:      makeLargeSummaryPayload(t, fmt.Sprintf("gd-%02d", i), 50),
		})
	}

	store := &stubStore{page: pgct.ActiveSummaryPage{Rows: rows}}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?limit=100&offset=0", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if rec.Body.Len() > MaxResponseBytes {
		t.Fatalf("response size = %d bytes, exceeds MaxResponseBytes (%d)", rec.Body.Len(), MaxResponseBytes)
	}
	var env apiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if env.Data.Count < 1 || env.Data.Count >= len(rows) {
		t.Fatalf("count = %d, want trimmed into [1, %d)", env.Data.Count, len(rows))
	}
	if !env.Data.Truncated || !env.Data.HasMore {
		t.Fatalf("Truncated=%v HasMore=%v, want both true", env.Data.Truncated, env.Data.HasMore)
	}
	if env.Data.NextOffset == nil || *env.Data.NextOffset != env.Data.Count {
		t.Fatalf("NextOffset = %v, want %d", env.Data.NextOffset, env.Data.Count)
	}
	if env.Truth == nil || !env.Truth.Truncated {
		t.Fatalf("truth.Truncated = false, want true")
	}
	hasBudgetOmission := false
	for _, om := range env.Truth.Omissions {
		if om.Section == "summaries" && strings.Contains(om.Detail, "256 KiB") {
			hasBudgetOmission = true
		}
	}
	if !hasBudgetOmission {
		t.Fatalf("missing 256 KiB response budget omission in truth.Omissions: %+v", env.Truth.Omissions)
	}
}

func TestHandleListDecodeFailureAndTruncationOmissions(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	store := &stubStore{
		page: pgct.ActiveSummaryPage{
			ScopesTruncated: true,
			RowsTruncated:   true,
			Rows: []pgct.RawSummaryRow{
				{
					ScopeID:      "aws:123456789012:us-east-1:cloudtrail",
					GenerationID: "gen-2",
					FactID:       "fact-valid",
					ObservedAt:   now,
					Payload:      samplePayload(t, "gd-1", "123456789012", "us-east-1", awsv1.CloudTrailAnchorKindAccessKeyID, "ASIA1"),
				},
				{
					ScopeID:      "aws:123456789012:us-east-1:cloudtrail",
					GenerationID: "gen-2",
					FactID:       "fact-corrupt",
					ObservedAt:   now,
					Payload:      map[string]any{"account_id": 12345},
				},
			},
		},
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	rec := httptest.NewRecorder()
	HandleList(rec, req, Deps{Store: store, Profile: querycontract.ProfileProduction})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var env apiEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if env.Data.Count != 1 || !env.Data.Truncated {
		t.Fatalf("count=%d truncated=%v, want 1 and true", env.Data.Count, env.Data.Truncated)
	}
	if env.Data.Pagination.TotalCountAccuracy != pagination.AccuracyLowerBound {
		t.Fatalf("TotalCountAccuracy = %q, want lower_bound", env.Data.Pagination.TotalCountAccuracy)
	}
	seenSections := map[string]bool{}
	for _, om := range env.Truth.Omissions {
		seenSections[om.Section] = true
	}
	for _, want := range []string{
		"cloudtrail_activity.decode_errors",
		"cloudtrail_activity.scopes_truncated",
		"cloudtrail_activity.rows_truncated",
	} {
		if !seenSections[want] {
			t.Fatalf("missing truth omission section %q in %+v", want, env.Truth.Omissions)
		}
	}
}

func TestHandleListRejectsInvalidQueryParams(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		query string
	}{
		{"limit_zero", "limit=0"},
		{"limit_negative", "limit=-5"},
		{"limit_too_large", "limit=101"},
		{"limit_non_int", "limit=abc"},
		{"offset_negative", "offset=-1"},
		{"offset_too_large", "offset=10001"},
		{"offset_non_int", "offset=xyz"},
		{"finding_uid_too_long", "finding_uid=" + strings.Repeat("a", 257)},
		{"account_id_too_long", "account_id=" + strings.Repeat("1", 65)},
		{"region_too_long", "region=" + strings.Repeat("r", 65)},
		{"anchor_value_too_long", "anchor_value=" + strings.Repeat("v", 513)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodGet, "/api/v0/security/cloudtrail/activity?"+tc.query, nil)
			rec := httptest.NewRecorder()
			HandleList(rec, req, Deps{Store: &stubStore{}, Profile: querycontract.ProfileProduction})
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("query %q status = %d, want 400 (body=%s)", tc.query, rec.Code, rec.Body.String())
			}
		})
	}
}
