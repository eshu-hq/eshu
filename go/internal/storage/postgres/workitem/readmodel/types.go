// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package readmodel

import (
	"time"

	"github.com/eshu-hq/eshu/go/internal/storage/postgres/fenced"
)

// Table is the read-model table this package writes.
const Table = "work_items_current"

// Key identifies one work item row inside a scope: the collector's own
// identity for a work_item.record fact.
type Key struct {
	Provider           string
	ProviderWorkItemID string
}

// IssueLink is one Jira issue link the record reported, stored in the
// issue_links JSONB column.
type IssueLink struct {
	LinkType          string `json:"link_type,omitempty"`
	Direction         string `json:"direction,omitempty"`
	TargetWorkItemKey string `json:"target_work_item_key,omitempty"`
	TargetSummary     string `json:"target_summary,omitempty"`
}

// ExternalLink is one remote link (development panel or remote-link API)
// attached to the work item, stored in the external_links JSONB column. Only
// sanitized URLs are stored; a raw remote-link URL the collector redacted is
// never written.
type ExternalLink struct {
	ApplicationName    string `json:"application_name,omitempty"`
	ApplicationType    string `json:"application_type,omitempty"`
	Relationship       string `json:"relationship,omitempty"`
	Title              string `json:"title,omitempty"`
	SanitizedURL       string `json:"sanitized_url,omitempty"`
	LinkedRepositoryID string `json:"linked_repository_id,omitempty"`
	RepositoryURL      string `json:"repository_url,omitempty"`
	CommitSHA          string `json:"commit_sha,omitempty"`
	BranchName         string `json:"branch_name,omitempty"`
	PullRequestURL     string `json:"pull_request_url,omitempty"`
	LinkSource         string `json:"link_source,omitempty"`
	// URLFingerprint is the link's tracking fingerprint (#12263):
	// "sha256:" + hex(sha256(sanitized URL)), computed from SanitizedURL when
	// it is set and otherwise the collector's own url_fingerprint. It is a
	// one-way hash, never the URL itself. The graph TRACKED_BY bridge joins it
	// to an Incident's sanitized URL fingerprint.
	URLFingerprint string `json:"url_fingerprint,omitempty"`
}

// WorkItem is one work_items_current row. Fence is the source
// work_item.record fact's fence; an empty Fence.GenerationID means the
// write's own generation. CreatedAt, UpdatedAt, and ResolvedAt are provider
// times; nil stores NULL. Assignee and reporter identity are deliberately
// absent.
type WorkItem struct {
	fenced.Fence
	Key
	WorkItemKey         string
	FactID              string
	ProjectKey          string
	ProjectName         string
	IssueType           string
	Status              string
	Priority            string
	Resolution          string
	Summary             string
	SourceURL           string
	ParentKey           string
	EpicKey             string
	SprintName          string
	SprintState         string
	Labels              []string
	Components          []string
	FixVersions         []string
	SubtaskKeys         []string
	IssueLinks          []IssueLink
	LinkedRepositoryIDs []string
	ExternalLinks       []ExternalLink
	CreatedAt           *time.Time
	UpdatedAt           *time.Time
	ResolvedAt          *time.Time
}

// CurrentItem is one stored work_items_current row read back with its scope.
// The embedded WorkItem carries the stored row's own fence, so a graph
// projection from it writes exactly the winning row.
type CurrentItem struct {
	ScopeID string
	WorkItem
}

// Deletion removes one row on tombstone evidence. The row is removed only
// when Fence outranks or equals the stored row's fence.
type Deletion struct {
	fenced.Fence
	Key
}

// Write is one scope generation's work item changes. The Jira collector is
// incremental, so a write carries only the items that changed: the store
// upserts and deletes on tombstones and never prunes absent rows.
type Write struct {
	ScopeID      string
	GenerationID string
	Items        []WorkItem
	Deletions    []Deletion
}

// Result reports what one Write changed. Superseded means the scope's active
// generation moved on, so nothing was written and every item counts as
// StaleSkipped.
type Result struct {
	Superseded   bool
	Upserted     int64
	StaleSkipped int64
	Deleted      int64
}
