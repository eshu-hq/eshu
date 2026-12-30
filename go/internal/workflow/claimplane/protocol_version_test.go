// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claimplane

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	workflowv1 "github.com/eshu-hq/eshu-sdk/workflowv1"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

// claimPlaneVersionedMethods names every exported ClaimPlaneClient method.
// Invariant: all ClaimPlaneClient HTTP traffic goes through
// (*ClaimPlaneClient).post, the sole Workflow-Protocol-Version setter, so
// every name listed here must be exercised below and observed with major "1".
// The list is centralized here (not scattered across stub and test) so that
// adding a client method forces a test update: the reflect pin below fails on
// any method outside this list, and wantRoutes fails on any listed method the
// test stops exercising.
var claimPlaneVersionedMethods = []string{
	"CheckClaimPacing",
	"ClaimNextEligible",
	"CommitClaimFacts",
	"CompleteClaim",
	"CoordinatorStatusSnapshot",
	"CreateRun",
	"EnqueueWorkItems",
	"EnqueueWorkItemsAdmission",
	"FailClaimRetryable",
	"FailClaimTerminal",
	"GetRunCompleteness",
	"GetRunStatus",
	"HeartbeatClaim",
	"ListCollectorInstances",
	"ListRuns",
	"PinClaimForCommit",
	"QueueDepthSnapshot",
	"ReapExpiredClaims",
	"ReconcileCollectorInstances",
	"ReconcileWorkflowRuns",
	"ReleaseClaim",
	"ReportRunProgress",
	"UpsertCompletenessStates",
}

// versionRecordingPlane records the Workflow-Protocol-Version header of every
// request while serving minimal valid workflow.v1 bodies. It proves the
// client pins one protocol major across all routes through the shared post
// path: oldest and newest supported server is v1 until a new major lands
// with its own compat test.
type versionRecordingPlane struct {
	t       testing.TB
	seen    []string
	handler http.Handler
}

func newVersionRecordingPlane(t testing.TB) *versionRecordingPlane {
	p := &versionRecordingPlane{t: t}
	mux := http.NewServeMux()
	write := func(writer http.ResponseWriter, value any) {
		writer.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(writer).Encode(value); err != nil {
			p.t.Fatalf("encode stub response: %v", err)
		}
	}
	record := func(next http.HandlerFunc) http.HandlerFunc {
		return func(writer http.ResponseWriter, request *http.Request) {
			p.seen = append(p.seen, request.Header.Get("Workflow-Protocol-Version"))
			next(writer, request)
		}
	}
	ok := map[string]any{"ok": true}
	now := time.Now().UTC()
	mux.HandleFunc("/workflow.v1/ClaimNext", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{
			"issued": true,
			"grant": map[string]any{
				"work_item": map[string]any{
					"work_item_id": "item-1", "run_id": "run-1",
					"collector_kind": "jira", "collector_instance_id": "jira-primary",
					"source_system": "jira", "scope_id": "scope-1",
					"acceptance_unit_id": "au-1", "source_run_id": "sr-1",
					"generation_id": "gen-1", "status": "claimed",
					"attempt_count": 1, "current_claim_id": "claim-1",
					"current_fencing_token": 1, "current_owner_id": "owner-1",
					"created_at": now, "updated_at": now,
				},
				"claim": map[string]any{
					"claim_id": "claim-1", "work_item_id": "item-1",
					"fencing_token": 1, "owner_id": "owner-1", "status": "active",
					"claimed_at": now, "heartbeat_at": now,
					"lease_expires_at": now.Add(time.Minute),
					"created_at":       now, "updated_at": now,
				},
			},
		})
	}))
	mux.HandleFunc("/workflow.v1/HeartbeatClaim", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/CompleteClaim", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/CommitClaimFacts", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/ReleaseClaim", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/FailClaimRetryable", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/FailClaimTerminal", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/ValidateAndPinClaimForCommit", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"pinned": true, "commit_id": "commit-1"})
	}))
	mux.HandleFunc("/workflow.v1/CheckClaimPacing", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"paced": false})
	}))
	mux.HandleFunc("/workflow.v1/ListCollectorInstances", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"instances": []map[string]any{}, "as_of": now})
	}))
	mux.HandleFunc("/workflow.v1/CreateRun", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"run_id": "run-1"})
	}))
	mux.HandleFunc("/workflow.v1/EnqueueWorkItems", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"accepted": 1, "inserted_work_items": 1})
	}))
	mux.HandleFunc("/workflow.v1/ReconcileCollectorInstances", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/UpsertCompletenessStates", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/ReconcileWorkflowRuns", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"transitioned": 0})
	}))
	mux.HandleFunc("/workflow.v1/ReapExpiredClaims", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{})
	}))
	mux.HandleFunc("/workflow.v1/GetRunStatus", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{
			"run": map[string]any{
				"run_id": "run-1", "trigger_kind": "schedule",
				"status":     "collection_active",
				"created_at": now,
				"updated_at": now,
			},
			"as_of": now,
		})
	}))
	mux.HandleFunc("/workflow.v1/ListRuns", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"runs": []map[string]any{}, "as_of": now})
	}))
	mux.HandleFunc("/workflow.v1/GetRunCompleteness", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"run_id": "run-1", "as_of": now})
	}))
	mux.HandleFunc("/workflow.v1/QueueDepthSnapshot", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"global_pending": 0, "global_claimed": 0, "as_of": now})
	}))
	mux.HandleFunc("/workflow.v1/ReportRunProgress", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, ok)
	}))
	mux.HandleFunc("/workflow.v1/CoordinatorStatusSnapshot", record(func(writer http.ResponseWriter, _ *http.Request) {
		write(writer, map[string]any{"as_of": now})
	}))
	p.handler = mux
	return p
}

