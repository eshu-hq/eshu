// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package graphmodel

import (
	"slices"
	"testing"
	"time"

	contractworkitem "github.com/eshu-hq/eshu/go/internal/contract/model/workitem"
	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
	pgworkitem "github.com/eshu-hq/eshu/go/internal/storage/postgres/workitem/readmodel"
)

var t0 = time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC)

func row(scope, id, key string, mutate func(*pgworkitem.WorkItem)) pgworkitem.CurrentItem {
	item := pgworkitem.WorkItem{
		Fence:       fenced.Fence{GenerationID: "g1", Token: 3, ObservedAt: t0},
		Key:         pgworkitem.Key{Provider: "jira", ProviderWorkItemID: id},
		WorkItemKey: key,
		ProjectKey:  "PROJ",
		Summary:     "Fix login",
	}
	if mutate != nil {
		mutate(&item)
	}
	return pgworkitem.CurrentItem{ScopeID: scope, WorkItem: item}
}

func TestBuildGraphMapsExactJiraEvidenceToEdges(t *testing.T) {
	t.Parallel()
	r := row("s", "10", "PROJ-5", func(w *pgworkitem.WorkItem) {
		w.ParentKey = "PROJ-1"
		w.LinkedRepositoryIDs = []string{"repo-b", " repo-a ", "repo-b", ""}
		w.IssueLinks = []pgworkitem.IssueLink{
			{LinkType: "Blocks", Direction: "outward", TargetWorkItemKey: "PROJ-9"},
			{LinkType: "Blocks", Direction: "inward", TargetWorkItemKey: "PROJ-2"},
			{LinkType: "Relates", Direction: "outward", TargetWorkItemKey: "PROJ-7"},
			{LinkType: "Relates", Direction: "inward", TargetWorkItemKey: "PROJ-3"},
			{LinkType: "Relates", Direction: "outward", TargetWorkItemKey: "PROJ-7"},
		}
	})
	write, tracking, stats := BuildGraph("s", "g1", []pgworkitem.CurrentItem{r}, nil, IncidentIndex{})
	if len(write.Nodes) != 1 || len(tracking) != 1 {
		t.Fatalf("nodes=%d tracking=%d, want 1 each", len(write.Nodes), len(tracking))
	}
	node := write.Nodes[0]
	if node.UID != NodeUID("s", "jira", "10") || node.Key != "PROJ-5" || node.ParentKey != "PROJ-1" {
		t.Fatalf("node identity = %+v", node)
	}
	if !node.Fence.ObservedAt.Equal(t0) || node.Fence.Token != 3 || node.Fence.GenerationID != "g1" {
		t.Fatalf("node fence = %+v, want the stored row fence", node.Fence)
	}
	if !slices.Equal(node.RepositoryIDs, []string{"repo-a", "repo-b"}) {
		t.Fatalf("repository ids = %v", node.RepositoryIDs)
	}
	var keys []string
	for _, e := range node.Edges {
		keys = append(keys, contractworkitem.EdgeKey(e))
	}
	want := []string{"BLOCKS|in|PROJ-2", "BLOCKS|out|PROJ-9", "RELATES_TO|in|PROJ-3", "RELATES_TO|out|PROJ-7"}
	if !slices.Equal(keys, want) {
		t.Fatalf("edges = %v, want %v (blocker->blocked, relates from the smaller key)", keys, want)
	}
	if stats.Edges != 7 || stats.UnmappedSkipped != 0 {
		t.Fatalf("stats = %+v, want 7 edges (2 repos + parent + 4 links)", stats)
	}
	if _, ok := node.Properties["assignee_account_id"]; ok {
		t.Fatal("WorkItem properties must not carry assignee identity")
	}
}

