// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sharedintent

import (
	"testing"

	contractintent "github.com/eshu-hq/eshu/go/internal/contract/intent"
)

func TestLayer0SharedIntentWiring(t *testing.T) {
	if UnroutableReasonMissingRequiredField != contractintent.UnroutableReasonMissingRequiredField {
		t.Fatalf("alias mismatch for UnroutableReasonMissingRequiredField")
	}
	if RepoRefreshIntentType != contractintent.RepoRefreshIntentType {
		t.Fatalf("alias mismatch for RepoRefreshIntentType")
	}
	if UnusableDeltaScopeReason != contractintent.UnusableDeltaScopeReason {
		t.Fatalf("alias mismatch for UnusableDeltaScopeReason")
	}
	rows := MarkRowsRetractViaRefresh(nil)
	if len(rows) != 0 {
		t.Fatalf("MarkRowsRetractViaRefresh(nil) must be empty")
	}
}
