// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package backfill

import (
	"testing"

	contractdomain "github.com/eshu-hq/eshu/go/internal/contract/domain"
)

// TestBackfillUsesLayer0DomainPort pins the Wave 1A inversion: the ARN
// fingerprint values the reopen SQL embeds resolve to the identical Layer 0
// definitions, and the fingerprint is deterministic with the documented
// empty-snapshot sentinel.
func TestBackfillUsesLayer0DomainPort(t *testing.T) {
	t.Parallel()

	if contractdomain.EmptyARNInputFingerprint != "empty-arn-input" {
		t.Fatalf("EmptyARNInputFingerprint = %q", contractdomain.EmptyARNInputFingerprint)
	}
	if contractdomain.AWSRuntimeDriftLogicVersion != 2 {
		t.Fatalf("AWSRuntimeDriftLogicVersion = %d, want 2", contractdomain.AWSRuntimeDriftLogicVersion)
	}
	snapshot := map[string]string{"arn:aws:iam::123:role/a": "hash-a"}
	first, second := contractdomain.ComputeARNInputFingerprint(snapshot), contractdomain.ComputeARNInputFingerprint(snapshot)
	if first != second || first == "" || first == contractdomain.EmptyARNInputFingerprint {
		t.Fatalf("ComputeARNInputFingerprint not deterministic: %q vs %q", first, second)
	}
	if got := contractdomain.ComputeARNInputFingerprint(nil); got != contractdomain.EmptyARNInputFingerprint {
		t.Fatalf("ComputeARNInputFingerprint(nil) = %q, want empty sentinel %q", got, contractdomain.EmptyARNInputFingerprint)
	}
}
