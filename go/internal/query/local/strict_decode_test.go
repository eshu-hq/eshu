// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package local

import (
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
