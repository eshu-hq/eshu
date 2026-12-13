// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// HeadCommit is the head commit metadata a provider reports on a run (GitHub:
// workflow_run.head_commit), added to Run by eshu-sdk#110. It is a nested
// shape, not a fact kind. It deliberately omits the commit message and the
// author and committer email addresses: the message is unbounded free text and
// the emails are personal data the correlation does not need. Every field is
// optional.
type HeadCommit struct {
	// SHA is the head commit SHA (GitHub: head_commit.id). Optional.
	SHA *string `json:"sha,omitempty"`

	// TreeID is the head commit's tree SHA. Optional.
	TreeID *string `json:"tree_id,omitempty"`

	// Timestamp is the head commit timestamp (RFC 3339). Optional.
	Timestamp *string `json:"timestamp,omitempty"`

	// AuthorName is the head commit author's display name. Optional.
	AuthorName *string `json:"author_name,omitempty"`

	// CommitterName is the head commit committer's display name. Optional.
	CommitterName *string `json:"committer_name,omitempty"`
}

// PullRequestRef is one pull request a provider associates with a run
// (GitHub: workflow_run.pull_requests[]), added to Run by eshu-sdk#110. It is a
// nested shape, not a fact kind. Every field is optional.
type PullRequestRef struct {
	// Number is the pull request number within its repository. Optional.
	Number *int64 `json:"number,omitempty"`

	// ProviderPullRequestID is the provider's own pull request identifier,
	// stringified. Optional.
	ProviderPullRequestID *string `json:"provider_pull_request_id,omitempty"`

	// URL is the pull request's provider URL, with credentials and query
	// string removed by the collector. Optional.
	URL *string `json:"url,omitempty"`

	// HeadRef is the pull request's head branch. Optional.
	HeadRef *string `json:"head_ref,omitempty"`

	// HeadSHA is the pull request's head commit SHA. Optional.
	HeadSHA *string `json:"head_sha,omitempty"`

	// BaseRef is the pull request's base branch. Optional.
	BaseRef *string `json:"base_ref,omitempty"`

	// BaseSHA is the pull request's base commit SHA. Optional.
	BaseSHA *string `json:"base_sha,omitempty"`
}

// ReferencedWorkflow is one reusable workflow a run called (GitHub:
// workflow_run.referenced_workflows[]), added to Run by eshu-sdk#110. It is a
// nested shape, not a fact kind. Every field is optional.
type ReferencedWorkflow struct {
	// Path is the called workflow's path, including the repository and ref
	// suffix GitHub reports (for example
	// "eshu-hq/shared/.github/workflows/build.yml@v1"). Optional.
	Path *string `json:"path,omitempty"`

	// SHA is the commit SHA the called workflow resolved to. Optional.
	SHA *string `json:"sha,omitempty"`

	// Ref is the git ref the called workflow was referenced by, when the
	// provider reports one. Optional.
	Ref *string `json:"ref,omitempty"`
}
