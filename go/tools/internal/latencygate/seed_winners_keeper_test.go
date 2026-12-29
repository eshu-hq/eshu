// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package latencygate

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	supplychaincore "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/core"
)

// winnersStandIn models the two halves of the winners freshness contract on one clock: the
// maintainer's keyed tick stamps the watermark at the current time, and an aggregate read
// refuses with 503 when the watermark is older than WinnersFreshnessWindow, the
// predicate resolveAggregateFreshness applies. Each served request advances the clock, so a
// sweep long enough to outlast the window ages the watermark the way the live legacy leg does.
type winnersStandIn struct {
	mu         sync.Mutex
	clock      time.Time
	watermark  time.Time
	perRequest time.Duration
	tickErr    error
	tick       supplychaincore.SupplyChainImpactWinnersResweep
	ticks      int
}

func (s *winnersStandIn) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *winnersStandIn) ResweepWinnersKeyed(context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ticks++
	if s.tickErr != nil {
		return supplychaincore.SupplyChainImpactWinnersResweep{}, s.tickErr
	}
	// Production stamps whenever the claim is won: an idle or drained tick stamps its tick
	// clock, and a bounded tick stamps the horizon over the rows left queued, so a bounded
	// result carries a NON-zero watermark (ResweepWinnersKeyed, admitted == 0 branch). Only a
	// skipped tick (claim lost, or stood down) stamps nothing and returns the zero watermark.
	result := s.tick
	if !result.Skipped {
		s.watermark = s.clock
		result.Watermark = s.clock
	}
	return result, nil
}

