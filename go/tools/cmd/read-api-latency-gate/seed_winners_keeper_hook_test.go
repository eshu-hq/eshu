// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// hookEvents records the BeforeRoute hook and the API requests on one ordered log.
type hookEvents struct {
	mu     sync.Mutex
	events []string
}

func (h *hookEvents) add(event string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, event)
}

func (h *hookEvents) snapshot() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.events...)
}

// recordAPI wraps a handler so every /api/ request lands in the event log as "req".
func (h *hookEvents) recordAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.add("req")
		}
		next.ServeHTTP(w, r)
	})
}

// TestSweepRouteCoverageRunsTheHookBeforeEachRoute proves SweepRouteCoverage calls
// RouteCoverageOptions.BeforeRoute once before every covered request, ahead of that request's
// own traffic, and aborts the sweep on a hook error. With the call removed the log holds no
// "hook"; with the call moved after the requests the log no longer starts with one.
func TestSweepRouteCoverageRunsTheHookBeforeEachRoute(t *testing.T) {
	t.Parallel()
	rows := routeCoverageRows()

	t.Run("hook runs before each route", func(t *testing.T) {
		t.Parallel()
		log := &hookEvents{}
		core := &fakeCore{counts: map[string]float64{}, labelFor: labelsForRow(rows)}
		server := httptest.NewServer(log.recordAPI(core.handler()))
		defer server.Close()
		opts := coverageOptions(server, "granted-key")
		opts.BeforeRoute = func(context.Context) error { log.add("hook"); return nil }
		if _, problems, err := SweepRouteCoverage(opts); err != nil || len(problems) != 0 {
			t.Fatalf("SweepRouteCoverage = problems %v err %v", problems, err)
		}
		events := log.snapshot()
		hooks, requestsSinceHook := 0, 0
		for i, event := range events {
			switch event {
			case "hook":
				if hooks > 0 && requestsSinceHook == 0 {
					t.Fatalf("two hooks with no request between them at event %d: %v", i, events)
				}
				hooks++
				requestsSinceHook = 0
			case "req":
				if hooks == 0 {
					t.Fatalf("a request ran before the first hook: %v", events)
				}
				requestsSinceHook++
			}
		}
		if hooks != len(rows) {
			t.Fatalf("hook ran %d times, want once per covered request (%d): %v", hooks, len(rows), events)
		}
	})

	t.Run("a hook error aborts the sweep before the route's traffic", func(t *testing.T) {
		t.Parallel()
		log := &hookEvents{}
		core := &fakeCore{counts: map[string]float64{}, labelFor: labelsForRow(rows)}
		server := httptest.NewServer(log.recordAPI(core.handler()))
		defer server.Close()
		opts := coverageOptions(server, "granted-key")
		opts.BeforeRoute = func(context.Context) error { return errors.New("keeper refused") }
		_, _, err := SweepRouteCoverage(opts)
		if err == nil || !strings.Contains(err.Error(), "keeper refused") || !strings.Contains(err.Error(), rows[0].Name) {
			t.Fatalf("SweepRouteCoverage = %v, want the hook error naming route %q", err, rows[0].Name)
		}
		if events := log.snapshot(); len(events) != 0 {
			t.Fatalf("requests ran after a refused hook: %v", events)
		}
	})
}