func TestClaimPlaneClientPinsProtocolMajorOne(t *testing.T) {
	plane := newVersionRecordingPlane(t)
	server := httptest.NewServer(plane.handler)
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())
	ctx := context.Background()
	now := time.Now().UTC()

	if _, _, _, err := client.ClaimNextEligible(ctx, testSelector(), now, time.Minute); err != nil {
		t.Fatalf("claim next: %v", err)
	}
	for _, op := range []struct {
		name string
		call func() error
	}{
		{"heartbeat", func() error { return client.HeartbeatClaim(ctx, testMutation()) }},
		{"complete", func() error { return client.CompleteClaim(ctx, testMutation()) }},
		{"commit facts", func() error {
			mutation := testMutation()
			mutation.ScopeID = "scope-commit-lane"
			mutation.SourceRunID = "source-run-commit-lane"
			mutation.GenerationID = "gen-commit-lane"
			return client.CommitClaimFacts(ctx, mutation, "commit-1", json.RawMessage(`{"state":"complete"}`))
		}},
		{"release", func() error { return client.ReleaseClaim(ctx, testMutation()) }},
		{"fail retryable", func() error { return client.FailClaimRetryable(ctx, testMutation()) }},
		{"fail terminal", func() error { return client.FailClaimTerminal(ctx, testMutation()) }},
	} {
		if err := op.call(); err != nil {
			t.Fatalf("%s: %v", op.name, err)
		}
	}
	if _, err := client.PinClaimForCommit(ctx, "claim-1", 1, "scope-1", "sr-1", "gen-1", now.Add(time.Hour)); err != nil {
		t.Fatalf("pin: %v", err)
	}
	if _, err := client.CheckClaimPacing(ctx, testSelector(), workflow.ClaimPacingConfig{}, now); err != nil {
		t.Fatalf("pacing: %v", err)
	}
	if _, err := client.ListCollectorInstances(ctx); err != nil {
		t.Fatalf("list instances: %v", err)
	}
	if err := client.CreateRun(ctx, workflow.Run{}); err != nil {
		t.Fatalf("create run: %v", err)
	}
	if err := client.EnqueueWorkItems(ctx, []workflow.WorkItem{{}}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if _, err := client.EnqueueWorkItemsAdmission(ctx, []workflow.WorkItem{{}}); err != nil {
		t.Fatalf("enqueue admission: %v", err)
	}
	if err := client.ReconcileCollectorInstances(ctx, now, nil); err != nil {
		t.Fatalf("reconcile instances: %v", err)
	}
	if err := client.UpsertCompletenessStates(ctx, []workflow.CompletenessState{{}}); err != nil {
		t.Fatalf("upsert completeness: %v", err)
	}
	if _, err := client.ReconcileWorkflowRuns(ctx, now); err != nil {
		t.Fatalf("reconcile runs: %v", err)
	}
	if _, err := client.ReapExpiredClaims(ctx, now, 10, time.Minute); err != nil {
		t.Fatalf("reap: %v", err)
	}
	if _, err := client.GetRunStatus(ctx, "run-1"); err != nil {
		t.Fatalf("get run status: %v", err)
	}
	if _, err := client.ListRuns(ctx, "", 0, ""); err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if _, err := client.GetRunCompleteness(ctx, "run-1"); err != nil {
		t.Fatalf("get run completeness: %v", err)
	}
	if _, err := client.QueueDepthSnapshot(ctx); err != nil {
		t.Fatalf("queue depth snapshot: %v", err)
	}
	if err := client.ReportRunProgress(ctx, "run-1", now, []workflow.CollectorRunProgress{{}}); err != nil {
		t.Fatalf("report run progress: %v", err)
	}
	if _, err := client.CoordinatorStatusSnapshot(ctx, workflowv1.CoordinatorStatusSnapshotRequest{}); err != nil {
		t.Fatalf("coordinator status snapshot: %v", err)
	}

	// Pin the client surface: any exported method added to *ClaimPlaneClient
	// without joining claimPlaneVersionedMethods (and a versioned-path call
	// below) fails here instead of slipping past the route count.
	clientType := reflect.TypeOf(&ClaimPlaneClient{})
	var have []string
	for i := range clientType.NumMethod() {
		have = append(have, clientType.Method(i).Name)
	}
	sort.Strings(have)
	want := append([]string(nil), claimPlaneVersionedMethods...)
	sort.Strings(want)
	if !reflect.DeepEqual(have, want) {
		t.Fatalf("ClaimPlaneClient methods = %v, want %v", have, want)
	}

	wantRoutes := len(claimPlaneVersionedMethods)
	if len(plane.seen) != wantRoutes {
		t.Fatalf("recorded %d versioned requests, want %d", len(plane.seen), wantRoutes)
	}
	for i, got := range plane.seen {
		if got != "1" {
			t.Fatalf("request %d protocol version = %q, want \"1\"", i, got)
		}
	}
}

func TestClaimPlaneClientVersionMismatchIsInvalidNotRejected(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/workflow.v1/HeartbeatClaim", func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"code": "version_mismatch", "message": "server requires major 2",
		})
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := NewClaimPlaneClient(server.URL, server.Client())

	err := client.HeartbeatClaim(context.Background(), testMutation())
	if err == nil {
		t.Fatal("mismatch heartbeat succeeded, want invalid error")
	}
	if !strings.Contains(err.Error(), "invalid") {
		t.Fatalf("mismatch err = %v, want invalid mapping", err)
	}
	if errors.Is(err, workflow.ErrClaimRejected) {
		t.Fatalf("mismatch err = %v, must not read as a fence rejection", err)
	}
}
