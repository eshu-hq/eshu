// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package config

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestProviderConfigStrictDecodeNamesUnknownField proves each
// provider-config mutation's 400 names the unknown field, and never echoes
// the secret value carried in the same body (#11766 review).
func TestProviderConfigStrictDecodeNamesUnknownField(t *testing.T) {
	t.Parallel()
	const canary = "s3cr3t-canary-value"
	cases := []struct{ name, target, body, unknown string }{
		{
			"create", "/api/v0/auth/admin/provider-configs",
			`{"provider_kind":"oidc","issuer":"https://idp.example.test","client_id":"c1","client_secret":"` + canary + `","client_secert":"x"}`, "client_secert",
		},
		{
			"update", "/api/v0/auth/admin/provider-configs/pc_1",
			`{"provider_kind":"oidc","issuer":"https://idp.example.test","client_id":"c1","client_secret":"` + canary + `","client_secert":"x"}`, "client_secert",
		},
		{
			"revert", "/api/v0/auth/admin/provider-configs/pc_1/revert",
			`{"revision_id":"rev_1","revisionid":"x"}`, "revisionid",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &fakeAdminProviderConfigMutationStore{result: WriteResult{Found: true}}
			mux := newProviderConfigMutationMux(store, nil, &testutil.FakeGovernanceAuditAppender{})
			req := httptest.NewRequest(http.MethodPost, tc.target, strings.NewReader(tc.body))
			req = req.WithContext(auth.ContextWithAuthContext(req.Context(), providerConfigAdminAuth()))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.unknown) {
				t.Fatalf("body does not name %q: %s", tc.unknown, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), canary) {
				t.Fatalf("body leaks secret value: %s", rec.Body.String())
			}
		})
	}
}
