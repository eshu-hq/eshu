// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scoperetirement

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/admin/audit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
	pgstorage "github.com/eshu-hq/eshu/go/internal/storage/postgres"
)

type fakeScopeRetireStore struct {
	previews    []pgstorage.ScopeRetirementPreview
	previewErr  error
	fenceResult pgstorage.ScopeRetirementFenceResult
	fenceErr    error
	fenceCalls  int
	byID        map[string]*pgstorage.ScopeRetirementRecord
}

func (f *fakeScopeRetireStore) PreviewScopes(_ context.Context, _ []string) ([]pgstorage.ScopeRetirementPreview, error) {
	return f.previews, f.previewErr
}

func (f *fakeScopeRetireStore) FenceScopes(_ context.Context, _ pgstorage.ScopeRetirementFenceRequest) (pgstorage.ScopeRetirementFenceResult, error) {
	f.fenceCalls++
	return f.fenceResult, f.fenceErr
}

func (f *fakeScopeRetireStore) GetByID(_ context.Context, id string) (*pgstorage.ScopeRetirementRecord, error) {
	return f.byID[id], nil
}

type fakeGraphPreview struct {
	nodes int64
	rels  int64
}

func (f fakeGraphPreview) Run(_ context.Context, cypher string, _ map[string]any) ([]map[string]any, error) {
	if strings.Contains(cypher, "(n:Package {scope_id: $scope_id})-[r]") {
		return []map[string]any{{"total": f.rels}}, nil
	}
	if strings.Contains(cypher, "(n:Package {scope_id: $scope_id})\nRETURN count(n)") {
		return []map[string]any{{"total": f.nodes}}, nil
	}
	return []map[string]any{{"total": int64(0)}}, nil
}

func (f fakeGraphPreview) RunSingle(_ context.Context, _ string, _ map[string]any) (map[string]any, error) {
	return nil, nil
}

type recordingAudit struct {
	events []governanceaudit.Event
}

func (a *recordingAudit) Append(_ context.Context, events []governanceaudit.Event) error {
	a.events = append(a.events, events...)
	return nil
}

func TestRetireScopesDryRunDefaultsTrueAndWritesNothing(t *testing.T) {
	t.Parallel()

	store := &fakeScopeRetireStore{
		previews: []pgstorage.ScopeRetirementPreview{{
			ScopeID:       "oci-registry://ghcr.io/org/app",
			CollectorKind: "oci_registry",
			Generations:   1,
			FactRecords:   5,
		}},
	}
	aud := &recordingAudit{}
	h := &Handler{Store: store, Graph: fakeGraphPreview{nodes: 2, rels: 3}, Audit: aud}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements",
		strings.NewReader(`{"scope_ids":["oci-registry://ghcr.io/org/app"]}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s, want 200", rec.Code, rec.Body.String())
	}
	if store.fenceCalls != 0 {
		t.Fatalf("dry-run called FenceScopes %d times, want 0", store.fenceCalls)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["dry_run"] != true || body["graph_preview_available"] != true {
		t.Fatalf("unexpected dry-run body: %+v", body)
	}
	if len(aud.events) != 1 || aud.events[0].ScopeClass != governanceaudit.ScopeClassCollectorKind {
		t.Fatalf("audit events = %+v, want 1 collector_kind event", aud.events)
	}
}

func TestRetireScopesStrictDecodeAndConfirmScopeIDsValidation(t *testing.T) {
	t.Parallel()

	store := &fakeScopeRetireStore{}
	h := &Handler{Store: store}
	mux := http.NewServeMux()
	h.Mount(mux)

	for _, tc := range []struct {
		name string
		body string
		want int
	}{
		{"unknown field", `{"scope_ids":["s1"],"bogus":1}`, http.StatusBadRequest},
		{"trailing data", `{"scope_ids":["s1"]} trailing`, http.StatusBadRequest},
		{"missing reason", `{"scope_ids":["s1"],"idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s1"]}`, http.StatusBadRequest},
		{"missing idempotency_key", `{"scope_ids":["s1"],"reason":"cleanup","dry_run":false,"confirm_scope_ids":["s1"]}`, http.StatusBadRequest},
		{"confirm mismatch", `{"scope_ids":["s1"],"reason":"cleanup","idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s2"]}`, http.StatusBadRequest},
		{"multi-scope confirm mismatch", `{"scope_ids":["s1","s2"],"reason":"cleanup","idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s2","s3"]}`, http.StatusBadRequest},
		{"multi-scope confirm duplicate", `{"scope_ids":["s1","s2"],"reason":"cleanup","idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s1","s1"]}`, http.StatusBadRequest},
		{"multi-scope confirm missing element", `{"scope_ids":["s1","s2"],"reason":"cleanup","idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s1"]}`, http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements", strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}
}

func TestRetireScopesConfirmScopeIDsOrderInsensitive(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	store := &fakeScopeRetireStore{
		fenceResult: pgstorage.ScopeRetirementFenceResult{
			Retirements: []pgstorage.ScopeRetirementRecord{
				{
					RetirementID:  "sr_s1",
					ScopeID:       "s1",
					CollectorKind: "oci_registry",
					State:         pgstorage.ScopeRetirementStatePending,
					Phase:         pgstorage.ScopeRetirementPhaseFenced,
					RequestedAt:   now,
				},
				{
					RetirementID:  "sr_s2",
					ScopeID:       "s2",
					CollectorKind: "oci_registry",
					State:         pgstorage.ScopeRetirementStatePending,
					Phase:         pgstorage.ScopeRetirementPhaseFenced,
					RequestedAt:   now,
				},
			},
		},
	}
	h := &Handler{Store: store}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements",
		strings.NewReader(`{"scope_ids":["s2","s1","s3"],"reason":"cleanup","idempotency_key":"k-multi","dry_run":false,"confirm_scope_ids":["s3","s1","s2"]}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("reordered multi-scope status = %d body=%s, want 202", rec.Code, rec.Body.String())
	}
	if store.fenceCalls != 1 {
		t.Fatalf("FenceScopes calls = %d, want 1", store.fenceCalls)
	}
}

