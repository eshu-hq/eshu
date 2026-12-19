// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestSetupCompleteMFAGeneratesCodesAndSealsSetup(t *testing.T) {
	t.Parallel()

	store := &fakeSetupStore{
		needsSetup:    true,
		validUsername: "admin",
		validPassword: "operator-chosen-password",
		owner: SetupOwner{
			UserID:        "user-1",
			SubjectIDHash: "sha256:owner-subject",
			TenantID:      "default",
			WorkspaceID:   "default",
		},
		completeMFAResult: true,
	}
	sessions := &fakeBrowserSessionStore{}
	handler := &SetupHandler{
		Store:    store,
		Sessions: sessions,
		// Session issuance now runs BEFORE the atomic MFA-rotate/consume
		// call (#4990 P2), so the secret sequence is session, csrf, then
		// the MFA factor id.
		NewSecret: sequenceSecrets("session-secret", "csrf-secret", "mfa-factor-id"),
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"username":"admin","password":"operator-chosen-password"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	if store.completeMFACalls != 1 {
		t.Fatalf("CompleteSetupMFA calls = %d, want 1", store.completeMFACalls)
	}
	if store.completeMFAInput.SubjectIDHash != "sha256:owner-subject" {
		t.Fatalf("completed subject = %q, want owner subject hash", store.completeMFAInput.SubjectIDHash)
	}
	if store.completeMFAInput.MFAFactorID != "mfa-factor-id" {
		t.Fatalf("mfa factor id = %q, want %q", store.completeMFAInput.MFAFactorID, "mfa-factor-id")
	}
	if len(store.completeMFAInput.RecoveryCodeHashes) != setupRecoveryCodeCount {
		t.Fatalf("recovery hashes = %d, want %d", len(store.completeMFAInput.RecoveryCodeHashes), setupRecoveryCodeCount)
	}
	for _, hash := range store.completeMFAInput.RecoveryCodeHashes {
		if !strings.HasPrefix(hash, "sha256:") {
			t.Fatalf("recovery code hash %q is not hash-only", hash)
		}
	}
	if len(sessions.created) != 1 {
		t.Fatalf("created sessions = %d, want 1 (wizard completion logs the operator in)", len(sessions.created))
	}
	if sessions.created[0].AllScopes != true {
		t.Fatalf("created session AllScopes = %t, want true (owner)", sessions.created[0].AllScopes)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no session cookies were set on wizard completion")
	}
}

func TestSetupCompleteMFARejectsWrongCredentialAndDoesNotSeal(t *testing.T) {
	t.Parallel()

	store := &fakeSetupStore{needsSetup: true, validUsername: "admin", validPassword: "correct-password"}
	handler := &SetupHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"username":"admin","password":"wrong"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusUnauthorized, rec.Body.String())
	}
	if store.completeMFACalls != 0 {
		t.Fatal("CompleteSetupMFA must not run on a rejected credential")
	}
}

