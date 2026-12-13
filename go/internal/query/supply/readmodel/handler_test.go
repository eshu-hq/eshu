// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func init() {
	querycontract.RegisterCapabilities(
		querycontract.CapabilityRegistration{Capability: CapabilitySBOMComponents, Support: CapabilitySupport()},
		querycontract.CapabilityRegistration{Capability: CapabilityCodeScanningAlerts, Support: CapabilitySupport()},
		querycontract.CapabilityRegistration{Capability: CapabilitySecretScanningAlerts, Support: CapabilitySupport()},
	)
}

type fakeStore struct {
	sbomRows    []SBOMComponentRow
	codeRows    []CodeScanningAlertRow
	secretRows  []SecretScanningAlertRow
	err         error
	lastSBOM    SBOMComponentFilter
	lastCode    ScanningAlertFilter
	lastSecret  ScanningAlertFilter
	sbomCalls   int
	codeCalls   int
	secretCalls int
}

func (f *fakeStore) ListSBOMComponents(_ context.Context, filter SBOMComponentFilter) ([]SBOMComponentRow, error) {
	f.sbomCalls++
	f.lastSBOM = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.sbomRows, nil
}

func (f *fakeStore) ListCodeScanningAlerts(_ context.Context, filter ScanningAlertFilter) ([]CodeScanningAlertRow, error) {
	f.codeCalls++
	f.lastCode = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.codeRows, nil
}

func (f *fakeStore) ListSecretScanningAlerts(_ context.Context, filter ScanningAlertFilter) ([]SecretScanningAlertRow, error) {
	f.secretCalls++
	f.lastSecret = filter
	if f.err != nil {
		return nil, f.err
	}
	return f.secretRows, nil
}

func newTestMux(h *Handler) *http.ServeMux {
	mux := http.NewServeMux()
	h.Mount(mux)
	return mux
}

func scopedRequest(method, target string, repos, scopes []string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	ctx := auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "ws-a",
		AllowedRepositoryIDs: repos,
		AllowedScopeIDs:      scopes,
	})
	return req.WithContext(ctx)
}

