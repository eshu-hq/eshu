// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestBuildWriteRetriedRecordKeepsLinksOnTheWinningItem proves a retried
// work_item.record (token 1 at T1, then token 2 at T2) collapses to the
// winning item before links attach, so that item keeps its external links
// and linked repository ids, and a retried identical work_item.external_link
// is stored once. Every fact order must produce the same write.
func TestBuildWriteRetriedRecordKeepsLinksOnTheWinningItem(t *testing.T) {
	t.Parallel()
	t1 := observed
	t2 := observed.Add(time.Minute)
	stale := envelope(facts.WorkItemRecordFactKind, "rec-1", "gen-2", 1, record("10001", "PROJ-1"))
	stale.ObservedAt = t1
	stale.Payload["status_name"] = "Open"
	fresh := envelope(facts.WorkItemRecordFactKind, "rec-2", "gen-2", 2, record("10001", "PROJ-1"))
	fresh.ObservedAt = t2
	fresh.Payload["status_name"] = "Done"
	linkPayload := func() map[string]any {
		return map[string]any{
			"provider": "jira", "provider_work_item_id": "10001",
			"linked_repository_id": "repo-a", "sanitized_url": "https://git/a",
		}
	}
	link := envelope(facts.WorkItemExternalLinkFactKind, "link-1", "gen-2", 1, linkPayload())
	retriedLink := envelope(facts.WorkItemExternalLinkFactKind, "link-1-retry", "gen-2", 2, linkPayload())
	byKeyLink := envelope(facts.WorkItemExternalLinkFactKind, "link-2", "gen-2", 2, map[string]any{
		"provider": "jira", "work_item_key": "PROJ-1", "linked_repository_id": "repo-a", "sanitized_url": "https://git/a",
	})

	orders := map[string][]facts.Envelope{
		"stale first":        {stale, fresh, link, retriedLink, byKeyLink},
		"fresh first":        {fresh, stale, retriedLink, link, byKeyLink},
		"links before items": {byKeyLink, link, retriedLink, fresh, stale},
	}
	for name, envelopes := range orders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWrite(envelopes, "jira:site", "gen-2")
			if err != nil {
				t.Fatalf("buildWrite: %v", err)
			}
			if len(out.write.Items) != 1 {
				t.Fatalf("items = %d, want the retried record collapsed to one", len(out.write.Items))
			}
			got := out.write.Items[0]
			if got.FactID != "rec-2" || got.Status != "Done" || got.Token != 2 || !got.ObservedAt.Equal(t2) {
				t.Fatalf("winner = fact %q status %q fence %+v, want rec-2/Done/token 2", got.FactID, got.Status, got.Fence)
			}
			if len(got.ExternalLinks) != 1 {
				t.Fatalf("external links = %+v, want exactly one (no loss, no duplicates)", got.ExternalLinks)
			}
			if l := got.ExternalLinks[0]; l.LinkedRepositoryID != "repo-a" || l.SanitizedURL != "https://git/a" {
				t.Fatalf("external link = %+v", l)
			}
			if ids := got.LinkedRepositoryIDs; len(ids) != 1 || ids[0] != "repo-a" {
				t.Fatalf("linked repository ids = %v, want [repo-a]", ids)
			}
			if out.orphanLinks != 0 {
				t.Fatalf("orphan links = %d, want 0", out.orphanLinks)
			}
		})
	}
}

// TestBuildWriteEqualFenceDuplicateBreaksTieOnFactID proves two records of
// one key at an identical fence resolve to the greater fact id whatever the
// fact order, so replays write the same row.
func TestBuildWriteEqualFenceDuplicateBreaksTieOnFactID(t *testing.T) {
	t.Parallel()
	a := envelope(facts.WorkItemRecordFactKind, "rec-a", "gen-2", 3, record("10001", "PROJ-1"))
	a.Payload["status_name"] = "Open"
	b := envelope(facts.WorkItemRecordFactKind, "rec-b", "gen-2", 3, record("10001", "PROJ-1"))
	b.Payload["status_name"] = "Done"
	for name, envelopes := range map[string][]facts.Envelope{"a first": {a, b}, "b first": {b, a}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWrite(envelopes, "jira:site", "gen-2")
			if err != nil {
				t.Fatalf("buildWrite: %v", err)
			}
			if len(out.write.Items) != 1 || out.write.Items[0].FactID != "rec-b" {
				t.Fatalf("items = %+v, want only rec-b", out.write.Items)
			}
		})
	}
}

// TestBuildWriteSupersededRetryLeavesNoStaleKeyAlias proves a retried
// work_item.record whose work_item_key changed between attempts (PROJ-OLD at
// token 1, PROJ-1 at token 2) aliases only the winning key, so a link filed
// by the superseded key is an orphan rather than attached to the winner.
func TestBuildWriteSupersededRetryLeavesNoStaleKeyAlias(t *testing.T) {
	t.Parallel()
	stale := envelope(facts.WorkItemRecordFactKind, "rec-1", "gen-2", 1, record("10001", "PROJ-OLD"))
	fresh := envelope(facts.WorkItemRecordFactKind, "rec-2", "gen-2", 2, record("10001", "PROJ-1"))
	staleKeyLink := envelope(facts.WorkItemExternalLinkFactKind, "link-old", "gen-2", 1, map[string]any{
		"provider": "jira", "work_item_key": "PROJ-OLD", "linked_repository_id": "repo-old", "sanitized_url": "https://git/old",
	})
	freshKeyLink := envelope(facts.WorkItemExternalLinkFactKind, "link-new", "gen-2", 2, map[string]any{
		"provider": "jira", "work_item_key": "PROJ-1", "linked_repository_id": "repo-a", "sanitized_url": "https://git/a",
	})
	orders := map[string][]facts.Envelope{
		"stale first": {stale, fresh, staleKeyLink, freshKeyLink},
		"fresh first": {fresh, stale, freshKeyLink, staleKeyLink},
	}
	for name, envelopes := range orders {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := buildWrite(envelopes, "jira:site", "gen-2")
			if err != nil {
				t.Fatalf("buildWrite: %v", err)
			}
			if len(out.write.Items) != 1 || out.write.Items[0].WorkItemKey != "PROJ-1" {
				t.Fatalf("items = %+v, want only the PROJ-1 winner", out.write.Items)
			}
			got := out.write.Items[0]
			if ids := got.LinkedRepositoryIDs; len(ids) != 1 || ids[0] != "repo-a" {
				t.Fatalf("linked repository ids = %v, want [repo-a] (no stale-alias link)", ids)
			}
			if out.orphanLinks != 1 {
				t.Fatalf("orphan links = %d, want 1 (the superseded-key link)", out.orphanLinks)
			}
		})
	}
}
