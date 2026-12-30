// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claimplane

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// readReportStub serves the five read/report-plane routes with
// satellite-shaped bodies so the compat tests prove the client decodes
// those bodies into the in-tree types. The bodies are hand-written, so they
// do not prove the live wire shapes: that proof lives only in
// TestReadReportPlaneLiveCompat, which runs against the bound satellite
// build when the satellite leg is configured and skips otherwise.
// It is distinct from versionRecordingPlane: that pin proves every route
// carries major "1"; this stub proves the five uncalled routes decode into
// the in-tree types.
type readReportStub struct {
	t      testing.TB
	seen   []string
	status int
	body   map[string]any
}

func (s *readReportStub) handler() http.Handler {
	mux := http.NewServeMux()
	write := func(writer http.ResponseWriter, route string, value any) {
		s.t.Helper()
		s.seen = append(s.seen, route)
		writer.Header().Set("Content-Type", "application/json")
		if s.status != 0 {
			writer.WriteHeader(s.status)
		}
		if err := json.NewEncoder(writer).Encode(value); err != nil {
			s.t.Fatalf("encode stub response: %v", err)
		}
	}
	now := time.Now().UTC()
	run := map[string]any{
		"run_id": "run-1", "trigger_kind": "schedule",
		"status":     "collection_active",
		"created_at": now, "updated_at": now,
	}
	progress := []map[string]any{{
		"collector_kind":   "jira",
		"total_work_items": 4, "pending_work_items": 1,
		"claimed_work_items": 1, "completed_work_items": 2,
		"failed_terminal_items": 0, "factless_completed_items": 0,
		"published_phase_counts":      map[string]int{"graph/canonical": 2},
		"terminal_dead_letter_counts": map[string]int{},
	}}
	states := []map[string]any{{
		"run_id": "run-1", "collector_kind": "jira",
		"keyspace": "graph", "phase_name": "canonical",
		"required": true, "status": "pending",
		"observed_at": now, "updated_at": now,
	}}
	mux.HandleFunc("/workflow.v1/GetRunStatus", func(writer http.ResponseWriter, _ *http.Request) {
		if s.body != nil {
			write(writer, "GetRunStatus", s.body)
			return
		}
		write(writer, "GetRunStatus", map[string]any{
			"run": run, "progress": progress,
			"completeness": states, "as_of": now,
		})
	})
	mux.HandleFunc("/workflow.v1/ListRuns", func(writer http.ResponseWriter, _ *http.Request) {
		if s.body != nil {
			write(writer, "ListRuns", s.body)
			return
		}
		write(writer, "ListRuns", map[string]any{
			"runs": []map[string]any{run}, "as_of": now,
		})
	})
	mux.HandleFunc("/workflow.v1/GetRunCompleteness", func(writer http.ResponseWriter, _ *http.Request) {
		if s.body != nil {
			write(writer, "GetRunCompleteness", s.body)
			return
		}
		write(writer, "GetRunCompleteness", map[string]any{
			"run_id": "run-1", "states": states, "as_of": now,
		})
	})
	mux.HandleFunc("/workflow.v1/QueueDepthSnapshot", func(writer http.ResponseWriter, _ *http.Request) {
		if s.body != nil {
			write(writer, "QueueDepthSnapshot", s.body)
			return
		}
		write(writer, "QueueDepthSnapshot", map[string]any{
			"families": []map[string]any{
				{"collector_kind": "jira", "pending": 1, "claimed": 1},
			},
			"global_pending": 1, "global_claimed": 1, "as_of": now,
		})
	})
	mux.HandleFunc("/workflow.v1/ReportRunProgress", func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, "ReportRunProgress", map[string]any{"ok": true})
	})
	return mux
}

func testReportProgress() []workflow.CollectorRunProgress {
	return []workflow.CollectorRunProgress{{
		CollectorKind:       scope.CollectorKind("jira"),
		TotalWorkItems:      4,
		PendingWorkItems:    1,
		ClaimedWorkItems:    1,
		CompletedWorkItems:  2,
		FailedTerminalItems: 0,
		PublishedPhaseCounts: map[workflow.PhasePublicationKey]int{
			{Keyspace: "graph", PhaseName: "canonical"}: 2,
		},
		TerminalDeadLetterCounts: map[workflow.PhasePublicationKey]int{},
	}}
}

