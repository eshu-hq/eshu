// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"github.com/eshu-hq/eshu/go/internal/facts"
	projectorintent "github.com/eshu-hq/eshu/go/internal/projector/intent"
	"github.com/eshu-hq/eshu/go/internal/reducer"
)

// BuildReadModelReducerIntent returns one DomainWorkItemReadModel reducer
// intent when the scope generation carries any work_item.record or
// work_item.external_link fact (eshu-hq/eshu#12262), so a Jira generation
// populates work_items_current without operator action. The anchor is the
// earliest such fact in original generation order. Only envelope metadata is
// read. Metadata-only work-item kinds (project, issue type, status,
// workflow, field metadata, warnings, transitions) never trigger: the read
// model does not read them.
func BuildReadModelReducerIntent(
	scopeID string,
	generationID string,
	lookup projectorintent.FactLookup,
) (projectorintent.ReducerIntent, bool) {
	envelope, ok := lookup.FirstAcrossKinds(
		func(facts.Envelope) bool { return true },
		facts.WorkItemRecordFactKind,
		facts.WorkItemExternalLinkFactKind,
	)
	if !ok {
		return projectorintent.ReducerIntent{}, false
	}
	return projectorintent.ReducerIntent{
		ScopeID:      scopeID,
		GenerationID: generationID,
		Domain:       reducer.DomainWorkItemReadModel,
		EntityKey:    "work_item_read_model:" + scopeID,
		Reason:       "work item facts observed",
		FactID:       envelope.FactID,
		SourceSystem: projectorintent.SourceSystem(envelope),
	}, true
}
