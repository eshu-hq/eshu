// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package edgetype

// Work item and documentation graph relationship types (#12263). They connect
// the WorkItem and DocumentationSection node labels to Repository, Incident,
// and other WorkItem nodes. Every edge is written only
// from an exact, reported join key; an absent or ambiguous anchor writes
// nothing.
const (
	// LinkedToRepo is the "LINKED_TO_REPO" graph relationship type from a
	// WorkItem to a Repository its development panel or remote links name by
	// exact canonical repository id.
	LinkedToRepo EdgeType = "LINKED_TO_REPO"
	// ChildOf is the "CHILD_OF" graph relationship type from a WorkItem to the
	// WorkItem its parent_key names in the same scope and provider.
	ChildOf EdgeType = "CHILD_OF"
	// Blocks is the "BLOCKS" graph relationship type from the blocking
	// WorkItem to the blocked WorkItem of a Jira "Blocks" issue link. Inward
	// and outward reports normalize to this one direction.
	Blocks EdgeType = "BLOCKS"
	// RelatesTo is the "RELATES_TO" graph relationship type between two
	// WorkItems of a Jira "Relates" issue link, written once per pair from the
	// lexically smaller work item key.
	RelatesTo EdgeType = "RELATES_TO"
	// TrackedBy is the "TRACKED_BY" graph relationship type from an Incident
	// to the WorkItem whose external link names the incident's exact
	// sanitized URL fingerprint.
	TrackedBy EdgeType = "TRACKED_BY"
	// DocumentsRepo is the "DOCUMENTS_REPO" graph relationship type from a
	// DocumentationSection or DocumentationDocument to the Repository an
	// exact documentation link or mention names.
	DocumentsRepo EdgeType = "DOCUMENTS_REPO"
	// ReferencesWorkItem is the "REFERENCES_WORK_ITEM" graph relationship type
	// from a DocumentationDocument to the WorkItem an exact, unambiguous
	// structured work-item link names.
	ReferencesWorkItem EdgeType = "REFERENCES_WORK_ITEM"
)
