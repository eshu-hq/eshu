// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// CodeScanningAlert is the schema-version-1 typed payload for the
// "security_alert.code_scanning_alert" fact kind: one repository-scoped static
// analysis alert reported by a code scanning provider (for example GitHub code
// scanning fed by a CodeQL or third-party SARIF upload). Like RepositoryAlert
// it is provider source evidence, not graph truth: the alert's state is never
// itself promoted as canonical truth.
//
// The repository identity fields follow RepositoryAlert's conventions
// (repository_id, provider, provider_alert_id, provider_alert_number,
// provider_state, repository_name, source_url, the RFC 3339 timestamps,
// correlation_anchors, collector_instance_id), plus provider_repository_id
// matching the ci_cd_run family's raw provider locator.
//
// RepositoryID and RuleID are required. RepositoryID is the repository join
// anchor every security_alert kind shares; RuleID is the analysis rule the
// alert instantiates, which every code scanning provider reports on every
// alert. Decode also rejects a blank or whitespace-only value for either.
// Every other field is optional.
//
// The payload is metadata only. It carries no source snippet, no SARIF message
// text, and no dismissal comment, so code content and free-text reviewer notes
// cannot ride along with the alert.
type CodeScanningAlert struct {
	// RepositoryID is the canonical repository identifier the alert belongs
	// to. Required.
	RepositoryID string `json:"repository_id"`

	// RuleID is the analysis rule identifier (for example
	// "js/sql-injection"). Required.
	RuleID string `json:"rule_id"`

	// Provider names the alert source (for example "github_code_scanning").
	// Optional.
	Provider *string `json:"provider,omitempty"`

	// ProviderRepositoryID is the raw provider-level repository locator (for
	// example "github.com/eshu-hq/eshu"), kept as provenance beside the
	// canonical RepositoryID. Optional.
	ProviderRepositoryID *string `json:"provider_repository_id,omitempty"`

	// RepositoryName is the human-readable repository name. Optional.
	RepositoryName *string `json:"repository_name,omitempty"`

	// ProviderAlertID is the provider-stable alert identifier. Optional.
	ProviderAlertID *string `json:"provider_alert_id,omitempty"`

	// ProviderAlertNumber is the provider's numeric alert identifier.
	// Optional.
	ProviderAlertNumber *int64 `json:"provider_alert_number,omitempty"`

	// ProviderState is the provider-reported alert state ("open", "fixed",
	// "dismissed"). Optional, free string like RepositoryAlert.ProviderState.
	ProviderState *string `json:"provider_state,omitempty"`

	// RuleName is the rule's short display name. Optional.
	RuleName *string `json:"rule_name,omitempty"`

	// RuleSeverity is the rule's SARIF level ("error", "warning", "note",
	// "none"). Optional.
	RuleSeverity *string `json:"rule_severity,omitempty"`

	// Severity is the security severity label ("critical", "high",
	// "medium", "low"). Optional.
	Severity *string `json:"severity,omitempty"`

	// CWEs lists the CWE identifiers the rule is tagged with (for example
	// "CWE-89"). Optional.
	CWEs []string `json:"cwes,omitempty"`

	// ToolName is the analysis tool that produced the alert (for example
	// "CodeQL"). Optional.
	ToolName *string `json:"tool_name,omitempty"`

	// ToolVersion is the analysis tool's version. Optional.
	ToolVersion *string `json:"tool_version,omitempty"`

	// FilePath is the repository-relative path of the SARIF result's primary
	// physical location. Optional.
	FilePath *string `json:"file_path,omitempty"`

	// StartLine is the 1-based first line of the alert's location. Optional.
	StartLine *int64 `json:"start_line,omitempty"`

	// EndLine is the 1-based last line of the alert's location. Optional.
	EndLine *int64 `json:"end_line,omitempty"`

	// StartColumn is the 1-based first column, when the provider reports
	// one. Optional.
	StartColumn *int64 `json:"start_column,omitempty"`

	// EndColumn is the 1-based end column, when the provider reports one.
	// Optional.
	EndColumn *int64 `json:"end_column,omitempty"`

	// Ref is the git ref of the most recent analysis that reported the alert
	// (for example "refs/heads/main"). Optional.
	Ref *string `json:"ref,omitempty"`

	// CommitSHA is the commit of the most recent analysis that reported the
	// alert. Optional.
	CommitSHA *string `json:"commit_sha,omitempty"`

	// Category is the analysis category the provider groups uploads under.
	// Optional.
	Category *string `json:"category,omitempty"`

	// DismissedReason is the provider's closed dismissal reason (GitHub:
	// "false positive", "won't fix", "used in tests"). Optional. The
	// free-text dismissal comment is deliberately not modeled.
	DismissedReason *string `json:"dismissed_reason,omitempty"`

	// SourceURL is the provider's alert URL with credentials and query
	// string removed by the collector. Optional.
	SourceURL *string `json:"source_url,omitempty"`

	// CreatedAt is the alert creation timestamp (RFC 3339). Optional.
	CreatedAt *string `json:"created_at,omitempty"`

	// UpdatedAt is the alert last-updated timestamp (RFC 3339). Optional.
	UpdatedAt *string `json:"updated_at,omitempty"`

	// DismissedAt is the alert dismissal timestamp (RFC 3339). Optional.
	DismissedAt *string `json:"dismissed_at,omitempty"`

	// FixedAt is the alert fixed timestamp (RFC 3339). Optional.
	FixedAt *string `json:"fixed_at,omitempty"`

	// SourceFreshness is the collector's freshness classification for the
	// alert's coverage ("active", "partial", ...). Optional, mirroring
	// RepositoryAlert.SourceFreshness verbatim (#12785).
	SourceFreshness *string `json:"source_freshness,omitempty"`

	// CollectionCoverageState is the collector's coverage-completeness state
	// ("complete", "incomplete"). Optional, mirroring
	// RepositoryAlert.CollectionCoverageState verbatim (#12785). Only an
	// explicit "complete" stamp on every alert of a whole generation lets
	// the reducer sweep out-of-window rows; an absent stamp is an unstamped
	// legacy generation and never proves completeness.
	CollectionCoverageState *string `json:"collection_coverage_state,omitempty"`

	// CollectionTruncated reports whether provider paging was truncated.
	// Optional, mirroring RepositoryAlert.CollectionTruncated verbatim.
	CollectionTruncated *bool `json:"collection_truncated,omitempty"`

	// CollectionPagesFetched is the number of provider pages fetched.
	// Optional, mirroring RepositoryAlert.CollectionPagesFetched verbatim.
	CollectionPagesFetched *int64 `json:"collection_pages_fetched,omitempty"`

	// CollectionStateFilter is the provider alert state filter the collector
	// requested ("open", ...). Optional, mirroring
	// RepositoryAlert.CollectionStateFilter verbatim.
	CollectionStateFilter *string `json:"collection_state_filter,omitempty"`

	// CollectionIncompleteReasons lists why coverage was incomplete.
	// Optional, mirroring RepositoryAlert.CollectionIncompleteReasons
	// verbatim.
	CollectionIncompleteReasons []string `json:"collection_incomplete_reasons,omitempty"`

	// CorrelationAnchors lists durable non-empty identity anchors. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