// TestSetupCompleteMFAReturnsConflictWhenConcurrentCompletionWon proves the
// P1 fix (#4990): when the store reports completed=false (a concurrent
// /setup/mfa call already won the advisory-locked race), the handler MUST
// fail closed with 409 instead of returning the generated recovery codes as
// if they were persisted. The operator already reproved ownership, so a
// session is issued regardless (see handleCompleteMFA's doc comment) — but
// the response body must never claim "completed" for codes nobody can use.
func TestSetupCompleteMFAReturnsConflictWhenConcurrentCompletionWon(t *testing.T) {
	t.Parallel()

	store := &fakeSetupStore{
		needsSetup:    true,
		validUsername: "admin",
		validPassword: "operator-chosen-password",
		owner: SetupOwner{
			UserID:        "user-1",
			SubjectIDHash: "sha256:owner-subject",
			TenantID:      "default",
			WorkspaceID:   "default",
		},
		completeMFAResult: false, // a concurrent caller already won.
	}
	audit := &fakeGovernanceAuditAppender{}
	sessions := &fakeBrowserSessionStore{}
	handler := &SetupHandler{
		Store:     store,
		Sessions:  sessions,
		Audit:     audit,
		NewSecret: sequenceSecrets("session-secret", "csrf-secret", "mfa-factor-id"),
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"username":"admin","password":"operator-chosen-password"}`))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusConflict, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), `"status":"completed"`) {
		t.Fatalf("response falsely claimed completion for a losing race: %s", rec.Body.String())
	}
	if store.completeMFACalls != 1 {
		t.Fatalf("CompleteSetupMFA calls = %d, want 1", store.completeMFACalls)
	}
	found := false
	for _, event := range audit.events {
		if event.ReasonCode == "setup_mfa_concurrent_completion" {
			found = true
		}
	}
	if !found {
		t.Fatalf("audit events = %#v, want a setup_mfa_concurrent_completion denial", audit.events)
	}
	if cookies := rec.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("409 losing /setup/mfa emitted %d Set-Cookie headers (%v), want 0", len(cookies), cookies)
	}
}

// TestSetupMFADeferSealThenImmediateSealCannotOrphanRecoveryCodes proves P1-1
// and P1-2: once step 3 (defer_seal=true) consumes bootstrap credentials, a
// follow-up defer_seal=false call AND unauthenticated setup_token calls to
// /setup/claim, /setup/admin, and /setup/mfa all fail closed with 409 Conflict
// without mutating MFA or credentials, while authenticated /setup/complete
// seals setup permanently.
func TestSetupMFADeferSealThenImmediateSealCannotOrphanRecoveryCodes(t *testing.T) {
	t.Parallel()

	const setupToken = "operator-universal-setup-token-0123456789"
	store := &atomicRaceSetupStore{}
	handler := &SetupHandler{
		Store:              store,
		Sessions:           &syncSafeBrowserSessionStore{},
		SetupTokenVerifier: NewSetupTokenVerifier(setupToken),
		PasswordCost:       4,
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	// Step 3 with defer_seal=true succeeds and consumes credentials.
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"setup_token":"`+setupToken+`","defer_seal":true}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("step 3 defer_seal=true status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.mfaPersistRuns != 1 {
		t.Fatalf("mfaPersistRuns = %d, want 1", store.mfaPersistRuns)
	}

	// Follow-up defer_seal=false AND setup_token attempts on claim/admin/mfa MUST return 409.
	for _, tc := range []struct {
		name string
		path string
		body string
	}{
		{"claim blocked", "/api/v0/auth/setup/claim", `{"setup_token":"` + setupToken + `"}`},
		{"admin blocked", "/api/v0/auth/setup/admin", `{"setup_token":"` + setupToken + `","new_username":"evil","new_password":"attacker-password-123"}`},
		{"mfa immediate seal blocked", "/api/v0/auth/setup/mfa", `{"setup_token":"` + setupToken + `","defer_seal":false}`},
	} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s (%s) status = %d, want 409: %s", tc.name, tc.path, rec.Code, rec.Body.String())
		}
		if cookies := rec.Result().Cookies(); len(cookies) != 0 {
			t.Fatalf("%s emitted Set-Cookie on 409: %v", tc.name, cookies)
		}
	}
	if store.mfaPersistRuns != 1 {
		t.Fatalf("mfaPersistRuns = %d after blocked follow-ups, want 1 (never orphan recovery codes)", store.mfaPersistRuns)
	}

	// Authenticated step 4 /setup/complete still succeeds and permanently seals.
	ownerCtx := AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: "sha256:admin", AllScopes: true,
	}
	completeReq := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", bytes.NewBufferString(`{}`))
	completeReq = completeReq.WithContext(ContextWithAuthContext(completeReq.Context(), ownerCtx))
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, completeReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("step 4 /setup/complete status = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// After step 4 seal, all setup routes return 410 Gone.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/claim",
		bytes.NewBufferString(`{"setup_token":"`+setupToken+`"}`)))
	if rec.Code != http.StatusGone {
		t.Fatalf("post-seal claim status = %d, want 410", rec.Code)
	}
}

// TestSetupMFAConcurrentDeferAndImmediateSealRace proves racing defer_seal=true
// and defer_seal=false calls cannot double-rotate MFA or orphan recovery codes.
func TestSetupMFAConcurrentDeferAndImmediateSealRace(t *testing.T) {
	t.Parallel()

	store := &atomicRaceSetupStore{}
	handler := &SetupHandler{Store: store, Sessions: &syncSafeBrowserSessionStore{}}
	mux := http.NewServeMux()
	handler.Mount(mux)

	const racers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	statuses := make(chan int, racers)
	cookieCounts := make(chan int, racers)

	for i := 0; i < racers; i++ {
		deferSeal := i%2 == 0
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			body := `{"username":"admin","password":"bootstrap-pw","defer_seal":false}`
			if deferSeal {
				body = `{"username":"admin","password":"bootstrap-pw","defer_seal":true}`
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa", bytes.NewBufferString(body)))
			statuses <- rec.Code
			if rec.Code == http.StatusConflict {
				cookieCounts <- len(rec.Result().Cookies())
			}
		}()
	}
	close(start)
	wg.Wait()
	close(statuses)
	close(cookieCounts)

	okCount := 0
	for code := range statuses {
		switch code {
		case http.StatusOK:
			okCount++
		case http.StatusConflict, http.StatusGone:
		default:
			t.Fatalf("unexpected status %d in defer/immediate MFA race", code)
		}
	}
	if okCount != 1 {
		t.Fatalf("200 OK winners = %d, want exactly 1", okCount)
	}
	if store.mfaPersistRuns != 1 {
		t.Fatalf("mfaPersistRuns = %d, want exactly 1", store.mfaPersistRuns)
	}
	for n := range cookieCounts {
		if n != 0 {
			t.Fatalf("409 losing MFA racer emitted %d Set-Cookie headers, want 0", n)
		}
	}
}

// TestSetupReopenHandlerStateLifecycle verifies SetupHandler's HTTP state
// transitions across initial seal, simulated store reopen (clearing sealed and
// consumed flags on the in-memory fake store), and re-completion via
// setup_token back to needs_setup=false and 410 Gone. This handler test uses
// atomicRaceSetupStore and does not invoke real login or Postgres
// ConsumeBootstrapCredential; the live PostgreSQL proof that
// ConsumeBootstrapCredential (WHERE envelope_present = TRUE) is a no-op after
// ReopenSetup lives in
// go/internal/storage/postgres/identity_setup_seal_live_test.go
// (TestIdentitySetupSealLiveReopenThenConsumeBootstrapCredentialIsNoOp).
func TestSetupReopenHandlerStateLifecycle(t *testing.T) {
	t.Parallel()

	const setupToken = "reopen-lifecycle-setup-token-0123456789ab"
	store := &atomicRaceSetupStore{}
	handler := &SetupHandler{
		Store:              store,
		Sessions:           &syncSafeBrowserSessionStore{},
		SetupTokenVerifier: NewSetupTokenVerifier(setupToken),
		BootstrapMode:      "generated",
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	ownerCtx := AuthContext{
		Mode: AuthModeBrowserSession, TenantID: "default", WorkspaceID: "default",
		SubjectIDHash: "sha256:admin", AllScopes: true,
	}
	getState := func() SetupStateResponse {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v0/auth/setup-state", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("setup-state status = %d, want 200", rec.Code)
		}
		var resp SetupStateResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal setup-state: %v", err)
		}
		return resp
	}

	// 1. Complete initial setup.
	req := httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/complete", bytes.NewBufferString(`{}`))
	req = req.WithContext(ContextWithAuthContext(req.Context(), ownerCtx))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("initial complete status = %d, want 200", rec.Code)
	}
	if st := getState(); st.NeedsSetup {
		t.Fatalf("after initial complete needs_setup = true, want false")
	}

	// 2. Simulate store reopen (setup_completed_at and consumed_at cleared on
	// the fake store) and verify setup-state exposes needs_setup=true again.
	store.mu.Lock()
	store.sealed = false
	store.consumed = false
	store.mu.Unlock()

	if st := getState(); !st.NeedsSetup {
		t.Fatalf("after simulated reopen needs_setup = false, want true")
	}

	// 3. Re-complete wizard via setup_token -> sealed permanently again.
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/mfa",
		bytes.NewBufferString(`{"setup_token":"`+setupToken+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("reopened setup/mfa status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if st := getState(); st.NeedsSetup || st.ClaimMode != SetupClaimModeSealed {
		t.Fatalf("after re-complete state = %+v, want needs_setup=false claim_mode=sealed", st)
	}
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v0/auth/setup/claim",
		bytes.NewBufferString(`{"setup_token":"`+setupToken+`"}`)))
	if rec.Code != http.StatusGone {
		t.Fatalf("post-recomplete claim status = %d, want 410", rec.Code)
	}
}
