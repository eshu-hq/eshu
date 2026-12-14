// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildReadModelReducerIntentTriggersOnRecordsAndLinks(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{facts.WorkItemRecordFactKind, facts.WorkItemExternalLinkFactKind} {
		lookup := projectorintent.NewFactLookup([]facts.Envelope{
			{FactID: "status", FactKind: facts.WorkItemStatusMetadataFactKind},
			{FactID: "anchor", FactKind: kind, SourceRef: facts.Ref{SourceSystem: "jira"}},
		})
		intent, ok := BuildReadModelReducerIntent("jira:site", "gen-1", lookup)
		if !ok {
			t.Fatalf("%s: ok = false, want true", kind)
		}
		if intent.Domain != reducer.DomainWorkItemReadModel || intent.FactID != "anchor" ||
			intent.EntityKey != "work_item_read_model:jira:site" || intent.SourceSystem != "jira" {
			t.Fatalf("%s: intent = %+v, want work_item_read_model anchored to the trigger fact", kind, intent)
		}
	}
}

func TestBuildReadModelReducerIntentSkipsMetadataOnlyGenerations(t *testing.T) {
	t.Parallel()
	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactID: "status", FactKind: facts.WorkItemStatusMetadataFactKind},
		{FactID: "transition", FactKind: facts.WorkItemTransitionFactKind},
	})
	if intent, ok := BuildReadModelReducerIntent("jira:site", "gen-1", lookup); ok {
		t.Fatalf("intent = %+v, want none for a metadata-only generation", intent)
	}
}
