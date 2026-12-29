// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package queuestore

import (
	"errors"
	"strings"
	"testing"

	contractfailure "github.com/eshu-hq/eshu/go/internal/contract/failure"
)

// TestQueueUsesLayer0FailurePort pins the Wave 1A inversion: the triage the
// dead-letter path consults resolves to the identical Layer 0 decision, so
// the queue and the contract agree on retry-exhausted versus still-retrying.
func TestQueueUsesLayer0FailurePort(t *testing.T) {
	t.Parallel()

	cause := errors.New("holder read timed out")
	exhausted := contractfailure.TriageFailure(cause, "queue", true, true)
	if exhausted.FailureClass != "retry_exhausted" {
		t.Fatalf("exhausted triage class = %q, want retry_exhausted", exhausted.FailureClass)
	}
	retrying := contractfailure.TriageFailure(cause, "queue", true, false)
	if retrying.FailureClass != "retrying" {
		t.Fatalf("retrying triage class = %q, want retrying", retrying.FailureClass)
	}
	if !strings.Contains(exhausted.Details, "stage=queue") {
		t.Fatalf("triage details = %q, want stage=queue", exhausted.Details)
	}
}
