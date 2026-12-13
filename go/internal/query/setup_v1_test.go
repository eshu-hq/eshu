// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
)

func TestSetupStateClaimModeReflectsTokenAndSeal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		needs     bool
		token     string
		wantClaim string
	}{
		{"open generated credential", true, "", SetupClaimModeGeneratedCredential},
		{"open setup token", true, "secret-setup-token-0123456789abcdef", SetupClaimModeSetupToken},
		{"sealed hides token presence", false, "secret-setup-token-0123456789abcdef", SetupClaimModeSealed},
		{"sealed without token", false, "", SetupClaimModeSealed},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler := &SetupHandler{
				Store:              &fakeSetupStore{needsSetup: tc.needs},
				BootstrapMode:      "generated",
				SetupTokenVerifier: NewSetupTokenVerifier(tc.token),
			}
			mux := http.NewServeMux()
			handler.Mount(mux)

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/setup-state", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
			}
			var body SetupStateResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			if body.NeedsSetup != tc.needs {
				t.Fatalf("needs_setup = %t, want %t", body.NeedsSetup, tc.needs)
			}
			if body.ClaimMode != tc.wantClaim {
				t.Fatalf("claim_mode = %q, want %q", body.ClaimMode, tc.wantClaim)
			}
		})
	}
}

