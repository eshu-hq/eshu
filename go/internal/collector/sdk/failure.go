// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sdk

// Version is the first-party collector SDK contract version.
const Version = "v0.1.0"

// FailureClass is a bounded workflow retry class safe for status rows,
// telemetry dimensions, and logs.
type FailureClass string

const (
	// FailureAuthDenied marks missing, invalid, or unauthorized credentials.
	FailureAuthDenied FailureClass = "auth_denied"
	// FailurePermissionHidden marks source data hidden by provider permissions.
	FailurePermissionHidden FailureClass = "permission_hidden"
	// FailureNotFound marks missing provider resources.
	FailureNotFound FailureClass = "not_found"
	// FailureDeleted marks provider resources that were removed or hidden by absence.
	FailureDeleted FailureClass = "deleted"
	// FailureArchived marks provider resources no longer active but still known.
	FailureArchived FailureClass = "archived"
	// FailureRateLimited marks provider throttling as retryable.
	FailureRateLimited FailureClass = "rate_limited"
	// FailureRetryable marks transient transport or provider failures.
	FailureRetryable FailureClass = "retryable"
	// FailureTerminal marks malformed input or non-retryable provider failures.
	FailureTerminal FailureClass = "terminal"
)