func TestRetireScopesRefusalStatusMappingsAndAccept202(t *testing.T) {
	t.Parallel()

	validBody := `{"scope_ids":["s1"],"reason":"orphan","idempotency_key":"k1","dry_run":false,"confirm_scope_ids":["s1"]}`
	for _, tc := range []struct {
		name string
		err  error
		want int
	}{
		{"not found", pgstorage.ErrScopeRetirementNotFound, http.StatusBadRequest},
		{"repo scope", pgstorage.ErrScopeRetirementRepositoryScope, http.StatusBadRequest},
		{"unsupported collector kind", pgstorage.ErrScopeRetirementUnsupportedCollectorKind, http.StatusBadRequest},
		{"child scope", pgstorage.ErrScopeRetirementHasChildren, http.StatusBadRequest},
		{"live work", pgstorage.ErrScopeRetirementLiveWork, http.StatusConflict},
		{"already open", pgstorage.ErrScopeRetirementAlreadyOpen, http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := &Handler{Store: &fakeScopeRetireStore{fenceErr: tc.err}}
			mux := http.NewServeMux()
			h.Mount(mux)
			req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements", strings.NewReader(validBody))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d body=%s, want %d", rec.Code, rec.Body.String(), tc.want)
			}
		})
	}

	now := time.Now().UTC()
	h := &Handler{Store: &fakeScopeRetireStore{
		fenceResult: pgstorage.ScopeRetirementFenceResult{
			Retirements: []pgstorage.ScopeRetirementRecord{{
				RetirementID:  "sr_abc",
				ScopeID:       "s1",
				CollectorKind: "oci_registry",
				State:         pgstorage.ScopeRetirementStatePending,
				Phase:         pgstorage.ScopeRetirementPhaseFenced,
				RequestedAt:   now,
			}},
			Duplicate: true,
		},
		byID: map[string]*pgstorage.ScopeRetirementRecord{
			"sr_abc": {
				RetirementID:              "sr_abc",
				ScopeID:                   "s1",
				CollectorKind:             "oci_registry",
				State:                     pgstorage.ScopeRetirementStateComplete,
				Phase:                     pgstorage.ScopeRetirementPhaseComplete,
				RowsDeleted:               map[string]int64{"ingestion_scopes": 1},
				GraphNodesDeleted:         2,
				GraphRelationshipsDeleted: 4,
				RequestedAt:               now,
				RetiredAt:                 &now,
				UpdatedAt:                 now,
			},
		},
	}}
	mux := http.NewServeMux()
	h.Mount(mux)

	// 202 Accepted with duplicate=true.
	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements", strings.NewReader(validBody))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST status = %d body=%s, want 202", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"duplicate":true`) {
		t.Fatalf("body missing duplicate:true: %s", rec.Body.String())
	}

	// Scoped token refused with 403.
	scopedReq := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements", strings.NewReader(validBody))
	scopedReq = scopedReq.WithContext(auth.ContextWithAuthContext(scopedReq.Context(), auth.AuthContext{Mode: auth.AuthModeScoped, AllScopes: false}))
	scopedRec := httptest.NewRecorder()
	mux.ServeHTTP(scopedRec, scopedReq)
	if scopedRec.Code != http.StatusForbidden {
		t.Fatalf("scoped token status = %d, want 403", scopedRec.Code)
	}
}

func TestRetireScopesAuditAttributesOffendingScopeID(t *testing.T) {
	t.Parallel()

	aud := &recordingAudit{}
	offending := "state_snapshot:terraform/prod"
	h := &Handler{
		Store: &fakeScopeRetireStore{
			previewErr: &pgstorage.ScopeRetirementRefusalError{
				ScopeID: offending,
				Detail:  `unsupported_collector_kind (collector_kind="terraform_state")`,
				Err:     pgstorage.ErrScopeRetirementUnsupportedCollectorKind,
			},
		},
		Audit: aud,
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/admin/scope-retirements",
		strings.NewReader(`{"scope_ids":["oci-registry://ghcr.io/org/app","state_snapshot:terraform/prod"]}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s, want 400", rec.Code, rec.Body.String())
	}
	if len(aud.events) != 1 {
		t.Fatalf("audit events = %d, want 1", len(aud.events))
	}
	wantHash := audit.IdentityHash(offending)
	if aud.events[0].ScopeIDHash != wantHash {
		t.Fatalf("audit ScopeIDHash = %q, want offending scope hash %q", aud.events[0].ScopeIDHash, wantHash)
	}
	if aud.events[0].ReasonCode != "scope_retire_refused_unsupported_collector_kind" {
		t.Fatalf("audit ReasonCode = %q, want scope_retire_refused_unsupported_collector_kind", aud.events[0].ReasonCode)
	}
}

