// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package security

import (
	"errors"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

// TestDecodeSecurityFindingAWSWarningKeepsCauseChain pins that the decode
// wrapper keeps the contract error reachable, so a caller can still tell an
// unsupported schema major from a malformed payload.
func TestDecodeSecurityFindingAWSWarningKeepsCauseChain(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "w-major",
		FactKind:      cloud.AWSWarningFactKind,
		SchemaVersion: "99.0.0",
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": "guardduty",
			"warning_kind": "loader_failed",
			"error_class":  "throttled",
		},
	}
	_, err := decodeSecurityFindingAWSWarning(env)
	if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		t.Fatalf("decodeSecurityFindingAWSWarning() error = %v, want errors.Is ErrUnsupportedSchemaMajor", err)
	}

	env.SchemaVersion = "1.0.0"
	if _, err := decodeSecurityFindingAWSWarning(env); err != nil {
		t.Fatalf("decodeSecurityFindingAWSWarning() valid warning error = %v", err)
	}
}

func TestDecodeSecurityFindingAWSServiceAttemptKeepsCauseChain(t *testing.T) {
	t.Parallel()

	env := facts.Envelope{
		FactID:        "a-major",
		FactKind:      cloud.AWSServiceAttemptFactKind,
		SchemaVersion: "99.0.0",
		Payload: map[string]any{
			"account_id":   "123456789012",
			"region":       "us-east-1",
			"service_kind": "guardduty",
			"outcome":      "succeeded",
		},
	}
	_, err := decodeSecurityFindingAWSServiceAttempt(env)
	if !errors.Is(err, factschema.ErrUnsupportedSchemaMajor) {
		t.Fatalf("decodeSecurityFindingAWSServiceAttempt() error = %v, want errors.Is ErrUnsupportedSchemaMajor", err)
	}

	env.SchemaVersion = "1.0.0"
	if _, err := decodeSecurityFindingAWSServiceAttempt(env); err != nil {
		t.Fatalf("decodeSecurityFindingAWSServiceAttempt() valid attempt error = %v", err)
	}
}
