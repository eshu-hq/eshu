// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package mcp

import "testing"

func TestAWSWarningRemovedFromUnconsumedDisclosureLedger(t *testing.T) {
	t.Parallel()

	if isKindDisclosed("aws_warning") {
		t.Fatal(`isKindDisclosed("aws_warning") = true, want false after Postgres status/generation readback landed`)
	}
	if _, ok := grandfatheredUnconsumedKinds["aws_warning"]; ok {
		t.Fatal(`grandfatheredUnconsumedKinds still contains "aws_warning"`)
	}
	for _, entry := range kindDisclosureEntries {
		if entry.Kind == "aws_warning" {
			t.Fatalf("kindDisclosureEntries still contains aws_warning: %+v", entry)
		}
	}
	// Positive control: unconsumed sibling stays disclosed so the negative assertion is not vacuous.
	if !isKindDisclosed("aws_tag_observation") {
		t.Fatal(`isKindDisclosed("aws_tag_observation") = false, want true`)
	}
}