func TestClaimPlaneClientGetRunStatus(t *testing.T) {
	stub := &readReportStub{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	report, err := client.GetRunStatus(context.Background(), "run-1")
	if err != nil {
		t.Fatalf("get run status: %v", err)
	}
	if report.Run.RunID != "run-1" || report.Run.Status != workflow.RunStatusCollectionActive {
		t.Fatalf("run = %+v, want run-1/collection_active", report.Run)
	}
	if len(report.Progress) != 1 || report.Progress[0].CompletedWorkItems != 2 {
		t.Fatalf("progress = %+v, want one family with 2 completed", report.Progress)
	}
	if got := report.Progress[0].PublishedPhaseCounts[workflow.PhasePublicationKey{Keyspace: "graph", PhaseName: "canonical"}]; got != 2 {
		t.Fatalf("published phase count = %d, want 2", got)
	}
	if len(report.Completeness) != 1 || report.Completeness[0].PhaseName != "canonical" {
		t.Fatalf("completeness = %+v, want one canonical checkpoint", report.Completeness)
	}
	if report.AsOf.IsZero() {
		t.Fatal("as_of is zero")
	}
}

func TestClaimPlaneClientListRuns(t *testing.T) {
	stub := &readReportStub{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	page, err := client.ListRuns(context.Background(), workflow.RunStatusCollectionActive, 10, "")
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(page.Runs) != 1 || page.Runs[0].RunID != "run-1" {
		t.Fatalf("runs = %+v, want one run-1", page.Runs)
	}
	if page.AsOf.IsZero() {
		t.Fatal("as_of is zero")
	}
}

func TestClaimPlaneClientGetRunCompleteness(t *testing.T) {
	stub := &readReportStub{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	got, err := client.GetRunCompleteness(context.Background(), "run-1")
	if err != nil {
		t.Fatalf("get run completeness: %v", err)
	}
	if got.RunID != "run-1" || len(got.States) != 1 {
		t.Fatalf("completeness = %+v, want run-1 with one state", got)
	}
	if got.AsOf.IsZero() {
		t.Fatal("as_of is zero")
	}
}

func TestClaimPlaneClientQueueDepthSnapshot(t *testing.T) {
	stub := &readReportStub{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	snapshot, err := client.QueueDepthSnapshot(context.Background())
	if err != nil {
		t.Fatalf("queue depth snapshot: %v", err)
	}
	if snapshot.GlobalPending != 1 || snapshot.GlobalClaimed != 1 {
		t.Fatalf("snapshot = %+v, want 1 pending 1 claimed", snapshot)
	}
	if len(snapshot.Families) != 1 || string(snapshot.Families[0].CollectorKind) != "jira" {
		t.Fatalf("families = %+v, want one jira family", snapshot.Families)
	}
	if snapshot.AsOf.IsZero() {
		t.Fatal("as_of is zero")
	}
}

func TestClaimPlaneClientReportRunProgress(t *testing.T) {
	stub := &readReportStub{t: t}
	server := httptest.NewServer(stub.handler())
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	if err := client.ReportRunProgress(context.Background(), "run-1", time.Now().UTC(), testReportProgress()); err != nil {
		t.Fatalf("report run progress: %v", err)
	}
	if len(stub.seen) != 1 || stub.seen[0] != "ReportRunProgress" {
		t.Fatalf("seen = %v, want one ReportRunProgress", stub.seen)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (fn roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func inMemoryClaimPlaneClient(handler http.Handler) *ClaimPlaneClient {
	return NewClaimPlaneClient("http://claim-plane.test", &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			resp := rec.Result()
			resp.Request = req
			return resp, nil
		}),
	})
}

func TestClaimPlaneClientReadRoutesMapNotFound(t *testing.T) {
	t.Parallel()

	stub := &readReportStub{
		t:      t,
		status: http.StatusNotFound,
		body:   map[string]any{"code": "not_found", "message": "run is gone"},
	}
	client := inMemoryClaimPlaneClient(stub.handler())

	_, err := client.GetRunStatus(context.Background(), "run-1")
	if err == nil {
		t.Fatal("get run status succeeded, want not-found error")
	}
	if !errors.Is(err, workflow.ErrRunNotFound) {
		t.Fatalf("not-found err = %v, want errors.Is(workflow.ErrRunNotFound)", err)
	}
	if errors.Is(err, workflow.ErrClaimRejected) {
		t.Fatalf("not-found err = %v, must not read as a fence rejection", err)
	}

	_, err = client.GetRunCompleteness(context.Background(), "run-1")
	if err == nil {
		t.Fatal("get run completeness succeeded, want not-found error")
	}
	if !errors.Is(err, workflow.ErrRunNotFound) {
		t.Fatalf("completeness not-found err = %v, want errors.Is(workflow.ErrRunNotFound)", err)
	}
	if errors.Is(err, workflow.ErrClaimRejected) {
		t.Fatalf("completeness not-found err = %v, must not read as a fence rejection", err)
	}
}

func TestClaimPlaneClientGetRunStatusLargePayloadOverflowAndConcurrency(t *testing.T) {
	t.Parallel()

	// Verify payloads above the historical 1 MiB limit succeed cleanly under
	// the raised 16 MiB cap (large JSON-escaped requested_scope_set documents).
	largeScopeSet := `{"targets":["` + strings.Repeat("a", 1200*1024) + `"]}`
	largeHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"run": map[string]any{
				"run_id":              "run-large",
				"trigger_kind":        "schedule",
				"status":              "collection_active",
				"requested_collector": "vulnerability_intelligence",
				"requested_scope_set": largeScopeSet,
				"created_at":          time.Now().UTC().Format(time.RFC3339),
			},
		})
	})

	client := inMemoryClaimPlaneClient(largeHandler)
	var observed atomic.Int64
	client.Observe = func(_ context.Context, op string, outcome ClaimPlaneOutcome, _ time.Duration) {
		if op == "GetRunStatus" && outcome == ClaimPlaneOutcomeOK {
			observed.Add(1)
		}
	}

	// Exercise concurrent readers on the shared ClaimPlaneClient + Observe hook under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := client.GetRunStatus(context.Background(), "run-large")
			if err != nil {
				errCh <- err
				return
			}
			if got.Run.RequestedScopeSet != largeScopeSet {
				errCh <- errors.New("requested_scope_set mismatch")
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent GetRunStatus(>1MiB) error = %v", err)
	}
	if got := observed.Load(); got != 8 {
		t.Fatalf("observed OK GetRunStatus calls = %d, want 8", got)
	}

	// Verify responses exceeding maxResponseBytes fail explicitly instead of
	// silently truncating JSON (instance-scoped bound, zero global mutation).
	boundedClient := inMemoryClaimPlaneClient(largeHandler)
	boundedClient.maxResponseBytes = 256
	_, err := boundedClient.GetRunStatus(context.Background(), "run-large")
	if err == nil || !strings.Contains(err.Error(), "response body exceeded 256 bytes") {
		t.Fatalf("GetRunStatus(overflow) error = %v, want explicit response-exceeded error", err)
	}
}