// TestSweepWithCoverageRunsTheKeeperInTheCoverageSweep proves sweepWithCoverage passes the
// winners keeper into the coverage sweep as well as the generic one. The generic sweep has no
// routes here, so the only caller of the keeper is the coverage sweep: dropping the
// BeforeRoute pass-through leaves the keeper unticked. Not parallel: it swaps
// winnersKeeperOpener.
func TestSweepWithCoverageRunsTheKeeperInTheCoverageSweep(t *testing.T) {
	start := time.Date(2026, 11, 29, 6, 39, 0, 0, time.UTC)
	standIn := &winnersStandIn{clock: start, watermark: start}
	saved := winnersKeeperOpener
	defer func() { winnersKeeperOpener = saved }()
	winnersKeeperOpener = func(context.Context, string, io.Writer) (*winnersWatermarkKeeper, func(), error) {
		keeper := newWinnersWatermarkKeeper(standIn, nil)
		keeper.now = standIn.now
		return keeper, func() {}, nil
	}
	core := &fakeCore{counts: map[string]float64{}, labelFor: labelsForRow(routeCoverageRows())}
	server := httptest.NewServer(core.handler())
	defer server.Close()

	_, problems, err := sweepWithCoverage(context.Background(), runOptions{
		apiBaseURL: server.URL, apiKey: "admin", iterations: 1, requestTimeout: 5 * time.Second, winnersRead: true,
		coverage: coverageSettings{metricsURL: server.URL + "/metrics", grantedAPIKey: "granted-key"},
	}, nil, nil, nil)
	if err != nil || len(problems) != 0 {
		t.Fatalf("sweepWithCoverage = problems %v err %v", problems, err)
	}
	if standIn.ticks == 0 {
		t.Fatal("the winners keeper never ticked: the coverage sweep does not run the BeforeRoute hook")
	}
}

// TestSweepRoutesRunsTheHookBeforeTheWarmupAndTheMeterReset pins the hook's place against the
// work meter: it runs before a route's warmup and so before the meter's Reset, so the keeper's
// own statements are never charged to the route. A hook moved after the warmup or the reset
// changes the event order and fails here.
func TestSweepRoutesRunsTheHookBeforeTheWarmupAndTheMeterReset(t *testing.T) {
	var events []string
	var mu sync.Mutex
	srv := meteredServer(&events, &mu, http.StatusOK)
	defer srv.Close()
	meter := &fakeMeter{events: &events, counters: WorkCounters{Calls: 5}}

	_, err := SweepRoutes(SweepOptions{
		BaseURL: srv.URL, APIKey: "k", Routes: []string{"GET /r"},
		Iterations: 3, Timeout: 5 * time.Second, Meter: meter,
		BeforeRoute: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, "hook")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("SweepRoutes: %v", err)
	}
	want := "hook," + strings.Repeat("req,", warmupRequests) + "reset," + strings.Repeat("req,", 3) + "read"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("event order = %s, want %s", got, want)
	}
}

// TestSweepRoutesRunsTheHookBeforeTheSnapshotBegin is the same pin for a snapshot meter, whose
// BeginSnapshot replaces Reset on the targeted route.
func TestSweepRoutesRunsTheHookBeforeTheSnapshotBegin(t *testing.T) {
	var events []string
	var mu sync.Mutex
	srv := meteredServer(&events, &mu, http.StatusOK)
	defer srv.Close()
	token := time.Date(2026, time.October, 26, 19, 0, 0, 0, time.UTC)
	meter := &fakeSnapshotMeter{
		fakeMeter: fakeMeter{events: &events, counters: WorkCounters{Calls: 2}},
		token:     token,
		snapshot:  WorkSnapshot{Scope: "database_interval", Counters: WorkCounters{Calls: 2}},
	}
	_, err := SweepRoutes(SweepOptions{
		BaseURL: srv.URL, MCPBaseURL: srv.URL, APIKey: "k",
		Routes:     []string{"MCP search_entity_content"},
		Operations: map[string]Operation{"MCP search_entity_content": {Method: http.MethodPost, Path: "/mcp/message", MCP: true}},
		Iterations: 2, Timeout: 5 * time.Second, Meter: meter,
		BeforeRoute: func(context.Context) error {
			mu.Lock()
			defer mu.Unlock()
			events = append(events, "hook")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("SweepRoutes: %v", err)
	}
	want := "hook," + strings.Repeat("req,", warmupRequests) + "begin," + strings.Repeat("req,", 2) + "end"
	if got := strings.Join(events, ","); got != want {
		t.Fatalf("event order = %s, want %s", got, want)
	}
}
