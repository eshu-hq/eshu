// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package coreserve_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/coreserve"
)

// governanceEnv returns a Getenv backed by a fixed map; unset keys read empty.
func governanceEnv(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

// allScopeBearerResolver authenticates every bearer as a tenant-bound
// all-scope credential, the population the governance route policy gates.
type allScopeBearerResolver struct{}

func (allScopeBearerResolver) ResolveScopedToken(context.Context, string) (coreserve.AuthContext, bool, error) {
	return coreserve.AuthContext{
		Mode:        coreserve.AuthModeScoped,
		TenantID:    "tenant-a",
		WorkspaceID: "workspace-a",
		AllScopes:   true,
	}, true, nil
}

// grantBoundRoutes serves one grant-bound route (service changed-since)
// through a mux built with the given CoreServeDeps.Governance and a
// tenant-bound all-scope bearer, and returns the response status. The
// auth chain derives its route policy from deps.Governance exactly as
// core-api does, so 403 means the policy refused the credential before any
// handler ran, and any other status means it was admitted to the handler
// (which answers 503 here because no changed-since reader is wired).
func grantBoundRoutes(t *testing.T, governance coreserve.GovernanceStatusConfig) int {
	t.Helper()
	mux, err := coreserve.NewCoreServeMux(coreserve.CoreServeDeps{
		GraphVerify:               func(context.Context) error { return nil },
		Governance:                governance,
		ScopedTokenResolver:       allScopeBearerResolver{},
		AuthEnforcementConfigured: true,
	})
	if err != nil {
		t.Fatalf("NewCoreServeMux: %v", err)
	}
	req := httptest.NewRequest(
		http.MethodGet,
		"/api/v0/freshness/services/changed-since?service_id=svc-a&since_generation_id=gen-1",
		nil,
	)
	req.Header.Set("Authorization", "Bearer scoped-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec.Code
}

// TestGovernanceStatusConfigFromEnvMatchesCore proves the forwarder reads
// the same ESHU_GOVERNANCE_* variables core-api reads and that the policy it
// yields is the one core derives: unset and single-tenant modes admit
// tenant-bound all-scope callers, multi-tenant and unrecognized modes
// refuse them.
func TestGovernanceStatusConfigFromEnvMatchesCore(t *testing.T) {
	cases := []struct {
		name        string
		env         map[string]string
		wantMode    string
		wantRefused bool
	}{
		{name: "unset env is local_no_policy", env: nil, wantMode: "", wantRefused: false},
		{
			name:        "hosted_single_tenant admits",
			env:         map[string]string{"ESHU_GOVERNANCE_MODE": "hosted_single_tenant"},
			wantMode:    "hosted_single_tenant",
			wantRefused: false,
		},
		{
			name:        "hosted_multi_tenant refuses",
			env:         map[string]string{"ESHU_GOVERNANCE_MODE": "hosted_multi_tenant"},
			wantMode:    "hosted_multi_tenant",
			wantRefused: true,
		},
		{
			name:        "mode is trimmed",
			env:         map[string]string{"ESHU_GOVERNANCE_MODE": "  hosted_multi_tenant \n"},
			wantMode:    "hosted_multi_tenant",
			wantRefused: true,
		},
		{
			name:        "unrecognized mode fails closed",
			env:         map[string]string{"ESHU_GOVERNANCE_MODE": "bogus"},
			wantMode:    "bogus",
			wantRefused: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := coreserve.GovernanceStatusConfigFromEnv(governanceEnv(tc.env), true)
			if got.Mode != tc.wantMode {
				t.Fatalf("Mode = %q, want %q", got.Mode, tc.wantMode)
			}
			if !got.TokenConfigured {
				t.Fatalf("TokenConfigured = false, want the tokenConfigured argument carried through")
			}
			want := http.StatusServiceUnavailable
			if tc.wantRefused {
				want = http.StatusForbidden
			}
			if code := grantBoundRoutes(t, got); code != want {
				t.Fatalf("all-scope bearer status = %d, want %d", code, want)
			}
		})
	}
}

// TestGovernanceStatusConfigFromEnvNilGetenvAndZero proves a nil getenv reads
// as an empty environment (the empty posture) and that the
// token flag alters only TokenConfigured.
func TestGovernanceStatusConfigFromEnvNilGetenvAndZero(t *testing.T) {
	got := coreserve.GovernanceStatusConfigFromEnv(nil, false)
	if got.Mode != "" || got.State != "" || got.TokenConfigured || len(got.Reasons) != 0 {
		t.Fatalf("nil getenv, no token = %#v, want an empty posture", got)
	}
	withToken := coreserve.GovernanceStatusConfigFromEnv(nil, true)
	withToken.TokenConfigured = false
	if !reflect.DeepEqual(withToken, got) {
		t.Fatalf("token flag changed more than TokenConfigured: %#v vs %#v", withToken, got)
	}
}

// TestZeroGovernanceAdmitsMoreThanMultiTenantEnv is the negative control for
// the reason the forwarder exists: leaving CoreServeDeps.Governance zero
// selects the permissive all-scope admission policy even when the operator
// set a multi-tenant mode, so a consumer that omits the env-derived value
// admits more than core-api does.
func TestZeroGovernanceAdmitsMoreThanMultiTenantEnv(t *testing.T) {
	env := governanceEnv(map[string]string{"ESHU_GOVERNANCE_MODE": "hosted_multi_tenant"})

	if code := grantBoundRoutes(t, coreserve.GovernanceStatusConfig{}); code != http.StatusServiceUnavailable {
		t.Fatalf("zero Governance all-scope bearer status = %d, want 503 (admitted to the handler, the permissive default)", code)
	}
	derived := coreserve.GovernanceStatusConfigFromEnv(env, false)
	if code := grantBoundRoutes(t, derived); code != http.StatusForbidden {
		t.Fatalf("env-derived Governance all-scope bearer status = %d, want 403 refused", code)
	}
}
