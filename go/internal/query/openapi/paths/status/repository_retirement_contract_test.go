// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package status

import (
	"strings"
	"testing"
)

// TestRepositoryRetirementOpenAPIContract pins the S5 handoff shape: the
// 202 outcome enum is exactly retiring and no blocked_* field remains.
func TestRepositoryRetirementOpenAPIContract(t *testing.T) {
	t.Parallel()

	if !strings.Contains(RepositoryRetirement, `"enum": ["retiring"]`) {
		t.Fatalf("202 outcome enum must be [retiring]:\n%s", RepositoryRetirement)
	}
	for _, stale := range []string{"blocked_reason", "blocked_detail", "blocking_statuses", `"completed"`, `"blocked"`} {
		if strings.Contains(RepositoryRetirement, stale) {
			t.Fatalf("fragment still carries %q after the S5 handoff", stale)
		}
	}
	if !strings.Contains(RepositoryRetirement, "reducer-hosted retirement runner") {
		t.Fatal("description must name the reducer runner handoff")
	}
}
