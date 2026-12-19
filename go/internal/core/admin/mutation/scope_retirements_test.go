// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const (
	scopeRetirementsRoute    = "/api/v0/admin/scope-retirements"
	scopeRetirementNilDetail = "scope retirement handler not configured"
)

func TestMountScopeRetirementsRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountScopeRetirements(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountScopeRetirements(nil, ...) returned nil error")
	}
}

func TestMountScopeRetirementsGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountScopeRetirements, scopeRetirementsRoute,
		`{"scope_ids":["oci-registry://ghcr.io/org/app"]}`, scopeRetirementNilDetail)
}

func TestMountScopeRetirementsChecksPortBeforeBody(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := mutation.MountScopeRetirements(mux, mutation.Deps{}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, scopeRetirementsRoute, strings.NewReader(`{"scope_ids":`))
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), scopeRetirementNilDetail) {
		t.Fatalf("status = %d (%s), want 503 %q", rec.Code, rec.Body.String(), scopeRetirementNilDetail)
	}
}

func TestScopeRetirementsManifestHoldsNoDeletesOrPayload(t *testing.T) {
	t.Parallel()
	for _, g := range operationGrants(t, mutation.ScopeRetirements) {
		if g.Privilege == mutation.PrivilegeDelete {
			t.Fatalf("scope_retirements must hold no DELETE grants (purge lives in reducer): %+v", g)
		}
		if g.Table == replayLedgerTable {
			t.Fatalf("scope_retirements grants %s on %s; tombstone is its own idempotency record", g.Privilege, replayLedgerTable)
		}
	}
}
