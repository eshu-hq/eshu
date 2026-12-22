// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package catalog

import (
	"encoding/json"
	"os"
	"testing"
)

// implementedSurfacesFromInventory reads the committed inventory and returns the
// full set of implemented api_route/mcp_tool names, INCLUDING planner-excluded
// surfaces that Parse excludes. It lets the read-only gate reason about every
// surface, not just the ones that survive into the catalog.
func implementedSurfacesFromInventory(t *testing.T) map[string]struct{} {
	t.Helper()
	raw, err := os.ReadFile(realInventoryPath(t))
	if err != nil {
		t.Fatalf("read surface inventory: %v", err)
	}
	var env inventoryEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal inventory: %v", err)
	}
	out := make(map[string]struct{})
	for _, rec := range env.Surfaces {
		if rec.Readiness != "implemented" {
			continue
		}
		kind := SurfaceKind(rec.Category)
		if kind == KindAPIRoute || kind == KindMCPTool {
			out[rec.Name] = struct{}{}
		}
	}
	return out
}

// TestParseExcludesPlannerExcludedSurfaces proves the catalog contains retrieval
// paths only: admin writes and auth/session control surfaces present in the
// inventory never become callable catalog entries, while query reads do.
func TestParseExcludesPlannerExcludedSurfaces(t *testing.T) {
	t.Parallel()
	inv := `{"version":"v1","surfaces":[
			{"category":"api_route","name":"GET /api/v0/auth/browser-session","readiness":"implemented"},
			{"category":"api_route","name":"POST /api/v0/auth/setup/complete","readiness":"implemented"},
			{"category":"api_route","name":"POST /api/v0/admin/reindex","readiness":"implemented"},
			{"category":"api_route","name":"POST /api/v0/admin/work-items/query","readiness":"implemented"}
		]}`
	cat, err := Parse([]byte(inv))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if _, ok := cat.Lookup("POST /api/v0/admin/reindex"); ok {
		t.Fatal("admin write route POST /api/v0/admin/reindex must be excluded from the catalog")
	}
	if _, ok := cat.Lookup("GET /api/v0/auth/browser-session"); ok {
		t.Fatal("auth/session control route GET /api/v0/auth/browser-session must be excluded from the catalog")
	}
	if _, ok := cat.Lookup("POST /api/v0/auth/setup/complete"); ok {
		t.Fatal("setup seal route POST /api/v0/auth/setup/complete must be excluded from the catalog")
	}
	if _, ok := cat.Lookup("POST /api/v0/admin/work-items/query"); !ok {
		t.Fatal("query read route POST /api/v0/admin/work-items/query must be present in the catalog")
	}
}

// TestKnownAdminWriteRoutesArePlannerExcluded locks the curated registry: known
// admin recovery write routes must be planner-excluded so they can never leak
// into the Ask Eshu retrieval catalog.
func TestKnownAdminWriteRoutesArePlannerExcluded(t *testing.T) {
	t.Parallel()
	want := []string{
		"POST /api/v0/admin/backfill",
		"POST /api/v0/admin/dead-letter",
		"POST /api/v0/admin/nvd-baseline-trip/close",
		"POST /api/v0/admin/nvd-baseline/pause",
		"POST /api/v0/admin/nvd-baseline/resume",
		"POST /api/v0/admin/refinalize",
		"POST /api/v0/admin/reindex",
		"POST /api/v0/admin/replay",
		"POST /api/v0/admin/scope-retirements",
		"POST /api/v0/admin/skip",
		"POST /api/v0/supply-chain/impact/suppressions",
	}
	for _, name := range want {
		if !isPlannerExcludedSurface(name) {
			t.Errorf("expected %q to be planner-excluded", name)
		}
	}
}

// TestKnownAdminScopeRetirementRoutesArePlannerExcluded locks the standalone
// scope retirement carve-out: both the mark+fence mutation route and the admin
// tombstone status read route must stay out of the Ask Eshu retrieval catalog.
func TestKnownAdminScopeRetirementRoutesArePlannerExcluded(t *testing.T) {
	t.Parallel()
	want := []string{
		"GET /api/v0/admin/scope-retirements/{id}",
		"POST /api/v0/admin/scope-retirements",
	}
	for _, name := range want {
		if !isPlannerExcludedSurface(name) {
			t.Errorf("expected %q to be planner-excluded", name)
		}
	}
}

