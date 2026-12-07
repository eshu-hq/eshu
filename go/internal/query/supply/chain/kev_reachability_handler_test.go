// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package chain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
)

// Lane 2A sibling (#12259): chain handler wiring for the KEV and
// reachability rank filters on the list, count, and inventory routes, with
// the grouped dimensions failing closed.

type recordingFindingStore struct {
	calls      int
	lastFilter impact.FindingFilter
	rows       []impact.FindingRow
	err        error
}

func (s *recordingFindingStore) ListSupplyChainImpactFindings(
	_ context.Context,
	filter impact.FindingFilter,
) ([]impact.FindingRow, error) {
	s.calls++
	s.lastFilter = filter
	if s.err != nil {
		return nil, s.err
	}
	return s.rows, nil
}

func serveFindings(t *testing.T, handler *Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	handler.Mount(mux)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestListImpactFindingsForwardsKEVAndReachability(t *testing.T) {
	t.Parallel()

	store := &recordingFindingStore{rows: []impact.FindingRow{{}}}
	rec := serveFindings(t, &Handler{ImpactFindings: store},
		"/api/v0/supply-chain/impact/findings?limit=10&cve_id=CVE-2026-1&kev=true&reachability=reachable")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if store.calls != 1 {
		t.Fatalf("store calls = %d, want 1", store.calls)
	}
	if store.lastFilter.KEV != "true" {
		t.Fatalf("filter KEV = %q, want true", store.lastFilter.KEV)
	}
	if store.lastFilter.Reachability != "reachable" {
		t.Fatalf("filter reachability = %q, want reachable", store.lastFilter.Reachability)
	}
}

func TestListImpactFindingsRejectsInvalidKEVAndReachability(t *testing.T) {
	t.Parallel()

	for _, target := range []string{
		"/api/v0/supply-chain/impact/findings?limit=10&cve_id=CVE-2026-1&kev=yes",
		"/api/v0/supply-chain/impact/findings?limit=10&cve_id=CVE-2026-1&reachability=deployed",
	} {
		store := &recordingFindingStore{}
		rec := serveFindings(t, &Handler{ImpactFindings: store}, target)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body = %s", target, rec.Code, rec.Body.String())
		}
		if store.calls != 0 {
			t.Fatalf("%s: store read %d times on a rejected filter, want 0", target, store.calls)
		}
	}
}

func TestListImpactFindingsKEVAloneDoesNotSatisfyScope(t *testing.T) {
	t.Parallel()

	store := &recordingFindingStore{}
	rec := serveFindings(t, &Handler{ImpactFindings: store},
		"/api/v0/supply-chain/impact/findings?limit=10&kev=true&reachability=unknown")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if store.calls != 0 {
		t.Fatalf("store read %d times for an unscoped rank-only call, want 0", store.calls)
	}
}

func TestAggregateFilterBuilderParsesKEVAndReachability(t *testing.T) {
	t.Parallel()

	h := &Handler{}
	newRequest := func(rawQuery string) (*httptest.ResponseRecorder, *http.Request) {
		rec := httptest.NewRecorder()
		return rec, httptest.NewRequest(http.MethodGet, "/api/v0/supply-chain/impact/findings/count?"+rawQuery, nil)
	}
	access := querycontract.RepositoryAccessFilter{}

	rec, req := newRequest("cve_id=CVE-2026-1&kev=false&reachability=unknown")
	filter, ok := h.supplyChainImpactAggregateFilterFromRequest(rec, req, access)
	if !ok {
		t.Fatalf("valid kev/reachability rejected: %s", rec.Body.String())
	}
	if filter.KEV != "false" || filter.Reachability != "unknown" {
		t.Fatalf("filter = %#v/%#v, want false/unknown", filter.KEV, filter.Reachability)
	}
	scope := supplyChainImpactAggregateScope(filter)
	if scope["kev"] != "false" || scope["reachability"] != "unknown" {
		t.Fatalf("scope echo = %v, want kev and reachability echoed", scope)
	}

	for _, rawQuery := range []string{"kev=1", "reachability=not_called", "kev=TRUE"} {
		rec, req := newRequest(rawQuery)
		if _, ok := h.supplyChainImpactAggregateFilterFromRequest(rec, req, access); ok {
			t.Fatalf("%s: invalid filter accepted", rawQuery)
		}
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", rawQuery, rec.Code)
		}
	}
}

func TestGroupedInventoryRejectsKEVAndReachability(t *testing.T) {
	t.Parallel()

	for _, rawQuery := range []string{"group_by=service_id&kev=true", "group_by=workload_id&reachability=reachable", "group_by=environment&kev=false&reachability=unknown"} {
		store := &fakeGroupedInventoryStore{}
		rec, _ := serveGrouped(t, &Handler{ImpactGroupedInventory: store},
			"/api/v0/supply-chain/impact/inventory?"+rawQuery, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400; body = %s", rawQuery, rec.Code, rec.Body.String())
		}
		if store.calls != 0 {
			t.Fatalf("%s: store read %d times for a rejected filter, want 0 (22-arg contract cannot bind it)", rawQuery, store.calls)
		}
		if !strings.Contains(rec.Body.String(), "kev") {
			t.Fatalf("%s: rejection body does not name the filters: %s", rawQuery, rec.Body.String())
		}
	}
}

func TestGroupedInventoryWithoutFiltersStillReadsStore(t *testing.T) {
	t.Parallel()

	store := &fakeGroupedInventoryStore{}
	ctx := auth.ContextWithAuthContext(context.Background(), auth.AuthContext{Mode: auth.AuthModeShared})
	rec, _ := serveGrouped(t, &Handler{ImpactGroupedInventory: store},
		"/api/v0/supply-chain/impact/inventory?group_by=service_id", ctx)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if store.calls != 1 {
		t.Fatalf("store calls = %d, want 1", store.calls)
	}
	if store.lastFilter.KEV != "" || store.lastFilter.Reachability != "" {
		t.Fatalf("unset filters reached the store as %#v/%#v, want empty", store.lastFilter.KEV, store.lastFilter.Reachability)
	}
}
