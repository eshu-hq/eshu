// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claimplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"
)

// coordinatorStatusStub records hits and asserts the route and protocol
// version header every CoordinatorStatusSnapshot call must carry.
func coordinatorStatusStub(t *testing.T, hits *int, respond func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hits++
		if r.URL.Path != "/workflow.v1/CoordinatorStatusSnapshot" {
			t.Errorf("path = %q, want CoordinatorStatusSnapshot route", r.URL.Path)
		}
		if got := r.Header.Get("Workflow-Protocol-Version"); got != "1" {
			t.Errorf("protocol version = %q, want 1", got)
		}
		respond(w, r)
	}))
}

func TestClaimPlaneClientCoordinatorStatusSnapshotRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	want := workflowv1.CoordinatorStatusSnapshot{
		RunStatusCounts: []workflowv1.NamedCount{{Name: "running", Count: 2}},
		ActiveClaims:    3,
		AsOf:            now,
	}
	hits := 0
	server := coordinatorStatusStub(t, &hits, func(w http.ResponseWriter, r *http.Request) {
		var req workflowv1.CoordinatorStatusSnapshotRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.RecentFailureWindowSeconds != 1800 {
			t.Errorf("window = %d, want 1800", req.RecentFailureWindowSeconds)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(want)
	})
	defer server.Close()
	observed := 0
	client := NewClaimPlaneClient(server.URL, server.Client())
	client.Observe = func(_ context.Context, op string, _ ClaimPlaneOutcome, _ time.Duration) {
		observed++
		if op != "CoordinatorStatusSnapshot" {
			t.Errorf("observed op = %q", op)
		}
	}
	got, err := client.CoordinatorStatusSnapshot(context.Background(),
		workflowv1.CoordinatorStatusSnapshotRequest{RecentFailureWindowSeconds: 1800})
	if err != nil {
		t.Fatalf("CoordinatorStatusSnapshot: %v", err)
	}
	if hits != 1 || observed != 1 {
		t.Fatalf("hits=%d observed=%d, want 1/1", hits, observed)
	}
	if len(got.RunStatusCounts) != 1 || got.RunStatusCounts[0].Count != 2 || got.ActiveClaims != 3 || !got.AsOf.Equal(now) {
		t.Fatalf("got = %+v, want %+v", got, want)
	}
}

func TestClaimPlaneClientCoordinatorStatusSnapshotRejectsInvalidRequest(t *testing.T) {
	hits := 0
	server := coordinatorStatusStub(t, &hits, func(w http.ResponseWriter, _ *http.Request) {})
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())
	_, err := client.CoordinatorStatusSnapshot(context.Background(),
		workflowv1.CoordinatorStatusSnapshotRequest{RecentFailureWindowSeconds: -1})
	if err == nil || !strings.Contains(err.Error(), "recent_failure_window_seconds") {
		t.Fatalf("err = %v, want validation error", err)
	}
	if hits != 0 {
		t.Fatalf("server hit %d times on invalid request, want 0", hits)
	}
}

func TestClaimPlaneClientCoordinatorStatusSnapshotRejectsInvalidResponse(t *testing.T) {
	hits := 0
	server := coordinatorStatusStub(t, &hits, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"active_claims": -1})
	})
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())
	if _, err := client.CoordinatorStatusSnapshot(context.Background(), workflowv1.CoordinatorStatusSnapshotRequest{}); err == nil {
		t.Fatal("invalid response accepted, want validation error")
	}
}

func TestClaimPlaneClientCoordinatorStatusSnapshotPropagatesServerError(t *testing.T) {
	hits := 0
	server := coordinatorStatusStub(t, &hits, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(map[string]any{"code": "unavailable", "message": "plane down"})
	})
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())
	_, err := client.CoordinatorStatusSnapshot(context.Background(), workflowv1.CoordinatorStatusSnapshotRequest{})
	if err == nil || !strings.Contains(err.Error(), "plane down") {
		t.Fatalf("err = %v, want propagated server error", err)
	}
}

func TestNewClaimPlaneClientFromEnv(t *testing.T) {
	if c, ep, err := NewClaimPlaneClientFromEnv(nil, nil); err != nil || c != nil || ep != "" {
		t.Fatalf("nil getenv = (%v, %q, %v), want nil/empty/nil", c, ep, err)
	}
	if c, ep, err := NewClaimPlaneClientFromEnv(func(string) string { return "   " }, nil); err != nil || c != nil || ep != "" {
		t.Fatalf("blank env = (%v, %q, %v), want nil/empty/nil", c, ep, err)
	}
	if _, _, err := NewClaimPlaneClientFromEnv(func(string) string { return "https://u:pw@plane.local" }, nil); err == nil ||
		!strings.Contains(err.Error(), EnvClaimPlaneURL) || strings.Contains(err.Error(), "pw") {
		t.Fatalf("credentials err = %v, want error naming %s without password", err, EnvClaimPlaneURL)
	}
	called := false
	obs := func(context.Context, string, ClaimPlaneOutcome, time.Duration) { called = true }
	c, ep, err := NewClaimPlaneClientFromEnv(func(string) string { return "http://claim-plane.local:8080/" }, obs)
	if err != nil || c == nil || ep != "http://claim-plane.local:8080" || c.Observe == nil {
		t.Fatalf("valid env = (%v, %q, %v), want bound client", c, ep, err)
	}
	c.Observe(context.Background(), "CoordinatorStatusSnapshot", ClaimPlaneOutcomeOK, time.Millisecond)
	if !called {
		t.Fatal("observer not bound on NewClaimPlaneClientFromEnv client")
	}
}
