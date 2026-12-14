// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package docintent

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/docs"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// triggerKinds are the documentation content kinds that change what the
// DOCUMENTS edge materializer reads or retracts. documentation_source is
// connector metadata only and never triggers.
var triggerKinds = []string{
	docs.DocumentFactKind,
	docs.SectionFactKind,
	docs.LinkFactKind,
	docs.EntityMentionFactKind,
}

// BuildMaterializationReducerIntent returns one DomainDocumentationMaterialization
// reducer intent when the scope generation carries any documentation
// document, section, link, or entity-mention fact (eshu-hq/eshu#12262). The
// anchor is the earliest such fact in original generation order across all
// four kinds, so the reducer claim is stable across reprojections. Only
// envelope metadata is read. A generation without one of those kinds
// enqueues nothing.
func BuildMaterializationReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(func(facts.Envelope) bool { return true }, triggerKinds...)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainDocumentationMaterialization,
		EntityKey:    "documentation_materialization:" + scopeID,
		Reason:       "documentation facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
