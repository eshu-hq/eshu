// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package contract

import "testing"

// TestSpanAWSCarryForwardName pins the AWS carry-forward span name that the
// trace reference docs and operator queries filter on.
func TestSpanAWSCarryForwardName(t *testing.T) {
	t.Parallel()

	if SpanAWSCarryForward != "collector.aws_carry_forward" {
		t.Fatalf("SpanAWSCarryForward = %q, want %q", SpanAWSCarryForward, "collector.aws_carry_forward")
	}
}
