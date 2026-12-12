// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package v1

// Closed outcome enum members for ServiceAttempt.Outcome. The JSON Schema and
// the decode seam constrain the field to exactly these three values.
const (
	// AttemptOutcomeSucceeded marks a service collection that completed. A
	// completed collection that observed nothing is still a success.
	AttemptOutcomeSucceeded = "succeeded"
	// AttemptOutcomeDegraded marks a service collection that completed only
	// in part, so its observations may be incomplete.
	AttemptOutcomeDegraded = "degraded"
	// AttemptOutcomeFailed marks a service collection that did not complete.
	AttemptOutcomeFailed = "failed"
)

// ServiceAttempt is the schema-version-1 typed payload for the
// "aws_service_attempt" fact kind: one service collection attempt for one
// account and region. It distinguishes "collected and found nothing" from
// "did not collect".
//
// The payload is deliberately minimal and deterministic. It carries no counts,
// attributes, or message, so typed-evidence digests stay stable across clean
// empty generations. Warning detail belongs on aws_warning.
type ServiceAttempt struct {
	// AccountID is the AWS account the attempt ran against. Required.
	AccountID string `json:"account_id"`

	// Region is the AWS region the attempt ran against. Required.
	Region string `json:"region"`

	// ServiceKind is the collector loader name, for example "guardduty",
	// "securityhub", or "inspector2". Required.
	ServiceKind string `json:"service_kind"`

	// Outcome is the closed attempt result: "succeeded", "degraded", or
	// "failed". Required.
	Outcome string `json:"outcome" jsonschema:"enum=succeeded,enum=degraded,enum=failed"`

	// CollectorInstanceID identifies the collector instance that made the
	// attempt. Optional.
	CollectorInstanceID *string `json:"collector_instance_id,omitempty"`
}
