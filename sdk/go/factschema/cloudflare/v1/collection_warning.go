// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// CollectionWarning is the schema-version-1 payload for the
// "cloudflare_collection_warning" fact kind. It records degraded collection
// coverage (permission denial, plan limitation, rate limit, or truncated
// listing) without exposing credentials or raw API error payloads.
type CollectionWarning struct {
	// AccountID is the Cloudflare account identifier where collection ran.
	AccountID string `json:"account_id"`
	// WarningKind classifies the collection degradation (for example
	// "permission_denied", "plan_unavailable", "rate_limited", "truncated").
	WarningKind string `json:"warning_kind"`
	// Outcome summarizes the collection impact (for example "partial", "skipped").
	Outcome string `json:"outcome"`

	// ZoneID is the optional zone identifier when the warning is zone-scoped.
	ZoneID *string `json:"zone_id,omitempty"`
	// Endpoint is the optional sanitized Cloudflare API endpoint path that
	// produced the warning (without query tokens or secrets).
	Endpoint *string `json:"endpoint,omitempty"`
	// HTTPStatus is the optional HTTP status code returned by Cloudflare.
	HTTPStatus *int32 `json:"http_status,omitempty"`
	// Reason is the optional sanitized, bounded human-readable explanation.
	Reason *string `json:"reason,omitempty"`
	// Retryable reports whether retrying the collection may succeed later.
	Retryable *bool `json:"retryable,omitempty"`
	// HiddenCount is the optional count of records omitted or unreadable due to
	// pagination caps or permission boundaries.
	HiddenCount *int64 `json:"hidden_count,omitempty"`
}
