// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package incident

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/incident/model"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

// failingIncidentContextStore fails if its read is reached, proving a scoped
// denial fails closed before any incident context is served.
type failingIncidentContextStore struct {
	called bool
}

func (s *failingIncidentContextStore) ReadIncidentContext(
	context.Context,
	model.IncidentContextFilter,
) (model.IncidentContextSnapshot, error) {
	s.called = true
	return model.IncidentContextSnapshot{}, errors.New("incident context read reached under fail-closed scoped token")
}

// recordingIncidentRepositoryAuthorizer returns a fixed durable repository set
// and records the resolved arguments.
type recordingIncidentRepositoryAuthorizer struct {
	repositories       []string
	err                error
	called             bool
	calls              int
	provider           string
	providerIncidentID string
	scopeID            string
}

func (a *recordingIncidentRepositoryAuthorizer) ResolveDurableIncidentRepositories(
	_ context.Context,
	provider string,
	providerIncidentID string,
	scopeID string,
) ([]string, error) {
	a.called = true
	a.calls++
	a.provider = provider
	a.providerIncidentID = providerIncidentID
	a.scopeID = scopeID
	return a.repositories, a.err
}

func TestIncidentContextScopedEmptyGrantReturnsNotFoundWithoutReads(t *testing.T) {
	t.Parallel()

	store := &failingIncidentContextStore{}
	authorizer := &recordingIncidentRepositoryAuthorizer{repositories: []string{"repo-team-a"}}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:        auth.AuthModeScoped,
		TenantID:    "tenant-a",
		WorkspaceID: "workspace-a",
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.called {
		t.Fatal("incident context store read for empty scoped grant")
	}
	if authorizer.called {
		t.Fatal("authorizer consulted for empty scoped grant")
	}
	assertNoIncidentIdentifierLeak(t, rec.Body.Bytes())
}

func TestIncidentContextScopedOutOfGrantReturnsNotFoundWithoutStoreRead(t *testing.T) {
	t.Parallel()

	store := &failingIncidentContextStore{}
	authorizer := &recordingIncidentRepositoryAuthorizer{repositories: []string{"repo-owner-x"}}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?provider=pagerduty&scope_id=pd-prod&limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.called {
		t.Fatal("incident context store read for out-of-grant durable repository")
	}
	if !authorizer.called {
		t.Fatal("authorizer not consulted for non-empty scoped grant")
	}
	if got, want := authorizer.provider, "pagerduty"; got != want {
		t.Fatalf("authorizer provider = %q, want %q", got, want)
	}
	if got, want := authorizer.providerIncidentID, "PABC123"; got != want {
		t.Fatalf("authorizer provider incident id = %q, want %q", got, want)
	}
	if got, want := authorizer.scopeID, "pd-prod"; got != want {
		t.Fatalf("authorizer scope id = %q, want %q", got, want)
	}
	if strings.Contains(rec.Body.String(), "repo-owner-x") || strings.Contains(rec.Body.String(), "PABC123") {
		t.Fatalf("out-of-grant response leaked an identifier: %s", rec.Body.String())
	}
}

func TestIncidentContextScopedNoDurableEdgeReturnsNotFound(t *testing.T) {
	t.Parallel()

	store := &failingIncidentContextStore{}
	authorizer := &recordingIncidentRepositoryAuthorizer{repositories: nil}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=10", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.called {
		t.Fatal("incident context store read for incident with no durable edge")
	}
	if !authorizer.called {
		t.Fatal("authorizer not consulted for non-empty scoped grant")
	}
	assertNoIncidentIdentifierLeak(t, rec.Body.Bytes())
}

func TestIncidentContextScopedInGrantServesContext(t *testing.T) {
	t.Parallel()

	store := &recordingIncidentContextStore{
		snapshot: model.IncidentContextSnapshot{
			Query: model.IncidentContextQuery{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				ServiceID:          "P-SVC",
				Limit:              6,
			},
			Incident: model.IncidentContextIncident{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				Title:              "checkout-api elevated errors",
				Service:            model.IncidentContextReference{ID: "P-SVC", Summary: "checkout-api"},
				EvidenceFactID:     "incident-fact",
			},
		},
	}
	authorizer := &recordingIncidentRepositoryAuthorizer{repositories: []string{"repo-team-a"}}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if store.lastFilter.ProviderIncidentID == "" {
		t.Fatal("store read not reached for in-grant scoped incident")
	}
	if !authorizer.called {
		t.Fatal("authorizer not consulted for in-grant scoped incident")
	}
}

func TestIncidentContextSharedTokenSkipsAuthorizer(t *testing.T) {
	t.Parallel()

	store := &recordingIncidentContextStore{
		snapshot: model.IncidentContextSnapshot{
			Query:    model.IncidentContextQuery{Provider: "pagerduty", ProviderIncidentID: "PABC123", Limit: 6},
			Incident: model.IncidentContextIncident{Provider: "pagerduty", ProviderIncidentID: "PABC123", EvidenceFactID: "incident-fact"},
		},
	}
	authorizer := &recordingIncidentRepositoryAuthorizer{err: errors.New("authorizer must not run for shared tokens")}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{Mode: auth.AuthModeShared, SubjectClass: "shared_token", AllScopes: true}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if authorizer.called {
		t.Fatal("authorizer consulted for shared (unscoped) token")
	}
}