func TestSetupTokenClaimVerifyAndZeroEffectAfterSeal(t *testing.T) {
	t.Parallel()

	if NewSetupTokenVerifier("   ") != nil {
		t.Fatal("NewSetupTokenVerifier must return nil for whitespace-only token")
	}
	if NewSetupTokenVerifier(strings.Repeat("a", MinSetupTokenLength-1)) != nil {
		t.Fatalf("NewSetupTokenVerifier must return nil for token shorter than %d bytes", MinSetupTokenLength)
	}

	const validSetupToken = "universal-setup-token-1234567890abcdef"
	store := &fakeSetupStore{
		needsSetup: true,
		owner: SetupOwner{
			UserID: "user-1", SubjectIDHash: localIdentityHash("admin"),
			TenantID: "default", WorkspaceID: "default",
		},
		completeMFAResult: true,
	}
	handler := &SetupHandler{
		Store:              store,
		Sessions:           &fakeBrowserSessionStore{},
		NewSecret:          sequenceSecrets("cred-1", "sess-1", "csrf-1", "mfa-1"),
		PasswordCost:       4,
		SetupTokenVerifier: NewSetupTokenVerifier(validSetupToken),
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Wrong token -> 401 with uniform message mentioning setup token & credential.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/claim",
		bytes.NewBufferString(`{"setup_token":"wrong-token-0123456789abcdefghijkl"}`)))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong setup_token status = %d, want 401", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "setup token") {
		t.Fatalf("401 body = %s, want clear setup-token guidance", rec.Body.String())
	}

	// Valid token -> 200 claimed.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/claim",
		bytes.NewBufferString(`{"setup_token":"`+validSetupToken+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("valid setup_token status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Step 2 with setup_token + new_username.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/admin",
		bytes.NewBufferString(`{"setup_token":"`+validSetupToken+`","new_username":"alice","new_password":"very-strong-password-1"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("setup/admin with setup_token status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.updatedAdmin.NewSubjectIDHash != localIdentityHash("alice") {
		t.Fatalf("NewSubjectIDHash = %q, want hash(alice)", store.updatedAdmin.NewSubjectIDHash)
	}
	if !strings.Contains(rec.Body.String(), `"username":"alice"`) {
		t.Fatalf("body = %s, want echoed username alice", rec.Body.String())
	}

	// Once sealed, ESHU_SETUP_TOKEN has zero effect: every mutating route returns 410 Gone.
	store.needsSetup = false
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/v0/auth/setup/claim", `{"setup_token":"` + validSetupToken + `"}`},
		{"/api/v0/auth/setup/admin", `{"setup_token":"` + validSetupToken + `","new_password":"very-strong-password-1"}`},
		{"/api/v0/auth/setup/mfa", `{"setup_token":"` + validSetupToken + `"}`},
	} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != http.StatusGone {
			t.Fatalf("sealed %s with setup_token status = %d, want 410", tc.path, rec.Code)
		}
	}
}

func TestSetupAdminUsernameValidationAndCollision(t *testing.T) {
	t.Parallel()

	invalidUsernames := []string{"   ", "a", "-leadingdash", "has space", "bad/slash", strings.Repeat("a", 129)}
	for _, bad := range invalidUsernames {
		bad := bad
		t.Run("invalid_"+bad, func(t *testing.T) {
			t.Parallel()
			store := &fakeSetupStore{needsSetup: true, validUsername: "admin", validPassword: "generated-pw"}
			handler := &SetupHandler{Store: store, PasswordCost: 4}
			mux := http.NewServeMux()
			handler.Mount(mux)

			body, _ := json.Marshal(map[string]string{
				"username":     "admin",
				"password":     "generated-pw",
				"new_username": bad,
				"new_password": "very-strong-password-1",
			})
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/admin", bytes.NewReader(body)))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("new_username=%q status = %d, want 400: %s", bad, rec.Code, rec.Body.String())
			}
		})
	}

	t.Run("username collision answers 409", func(t *testing.T) {
		t.Parallel()
		store := &fakeSetupStore{
			needsSetup:        true,
			validUsername:     "admin",
			validPassword:     "generated-pw",
			owner:             SetupOwner{UserID: "user-1", SubjectIDHash: localIdentityHash("admin"), TenantID: "default", WorkspaceID: "default"},
			rotatePasswordErr: ErrSetupUsernameConflict,
		}
		audit := &fakeGovernanceAuditAppender{}
		handler := &SetupHandler{Store: store, Audit: audit, NewSecret: sequenceSecrets("cred-1"), PasswordCost: 4}
		mux := http.NewServeMux()
		handler.Mount(mux)

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/admin",
			bytes.NewBufferString(`{"username":"admin","password":"generated-pw","new_username":"taken","new_password":"very-strong-password-1"}`)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409: %s", rec.Code, rec.Body.String())
		}
		if len(audit.events) != 1 || audit.events[0].ReasonCode != "setup_admin_username_conflict" {
			t.Fatalf("audit = %#v, want setup_admin_username_conflict", audit.events)
		}
	})
}

func TestSetupMFADeferSealAndStep4CompleteEndpoint(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	store := &fakeSetupStore{
		needsSetup:    true,
		validUsername: "admin",
		validPassword: "generated-pw",
		owner: SetupOwner{
			UserID: "user-1", SubjectIDHash: localIdentityHash("alice"),
			TenantID: "default", WorkspaceID: "default",
		},
		completeMFAResult:   true,
		completeSetupResult: true,
	}
	sessions := &fakeBrowserSessionStore{}
	audit := &fakeGovernanceAuditAppender{}
	handler := &SetupHandler{
		Store:     store,
		Sessions:  sessions,
		Audit:     audit,
		Now:       func() time.Time { return fixedNow },
		NewSecret: sequenceSecrets("sess-1", "csrf-1", "mfa-1"),
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Step 3 with defer_seal=true returns mfa_enrolled + recovery codes + session cookies.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"username":"admin","password":"generated-pw","defer_seal":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("step 3 defer_seal status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !store.completeMFAInput.DeferSeal {
		t.Fatal("CompleteSetupMFAInput.DeferSeal = false, want true")
	}
	var mfaResp SetupCompleteResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &mfaResp); err != nil {
		t.Fatalf("unmarshal mfaResp: %v", err)
	}
	if mfaResp.Status != "mfa_enrolled" {
		t.Fatalf("status = %q, want mfa_enrolled", mfaResp.Status)
	}
	if len(mfaResp.RecoveryCodes) != setupRecoveryCodeCount {
		t.Fatalf("recovery_codes = %d, want %d", len(mfaResp.RecoveryCodes), setupRecoveryCodeCount)
	}

	// Step 4 unauthenticated -> 401.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated setup/complete status = %d, want 401", rec.Code)
	}

	// Step 4 non-admin -> 403.
	nonAdminReq := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", nil)
	nonAdminReq = nonAdminReq.WithContext(ContextWithAuthContext(nonAdminReq.Context(), AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: "sha256:viewer", AllScopes: false,
	}))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, nonAdminReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin setup/complete status = %d, want 403", rec.Code)
	}

	// Step 4 authenticated owner with empty body -> 200 completed.
	ownerCtx := AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: localIdentityHash("alice"), AllScopes: true,
	}
	completeReq := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", nil)
	completeReq = completeReq.WithContext(ContextWithAuthContext(completeReq.Context(), ownerCtx))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, completeReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner setup/complete status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var sealResp SetupSealResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &sealResp); err != nil {
		t.Fatalf("unmarshal sealResp: %v", err)
	}
	if sealResp.Status != "completed" || !sealResp.SetupCompletedAt.Equal(fixedNow) {
		t.Fatalf("sealResp = %+v, want status=completed setup_completed_at=%v", sealResp, fixedNow)
	}
	if store.completeSetupCalls != 1 {
		t.Fatalf("CompleteSetup calls = %d, want 1", store.completeSetupCalls)
	}

	// Subsequent call after sealed -> 410 Gone.
	store.needsSetup = false
	afterReq := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", bytes.NewBufferString(`{}`))
	afterReq = afterReq.WithContext(ContextWithAuthContext(afterReq.Context(), ownerCtx))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, afterReq)
	if rec.Code != http.StatusGone {
		t.Fatalf("post-seal setup/complete status = %d, want 410", rec.Code)
	}
}

// atomicRaceSetupStore simulates advisory-lock serialization for an in-process
// concurrency test proving racing CompleteSetup / CompleteSetupMFA calls can
// never double-seal, panic, or orphan recovery codes.
type atomicRaceSetupStore struct {
	mu             sync.Mutex
	sealed         bool
	consumed       bool
	mfaPersistRuns int
	sealRuns       int
}

func (s *atomicRaceSetupStore) SetupNeeded(_ context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.sealed, nil
}

func (s *atomicRaceSetupStore) SetupClaimOpen(_ context.Context) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.sealed && !s.consumed, nil
}

func (s *atomicRaceSetupStore) VerifyBootstrapCredential(_ context.Context, u, p string) (bool, error) {
	return u == "admin" && p == "bootstrap-pw", nil
}

func (s *atomicRaceSetupStore) ResolveSetupOwner(_ context.Context) (SetupOwner, error) {
	return SetupOwner{UserID: "user-1", SubjectIDHash: "sha256:admin", TenantID: "default", WorkspaceID: "default"}, nil
}

func (s *atomicRaceSetupStore) UpdateSetupAdmin(_ context.Context, _ SetupAdminUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed {
		return ErrSetupAlreadyCompleted
	}
	if s.consumed {
		return ErrSetupCredentialsConsumed
	}
	return nil
}

func (s *atomicRaceSetupStore) CompleteSetupMFA(_ context.Context, in CompleteSetupMFAInput) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed || s.consumed {
		return false, nil
	}
	s.mfaPersistRuns++
	s.consumed = true
	if !in.DeferSeal {
		s.sealed = true
		s.sealRuns++
	}
	return true, nil
}

func (s *atomicRaceSetupStore) CompleteSetup(_ context.Context, _ time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed {
		return false, nil
	}
	s.sealed = true
	s.consumed = true
	s.sealRuns++
	return true, nil
}

type syncSafeBrowserSessionStore struct {
	mu sync.Mutex
}

func (s *syncSafeBrowserSessionStore) CreateBrowserSession(_ context.Context, _ BrowserSessionCreateRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return nil
}

func (s *syncSafeBrowserSessionStore) RevokeBrowserSession(_ context.Context, _ string, _ time.Time) error {
	return nil
}

func (s *syncSafeBrowserSessionStore) SwitchBrowserSessionWorkspace(_ context.Context, _, _, _ string, _ time.Time) (AuthContext, bool, error) {
	return AuthContext{}, false, nil
}

func TestSetupConcurrentCompleteAndMFACannotDoubleSealOrOrphanCodes(t *testing.T) {
	t.Parallel()

	store := &atomicRaceSetupStore{}
	handler := &SetupHandler{
		Store:    store,
		Sessions: &syncSafeBrowserSessionStore{},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	const workers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	codes := make(chan int, workers)
	ownerCtx := AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: "sha256:admin", AllScopes: true,
	}

	for i := 0; i < workers; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			var req *http.Request
			if i%2 == 0 {
				req = httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", bytes.NewBufferString(`{}`))
				req = req.WithContext(ContextWithAuthContext(req.Context(), ownerCtx))
			} else {
				req = httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
					bytes.NewBufferString(`{"username":"admin","password":"bootstrap-pw"}`))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			codes <- rec.Code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)

	okCount := 0
	for code := range codes {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusConflict, http.StatusGone:
			// clean loser rejection
		default:
			t.Fatalf("unexpected status code %d in concurrent setup race", code)
		}
	}
	if okCount != 1 {
		t.Fatalf("200 OK count = %d, want exactly 1 winner across %d racers", okCount, workers)
	}
	if store.sealRuns != 1 {
		t.Fatalf("sealRuns = %d, want exactly 1 (never double-seal)", store.sealRuns)
	}
	if store.mfaPersistRuns > 1 {
		t.Fatalf("mfaPersistRuns = %d, want at most 1 (never orphan recovery codes)", store.mfaPersistRuns)
	}
}

func TestSetupCompleteAuditEventRecordsOperatorDecision(t *testing.T) {
	t.Parallel()

	store := &fakeSetupStore{needsSetup: true, completeSetupResult: true}
	audit := &fakeGovernanceAuditAppender{}
	handler := &SetupHandler{Store: store, Audit: audit}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", bytes.NewBufferString(`{}`))
	req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: "sha256:alice", AllScopes: true,
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(audit.events) != 1 || audit.events[0].Decision != governanceaudit.DecisionAllowed || audit.events[0].ReasonCode != "setup_completed" {
		t.Fatalf("audit events = %#v, want allowed setup_completed", audit.events)
	}
}
