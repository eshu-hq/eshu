// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mutation_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/core/admin/mutation"
	"github.com/eshu-hq/eshu/go/internal/query"
)

const retirementNilDetail = "repository retirement handler not configured"

func TestMountRepositoryRetirementsRejectsNilMux(t *testing.T) {
	t.Parallel()
	if err := mutation.MountRepositoryRetirements(nil, mutation.Deps{}); err == nil {
		t.Fatal("MountRepositoryRetirements(nil, ...) returned nil error")
	}
}

func TestMountRepositoryRetirementsGuardAndNilStore(t *testing.T) {
	t.Parallel()
	requireGuardAndNilStore(t, mutation.MountRepositoryRetirements, retirementsRoute,
		`{"repositories":["r"],"reason":"r","idempotency_key":"k"}`, retirementNilDetail)
}

// TestMountRepositoryRetirementsChecksPortsBeforeTheBody: core checks its
// ports before it decodes the body, so a malformed body over a nil DB still
// answers the configured 503, never a 400.
func TestMountRepositoryRetirementsChecksPortsBeforeTheBody(t *testing.T) {
	t.Parallel()
	mux := http.NewServeMux()
	if err := mutation.MountRepositoryRetirements(mux, mutation.Deps{}); err != nil {
		t.Fatalf("mount: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, retirementsRoute, strings.NewReader(`{"repositories":`))
	req = req.WithContext(query.ContextWithSharedAuthContext(req.Context()))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), retirementNilDetail) {
		t.Fatalf("status = %d (%s), want 503 %q", rec.Code, rec.Body.String(), retirementNilDetail)
	}
}

// TestRepositoryRetirementsManifestShape pins what the retirement role may
// never hold: no ledger row (the tombstone is its own idempotency record),
// no DELETE on the tombstone, no Trigger on a row the route's own statements
// need, and exactly one sequence row, the reset trigger's.
func TestRepositoryRetirementsManifestShape(t *testing.T) {
	t.Parallel()
	var sequences []mutation.Grant
	for _, g := range operationGrants(t, mutation.RepositoryRetirements) {
		switch {
		case g.Table == replayLedgerTable:
			t.Fatalf("retirement grants %s on %s; it claims no admin replay key", g.Privilege, replayLedgerTable)
		case g.Table == "repository_retirements" && g.Privilege == mutation.PrivilegeDelete:
			t.Fatal("retirement role holds DELETE on repository_retirements; it must never erase a tombstone")
		case g.Kind == mutation.ObjectSequence:
			sequences = append(sequences, g)
		}
		if g.RetiredBy != "" {
			t.Fatalf("retirement row %s %s names RetiredBy %q; no migration retires it", g.Privilege, g.Table, g.RetiredBy)
		}
	}
	want := mutation.Grant{
		Kind: mutation.ObjectSequence, Schema: "public", Table: epochSequence, Privilege: mutation.PrivilegeUsage,
		Trigger: "ingestion_scopes_container_image_identity_state_reset",
	}
	if len(sequences) != 1 || !sameGrant(sequences[0], want) {
		t.Fatalf("sequence rows = %+v, want exactly %+v", sequences, want)
	}
	for _, op := range mutation.Operations() {
		if op.ID == mutation.RepositoryRetirements || op.ID == mutation.ScopeRetirements {
			continue
		}
		if slices.ContainsFunc(op.Grants, func(g mutation.Grant) bool { return g.Kind == mutation.ObjectSequence }) {
			t.Fatalf("%s holds a sequence row; only retirement fences fire a nextval trigger", op.ID)
		}
	}
}
