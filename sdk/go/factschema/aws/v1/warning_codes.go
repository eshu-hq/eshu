// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Canonical WarningKind and ErrorClass values carried on aws_warning Warning
// payloads. These constants are additive vocabulary tokens and do not narrow
// or alter the aws_warning JSON schema.
const (
	// WarningKindPermissionDenied marks a collector warning emitted when an
	// AWS API read is denied by IAM or SCP policy.
	WarningKindPermissionDenied = "permission_denied"
	// WarningKindLoaderFailed marks a collector warning emitted when a service
	// loader fails for a non-permission error.
	WarningKindLoaderFailed = "loader_failed"
	// WarningKindServiceSkipped marks a collector warning emitted when a
	// configured service is skipped during collection.
	WarningKindServiceSkipped = "service_skipped"

	// ErrorClassAccessDenied classifies an AWS AccessDenied / Unauthorized error.
	ErrorClassAccessDenied = "access_denied"
	// ErrorClassPermissionDenied classifies a permission-denied error.
	ErrorClassPermissionDenied = "permission_denied"
	// ErrorClassThrottled classifies an AWS API throttling / rate-limit error.
	ErrorClassThrottled = "throttled"
	// ErrorClassNotFound classifies a missing-resource or not-found error.
	ErrorClassNotFound = "not_found"
	// ErrorClassNetworkTimeout classifies a network or request timeout error.
	ErrorClassNetworkTimeout = "network_timeout"
	// ErrorClassLoaderError classifies a generic service loader failure.
	ErrorClassLoaderError = "loader_error"
)