func assertNoIncidentIdentifierLeak(t *testing.T, body []byte) {
	t.Helper()

	var envelope querycontract.ResponseEnvelope
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatalf("decode not-found envelope: %v; body = %s", err, string(body))
	}
	if envelope.Error == nil {
		t.Fatalf("not-found envelope missing error: %s", string(body))
	}
	if got, want := envelope.Error.Code, querycontract.ErrorCodeNotFound; got != want {
		t.Fatalf("error code = %q, want %q", got, want)
	}
	if envelope.Error.Details != nil {
		t.Fatalf("not-found envelope leaked details: %#v", envelope.Error.Details)
	}
}

// scopeSensitiveIncidentRepositoryAuthorizer resolves durable repositories per
// scope, so a test can admit the pre-read authorization through one scope and
// deny the selected anchor's scope.
type scopeSensitiveIncidentRepositoryAuthorizer struct {
	byScope map[string][]string
	calls   []string
}

func (a *scopeSensitiveIncidentRepositoryAuthorizer) ResolveDurableIncidentRepositories(
	_ context.Context,
	_ string,
	_ string,
	scopeID string,
) ([]string, error) {
	a.calls = append(a.calls, scopeID)
	return a.byScope[scopeID], nil
}

// TestIncidentContextScopedForeignAnchorScopeDeniedAfterRead is the #11853
// handler regression: the pre-read authorization admits the incident, but the
// store serves an anchor from a foreign scope. The selected anchor's scope is
// passed back through the authorizer, so the scoped caller gets not-found
// instead of the foreign incident.
func TestIncidentContextScopedForeignAnchorScopeDeniedAfterRead(t *testing.T) {
	t.Parallel()

	store := &recordingIncidentContextStore{
		snapshot: model.IncidentContextSnapshot{
			Query: model.IncidentContextQuery{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				Limit:              6,
			},
			Incident: model.IncidentContextIncident{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				ScopeID:            "pd:foreign",
				Title:              "foreign incident",
				Service:            model.IncidentContextReference{ID: "P-FOREIGN", Summary: "foreign-service"},
				EvidenceFactID:     "incident-fact-foreign",
			},
		},
	}
	authorizer := &scopeSensitiveIncidentRepositoryAuthorizer{byScope: map[string][]string{
		"":           {"repo-team-a"},
		"pd:foreign": {"repo-owner-x"},
	}}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusNotFound; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if len(authorizer.calls) != 2 || authorizer.calls[1] != "pd:foreign" {
		t.Fatalf("authorizer scopes = %v, want the pre-read check and the anchor-scope recheck", authorizer.calls)
	}
	if body := rec.Body.String(); strings.Contains(body, "incident-fact-foreign") || strings.Contains(body, "foreign incident") {
		t.Fatalf("denial leaked the foreign incident: %s", body)
	}
	assertNoIncidentIdentifierLeak(t, rec.Body.Bytes())
}

// TestIncidentContextScopedExplicitScopeSkipsAnchorRecheck pins that a scoped
// caller who names scope_id pays for one authorization: the pre-read check
// already bound that scope, so the served anchor needs no second resolve.
func TestIncidentContextScopedExplicitScopeSkipsAnchorRecheck(t *testing.T) {
	t.Parallel()

	store := &recordingIncidentContextStore{
		snapshot: model.IncidentContextSnapshot{
			Query: model.IncidentContextQuery{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				ScopeID:            "pd-prod",
				Limit:              6,
			},
			Incident: model.IncidentContextIncident{
				Provider:           "pagerduty",
				ProviderIncidentID: "PABC123",
				ScopeID:            "pd-prod",
				Service:            model.IncidentContextReference{ID: "P-SVC", Summary: "checkout-api"},
				EvidenceFactID:     "incident-fact",
			},
		},
	}
	authorizer := &recordingIncidentRepositoryAuthorizer{repositories: []string{"repo-team-a"}}
	handler := &IncidentHandler{Context: store, Authorizer: authorizer, Profile: querycontract.ProfileProduction}
	mux := http.NewServeMux()
	handler.Mount(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/v0/incidents/PABC123/context?scope_id=pd-prod&limit=5", nil)
	req.Header.Set("Accept", querycontract.EnvelopeMIMEType)
	req = req.WithContext(auth.ContextWithAuthContext(req.Context(), auth.AuthContext{
		Mode:                 auth.AuthModeScoped,
		TenantID:             "tenant-a",
		WorkspaceID:          "workspace-a",
		AllowedRepositoryIDs: []string{"repo-team-a"},
	}))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if got, want := rec.Code, http.StatusOK; got != want {
		t.Fatalf("status = %d, want %d; body = %s", got, want, rec.Body.String())
	}
	if authorizer.calls != 1 {
		t.Fatalf("authorizer calls = %d, want exactly the pre-read check", authorizer.calls)
	}
}
