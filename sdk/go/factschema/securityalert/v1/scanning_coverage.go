// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed enum members for ScanningCoverage.AlertKind. The JSON Schema and the
// decode seam constrain alert_kind to exactly these scanning alert families.
const (
	// ScanningAlertKindCodeScanning identifies code-scanning coverage verdicts.
	ScanningAlertKindCodeScanning = "code_scanning"
	// ScanningAlertKindSecretScanning identifies secret-scanning coverage verdicts.
	ScanningAlertKindSecretScanning = "secret_scanning"
)

// KnownScanningAlertKinds lists every ScanningCoverage.AlertKind member.
var KnownScanningAlertKinds = []string{
	ScanningAlertKindCodeScanning,
	ScanningAlertKindSecretScanning,
}

// Closed enum members for ScanningCoverage.CollectionCoverageState.
const (
	// ScanningCoverageStateComplete marks a proven-complete collection pass for
	// the (alert_kind, provider) surface within the generation.
	ScanningCoverageStateComplete = "complete"
	// ScanningCoverageStateIncomplete marks an unavailable, truncated, or
	// otherwise incomplete collection pass that must not sweep prior alerts.
	ScanningCoverageStateIncomplete = "incomplete"
)

// KnownScanningCoverageStates lists every ScanningCoverage.CollectionCoverageState member.
var KnownScanningCoverageStates = []string{
	ScanningCoverageStateComplete,
	ScanningCoverageStateIncomplete,
}

// ScanningCoverage is the schema-version-1 typed payload for the
// "security_alert.scanning_coverage" fact kind: one per-(alert_kind, provider)
// collection coverage verdict emitted by a security-alerts collector for a
// generation (eshu-hq/eshu#13065).
//
// It carries a replay-deterministic completeness verdict even when zero alerts
// were emitted for that surface (either on a literal zero-alert generation or
// on a mixed generation where one scanning surface returned alerts and the
// other returned a proven-complete zero).
//
// SECURITY INVARIANT: this contract is metadata only. No field can carry raw
// secrets, snippets, or free-text provider errors, and no open map or nested
// object is declared. DecodeSecurityAlertScanningCoverage enforces a closed
// root key set on schema major 1.
type ScanningCoverage struct {
	// AlertKind names the scanning alert surface covered by this verdict:
	// "code_scanning" or "secret_scanning". Required.
	AlertKind string `json:"alert_kind" jsonschema:"enum=code_scanning,enum=secret_scanning"`

	// Provider names the alert source (for example "github_code_scanning" or
	// "github_secret_scanning") and matches emitted alert facts' provider
	// value. Required.
	Provider string `json:"provider"`

	// CollectionCoverageState reports whether the surface read completed
	// ("complete") or was unavailable/truncated/incomplete ("incomplete").
	// Required.
	CollectionCoverageState string `json:"collection_coverage_state" jsonschema:"enum=complete,enum=incomplete"`

	// CollectionTruncated reports whether provider pagination or fan-out
	// truncated the surface read. Required (explicit true or false).
	CollectionTruncated bool `json:"collection_truncated"`

	// CollectionPagesFetched reports how many provider pages were fetched for
	// this surface during the generation. Optional.
	CollectionPagesFetched *int64 `json:"collection_pages_fetched,omitempty"`

	// CollectionStateFilter records the state filter passed to the provider
	// API (for example "all"). Optional.
	CollectionStateFilter *string `json:"collection_state_filter,omitempty"`

	// CollectionIncompleteReasons lists bounded machine-readable reason codes
	// explaining why coverage is incomplete (for example
	// "code_scanning_unavailable"). Optional.
	CollectionIncompleteReasons []string `json:"collection_incomplete_reasons,omitempty"`

	// SourceFreshness records the collector's freshness classification
	// ("active" or "partial"). Optional.
	SourceFreshness *string `json:"source_freshness,omitempty"`

	// AlertCount records the non-negative count of alert facts emitted for
	// this (alert_kind, provider) surface in the generation. Optional.
	AlertCount *int64 `json:"alert_count,omitempty"`

	// CollectorInstanceID identifies the collector instance that produced the
	// coverage verdict. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
