// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package claimplane

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/scope"
	"github.com/eshu-hq/eshu/go/internal/workflow"
)

func TestClaimPlaneClientEnqueueWorkItemsAdmission(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC)
	item := workflow.WorkItem{
		WorkItemID:          "wi-1",
		RunID:               "run-1",
		CollectorKind:       scope.CollectorVulnerabilityIntelligence,
		CollectorInstanceID: "vuln-1",
		SourceSystem:        string(scope.CollectorVulnerabilityIntelligence),
		ScopeID:             "vuln-intel://osv/npm/lodash",
		AcceptanceUnitID:    "vuln-intel://osv/npm/lodash",
		SourceRunID:         "gen-1",
		GenerationID:        "gen-1",
		FairnessKey:         "vuln:vuln-1:osv",
		Status:              workflow.WorkItemStatusPending,
		CreatedAt:           now,
		UpdatedAt:           now,
	}

	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/workflow.v1/EnqueueWorkItems" {
			t.Errorf("path = %q, want /workflow.v1/EnqueueWorkItems", r.URL.Path)
		}
		if r.Header.Get("Workflow-Protocol-Version") != "1" {
			t.Errorf("protocol version header = %q, want 1", r.Header.Get("Workflow-Protocol-Version"))
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accepted":            1,
			"inserted_work_items": 1,
		})
	}))
	defer server.Close()

	client := NewClaimPlaneClient(server.URL, server.Client())

	// Empty batch must be a no-op with zero HTTP round trips.
	inserted, err := client.EnqueueWorkItemsAdmission(context.Background(), nil)
	if err != nil || inserted != 0 || calls != 0 {
		t.Fatalf("empty EnqueueWorkItemsAdmission() = (%d, %v), calls=%d; want (0, nil), calls=0", inserted, err, calls)
	}

	inserted, err = client.EnqueueWorkItemsAdmission(context.Background(), []workflow.WorkItem{item})
	if err != nil {
		t.Fatalf("EnqueueWorkItemsAdmission() error = %v", err)
	}
	if inserted != 1 || calls != 1 {
		t.Fatalf("EnqueueWorkItemsAdmission() = %d (calls=%d), want 1 (calls=1)", inserted, calls)
	}
}
