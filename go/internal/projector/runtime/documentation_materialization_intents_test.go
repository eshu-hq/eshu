// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package runtime

import (
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	"github.com/eshu-hq/eshu/go/internal/reducer"
	"github.com/eshu-hq/eshu/go/internal/scope"
)

// TestBuildProjectionQueuesDocumentationMaterialization is the
// eshu-hq/eshu#12262 regression: DomainDocumentationMaterialization had a
// registered reducer handler but no projector intent builder, so a committed
// documentation generation never reached the DOCUMENTS edge materializer.
// Each documentation kind on its own must enqueue exactly one scope-keyed
// intent anchored to the earliest documentation fact.
func TestBuildProjectionQueuesDocumentationMaterialization(t *testing.T) {
	t.Parallel()

	for _, kind := range []string{
		docs.DocumentFactKind,
		docs.SectionFactKind,
		docs.LinkFactKind,
		docs.EntityMentionFactKind,
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			scopeValue := scope.IngestionScope{ScopeID: "docs:confluence:ENG", SourceSystem: "confluence"}
			generation := scope.ScopeGeneration{ScopeID: scopeValue.ScopeID, GenerationID: "docs-gen-1"}
			version, _ := docs.SchemaVersion(kind)
			intents := appendScopeGenerationReducerIntents(nil, scopeValue, generation, []facts.Envelope{{
				FactID:        "doc-fact-1",
				ScopeID:       scopeValue.ScopeID,
				GenerationID:  generation.GenerationID,
				FactKind:      kind,
				SchemaVersion: version,
				ObservedAt:    time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
				SourceRef:     facts.Ref{SourceSystem: "confluence"},
			}})
			var matched []ReducerIntent
			for _, intent := range intents {
				if intent.Domain == reducer.DomainDocumentationMaterialization {
					matched = append(matched, intent)
				}
			}
			if len(matched) != 1 {
				t.Fatalf("%s generation enqueued %d documentation_materialization intents, want 1 (all intents: %+v)", kind, len(matched), intents)
			}
			intent := matched[0]
			if intent.FactID != "doc-fact-1" || intent.ScopeID != scopeValue.ScopeID || intent.GenerationID != generation.GenerationID {
				t.Fatalf("intent = %+v, want anchored to doc-fact-1 in %s/%s", intent, scopeValue.ScopeID, generation.GenerationID)
			}
			if intent.EntityKey != "documentation_materialization:"+scopeValue.ScopeID {
				t.Fatalf("EntityKey = %q, want documentation_materialization:%s", intent.EntityKey, scopeValue.ScopeID)
			}
		})
	}
}

// TestBuildProjectionSkipsDocumentationMaterializationWithoutDocumentationFacts
// is the negative case: documentation_source alone (connector metadata, not
// content) and unrelated kinds enqueue no documentation materialization.
func TestBuildProjectionSkipsDocumentationMaterializationWithoutDocumentationFacts(t *testing.T) {
	t.Parallel()
	scopeValue := scope.IngestionScope{ScopeID: "docs:confluence:ENG", SourceSystem: "confluence"}
	generation := scope.ScopeGeneration{ScopeID: scopeValue.ScopeID, GenerationID: "docs-gen-2"}
	intents := appendScopeGenerationReducerIntents(nil, scopeValue, generation, []facts.Envelope{{
		FactID: "src-1", ScopeID: scopeValue.ScopeID, GenerationID: generation.GenerationID,
		FactKind: docs.SourceFactKind, SchemaVersion: docs.FactSchemaVersion,
	}})
	for _, intent := range intents {
		if intent.Domain == reducer.DomainDocumentationMaterialization {
			t.Fatalf("documentation_source-only generation enqueued %+v, want no documentation_materialization intent", intent)
		}
	}
}