func TestListSBOMComponentsFiltersPaginationAndErrors(t *testing.T) {
	t.Parallel()
	obs := time.Date(2026, 12, 13, 1, 0, 0, 0, time.UTC)
	store := &fakeStore{
		sbomRows: []SBOMComponentRow{
			{ScopeID: "scope-1", DocumentID: "doc-1", ComponentKey: "c-1", PURL: "pkg:npm/lodash@4.17.21", PackageName: "lodash", Ecosystem: "npm", Version: "4.17.21", Licenses: []string{"MIT"}, ObservedAt: obs},
			{ScopeID: "scope-1", DocumentID: "doc-1", ComponentKey: "c-2", PURL: "pkg:npm/lodash@4.17.21", PackageName: "lodash", Ecosystem: "npm", Version: "4.17.21", Licenses: []string{"MIT"}, ObservedAt: obs},
		},
	}
	mux := newTestMux(&Handler{Store: store})

	q := "/api/v0/supply-chain/sbom-components?purl=pkg:npm/lodash@4.17.21&ecosystem=npm&package_name=lodash&version=4.17.21&subject_digest=sha256:abc&license=MIT&repository_id=repository:r_1&workload_id=workload:w_1&scope_id=scope-1&limit=1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, q, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.lastSBOM.Limit != 2 || store.lastSBOM.Match.PURL != "pkg:npm/lodash@4.17.21" ||
		store.lastSBOM.Match.Ecosystem != "npm" || store.lastSBOM.Match.PackageName != "lodash" ||
		store.lastSBOM.Match.Version != "4.17.21" || store.lastSBOM.Match.SubjectDigest != "sha256:abc" ||
		store.lastSBOM.Match.License != "MIT" || store.lastSBOM.Match.RepositoryID != "repository:r_1" ||
		store.lastSBOM.Match.WorkloadID != "workload:w_1" || store.lastSBOM.Match.ScopeID != "scope-1" {
		t.Fatalf("captured filter = %+v", store.lastSBOM)
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload["truncated"] != true || payload["count"].(float64) != 1 {
		t.Fatalf("unexpected page metadata: %+v", payload)
	}
	cursor, _ := payload["next_cursor"].(string)
	if cursor == "" {
		t.Fatal("expected non-empty next_cursor on truncated page")
	}
	if pg, ok := payload["pagination"].(map[string]any); !ok || pg["mode"] != "cursor" || pg["has_more"] != true {
		t.Fatalf("expected cursor pagination metadata on sbom components: %+v", payload["pagination"])
	}

	// Page 2 with matching cursor succeeds and passes After keyset.
	rec2 := httptest.NewRecorder()
	mux.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, q+"&cursor="+url.QueryEscape(cursor), nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("page 2 status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	if store.lastSBOM.After == nil || store.lastSBOM.After.ComponentKey != "c-1" {
		t.Fatalf("After = %+v, want c-1", store.lastSBOM.After)
	}

	// Mismatched cursor filter returns 400.
	recBad := httptest.NewRecorder()
	mux.ServeHTTP(recBad, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/sbom-components?ecosystem=pypi&cursor="+url.QueryEscape(cursor), nil))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("mismatched cursor status = %d, want 400", recBad.Code)
	}

	// Invalid limits return 400.
	for _, bad := range []string{"0", "-5", "201", "abc"} {
		recLim := httptest.NewRecorder()
		mux.ServeHTTP(recLim, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/sbom-components?limit="+bad, nil))
		if recLim.Code != http.StatusBadRequest {
			t.Fatalf("limit=%s status = %d, want 400", bad, recLim.Code)
		}
	}

	// Empty scoped grant returns empty 200 without hitting store.
	callsBefore := store.sbomCalls
	recEmpty := httptest.NewRecorder()
	mux.ServeHTTP(recEmpty, scopedRequest(http.MethodGet, "/api/v0/supply-chain/sbom-components", nil, nil))
	if recEmpty.Code != http.StatusOK || store.sbomCalls != callsBefore {
		t.Fatalf("empty grant code=%d calls=%d (before %d)", recEmpty.Code, store.sbomCalls, callsBefore)
	}
}

func TestListCodeScanningAlertsAndSecretScanningMetadataOnly(t *testing.T) {
	t.Parallel()
	updated := time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)
	obs := time.Date(2026, 12, 13, 2, 5, 0, 0, time.UTC)
	num := int64(17)
	line := int64(42)
	bTrue := true
	bFalse := false
	store := &fakeStore{
		codeRows: []CodeScanningAlertRow{
			{
				ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1", AlertKey: "17",
				ProviderAlertNumber: &num, State: "open", Severity: "high", RuleID: "js/sql-injection",
				CWEs: []string{"CWE-89"}, FilePath: "src/db.js", StartLine: &line, ProviderUpdatedAt: &updated, ObservedAt: obs,
			},
			{
				ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1", AlertKey: "18",
				State: "open", Severity: "high", RuleID: "js/sql-injection", ProviderUpdatedAt: &updated, ObservedAt: obs,
			},
		},
		secretRows: []SecretScanningAlertRow{
			{
				ScopeID: "scope-1", Provider: "github", RepositoryID: "repository:r_1", AlertKey: "99",
				State: "open", SecretType: "aws_access_key_id", SecretTypeDisplayName: "AWS Access Key ID",
				Validity: "active", Resolution: "", PushProtectionBypassed: &bTrue, PubliclyLeaked: &bFalse,
				FilePath: "config/deploy.env", StartLine: &line, ProviderUpdatedAt: &updated, ObservedAt: obs,
			},
		},
	}
	mux := newTestMux(&Handler{Store: store})

	// Code scanning filters + cursor.
	codeTarget := "/api/v0/supply-chain/code-scanning/alerts?repository_id=repository:r_1&state=open&severity=high&rule_id=js/sql-injection&provider=github&scope_id=scope-1&limit=1"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, scopedRequest(http.MethodGet, codeTarget, []string{"repository:r_1"}, []string{"scope-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code scanning status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if store.lastCode.Match.AlertKind != AlertKindCodeScanning || store.lastCode.Match.RuleID != "js/sql-injection" ||
		len(store.lastCode.Grant.AllowedRepositoryIDs) != 1 {
		t.Fatalf("captured code filter = %+v", store.lastCode)
	}
	var codePayload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &codePayload); err != nil {
		t.Fatalf("decode code scanning: %v", err)
	}
	codeCursor, _ := codePayload["next_cursor"].(string)
	if codeCursor == "" {
		t.Fatal("expected next_cursor on truncated code scanning page")
	}
	recPage2 := httptest.NewRecorder()
	mux.ServeHTTP(recPage2, scopedRequest(http.MethodGet, codeTarget+"&cursor="+url.QueryEscape(codeCursor), []string{"repository:r_1"}, []string{"scope-1"}))
	if recPage2.Code != http.StatusOK || store.lastCode.After == nil || store.lastCode.After.AlertKey != "17" {
		t.Fatalf("code page 2 status=%d after=%+v", recPage2.Code, store.lastCode.After)
	}

	// Secret scanning: metadata-only security invariant!
	secTarget := "/api/v0/supply-chain/secret-scanning/alerts?repository_id=repository:r_1&state=open&secret_type=aws_access_key_id&validity=active&resolution=revoked&provider=github&scope_id=scope-1"
	recSec := httptest.NewRecorder()
	mux.ServeHTTP(recSec, httptest.NewRequest(http.MethodGet, secTarget, nil))
	if recSec.Code != http.StatusOK {
		t.Fatalf("secret scanning status = %d, want 200; body=%s", recSec.Code, recSec.Body.String())
	}
	if store.lastSecret.Match.AlertKind != AlertKindSecretScanning || store.lastSecret.Match.SecretType != "aws_access_key_id" ||
		store.lastSecret.Match.Validity != "active" || store.lastSecret.Match.Resolution != "revoked" {
		t.Fatalf("captured secret filter = %+v", store.lastSecret)
	}
	var secPayload map[string]any
	if err := json.Unmarshal(recSec.Body.Bytes(), &secPayload); err != nil {
		t.Fatalf("decode secret scanning: %v", err)
	}
	if secPayload["metadata_only"] != true {
		t.Fatalf("metadata_only = %v, want true", secPayload["metadata_only"])
	}
	alerts, _ := secPayload["alerts"].([]any)
	if len(alerts) != 1 {
		t.Fatalf("alerts len = %d, want 1", len(alerts))
	}
	rowMap := alerts[0].(map[string]any)
	for _, forbidden := range []string{
		"secret", "raw_secret", "secret_value", "match", "matched_text", "snippet",
		"message", "sarif_message", "dismissed_comment", "resolution_comment", "payload",
	} {
		if _, exists := rowMap[forbidden]; exists {
			t.Fatalf("secret scanning row MUST NOT include forbidden key %q: %+v", forbidden, rowMap)
		}
	}

	// Empty scoped grants short-circuit both alert routes without store calls.
	codeCallsBefore, secretCallsBefore := store.codeCalls, store.secretCalls
	for _, path := range []string{"/api/v0/supply-chain/code-scanning/alerts", "/api/v0/supply-chain/secret-scanning/alerts"} {
		rEmpty := httptest.NewRecorder()
		mux.ServeHTTP(rEmpty, scopedRequest(http.MethodGet, path, nil, nil))
		if rEmpty.Code != http.StatusOK {
			t.Fatalf("%s empty grant status = %d, want 200", path, rEmpty.Code)
		}
	}
	if store.codeCalls != codeCallsBefore || store.secretCalls != secretCallsBefore {
		t.Fatalf("empty grant hit store: code=%d->%d secret=%d->%d", codeCallsBefore, store.codeCalls, secretCallsBefore, store.secretCalls)
	}
}

func TestReadModelHandlerGatesAndErrorEnvelopes(t *testing.T) {
	t.Parallel()
	paths := []string{
		"/api/v0/supply-chain/sbom-components",
		"/api/v0/supply-chain/code-scanning/alerts",
		"/api/v0/supply-chain/secret-scanning/alerts",
	}

	// local_lightweight -> 501
	lwMux := newTestMux(&Handler{Store: &fakeStore{}, Profile: querycontract.ProfileLocalLightweight})
	for _, p := range paths {
		rec := httptest.NewRecorder()
		lwMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("%s local_lightweight status = %d, want 501", p, rec.Code)
		}
	}

	// nil store -> 503
	nilMux := newTestMux(&Handler{})
	for _, p := range paths {
		rec := httptest.NewRecorder()
		nilMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s nil store status = %d, want 503", p, rec.Code)
		}
	}

	// internal error -> 500 without leaking raw cause
	errMux := newTestMux(&Handler{Store: &fakeStore{err: errors.New("secret-db-host:5432 failure")}})
	for _, p := range paths {
		rec := httptest.NewRecorder()
		errMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s error status = %d, want 500", p, rec.Code)
		}
		if strings.Contains(rec.Body.String(), "secret-db-host") {
			t.Fatalf("%s leaked backend error in body: %s", p, rec.Body.String())
		}
	}

	// bad cursor -> 400 on all 3 routes
	okMux := newTestMux(&Handler{Store: &fakeStore{}})
	for _, p := range paths {
		rec := httptest.NewRecorder()
		okMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, p+"?cursor=not-valid-base64!!!", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s bad cursor status = %d, want 400", p, rec.Code)
		}
	}
}
