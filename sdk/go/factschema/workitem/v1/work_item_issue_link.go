// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// WorkItemIssueLink is one issue-to-issue link inside a work_item.record
// payload's "issue_links" array (eshu-hq/eshu-sdk#111). It is a nested
// struct, not a fact kind. Every field is optional, following the
// VaultACLPolicyRule precedent: the decode seam checks required keys only at
// the payload's top level, so an optional-only element keeps the schema and
// the decoder in agreement, and one incomplete link never fails the decode
// of the rest of the record.
type WorkItemIssueLink struct {
	// LinkType is the provider link type name (for example "Blocks",
	// "Relates", "Duplicate").
	LinkType *string `json:"link_type,omitempty"`

	// Direction is "inward" or "outward", relative to the record that
	// carries the link. The value set is documented, not schema-enforced.
	Direction *string `json:"direction,omitempty"`

	// TargetWorkItemKey is the key of the linked work item (for example
	// "OPS-130").
	TargetWorkItemKey *string `json:"target_work_item_key,omitempty"`

	// TargetSummary is the linked work item's summary.
	TargetSummary *string `json:"target_summary,omitempty"`
}
