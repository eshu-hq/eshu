// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"context"
	"reflect"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
)

// TestHandleReplayBuildsIdenticalWrite proves a replayed intent hands the
// store a byte-identical write, so with the store's equal-fence convergence
// a retry or replay leaves work_items_current unchanged. Fact order does not
// change the write.
func TestHandleReplayBuildsIdenticalWrite(t *testing.T) {
	t.Parallel()
	envelopes := []facts.Envelope{
		envelope(facts.WorkItemRecordFactKind, "f2", "gen-2", 3, record("10002", "PROJ-2")),
		envelope(facts.WorkItemExternalLinkFactKind, "l1", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "10002", "linked_repository_id": "repo-b",
		}),
		envelope(facts.WorkItemExternalLinkFactKind, "l2", "gen-2", 3, map[string]any{
			"provider": "jira", "provider_work_item_id": "10002", "linked_repository_id": "repo-a",
		}),
		envelope(facts.WorkItemRecordFactKind, "f1", "gen-2", 3, record("10001", "PROJ-1")),
	}
	reversed := make([]facts.Envelope, len(envelopes))
	for i, e := range envelopes {
		reversed[len(envelopes)-1-i] = e
	}
	first, second := &recordingWriter{}, &recordingWriter{}
	if _, err := (Handler{FactLoader: stubLoader{envelopes: envelopes}, Writer: first}).Handle(context.Background(), intent()); err != nil {
		t.Fatalf("first Handle: %v", err)
	}
	if _, err := (Handler{FactLoader: stubLoader{envelopes: reversed}, Writer: second}).Handle(context.Background(), intent()); err != nil {
		t.Fatalf("replay Handle: %v", err)
	}
	a, b := first.writes[0], second.writes[0]
	if len(a.Items) != len(b.Items) {
		t.Fatalf("items %d vs %d", len(a.Items), len(b.Items))
	}
	index := map[string]int{}
	for i, it := range b.Items {
		index[it.ProviderWorkItemID] = i
	}
	for _, it := range a.Items {
		if !reflect.DeepEqual(it, b.Items[index[it.ProviderWorkItemID]]) {
			t.Fatalf("replay changed item %s:\n%+v\n%+v", it.ProviderWorkItemID, it, b.Items[index[it.ProviderWorkItemID]])
		}
	}
}