func (s *winnersStandIn) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = s.clock.Add(s.perRequest)
	if s.clock.Sub(s.watermark) > WinnersFreshnessWindow {
		http.Error(w, "supply-chain impact aggregates are unavailable: the winners read model is not fresh", http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// sweepWinnersStandIn models the command sweep's hook contract locally: the
// BeforeRoute hook runs once before each route, then the route issues its
// warmup plus measured requests (2 + 20, mirroring the command's sweep).
// The real SweepRoutes hook wiring is proven in the command package; here
// the stand-in clock is what ages the watermark. It returns the routes
// whose requests were refused.
func sweepWinnersStandIn(t *testing.T, standIn *winnersStandIn, routes int, beforeRoute func(context.Context) error) []string {
	t.Helper()
	server := httptest.NewServer(standIn)
	t.Cleanup(server.Close)
	var failed []string
	for i := 0; i < routes; i++ {
		route := "GET /api/v0/supply-chain/impact/route-" + string(rune('a'+i))
		if beforeRoute != nil {
			if err := beforeRoute(context.Background()); err != nil {
				t.Fatalf("BeforeRoute: %v", err)
			}
		}
		routeFailed := false
		for req := 0; req < 22; req++ {
			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, server.URL+"/api/v0/supply-chain/impact", nil) // #13507: test stand-in URL
			if err != nil {
				t.Fatalf("stand-in request build: %v", err)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("stand-in request: %v", err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				routeFailed = true
			}
		}
		if routeFailed {
			failed = append(failed, route)
		}
	}
	return failed
}

// TestWinnersWatermarkKeeperHoldsTheSweepInsideTheFreshnessWindow is the seeded RED/GREEN pair
// for #11801. Eight routes at 22 requests and 1 s each run 176 s, about one and a half freshness windows,
// like the live legacy-then-winners run that aged the seed's stamp past 2 minutes.
//
// RED (no keeper, the gate before the fix): the stamp the seed wrote ages out and the sweep
// hard-fails with the 503 the live winners leg reported. A keeper slower than the window fails
// the same way, so the cadence is part of the contract. GREEN: the production cadence keeps
// every route inside the window.
func TestWinnersWatermarkKeeperHoldsTheSweepInsideTheFreshnessWindow(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 29, 6, 39, 0, 0, time.UTC)
	newStandIn := func() *winnersStandIn {
		return &winnersStandIn{clock: start, watermark: start, perRequest: time.Second}
	}

	t.Run("RED: no keeper lets the seed stamp age out", func(t *testing.T) {
		t.Parallel()
		if failed := sweepWinnersStandIn(t, newStandIn(), 8, nil); len(failed) == 0 {
			t.Fatal("a sweep with no keeper stayed fresh: the stand-in no longer models the aging watermark")
		}
	})
	t.Run("RED: a keeper slower than the window", func(t *testing.T) {
		t.Parallel()
		standIn := newStandIn()
		keeper := newWinnersWatermarkKeeper(standIn, nil)
		keeper.now, keeper.interval = standIn.now, WinnersFreshnessWindow+time.Minute
		if failed := sweepWinnersStandIn(t, standIn, 8, keeper.BeforeRoute); len(failed) == 0 {
			t.Fatal("a keeper slower than the freshness window kept the sweep fresh")
		}
	})
	t.Run("GREEN: the production cadence", func(t *testing.T) {
		t.Parallel()
		standIn := newStandIn()
		keeper := newWinnersWatermarkKeeper(standIn, nil)
		keeper.now = standIn.now
		if failed := sweepWinnersStandIn(t, standIn, 8, keeper.BeforeRoute); len(failed) != 0 {
			t.Fatalf("routes %v aged past the freshness window with the keeper on", failed)
		}
		// Each route runs 22 s: a tick before route 1, then before every second route (at
		// least 30 s apart), never one tick per route.
		if standIn.ticks < 2 || standIn.ticks >= 8 {
			t.Fatalf("keeper ran %d ticks over 8 routes, want the 30 s cadence (2..7)", standIn.ticks)
		}
	})
}

// TestWinnersKeeperIntervalLeavesHeadroomInTheWindow pins the cadence below half the freshness
// window, so the watermark stays fresh across a route that runs as long as the interval itself.
func TestWinnersKeeperIntervalLeavesHeadroomInTheWindow(t *testing.T) {
	t.Parallel()
	if 2*WinnersKeeperInterval > WinnersFreshnessWindow {
		t.Fatalf("WinnersKeeperInterval %s leaves under one interval of headroom in the %s window", WinnersKeeperInterval, WinnersFreshnessWindow)
	}
}

// fixedTicker is a keyed tick that returns one scripted result, untouched.
type fixedTicker supplychaincore.SupplyChainImpactWinnersResweep

func (f fixedTicker) ResweepWinnersKeyed(context.Context) (supplychaincore.SupplyChainImpactWinnersResweep, error) {
	return supplychaincore.SupplyChainImpactWinnersResweep(f), nil
}

// TestWinnersWatermarkKeeperRefusesATickThatDidNotStamp fails the sweep instead of measuring a
// 503. Every case is pinned by its own error text, and the skipped and bounded results carry a
// NON-zero watermark, so the zero-watermark case cannot answer for either: a production
// bounded tick stamps the horizon over the rows it left queued (the stand-in does the same),
// and the skipped result is scripted with a watermark so only the Skipped guard can fire.
func TestWinnersWatermarkKeeperRefusesATickThatDidNotStamp(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 29, 6, 39, 0, 0, time.UTC)
	for _, tc := range []struct {
		name   string
		ticker WinnersKeyedTicker
		want   string
	}{
		{"error", &winnersStandIn{clock: start, tickErr: errors.New("boom")}, "keyed tick: boom"},
		{"skipped", fixedTicker{Skipped: true, StoodDown: true, Watermark: start}, "the keyed tick skipped (stood_down=true)"},
		{"bounded", &winnersStandIn{clock: start, tick: supplychaincore.SupplyChainImpactWinnersResweep{Bounded: true, Remaining: 3}}, "bounded and left 3 rows queued"},
		{"no watermark", fixedTicker{}, "committed no watermark"},
	} {
		keeper := newWinnersWatermarkKeeper(tc.ticker, nil)
		err := keeper.BeforeRoute(context.Background())
		if err == nil || !strings.Contains(err.Error(), "winners watermark keeper") || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s tick: BeforeRoute = %v, want a keeper error containing %q", tc.name, err, tc.want)
		}
		if keeper.ticks != 0 {
			t.Fatalf("%s tick counted as a stamp", tc.name)
		}
	}
}