// TestKnownBrowserSessionRoutesArePlannerExcluded locks the session-control
// carve-out: browser-session routes exist for dashboard authentication but are
// not Ask Eshu retrieval surfaces.
func TestKnownBrowserSessionRoutesArePlannerExcluded(t *testing.T) {
	t.Parallel()
	want := []string{
		"DELETE /api/v0/auth/browser-session",
		"GET /api/v0/auth/browser-session",
		"PATCH /api/v0/auth/browser-session/context",
		"POST /api/v0/auth/browser-session",
	}
	for _, name := range want {
		if !isPlannerExcludedSurface(name) {
			t.Errorf("expected %q to be planner-excluded", name)
		}
	}
}

// TestKnownAuthFlowRoutesArePlannerExcluded locks the auth carve-out: SSO login
// flows (OIDC/SAML), local-auth credential flows, and local-user administration
// routes serve authentication and session control, not repository, graph,
// runtime, or cloud retrieval, so they must never enter the Ask Eshu catalog.
func TestKnownAuthFlowRoutesArePlannerExcluded(t *testing.T) {
	t.Parallel()
	want := []string{
		"GET /api/v0/auth/oidc/callback",
		"GET /api/v0/auth/oidc/login",
		"GET /api/v0/auth/saml/providers/{provider_id}/login",
		"GET /api/v0/auth/saml/providers/{provider_id}/metadata",
		"POST /api/v0/auth/local/bootstrap",
		"POST /api/v0/auth/local/break-glass",
		"POST /api/v0/auth/local/break-glass/session",
		"POST /api/v0/auth/local/invitations",
		"POST /api/v0/auth/local/invitations/accept",
		"POST /api/v0/auth/local/login",
		"POST /api/v0/auth/local/mfa/totp/begin",
		"POST /api/v0/auth/local/mfa/totp/confirm",
		"POST /api/v0/auth/local/password/rotate",
		"POST /api/v0/auth/local/users/{user_id}/disable",
		"POST /api/v0/auth/local/users/{user_id}/mfa-reset",
		"POST /api/v0/auth/local/users/{user_id}/password",
		"POST /api/v0/auth/saml/providers/{provider_id}/acs",
	}
	for _, name := range want {
		if !isPlannerExcludedSurface(name) {
			t.Errorf("expected %q to be planner-excluded", name)
		}
	}
}

// TestPlannerExcludedSurfacesAreImplementedAndExcluded is the registry-drift
// gate: every curated excluded name must (a) be a real implemented surface in
// the inventory (no stale entries) and (b) be absent from the parsed catalog.
func TestPlannerExcludedSurfacesAreImplementedAndExcluded(t *testing.T) {
	t.Parallel()
	implemented := implementedSurfacesFromInventory(t)
	inventoryJSON, err := os.ReadFile(realInventoryPath(t))
	if err != nil {
		t.Fatalf("read surface inventory: %v", err)
	}
	cat, err := Parse(inventoryJSON)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	for name := range plannerExcludedSurfaces() {
		if _, ok := implemented[name]; !ok {
			t.Errorf("planner-excluded surface %q is not an implemented inventory surface (stale entry)", name)
		}
		if _, ok := cat.Lookup(name); ok {
			t.Errorf("planner-excluded surface %q leaked into the retrieval catalog", name)
		}
	}
}

// TestEveryImplementedSurfaceIsReadOrPlannerExcluded is the anti-vanish gate:
// every implemented api_route/mcp_tool must be accounted for as EITHER a read
// catalog entry OR a curated planner exclusion. A surface that is neither means
// a new surface was silently dropped and must be classified.
func TestEveryImplementedSurfaceIsReadOrPlannerExcluded(t *testing.T) {
	t.Parallel()
	implemented := implementedSurfacesFromInventory(t)
	inventoryJSON, err := os.ReadFile(realInventoryPath(t))
	if err != nil {
		t.Fatalf("read surface inventory: %v", err)
	}
	cat, err := Parse(inventoryJSON)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	inCatalog := make(map[string]struct{}, len(cat.Entries()))
	for _, e := range cat.Entries() {
		inCatalog[e.Name] = struct{}{}
	}
	var unclassified []string
	for name := range implemented {
		_, isRead := inCatalog[name]
		if !isRead && !isPlannerExcludedSurface(name) {
			unclassified = append(unclassified, name)
		}
	}
	if len(unclassified) > 0 {
		t.Errorf("%d implemented surface(s) are neither a read catalog entry nor a curated planner exclusion; classify them:", len(unclassified))
		for _, name := range unclassified {
			t.Errorf("  %s", name)
		}
	}
}
