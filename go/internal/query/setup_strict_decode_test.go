// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package query

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// strictRouteNamingCase describes one strict-decoded route whose decode-error
// 400 must name the unknown field (#11766 review round 2): the fixed operator
// message gains UnknownFieldSuffix, which carries only the field name from
// Go's unknown-field error, while any other decode error keeps the bare
// fixed message.
type strictRouteNamingCase struct {
	name         string
	fixedMessage string
	serve        func(body string) *httptest.ResponseRecorder
	validBody    string
	wantValid    int
}

// TestSetupHandlersNameUnknownField proves the credential-bearing setup
// handlers name the misspelled field in their 400 without echoing any
// request value (#11766 review round 2): the fixed operator message
// gains querycontract.UnknownFieldSuffix, which carries only the field
// name from Go's unknown-field error.
func TestSetupHandlersNameUnknownField(t *testing.T) {
	t.Parallel()

	const canary = "CANARY-SECRET-VALUE"
	cases := []struct {
		name, path, body string
		withOwnerAuth    bool
	}{
		{"claim", "/api/v0/auth/setup/claim", `{"username":"admin","password":"` + canary + `","passwrod":"` + canary + `"}`, false},
		{"admin", "/api/v0/auth/setup/admin", `{"username":"admin","password":"` + canary + `","new_password":"` + canary + `","new_passwrod":"` + canary + `"}`, false},
		{"mfa", "/api/v0/auth/setup/mfa", `{"username":"admin","password":"` + canary + `","passwrod":"` + canary + `"}`, false},
		{"complete", "/api/v0/auth/setup/complete", `{"extra":"` + canary + `"}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeSetupStore{needsSetup: true, validUsername: "admin", validPassword: "generated-pw"}
			handler := &SetupHandler{Store: store}
			mux := http.NewServeMux()
			handler.Mount(mux)
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			if tc.withOwnerAuth {
				req = req.WithContext(ContextWithAuthContext(req.Context(), AuthContext{
					Mode:          AuthModeBrowserSession,
					TenantID:      "default",
					WorkspaceID:   "default",
					SubjectIDHash: "sha256:owner",
					AllScopes:     true,
				}))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, "unknown field") {
				t.Fatalf("body = %s, want it to name the unknown field", body)
			}
			if strings.Contains(body, canary) {
				t.Fatalf("body echoes a request value: %s", body)
			}
		})
	}
}

// TestStrictRoutesNameUnknownField proves the remaining strict-decoded
// non-credential routes name the misspelled field in their decode-error 400
// without echoing any request value (#11766 review round 2, PR #12278): the
// fixed operator message gains UnknownFieldSuffix, a valid body is
// unaffected, and a non-unknown-field decode error keeps the bare fixed
// message.
func TestStrictRoutesNameUnknownField(t *testing.T) {
	t.Parallel()

	cases := []strictRouteNamingCase{
		{
			name:         "sign-in-policy",
			fixedMessage: "invalid sign-in policy request",
			serve: func(body string) *httptest.ResponseRecorder {
				store := &fakeSignInPolicyMutationStore{result: SignInPolicy{TenantID: "tenant_a"}}
				handler := &SignInPolicyMutationHandler{Store: store, Audit: &fakeSignInPolicyAudit{}}
				mux := http.NewServeMux()
				handler.Mount(mux)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, adminSignInPolicyRequest(body))
				return rec
			},
			validBody: `{}`,
			wantValid: http.StatusOK,
		},
		{
			name:         "investigation-workflow-resolve",
			fixedMessage: "invalid investigation workflow resolve request",
			serve: func(body string) *httptest.ResponseRecorder {
				handler := &InvestigationWorkflowHandler{Profile: ProfileProduction}
				mux := http.NewServeMux()
				handler.Mount(mux)
				req := httptest.NewRequest(http.MethodPost, "/api/v0/investigation-workflows/resolve", bytes.NewBufferString(body))
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				return rec
			},
			validBody: `{"workflow_id":"guided_incident_context","inputs":{}}`,
			wantValid: http.StatusOK,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			t.Run("unknown field is named", func(t *testing.T) {
				t.Parallel()
				rec := tc.serve(`{"workflow_id":"guided_incident_context","inputs":{},"workflow_iid":"oops"}`)
				if tc.name == "sign-in-policy" {
					rec = tc.serve(`{"idle_timeout_seconds":300,"idle_timeout_secondz":300}`)
				}
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
				}
				body := rec.Body.String()
				if !strings.Contains(body, tc.fixedMessage) {
					t.Fatalf("body = %s, want fixed message %q", body, tc.fixedMessage)
				}
				if !strings.Contains(body, "unknown field") {
					t.Fatalf("body = %s, want it to name the unknown field", body)
				}
			})

			t.Run("valid body unaffected", func(t *testing.T) {
				t.Parallel()
				rec := tc.serve(tc.validBody)
				if rec.Code != tc.wantValid {
					t.Fatalf("status = %d, want %d: %s", rec.Code, tc.wantValid, rec.Body.String())
				}
				if strings.Contains(rec.Body.String(), "unknown field") {
					t.Fatalf("valid body answers with unknown-field suffix: %s", rec.Body.String())
				}
			})

			t.Run("other decode error keeps bare message", func(t *testing.T) {
				t.Parallel()
				rec := tc.serve(`{`)
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("status = %d, want 400: %s", rec.Code, rec.Body.String())
				}
				body := rec.Body.String()
				if !strings.Contains(body, tc.fixedMessage) {
					t.Fatalf("body = %s, want fixed message %q", body, tc.fixedMessage)
				}
				if strings.Contains(body, "unknown field") {
					t.Fatalf("body = %s, want bare fixed message without unknown-field suffix", body)
				}
			})
		})
	}
}
