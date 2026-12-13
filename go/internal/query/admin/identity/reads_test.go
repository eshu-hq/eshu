// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package identity

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/governanceaudit"
	"github.com/eshu-hq/eshu/go/internal/query/auth"
)

// fakeAdminIdentityReadStore records the tenant/workspace it was asked for and
// returns only rows whose tenant matches, modeling the Postgres tenant filter so
// handler-level isolation can be proven without a database.
type fakeAdminIdentityReadStore struct {
	gotTenantID    string
	gotWorkspaceID string
	gotUserID      string

	invitations     map[string][]InvitationListItem
	assignments     map[string][]RoleAssignmentListItem
	roles           map[string][]RoleListItem
	providers       map[string][]IdPProviderListItem
	groupMappings   map[string][]IdPGroupMappingListItem
	apiTokens       map[string][]APITokenListItem
	forceListError  error
	grantsTruncated bool
}

func (f *fakeAdminIdentityReadStore) ListAdminInvitations(_ context.Context, tenantID, workspaceID string) ([]InvitationListItem, error) {
	f.gotTenantID, f.gotWorkspaceID = tenantID, workspaceID
	if f.forceListError != nil {
		return nil, f.forceListError
	}
	return f.invitations[tenantID], nil
}

func (f *fakeAdminIdentityReadStore) ListAdminRoleAssignments(_ context.Context, tenantID, workspaceID, userID string) ([]RoleAssignmentListItem, error) {
	f.gotTenantID, f.gotWorkspaceID, f.gotUserID = tenantID, workspaceID, userID
	return f.assignments[tenantID], nil
}

func (f *fakeAdminIdentityReadStore) ListAdminRoles(_ context.Context, tenantID string) ([]RoleListItem, bool, error) {
	f.gotTenantID = tenantID
	if f.forceListError != nil {
		return nil, false, f.forceListError
	}
	return f.roles[tenantID], f.grantsTruncated, nil
}

func (f *fakeAdminIdentityReadStore) ListAdminIdPProviders(_ context.Context, tenantID string) ([]IdPProviderListItem, error) {
	f.gotTenantID = tenantID
	return f.providers[tenantID], nil
}

func (f *fakeAdminIdentityReadStore) ListAdminIdPGroupMappings(_ context.Context, tenantID, workspaceID, afterRef string) ([]IdPGroupMappingListItem, error) {
	f.gotTenantID, f.gotWorkspaceID = tenantID, workspaceID
	var page []IdPGroupMappingListItem
	for _, item := range f.groupMappings[tenantID] {
		if item.MappingRef > afterRef {
			page = append(page, item)
		}
		if len(page) == identityListLimit {
			break
		}
	}
	return page, nil
}

func (f *fakeAdminIdentityReadStore) ListAdminAPITokens(_ context.Context, tenantID, workspaceID string) ([]APITokenListItem, error) {
	f.gotTenantID, f.gotWorkspaceID = tenantID, workspaceID
	return f.apiTokens[tenantID], nil
}

// fakeAdminAuditReader records the query it received and returns canned events.
type fakeAdminAuditReader struct {
	gotQuery       AuditQuery
	events         []governanceaudit.Event
	summary        governanceaudit.Summary
	forceListError error
}

func (f *fakeAdminAuditReader) ListAuditEvents(_ context.Context, q AuditQuery) ([]governanceaudit.Event, error) {
	f.gotQuery = q
	if f.forceListError != nil {
		return nil, f.forceListError
	}
	return f.events, nil
}

func (f *fakeAdminAuditReader) SummarizeAuditEvents(_ context.Context) (governanceaudit.Summary, error) {
	return f.summary, nil
}

func (f *fakeAdminAuditReader) SummarizeAuditEventsForTenant(_ context.Context, _ string) (governanceaudit.Summary, error) {
	return f.summary, nil
}

