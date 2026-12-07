// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestOptionalBodyDecodersStrict proves the empty-body-tolerant local
// decoders still reject unknown fields when a body is present, while an
// empty body stays valid (#11766 review).
func TestOptionalBodyDecodersStrict(t *testing.T) {
	t.Parallel()
	t.Run("totp unknown field", func(t *testing.T) {
		t.Parallel()
		var req localIdentityTOTPBeginRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"account_labl":"a"}`))
		err := readOptionalTOTPBeginRequest(r, &req)
		if err == nil || !strings.Contains(err.Error(), "account_labl") {
			t.Fatalf("err = %v, want unknown field account_labl", err)
		}
	})
	t.Run("totp empty body", func(t *testing.T) {
		t.Parallel()
		var req localIdentityTOTPBeginRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(""))
		if err := readOptionalTOTPBeginRequest(r, &req); err != nil {
			t.Fatalf("empty body err = %v, want nil", err)
		}
	})
	t.Run("api token revoke unknown field", func(t *testing.T) {
		t.Parallel()
		var req localIdentityAPITokenRevokeRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"reasn":"x"}`))
		err := readOptionalAPITokenRevokeRequest(r, &req)
		if err == nil || !strings.Contains(err.Error(), "reasn") {
			t.Fatalf("err = %v, want unknown field reasn", err)
		}
	})
	t.Run("totp trailing data", func(t *testing.T) {
		t.Parallel()
		var req localIdentityTOTPBeginRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"account_label":"a"} {}`))
		if err := readOptionalTOTPBeginRequest(r, &req); err == nil {
			t.Fatal("trailing data err = nil, want rejection")
		}
	})
	t.Run("api token revoke trailing data", func(t *testing.T) {
		t.Parallel()
		var req localIdentityAPITokenRevokeRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(`{"reason_code":"x"} {}`))
		if err := readOptionalAPITokenRevokeRequest(r, &req); err == nil {
			t.Fatal("trailing data err = nil, want rejection")
		}
	})
	t.Run("api token revoke empty body", func(t *testing.T) {
		t.Parallel()
		var req localIdentityAPITokenRevokeRequest
		r := httptest.NewRequest("POST", "/x", strings.NewReader(""))
		if err := readOptionalAPITokenRevokeRequest(r, &req); err != nil {
			t.Fatalf("empty body err = %v, want nil", err)
		}
	})
}

// TestIdentityHandlersNameUnknownField proves the credential-bearing
// local-identity handlers name the misspelled field in their 400 without
// echoing any request value (#11766 review round 2): the fixed operator
// message gains querycontract.UnknownFieldSuffix, which carries only the
// field name from Go's unknown-field error.
func TestIdentityHandlersNameUnknownField(t *testing.T) {
	t.Parallel()

	const canary = "CANARY-SECRET-VALUE"
	cases := []struct {
		name  string
		path  string
		body  string
		apply func(*http.Request) *http.Request
	}{
		{"login", "/api/v0/auth/local/login", `{"login_id":"owner","password":"` + canary + `","passwrod":"` + canary + `"}`, nil},
		{"bootstrap", "/api/v0/auth/local/bootstrap", `{"login_id":"owner","password":"` + canary + `","passwrod":"` + canary + `"}`, sharedOperatorContext},
		{"break-glass session", "/api/v0/auth/local/break-glass/session", `{"break_glass_code":"` + canary + `","break_glass_cod":"` + canary + `"}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler := &IdentityHandler{Store: &fakeStore{}}
			mux := http.NewServeMux()
			handler.Mount(mux)
			req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewBufferString(tc.body))
			if tc.apply != nil {
				req = tc.apply(req)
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
