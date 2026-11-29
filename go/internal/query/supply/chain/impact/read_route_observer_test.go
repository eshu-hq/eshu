// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract/packet"
)

// TestReadRouteObserverNilAndEmptySafety pins the nil-tolerant contract of
// ReadRouteObserver: nil receivers, contexts without an observer, and empty
// routes are no-ops and never panic or overwrite a recorded route.
func TestReadRouteObserverNilAndEmptySafety(t *testing.T) {
	t.Parallel()

	var nilObs *ReadRouteObserver
	nilObs.record(RouteWinners)
	if got := nilObs.Route(); got != "" {
		t.Fatalf("nil observer Route() = %q, want empty", got)
	}
	if got := readRouteObserverFrom(nil); got != nil { //nolint:staticcheck // intentional nil context check
		t.Fatalf("readRouteObserverFrom(nil) = %v, want nil", got)
	}
	if got := readRouteObserverFrom(context.Background()); got != nil {
		t.Fatalf("readRouteObserverFrom(background) = %v, want nil", got)
	}

	ctx, obs := WithReadRouteObserver(context.Background())
	if got := readRouteObserverFrom(ctx); got != obs {
		t.Fatalf("readRouteObserverFrom(ctx) = %p, want %p", got, obs)
	}
	if got := obs.Route(); got != "" {
		t.Fatalf("fresh observer Route() = %q, want empty", got)
	}
	obs.record(RouteWinners)
	obs.record("")
	if got := obs.Route(); got != RouteWinners {
		t.Fatalf("Route() after empty record = %q, want %q", got, RouteWinners)
	}
}

// TestCountRouteRecordsObserverWithoutInstruments pins that countRoute records
// the chosen ReadRoute on the request observer even when telemetry instruments
// are nil, and overwrites with the final route on a two-statement explain.
func TestCountRouteRecordsObserverWithoutInstruments(t *testing.T) {
	t.Parallel()

	ctx, obs := WithReadRouteObserver(context.Background())
	store := NewPostgresFindingStoreWithReadStore(routeQueryer(), true)
	if _, err := store.ListSupplyChainImpactFindings(ctx, FindingFilter{
		Limit: 10, Status: "affected_exact", DetectionProfile: ProfilePrecise,
	}); err != nil {
		t.Fatalf("list = %v", err)
	}
	if got := obs.Route(); got != RouteWinnersSupplement {
		t.Fatalf("list observer Route() = %q, want %q", got, RouteWinnersSupplement)
	}

	ctx, obs = WithReadRouteObserver(context.Background())
	explainStore := NewPostgresFindingStoreWithReadStore(&explainRouteQueryer{ready: true}, true)
	if _, err := explainStore.ExplainSupplyChainImpact(ctx, packet.ExplanationFilter{
		FindingID: "finding:a",
	}); !errors.Is(err, ErrExplanationNotFound) {
		t.Fatalf("explain = %v, want ErrExplanationNotFound", err)
	}
	if got := obs.Route(); got != RouteSupportsSelector {
		t.Fatalf("explain fallback observer Route() = %q, want %q", got, RouteSupportsSelector)
	}

	ctx, obs = WithReadRouteObserver(context.Background())
	grouped := NewPostgresGroupedInventoryStoreWithReadStore(routeQueryer(), true, nil)
	grouped.Now = func() time.Time { return time.Now().UTC() }
	if _, err := grouped.SupplyChainImpactGroupedInventory(ctx, AggregateFilter{
		AllowedScopeIDs: []string{"scope:a"},
	}, GroupedInventoryByService, 10, 0); err != nil {
		t.Fatalf("grouped = %v", err)
	}
	if got := obs.Route(); got != RouteSupportsGrant {
		t.Fatalf("grouped observer Route() = %q, want %q", got, RouteSupportsGrant)
	}
}

// TestReadRouteObserverConcurrentAccess verifies ReadRouteObserver is race-free
// under concurrent record and Route calls.
func TestReadRouteObserverConcurrentAccess(t *testing.T) {
	t.Parallel()

	_, obs := WithReadRouteObserver(context.Background())
	routes := AllReadRoutes()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for j := range 50 {
				obs.record(routes[(worker+j)%len(routes)])
				_ = obs.Route()
			}
		}(i)
	}
	wg.Wait()
	if got := obs.Route(); got == "" {
		t.Fatal("observer Route() empty after concurrent writes")
	}
}