func adminRequest(t *testing.T, method, target string, authCtx auth.AuthContext) *http.Request {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	return req.WithContext(auth.ContextWithAuthContext(req.Context(), authCtx))
}

func allScopeAdminAuth(tenantID, workspaceID string) auth.AuthContext {
	return auth.AuthContext{
		Mode:        auth.AuthModeBrowserSession,
		TenantID:    tenantID,
		WorkspaceID: workspaceID,
		AllScopes:   true,
	}
}

// TestAdminIdentityReadsRequireAllScope verifies every admin read route returns
// 403 for a non-all-scope caller, even one carrying a tenant.
func TestAdminIdentityReadsRequireAllScope(t *testing.T) {
	t.Parallel()

	handler := &ReadHandler{
		Store: &fakeAdminIdentityReadStore{},
		Audit: &fakeAdminAuditReader{},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	scopedAuth := auth.AuthContext{
		Mode:        auth.AuthModeScoped,
		TenantID:    "tenant_a",
		WorkspaceID: "workspace_a",
		AllScopes:   false,
	}
	for _, path := range adminReadPaths() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, scopedAuth))
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s as non-admin = %d, want 403: %s", path, rec.Code, rec.Body.String())
		}
	}
}

// TestAdminIdentityReadsRequireTenant verifies an all-scope caller with no
// tenant is rejected, so a blank tenant can never list across tenants.
func TestAdminIdentityReadsRequireTenant(t *testing.T) {
	t.Parallel()

	handler := &ReadHandler{
		Store: &fakeAdminIdentityReadStore{},
		Audit: &fakeAdminAuditReader{},
	}
	mux := http.NewServeMux()
	handler.Mount(mux)

	tenantlessAdmin := auth.AuthContext{Mode: auth.AuthModeShared, AllScopes: true}
	for _, path := range adminReadPaths() {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, tenantlessAdmin))
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s with no tenant = %d, want 403: %s", path, rec.Code, rec.Body.String())
		}
	}
}

// TestAdminIdentityReadsTenantIsolation proves an admin can only ever read their
// own tenant's data: the handler passes the auth.AuthContext tenant to the store, and
// rows belonging to another tenant are never returned even when present.
func TestAdminIdentityReadsTenantIsolation(t *testing.T) {
	t.Parallel()

	store := &fakeAdminIdentityReadStore{
		invitations: map[string][]InvitationListItem{
			"tenant_a": {{InviteID: "inv_a", RoleID: "developer", Status: "active", TenantID: "tenant_a", WorkspaceID: "workspace_a"}},
			"tenant_b": {{InviteID: "inv_b", RoleID: "admin", Status: "active", TenantID: "tenant_b", WorkspaceID: "workspace_b"}},
		},
	}
	handler := &ReadHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, "/api/v0/auth/local/invitations", allScopeAdminAuth("tenant_a", "workspace_a")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.gotTenantID != "tenant_a" || store.gotWorkspaceID != "workspace_a" {
		t.Fatalf("store scoped to %q/%q, want tenant_a/workspace_a", store.gotTenantID, store.gotWorkspaceID)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "inv_a") {
		t.Fatalf("response missing own-tenant invitation: %s", body)
	}
	if strings.Contains(body, "inv_b") || strings.Contains(body, "tenant_b") {
		t.Fatalf("response leaked another tenant's data: %s", body)
	}
}

