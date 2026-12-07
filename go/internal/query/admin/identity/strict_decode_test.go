// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/testutil"
)

// TestAdminMutationsStrictDecodeNamesUnknownField proves each identity
// mutation's 400 names the unknown field instead of a fixed generic
// message (#11766 review).
func TestAdminMutationsStrictDecodeNamesUnknownField(t *testing.T) {
	t.Parallel()
	admin := auth.AuthContext{Mode: auth.AuthModeShared, TenantID: "tenant_a", WorkspaceID: "workspace_a", AllScopes: true}
	cases := []struct{ name, target, body, unknown string }{
		{"grant", "/api/v0/auth/admin/role-assignments", `{"user_id":"u1","role_id":"developer","usr_id":"u2"}`, "usr_id"},
		{"revoke", "/api/v0/auth/admin/role-assignments/revoke", `{"user_id":"u1","role_id":"developer","usr_id":"u2"}`, "usr_id"},
		{"mapping", "/api/v0/auth/admin/idp-group-mappings", `{"provider_config_id":"p1","external_group":"g","role_id":"developer","external_grup":"x"}`, "external_grup"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mux := newMutationMux(&fakeAdminMutationStore{}, &testutil.FakeGovernanceAuditAppender{})
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, mutationRequest(http.MethodPost, tc.target, tc.body, admin))
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}
			if !strings.Contains(rec.Body.String(), tc.unknown) {
				t.Fatalf("body does not name %q: %s", tc.unknown, rec.Body.String())
			}
		})
	}
}
