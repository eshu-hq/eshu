// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"strings"
	"testing"
)

func TestPriorFailureSQLPreservesAliasAndFields(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		sql   string
		alias string
	}{
		{name: "stale", sql: PriorFailureStaleSQL, alias: "stale"},
		{name: "work", sql: PriorFailureWorkSQL, alias: "work"},
	} {
		for _, want := range []string{
			tc.alias + ".status IN ('failed', 'dead_letter')",
			tc.alias + ".failure_class",
			tc.alias + ".failure_message",
			tc.alias + ".failure_details",
			tc.alias + ".updated_at",
			"'prior_failure'",
			"ELSE '{}'::jsonb",
		} {
			if !strings.Contains(tc.sql, want) {
				t.Fatalf("%s prior-failure SQL missing %q:\n%s", tc.name, want, tc.sql)
			}
		}
	}
	if strings.ReplaceAll(PriorFailureStaleSQL, "stale.", "work.") != PriorFailureWorkSQL {
		t.Fatal("PriorFailureWorkSQL drifted from PriorFailureStaleSQL")
	}
}
