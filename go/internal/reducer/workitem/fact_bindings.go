// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package workitem

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// WorkItemHandleBinding declares this package's verified reducer consumption
// of Jira work item records and external links into work_items_current
// (#12262). Build-time metadata only.
var WorkItemHandleBinding = contract.Bind(contract.Binding{
	ID: "workitem/workitem_handle", FamilyID: "work_item",
	ReducerDir: "go/internal/reducer/workitem", Symbol: "Handle",
	Kinds: []string{"work_item.external_link", "work_item.record"},
})
