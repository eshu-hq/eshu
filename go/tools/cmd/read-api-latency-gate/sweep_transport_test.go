// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestNewSweepHTTPClientIsolatesTransport pins the fix for the
// winners-keeper sweep flake: every sweep gets its own Transport cloned from
// http.DefaultTransport, never the shared pool itself. Parallel tests spin
// httptest servers whose ports recycle; a pooled idle connection to a closed
// server broke an unrelated in-flight sweep with
// "net/http: HTTP/1.x transport connection broken: http:
// CloseIdleConnections called".
func TestNewSweepHTTPClientIsolatesTransport(t *testing.T) {
	t.Parallel()
	first := newSweepHTTPClient(5 * time.Second)
	second := newSweepHTTPClient(5 * time.Second)
	if first.Timeout != 5*time.Second || second.Timeout != 5*time.Second {
		t.Fatalf("sweep clients keep the configured timeout, got %v and %v", first.Timeout, second.Timeout)
	}
	if first.Transport == nil || second.Transport == nil {
		t.Fatal("sweep clients need their own transport, got nil")
	}
	if first.Transport == http.DefaultTransport || second.Transport == http.DefaultTransport {
		t.Fatal("sweep clients must not share http.DefaultTransport's pool")
	}
	if first.Transport == second.Transport {
		t.Fatal("two sweeps must not share one transport pool")
	}
}

// TestParallelSweepsAgainstDistinctServers exercises the production sweep
// path the way the flake hit it: parallel sweeps against distinct httptest
// servers. Each sweep must succeed on its own server regardless of what the
// other sweep's server lifecycle does to the shared process state.
func TestParallelSweepsAgainstDistinctServers(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"first", "second"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))
			t.Cleanup(server.Close)
			results, err := SweepRoutes(SweepOptions{
				BaseURL: server.URL, APIKey: "k",
				Routes:     []string{"GET /api/v0/scope"},
				Iterations: 5, Timeout: 5 * time.Second,
			})
			if err != nil {
				t.Fatalf("SweepRoutes: %v", err)
			}
			if len(results) != 1 || !results[0].Exercised {
				t.Fatalf("sweep against its own server was not exercised: %+v", results)
			}
		})
	}
}
