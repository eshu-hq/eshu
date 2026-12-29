// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// TestARunWhoseSeedFailsSendsNoRequests pins that a seed problem stops the run
// before any route is swept: run() returns the seed error before it waits on the
// read model, opens the meter, or issues a single request to eshu-api.
func TestARunWhoseSeedFailsSendsNoRequests(t *testing.T) {
	var requests int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&requests, 1)
	}))
	defer srv.Close()

	err := run(runOptions{
		postgresDSN:    "postgresql://nobody:x@127.0.0.1:1/none?connect_timeout=1",
		apiBaseURL:     srv.URL,
		apiKey:         "k",
		totalScopes:    4,
		nodesPerLabel:  1,
		iacFactCount:   3,
		iterations:     2,
		requestTimeout: time.Second,
		backgroundIdle: time.Millisecond,
	})

	if err == nil {
		t.Fatal("run succeeded against an unreachable database")
	}
	if got := atomic.LoadInt32(&requests); got != 0 {
		t.Fatalf("eshu-api received %d requests although the seed failed", got)
	}
}
