// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/auth"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/query/supply/chain/impact"
	"github.com/eshu-hq/eshu/go/internal/scopedtoken"
)

// recordingImpactStores stands in for the Postgres impact stores behind the real
// supply-chain handler. It records the filter each read reached it with, so a test
// can tell a request the handler served from one it refused before any read.
type recordingImpactStores struct {
	mu       sync.Mutex
	lists    []impact.FindingFilter
	explains []packet.ExplanationFilter
}

func (s *recordingImpactStores) ListSupplyChainImpactFindings(_ context.Context, filter impact.FindingFilter) ([]impact.FindingRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lists = append(s.lists, filter)
	return nil, nil
}

func (s *recordingImpactStores) ExplainSupplyChainImpact(_ context.Context, filter packet.ExplanationFilter) (impact.ExplanationRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.explains = append(s.explains, filter)
	return impact.ExplanationRow{}, nil
}

func (s *recordingImpactStores) reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.lists) + len(s.explains)
}

// TestRouteCoverageRequestsReachTheImpactStore runs every declared coverage request through
// the real supply-chain handler (#11801). A request the handler refuses with 400 never reaches
// a store, so the live sweep reports it "not served (status 400)" and its route label is never
// observed: route:winners and route:winners_supplement asked for an unscoped findings page,
// which listImpactFindings rejects. A granted row runs as the caller the gate's own scoped-token
// registry resolves, so the route function sees the grant the live sweep's key carries.
func TestRouteCoverageRequestsReachTheImpactStore(t *testing.T) {
	t.Parallel()

	registryPath := filepath.Join(t.TempDir(), "scoped-tokens.json")
	const grantedKey = "route-coverage-handler-test-granted-key"
	if err := WriteGrantedTokenRegistry(registryPath, grantedKey); err != nil {
		t.Fatalf("WriteGrantedTokenRegistry: %v", err)
	}
	registry, err := scopedtoken.LoadRegistryFromFile(registryPath)
	if err != nil {
		t.Fatalf("LoadRegistryFromFile: %v", err)
	}
	grantedAuth, ok, err := registry.ResolveScopedToken(context.Background(), grantedKey)
	if err != nil || !ok {
		t.Fatalf("ResolveScopedToken = ok %v err %v, want the gate's granted key resolved", ok, err)
	}

	for _, row := range routeCoverageRows() {
		row := row
		t.Run(row.Name, func(t *testing.T) {
			t.Parallel()
			stores := &recordingImpactStores{}
			handler := &chain.Handler{ImpactFindings: stores, ImpactExplanations: stores}
			mux := http.NewServeMux()
			handler.Mount(mux)

			req := httptest.NewRequest(http.MethodGet, row.Path, nil)
			if row.Caller == callerGranted {
				req = req.WithContext(auth.ContextWithAuthContext(req.Context(), grantedAuth))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code == http.StatusBadRequest {
				t.Fatalf("%s %s answered 400 before any read: %s", row.Name, row.Path, rec.Body.String())
			}
			if stores.reads() == 0 {
				t.Fatalf("%s %s reached no impact store (status %d): its route label cannot be observed", row.Name, row.Path, rec.Code)
			}
			if row.Explain {
				return
			}
			filter := stores.lists[0]
			granted := len(filter.AllowedRepositoryIDs) > 0 || len(filter.AllowedScopeIDs) > 0
			got := impact.RouteForCall(true, granted, filter.ImageRef, filter.DetectionProfile)
			if len(row.Declared) != 1 || got != row.Declared[0] {
				t.Fatalf("%s reached the store with a filter that routes to %q, want %v", row.Name, got, row.Declared)
			}
			if row.Caller == callerGranted && !querycontract.RepositoryAccessFilterFromContext(req.Context()).Scoped() {
				t.Fatalf("%s ran without a scoped grant", row.Name)
			}
		})
	}
}
