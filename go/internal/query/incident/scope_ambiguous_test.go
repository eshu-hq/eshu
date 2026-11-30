// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// TestIncidentContextScopedAmbiguousOmitsCandidates is the #11848 review F7
// regression: a scoped caller who omits scope_id still gets the 409 and its
// message, but not the candidate list, which names other provider scopes,
// services, and source URLs. Unscoped callers keep the candidates.
func TestIncidentContextScopedAmbiguousOmitsCandidates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		scoped         bool
		wantCandidates bool
	}{
		{name: "scoped", scoped: true},
		{name: "unscoped", wantCandidates: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &recordingIncidentContextStore{
				err: model.IncidentContextAmbiguousError{
					ProviderIncidentID: "PABC123",
					Candidates: []model.IncidentContextIncidentCandidate{
						{Provider: "pagerduty", ProviderIncidentID: "PABC123", ScopeID: "pd-prod"},
						{
							Provider: "pagerduty", ProviderIncidentID: "PABC123", ScopeID: "pd-other-tenant",
							ServiceID: "PSECRET", ServiceName: "secret-service",
							SourceURL: "https://other-tenant.pagerduty.com/incidents/PABC123",
						},
					},
				},
			}
			authorizer := &recordingIncidentRepositoryAuthorizer{repositories: []string{"repo-team-a"}}
			handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
			mux := http.NewServeMux()
			handler.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=5", nil)
			req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
			if tc.scoped {
				req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
					Mode:                 auth.AuthModeScoped,
					TenantID:             "tenant-a",
					WorkspaceID:          "workspace-a",
					AllowedRepositoryIDs: []string{"repo-team-a"},
				}))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusConflict {
				t.Fatalf("status = %d, want 409; body = %s", rec.Code, rec.Body.String())
			}
			body := rec.Body.String()
			if !strings.Contains(body, `"code":"ambiguous"`) || !strings.Contains(body, "pass scope_id") {
				t.Fatalf("body = %s, want the ambiguous code and message", body)
			}
			for _, value := range []string{"pd-other-tenant", "PSECRET", "secret-service", "other-tenant.pagerduty.com"} {
				if got := strings.Contains(body, value); got != tc.wantCandidates {
					t.Fatalf("body contains %q = %v, want %v; body = %s", value, got, tc.wantCandidates, body)
				}
			}
		})
	}
}
