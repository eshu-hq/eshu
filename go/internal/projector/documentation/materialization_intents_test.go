// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docintent

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

func TestBuildMaterializationReducerIntentAnchorsEarliestDocumentationFact(t *testing.T) {
	t.Parallel()
	lookup := projectorintent.NewFactLookup([]facts.Envelope{
		{FactID: "src", FactKind: docs.SourceFactKind},
		{FactID: "mention", FactKind: docs.EntityMentionFactKind, SourceRef: facts.Ref{SourceSystem: "confluence"}},
		{FactID: "doc", FactKind: docs.DocumentFactKind},
	})
	intent, ok := BuildMaterializationReducerIntent("scope-a", "gen-1", lookup)
	if !ok {
		t.Fatal("BuildMaterializationReducerIntent() ok = false, want true")
	}
	if intent.Domain != reducer.DomainDocumentationMaterialization {
		t.Fatalf("Domain = %q, want %q", intent.Domain, reducer.DomainDocumentationMaterialization)
	}
	if intent.FactID != "mention" {
		t.Fatalf("FactID = %q, want the earliest documentation content fact %q", intent.FactID, "mention")
	}
	if intent.EntityKey != "documentation_materialization:scope-a" || intent.SourceSystem != "confluence" {
		t.Fatalf("intent = %+v, want EntityKey documentation_materialization:scope-a and SourceSystem confluence", intent)
	}
}

func TestBuildMaterializationReducerIntentSkipsSourceOnlyGenerations(t *testing.T) {
	t.Parallel()
	lookup := projectorintent.NewFactLookup([]facts.Envelope{{FactID: "src", FactKind: docs.SourceFactKind}})
	if intent, ok := BuildMaterializationReducerIntent("scope-a", "gen-1", lookup); ok {
		t.Fatalf("BuildMaterializationReducerIntent() = %+v, true; want no intent for a source-only generation", intent)
	}
}
