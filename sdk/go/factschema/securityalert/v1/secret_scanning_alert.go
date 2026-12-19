// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed enum members for SecretScanningAlert.Validity. The JSON Schema and
// the decode seam constrain the field to exactly these values (or null).
const (
	// SecretValidityActive marks a secret the provider confirmed is live.
	SecretValidityActive = "active"
	// SecretValidityInactive marks a secret the provider confirmed is no
	// longer live.
	SecretValidityInactive = "inactive"
	// SecretValidityUnknown marks a secret whose liveness the provider could
	// not determine.
	SecretValidityUnknown = "unknown"
)

// KnownSecretValidities lists every SecretScanningAlert.Validity member.
var KnownSecretValidities = []string{
	SecretValidityActive,
	SecretValidityInactive,
	SecretValidityUnknown,
}

// Closed enum members for SecretScanningAlert.Resolution, matching GitHub's
// secret scanning alert resolution values.
const (
	// SecretResolutionFalsePositive marks a match that is not a secret.
	SecretResolutionFalsePositive = "false_positive"
	// SecretResolutionWontFix marks an accepted, unremediated secret.
	SecretResolutionWontFix = "wont_fix"
	// SecretResolutionRevoked marks a secret that was revoked.
	SecretResolutionRevoked = "revoked"
	// SecretResolutionUsedInTests marks a secret used only in tests.
	SecretResolutionUsedInTests = "used_in_tests"
	// SecretResolutionPatternDeleted marks an alert closed because its
	// custom pattern was deleted.
	SecretResolutionPatternDeleted = "pattern_deleted"
	// SecretResolutionPatternEdited marks an alert closed because its custom
	// pattern was edited.
	SecretResolutionPatternEdited = "pattern_edited"
)

// KnownSecretResolutions lists every SecretScanningAlert.Resolution member.
var KnownSecretResolutions = []string{
	SecretResolutionFalsePositive,
	SecretResolutionWontFix,
	SecretResolutionRevoked,
	SecretResolutionUsedInTests,
	SecretResolutionPatternDeleted,
	SecretResolutionPatternEdited,
}