// TestAdminIdentityReadsNeverLeakSecrets renders every read with rows that would
// carry a secret if the projection were wrong, then asserts no secret-shaped
// token appears in any response body. The fake item structs contain only safe
// fields by construction, so this guards the JSON projection.
func TestAdminIdentityReadsNeverLeakSecrets(t *testing.T) {
	t.Parallel()

	store := &fakeAdminIdentityReadStore{
		invitations: map[string][]InvitationListItem{
			"tenant_a": {{InviteID: "inv_a", RoleID: "developer", Status: "active", TenantID: "tenant_a", WorkspaceID: "workspace_a"}},
		},
		assignments: map[string][]RoleAssignmentListItem{
			"tenant_a": {{UserID: "user_1", RoleID: "developer", AssignmentSource: "invitation", Status: "active", TenantID: "tenant_a", WorkspaceID: "workspace_a"}},
		},
		roles: map[string][]RoleListItem{
			"tenant_a": {{RoleID: "developer", Status: "active", BuiltIn: true, Grants: []RoleGrantListItem{{GrantID: "g1", Action: "read", Feature: "code", DataClass: "metadata", ScopeClass: "tenant", Status: "active"}}}},
		},
		providers: map[string][]IdPProviderListItem{
			"tenant_a": {{ProviderConfigID: "prov_1", ProviderKind: "oidc", Status: "active"}},
		},
		groupMappings: map[string][]IdPGroupMappingListItem{
			"tenant_a": {{MappingRef: "ref_1", ProviderConfigID: "prov_1", RoleID: "developer", Status: "active", TenantID: "tenant_a", WorkspaceID: "workspace_a"}},
		},
		apiTokens: map[string][]APITokenListItem{
			"tenant_a": {{TokenID: "tok_1", TokenClass: "personal", UserID: "user_1", Status: "active", TenantID: "tenant_a", WorkspaceID: "workspace_a"}},
		},
	}
	handler := &ReadHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	forbidden := []string{
		"_hash", "invite_code", "credential_handle", "external_group_hash",
		"token_hash", "password", "secret", "issuer_hash",
	}
	for _, path := range []string{
		"/api/v0/auth/local/invitations",
		"/api/v0/auth/admin/role-assignments",
		"/api/v0/auth/admin/roles",
		"/api/v0/auth/admin/idp-providers",
		"/api/v0/auth/admin/idp-group-mappings",
		"/api/v0/auth/admin/api-tokens",
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, allScopeAdminAuth("tenant_a", "workspace_a")))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200: %s", path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, secret := range forbidden {
			if strings.Contains(body, secret) {
				t.Errorf("GET %s leaked secret-shaped token %q: %s", path, secret, body)
			}
		}
	}
}

// TestAdminRoleAssignmentsUserFilterThreaded verifies the user_id query
// parameter is passed through to the store.
func TestAdminRoleAssignmentsUserFilterThreaded(t *testing.T) {
	t.Parallel()

	store := &fakeAdminIdentityReadStore{}
	handler := &ReadHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, "/api/v0/auth/admin/role-assignments?user_id=user_42", allScopeAdminAuth("tenant_a", "workspace_a")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if store.gotUserID != "user_42" {
		t.Fatalf("store user filter = %q, want user_42", store.gotUserID)
	}
}

