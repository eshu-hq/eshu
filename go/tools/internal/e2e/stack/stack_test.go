// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package stack

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRunner struct {
	mu      sync.Mutex
	calls   [][]string
	failNth int
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := append([]string{name}, args...)
	f.calls = append(f.calls, call)
	if f.failNth > 0 && len(f.calls) == f.failNth {
		return "boom", errors.New("simulated docker failure")
	}
	return "ok", nil
}

func TestReserveFreePort(t *testing.T) {
	p1, err := ReserveFreePort()
	if err != nil {
		t.Fatalf("ReserveFreePort failed: %v", err)
	}
	if p1 <= 0 || p1 > 65535 {
		t.Fatalf("unexpected port %d", p1)
	}
}

func TestStartAndCloseDockerLifecycle(t *testing.T) {
	runner := &fakeRunner{}
	st, err := Start(context.Background(), Config{
		Runner:         runner,
		WaitPostgresFn: func(context.Context, string, time.Duration) error { return nil },
		WaitNeo4jFn:    func(context.Context, string, string, string, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if len(st.Containers) != 2 {
		t.Fatalf("got %d containers, want 2", len(st.Containers))
	}
	for _, name := range st.Containers {
		if !strings.HasPrefix(name, "eshu-e2e-") {
			t.Errorf("container %q missing eshu-e2e- prefix", name)
		}
	}
	if err := st.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	// Idempotent second close should not invoke docker again.
	if err := st.Close(context.Background()); err != nil {
		t.Fatalf("second Close failed: %v", err)
	}
	if len(runner.calls) != 4 {
		t.Fatalf("got %d docker calls, want 4 (2 runs + 2 rm -f)", len(runner.calls))
	}
}

func TestStartCleansUpPostgresWhenNeo4jFails(t *testing.T) {
	runner := &fakeRunner{failNth: 2}
	_, err := Start(context.Background(), Config{
		Runner:         runner,
		WaitPostgresFn: func(context.Context, string, time.Duration) error { return nil },
		WaitNeo4jFn:    func(context.Context, string, string, string, time.Duration) error { return nil },
	})
	if err == nil {
		t.Fatal("expected error when neo4j container fails to start")
	}
	if len(runner.calls) != 3 {
		t.Fatalf("expected 3 docker calls (pg run, neo4j fail, pg rm -f), got %d", len(runner.calls))
	}
	if runner.calls[2][1] != "rm" || runner.calls[2][2] != "-f" {
		t.Fatalf("expected third call to be docker rm -f, got %v", runner.calls[2])
	}
}

func TestCloseRespectsKeepFlag(t *testing.T) {
	runner := &fakeRunner{}
	st, err := Start(context.Background(), Config{
		Keep:           true,
		Runner:         runner,
		WaitPostgresFn: func(context.Context, string, time.Duration) error { return nil },
		WaitNeo4jFn:    func(context.Context, string, string, string, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	if err := st.Close(context.Background()); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("keep=true should not remove containers; got %d calls", len(runner.calls))
	}
}

func TestNoDockerValidationFailsClosed(t *testing.T) {
	if _, err := Start(context.Background(), Config{NoDocker: true}); err == nil {
		t.Fatal("expected error when PostgresDSN is missing in NoDocker mode")
	}
	if _, err := Start(context.Background(), Config{NoDocker: true, PostgresDSN: "postgres://local/db"}); err == nil {
		t.Fatal("expected error when Neo4jURI is missing in NoDocker mode")
	}
	st, err := Start(context.Background(), Config{
		NoDocker:       true,
		PostgresDSN:    "postgres://local/db",
		Neo4jURI:       "bolt://127.0.0.1:7687",
		WaitPostgresFn: func(context.Context, string, time.Duration) error { return nil },
		WaitNeo4jFn:    func(context.Context, string, string, string, time.Duration) error { return nil },
	})
	if err != nil {
		t.Fatalf("NoDocker start failed: %v", err)
	}
	if len(st.Containers) != 0 {
		t.Fatalf("NoDocker should track 0 containers, got %d", len(st.Containers))
	}
}

func TestWaitHTTPRetriesThenSucceeds(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	if err := WaitHTTP(context.Background(), srv.URL, 5*time.Second); err != nil {
		t.Fatalf("WaitHTTP failed: %v", err)
	}
	if attempts.Load() < 2 {
		t.Fatalf("expected at least 2 attempts, got %d", attempts.Load())
	}
}

func TestWaitHTTPFailsOnTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	if err := WaitHTTP(context.Background(), srv.URL, 200*time.Millisecond); err == nil {
		t.Fatal("expected timeout error from WaitHTTP")
	}
}
