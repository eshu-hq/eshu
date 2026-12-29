// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package intent

import (
	"testing"
	"time"
)

func TestLayer0IntentContract(t *testing.T) {
	if RepoRefreshIntentType != "repo_refresh" {
		t.Fatalf("RepoRefreshIntentType = %q, want %q", RepoRefreshIntentType, "repo_refresh")
	}
	if RepoRefreshAction != "refresh" {
		t.Fatalf("RepoRefreshAction = %q, want %q", RepoRefreshAction, "refresh")
	}
	if RetractViaRefreshKey != "retract_via_refresh" {
		t.Fatalf("RetractViaRefreshKey = %q, want %q", RetractViaRefreshKey, "retract_via_refresh")
	}
	if UnusableDeltaScopeReason != "unusable_delta_scope" {
		t.Fatalf("UnusableDeltaScopeReason = %q, want %q", UnusableDeltaScopeReason, "unusable_delta_scope")
	}
	row := Build(Input{
		ProjectionDomain: "d",
		PartitionKey:     "p",
		ScopeID:          "s",
		RepositoryID:     "r",
		GenerationID:     "g",
		Payload:          map[string]any{"intent_type": RepoRefreshIntentType},
		CreatedAt:        time.Now(),
	})
	if row.IntentID == "" {
		t.Fatalf("Build must set IntentID")
	}
	if !IsRepoRefreshRow(row) {
		t.Fatalf("IsRepoRefreshRow must be true for refresh payload")
	}
	plain := Build(Input{ProjectionDomain: "d", PartitionKey: "p", ScopeID: "s", RepositoryID: "r", GenerationID: "g", Payload: map[string]any{}, CreatedAt: time.Now()})
	if IsRepoRefreshRow(plain) {
		t.Fatalf("IsRepoRefreshRow must be false for non-refresh payload")
	}
	marked := MarkRowsRetractViaRefresh([]Row{plain})
	if marked[0].Payload[RetractViaRefreshKey] != true {
		t.Fatalf("MarkRowsRetractViaRefresh must stamp marker")
	}
	refresh, edge := SplitRepoRefreshRows([]Row{row, plain})
	if len(refresh) != 1 || len(edge) != 1 {
		t.Fatalf("SplitRepoRefreshRows = %d/%d, want 1/1", len(refresh), len(edge))
	}
	if got := RepoWideRetractRefreshPartitionKey("dom", "repo"); got != "dom:refresh:v1:whole:repo" {
		t.Fatalf("RepoWideRetractRefreshPartitionKey = %q, want %q", got, "dom:refresh:v1:whole:repo")
	}
	rowErr := NewUnusableDeltaScopeRowError("repo-1")
	if rowErr == nil {
		t.Fatalf("NewUnusableDeltaScopeRowError must not be nil")
	} else if !IsUnusableDeltaScopeError(rowErr) {
		t.Fatalf("IsUnusableDeltaScopeError must recognize row error")
	}
	usableRow := plain
	usableRow.Payload = map[string]any{"delta_projection": true, "delta_file_paths": []string{"a"}}
	if !RowHasUsableDeltaScope(usableRow) {
		t.Fatalf("RowHasUsableDeltaScope must be true for usable row")
	}
	_ = StableIntentID(map[string]string{"a": "b"})
	_ = RepoWideRetractDomains()
	_ = UniqueRepositoryIDs([]Row{row, plain})
}
