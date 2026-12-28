// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import (
	"github.com/eshu-hq/eshu/go/internal/contract/truth"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// DomainDefinition returns the work_item_read_model domain definition
// without a handler; the reducer defaults attach one when the fact loader and
// the work_items_current store are both wired.
func DomainDefinition() reducercontract.DomainDefinition {
	return reducercontract.DomainDefinition{
		Domain:  reducercontract.DomainWorkItemReadModel,
		Summary: "project committed Jira work item records and external links into the work_items_current read model",
		Ownership: reducercontract.OwnershipShape{
			CrossSource:    true,
			CrossScope:     true,
			CanonicalWrite: true,
		},
		TruthContract: truth.Contract{
			CanonicalKind: "work_item_read_model",
			SourceLayers:  []truth.Layer{truth.LayerObservedResource},
		},
	}
}