// SecretScanningAlert is the schema-version-1 typed payload for the
// "security_alert.secret_scanning_alert" fact kind: one repository-scoped
// leaked-credential alert reported by a secret scanning provider (for example
// GitHub secret scanning). It is provider source evidence, not graph truth.
//
// SECURITY INVARIANT: this contract is metadata only. No field can carry the
// raw secret value, a snippet of the matched content, or free text that could
// quote it. There is no secret, secret_value, raw_secret, match, snippet,
// token, or resolution_comment field, and no open map or nested object a
// value could hide in. DecodeSecurityAlertSecretScanningAlert enforces this
// as a closed key set: any payload key the struct does not declare
// dead-letters as input_invalid, so a collector that forwards the provider's
// raw "secret" field cannot get it past the decode seam. The JSON Schema stays
// open at the top level only because the collector conformance validator
// refuses closed objects; it declares no raw-secret property.
//
// RepositoryID and SecretType are required, and decode rejects a blank or
// whitespace-only value for either. The repository identity fields follow
// RepositoryAlert's conventions plus provider_repository_id. The location
// fields describe the alert's first reported location.
type SecretScanningAlert struct {
	// RepositoryID is the canonical repository identifier the alert belongs
	// to. Required.
	RepositoryID string `json:"repository_id"`

	// SecretType is the provider's secret type slug (for example
	// "github_personal_access_token"). It names the detector, never the
	// secret. Required.
	SecretType string `json:"secret_type"`

	// Provider names the alert source (for example
	// "github_secret_scanning"). Optional.
	Provider *string `json:"provider,omitempty"`

	// ProviderRepositoryID is the raw provider-level repository locator.
	// Optional.
	ProviderRepositoryID *string `json:"provider_repository_id,omitempty"`

	// RepositoryName is the human-readable repository name. Optional.
	RepositoryName *string `json:"repository_name,omitempty"`

	// ProviderAlertID is the provider-stable alert identifier. Optional.
	ProviderAlertID *string `json:"provider_alert_id,omitempty"`

	// ProviderAlertNumber is the provider's numeric alert identifier.
	// Optional.
	ProviderAlertNumber *int64 `json:"provider_alert_number,omitempty"`

	// ProviderState is the provider-reported alert state ("open",
	// "resolved"). Optional, free string like RepositoryAlert.ProviderState.
	ProviderState *string `json:"provider_state,omitempty"`

	// SecretTypeDisplayName is the provider's human-readable detector name
	// (for example "GitHub Personal Access Token"). Optional.
	SecretTypeDisplayName *string `json:"secret_type_display_name,omitempty"`

	// Validity is the provider's liveness verdict: "active", "inactive", or
	// "unknown". Optional; any other value dead-letters.
	Validity *string `json:"validity,omitempty" jsonschema:"enum=active,enum=inactive,enum=unknown"`

	// Resolution is the provider's closed resolution reason (see
	// KnownSecretResolutions). Optional; any other value dead-letters. The
	// free-text resolution comment is deliberately not modeled.
	Resolution *string `json:"resolution,omitempty" jsonschema:"enum=false_positive,enum=wont_fix,enum=revoked,enum=used_in_tests,enum=pattern_deleted,enum=pattern_edited"`

	// PushProtectionBypassed reports whether a push protection block was
	// bypassed to commit the secret. Optional.
	PushProtectionBypassed *bool `json:"push_protection_bypassed,omitempty"`

	// PubliclyLeaked reports whether the provider also detected the secret
	// in a public location. Optional.
	PubliclyLeaked *bool `json:"publicly_leaked,omitempty"`

	// MultiRepo reports whether the provider detected the same secret in
	// more than one repository. Optional.
	MultiRepo *bool `json:"multi_repo,omitempty"`

	// LocationType is the kind of location the secret was found in (GitHub:
	// "commit", "wiki_commit", "issue_body", "pull_request_comment", ...).
	// Optional.
	LocationType *string `json:"location_type,omitempty"`

	// CommitSHA is the commit the secret was found in, for commit
	// locations. Optional.
	CommitSHA *string `json:"commit_sha,omitempty"`

	// FilePath is the repository-relative file path of a commit location.
	// Optional.
	FilePath *string `json:"file_path,omitempty"`

	// StartLine is the 1-based first line of the location. Optional.
	StartLine *int64 `json:"start_line,omitempty"`

	// EndLine is the 1-based last line of the location. Optional.
	EndLine *int64 `json:"end_line,omitempty"`

	// StartColumn is the 1-based first column of the location. Optional.
	StartColumn *int64 `json:"start_column,omitempty"`

	// EndColumn is the 1-based end column of the location. Optional.
	EndColumn *int64 `json:"end_column,omitempty"`

	// SourceURL is the provider's alert URL with credentials and query
	// string removed by the collector. Optional.
	SourceURL *string `json:"source_url,omitempty"`

	// CreatedAt is the alert creation timestamp (RFC 3339). Optional.
	CreatedAt *string `json:"created_at,omitempty"`

	// UpdatedAt is the alert last-updated timestamp (RFC 3339). Optional.
	UpdatedAt *string `json:"updated_at,omitempty"`

	// ResolvedAt is the alert resolution timestamp (RFC 3339). Optional.
	ResolvedAt *string `json:"resolved_at,omitempty"`

	// SourceFreshness is the collector's freshness classification for the
	// alert's coverage ("active", "partial", ...). Optional, mirroring
	// RepositoryAlert.SourceFreshness verbatim (#12785). These coverage
	// fields are collector bookkeeping scalars and counters; none can carry
	// a secret value, and the closed-key decode now admits exactly them.
	SourceFreshness *string `json:"source_freshness,omitempty"`

	// CollectionCoverageState is the collector's coverage-completeness state
	// ("complete", "incomplete"). Optional, mirroring
	// RepositoryAlert.CollectionCoverageState verbatim (#12785).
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

	// CollectionIncompleteReasons lists why coverage was incomplete. The
	// reasons are collector-generated labels, never provider free text.
	// Optional, mirroring RepositoryAlert.CollectionIncompleteReasons
	// verbatim.
	CollectionIncompleteReasons []string `json:"collection_incomplete_reasons,omitempty"`

	// CorrelationAnchors lists durable non-empty identity anchors. Collectors
	// must not put a secret value here. Optional.
	CorrelationAnchors []string `json:"correlation_anchors,omitempty"`

	// CollectorInstanceID is the collector boundary token. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