func TestBuildGraphWritesNothingForUnmappedOrSelfLinks(t *testing.T) {
	t.Parallel()
	r := row("s", "10", "PROJ-5", func(w *pgworkitem.WorkItem) {
		w.ParentKey = "PROJ-5"
		w.IssueLinks = []pgworkitem.IssueLink{
			{LinkType: "Duplicate", Direction: "outward", TargetWorkItemKey: "PROJ-9"},
			{LinkType: "Cloners", Direction: "inward", TargetWorkItemKey: "PROJ-8"},
			{LinkType: "Blocks", Direction: "sideways", TargetWorkItemKey: "PROJ-6"},
			{LinkType: "Blocks", Direction: "outward", TargetWorkItemKey: "PROJ-5"},
			{LinkType: "Blocks", Direction: "outward", TargetWorkItemKey: ""},
		}
	})
	write, _, stats := BuildGraph("s", "g1", []pgworkitem.CurrentItem{r}, nil, IncidentIndex{})
	node := write.Nodes[0]
	if len(node.Edges) != 0 || node.ParentKey != "" {
		t.Fatalf("edges = %+v parent = %q, want none (unmapped, self, or blank)", node.Edges, node.ParentKey)
	}
	if stats.UnmappedSkipped != 3 || stats.Edges != 0 {
		t.Fatalf("stats = %+v, want 3 unmapped and 0 edges", stats)
	}
}

func TestBuildGraphIgnoresRowsOfAnotherScopeAndMapsTombstones(t *testing.T) {
	t.Parallel()
	write, tracking, _ := BuildGraph("s", "g2",
		[]pgworkitem.CurrentItem{row("other", "1", "PROJ-1", nil)},
		[]pgworkitem.Deletion{{Fence: fenced.Fence{Token: 4, ObservedAt: t0}, Key: pgworkitem.Key{Provider: "jira", ProviderWorkItemID: "1"}}},
		IncidentIndex{})
	if len(write.Nodes) != 0 || len(tracking) != 0 {
		t.Fatalf("nodes=%d tracking=%d, want none for a foreign scope", len(write.Nodes), len(tracking))
	}
	if len(write.Deletions) != 1 || write.Deletions[0].UID != NodeUID("s", "jira", "1") || write.Deletions[0].Fence.GenerationID != "g2" {
		t.Fatalf("deletions = %+v, want the tombstone under the write's generation", write.Deletions)
	}
}

func TestTrackingResolvesOnlyExactUnambiguousIncidentFingerprints(t *testing.T) {
	t.Parallel()
	url := "https://acme.pagerduty.com/incidents/P1"
	index := BuildIncidentIndex([]IncidentURL{
		{ProviderIncidentID: "P1", URL: url + "?utm=x"},
		{ProviderIncidentID: "P2", URL: "https://acme.pagerduty.com/incidents/P2"},
		{ProviderIncidentID: "P3", URL: "https://acme.pagerduty.com/incidents/P2#dup"},
		{ProviderIncidentID: "", URL: "https://acme.pagerduty.com/incidents/P4"},
	})
	cases := map[string]struct {
		links         []pgworkitem.ExternalLink
		wantUIDs      []string
		wantAmbiguous int
	}{
		"exact match by sanitized url fingerprint": {
			links:    []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint(url)}},
			wantUIDs: []string{IncidentUID("P1")},
		},
		"two incidents share the url": {
			links:         []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint("https://acme.pagerduty.com/incidents/P2")}},
			wantUIDs:      []string{},
			wantAmbiguous: 1,
		},
		"no fingerprint, title names the incident": {
			links:    []pgworkitem.ExternalLink{{Title: "PagerDuty P1", ApplicationName: "PagerDuty"}},
			wantUIDs: []string{},
		},
		"blank-id incident is never a target": {
			links:    []pgworkitem.ExternalLink{{URLFingerprint: IncidentFingerprint("https://acme.pagerduty.com/incidents/P4")}},
			wantUIDs: []string{},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r := row("s", "1", "PROJ-1", func(w *pgworkitem.WorkItem) { w.ExternalLinks = tc.links })
			got, ambiguous := index.TrackingFor("s", r.WorkItem)
			if !slices.Equal(got.IncidentUIDs, tc.wantUIDs) || ambiguous != tc.wantAmbiguous {
				t.Fatalf("TrackingFor = %v ambiguous %d, want %v ambiguous %d", got.IncidentUIDs, ambiguous, tc.wantUIDs, tc.wantAmbiguous)
			}
			if got.UID != NodeUID("s", "jira", "1") || got.Fence.Token != 3 {
				t.Fatalf("tracking row identity = %+v", got)
			}
		})
	}
}