func TestGetRetirementStatusReturnsProgressRetryFieldsAnd404(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	h := &Handler{Store: &fakeScopeRetireStore{
		byID: map[string]*pgstorage.ScopeRetirementRecord{
			"sr_abc": {
				RetirementID:              "sr_abc",
				ScopeID:                   "s1",
				CollectorKind:             "oci_registry",
				State:                     pgstorage.ScopeRetirementStateComplete,
				Phase:                     pgstorage.ScopeRetirementPhaseComplete,
				RowsDeleted:               map[string]int64{"ingestion_scopes": 1},
				GraphNodesDeleted:         2,
				GraphRelationshipsDeleted: 4,
				AttemptCount:              2,
				LastErrorClass:            "",
				RequestedAt:               now,
				RetiredAt:                 &now,
				UpdatedAt:                 now,
			},
			"sr_retrying": {
				RetirementID:              "sr_retrying",
				ScopeID:                   "s2",
				CollectorKind:             "oci_registry",
				State:                     pgstorage.ScopeRetirementStatePending,
				Phase:                     pgstorage.ScopeRetirementPhaseGraphRetract,
				RowsDeleted:               map[string]int64{},
				GraphNodesDeleted:         3,
				GraphRelationshipsDeleted: 5,
				AttemptCount:              3,
				LastErrorClass:            "live_work_admitted",
				RequestedAt:               now,
				RetiredAt:                 nil,
				UpdatedAt:                 now,
			},
		},
	}}
	mux := http.NewServeMux()
	h.Mount(mux)

	getReq := httptest.NewRequest(http.MethodGet, "/api/v0/admin/scope-retirements/sr_abc", nil)
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"graph_nodes_deleted":2`) {
		t.Fatalf("GET status = %d body=%s, want 200 with graph_nodes_deleted", getRec.Code, getRec.Body.String())
	}

	retryReq := httptest.NewRequest(http.MethodGet, "/api/v0/admin/scope-retirements/sr_retrying", nil)
	retryRec := httptest.NewRecorder()
	mux.ServeHTTP(retryRec, retryReq)
	if retryRec.Code != http.StatusOK {
		t.Fatalf("GET retrying status = %d body=%s, want 200", retryRec.Code, retryRec.Body.String())
	}
	var retryBody map[string]any
	if err := json.Unmarshal(retryRec.Body.Bytes(), &retryBody); err != nil {
		t.Fatalf("decode retrying body: %v", err)
	}
	if retryBody["attempt_count"] != float64(3) || retryBody["last_error_class"] != "live_work_admitted" {
		t.Fatalf("retrying body missing retry fields: %+v", retryBody)
	}

	missReq := httptest.NewRequest(http.MethodGet, "/api/v0/admin/scope-retirements/sr_missing", nil)
	missRec := httptest.NewRecorder()
	mux.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("GET missing status = %d, want 404", missRec.Code)
	}
}