// TestAdminAuditEventsSetsOperatorAuthorizedAndFilters verifies the audit events
// handler sets OperatorAuthorized only after the admin gate passes and threads
// the bounded filter parameters.
func TestAdminAuditEventsSetsOperatorAuthorizedAndFilters(t *testing.T) {
	t.Parallel()

	reader := &fakeAdminAuditReader{
		events: []governanceaudit.Event{{
			Type:        governanceaudit.EventTypeTokenLifecycle,
			ActorClass:  governanceaudit.ActorClassOperator,
			ScopeClass:  governanceaudit.ScopeClassAdmin,
			Decision:    governanceaudit.DecisionAllowed,
			ReasonCode:  "api_token_issued",
			ActorIDHash: "sha256:should-not-render",
			ScopeIDHash: "sha256:should-not-render",
			OccurredAt:  time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC),
		}},
	}
	handler := &ReadHandler{Audit: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	target := "/api/v0/auth/admin/audit/events?event_type=token_lifecycle&decision=allowed&reason_code=api_token_issued&limit=10&occurred_after=2026-06-01T00:00:00Z"
	rec := httptest.NewRecorder()
	// Audit reads require the global shared-operator scope (governance_audit_events
	// has no tenant column; per-tenant audit is tracked in #3717).
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, target, auth.AuthContext{Mode: auth.AuthModeShared, AllScopes: true}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if !reader.gotQuery.OperatorAuthorized {
		t.Fatal("audit query OperatorAuthorized = false, want true after shared-operator gate")
	}
	if reader.gotQuery.EventType != "token_lifecycle" || reader.gotQuery.Decision != "allowed" ||
		reader.gotQuery.ReasonCode != "api_token_issued" || reader.gotQuery.Limit != 11 {
		t.Fatalf("audit filter not threaded: %#v", reader.gotQuery)
	}
	if reader.gotQuery.OccurredAfter.IsZero() {
		t.Fatal("occurred_after not parsed")
	}
	body := rec.Body.String()
	if strings.Contains(body, "should-not-render") || strings.Contains(body, "actor_id_hash") || strings.Contains(body, "scope_id_hash") {
		t.Fatalf("audit events leaked hashed identifiers: %s", body)
	}

	var decoded struct {
		Events []map[string]any `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if len(decoded.Events) != 1 || decoded.Events[0]["event_type"] != "token_lifecycle" {
		t.Fatalf("events = %#v, want one token_lifecycle event", decoded.Events)
	}
}

// TestAdminAuditEventsGating verifies audit endpoint access control (#3717).
//
// Allowed callers:
//   - Shared operator (auth.AuthModeShared): sees all events, no tenant filter.
//   - Tenant admin (AllScopes=true + TenantID set): sees own-tenant events only.
//
// Denied callers:
//   - Unauthenticated (no auth context).
//   - Scoped token without AllScopes.
//   - AllScopes caller with no TenantID and not auth.AuthModeShared.
func TestAdminAuditEventsGating(t *testing.T) {
	t.Parallel()

	reader := &fakeAdminAuditReader{}
	handler := &ReadHandler{Audit: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	auditPaths := []string{"/api/v0/auth/admin/audit/events", "/api/v0/auth/admin/audit/summary"}

	// Scoped (non-admin) caller without AllScopes: must be denied.
	scopedAuth := auth.AuthContext{Mode: auth.AuthModeScoped, TenantID: "tenant_a", AllScopes: false}
	for _, path := range auditPaths {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, scopedAuth))
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s as scoped non-admin = %d, want 403", path, rec.Code)
		}
	}

	// AllScopes with no TenantID and not auth.AuthModeShared: must be denied.
	tenantlessAdmin := auth.AuthContext{Mode: auth.AuthModeBrowserSession, TenantID: "", AllScopes: true}
	for _, path := range auditPaths {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, tenantlessAdmin))
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s as tenantless AllScopes = %d, want 403", path, rec.Code)
		}
	}

	// Tenant admin (AllScopes + TenantID): must be allowed (scoped to own tenant).
	tenantAdmin := auth.AuthContext{Mode: auth.AuthModeBrowserSession, TenantID: "tenant_a", WorkspaceID: "workspace_a", AllScopes: true}
	for _, path := range auditPaths {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, tenantAdmin))
		if rec.Code == http.StatusForbidden {
			t.Errorf("GET %s as tenant-admin (AllScopes+tenant) = 403, want 200: "+
				"tenant admin must reach their own tenant's audit data (#3717)", path)
		}
	}

	// Shared operator: must be allowed and must not have a tenant filter applied.
	sharedOp := auth.AuthContext{Mode: auth.AuthModeShared, AllScopes: true}
	for _, path := range auditPaths {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, path, sharedOp))
		// 200 or 503 (nil audit store case is separate test); must NOT be 403.
		if rec.Code == http.StatusForbidden {
			t.Errorf("GET %s as shared operator = 403, want non-403: shared operator must reach audit endpoints", path)
		}
	}
}

// TestAdminIdentityReadsNilStoreReturns503 verifies a nil store yields 503 not a
// panic.
func TestAdminIdentityReadsNilStoreReturns503(t *testing.T) {
	t.Parallel()

	handler := &ReadHandler{}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, "/api/v0/auth/local/invitations", allScopeAdminAuth("tenant_a", "workspace_a")))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status = %d, want 503", rec.Code)
	}
}

// adminReadPaths returns the tenant-admin identity read paths (all-scope +
// tenant gate). The audit paths use a separate combined gate (shared-operator
// OR tenant admin) and are tested separately in TestAdminAuditEventsGating.
func adminReadPaths() []string {
	return []string{
		"/api/v0/auth/local/invitations",
		"/api/v0/auth/admin/role-assignments",
		"/api/v0/auth/admin/roles",
		"/api/v0/auth/admin/idp-providers",
		"/api/v0/auth/admin/idp-group-mappings",
		"/api/v0/auth/admin/api-tokens",
	}
}

// TestAdminAuditEventsTruncatedReflectsEffectiveLimit verifies the audit
// "truncated" flag reflects the EFFECTIVE limit applied (the caller's limit or
// the default), not just the hard max — a page filled to the requested limit
// must report truncated so a client never treats it as complete.
func TestAdminAuditEventsTruncatedReflectsEffectiveLimit(t *testing.T) {
	t.Parallel()

	reader := &fakeAdminAuditReader{events: []governanceaudit.Event{
		{Type: governanceaudit.EventTypeTokenLifecycle, Decision: governanceaudit.DecisionAllowed, OccurredAt: time.Date(2026, 6, 24, 2, 0, 0, 0, time.UTC)},
		{Type: governanceaudit.EventTypeTokenLifecycle, Decision: governanceaudit.DecisionAllowed, OccurredAt: time.Date(2026, 6, 24, 1, 0, 0, 0, time.UTC)},
		{Type: governanceaudit.EventTypeTokenLifecycle, Decision: governanceaudit.DecisionAllowed, OccurredAt: time.Date(2026, 6, 24, 0, 0, 0, 0, time.UTC)},
	}}
	handler := &ReadHandler{Audit: reader}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, "/api/v0/auth/admin/audit/events?limit=2&offset=4", auth.AuthContext{Mode: auth.AuthModeShared, AllScopes: true}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if reader.gotQuery.Limit != 3 || reader.gotQuery.Offset != 4 {
		t.Fatalf("store query = %+v, want limit=3 offset=4", reader.gotQuery)
	}
	var decoded struct {
		Truncated  bool           `json:"truncated"`
		NextOffset *int           `json:"next_offset"`
		Pagination map[string]any `json:"pagination"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !decoded.Truncated || decoded.NextOffset == nil || *decoded.NextOffset != 6 || decoded.Pagination == nil {
		t.Fatalf("unexpected audit pagination: %+v", decoded)
	}
}

// TestAdminRolesTruncatedWhenGrantsCapped verifies the roles response reports
// truncated when the bounded grants read hit its cap, even if few roles are
// returned — otherwise an admin sees an incomplete grant set presented as
// complete.
func TestAdminRolesTruncatedWhenGrantsCapped(t *testing.T) {
	t.Parallel()

	store := &fakeAdminIdentityReadStore{
		roles: map[string][]RoleListItem{
			"tenant_a": {{RoleID: "developer", Status: "active", BuiltIn: true}},
		},
		grantsTruncated: true,
	}
	handler := &ReadHandler{Store: store}
	mux := http.NewServeMux()
	handler.Mount(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, adminRequest(t, http.MethodGet, "/api/v0/auth/admin/roles", allScopeAdminAuth("tenant_a", "workspace_a")))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var decoded struct {
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &decoded); err != nil {
		t.Fatalf("json.Unmarshal() error = %v", err)
	}
	if !decoded.Truncated {
		t.Fatal("truncated = false, want true: grants hit their cap so the grant set is incomplete")
	}
}
