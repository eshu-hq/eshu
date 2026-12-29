// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package overlay

import (
	"strings"
	"testing"
)

func sampleActiveQuery(extra string) string {
	return `
SELECT fact.fact_id
FROM fact_records AS fact
JOIN ingestion_scopes AS scope
  ON scope.scope_id = fact.scope_id
 AND scope.active_generation_id = fact.generation_id
JOIN scope_generations AS generation
  ON generation.scope_id = fact.scope_id
 AND generation.generation_id = fact.generation_id
WHERE fact.fact_kind = 'file'
  AND generation.status = 'active'
` + extra
}

func TestDeriveBaseQuerySuccessAndFailures(t *testing.T) {
	t.Parallel()

	derived, err := DeriveBaseQuery(sampleActiveQuery("AND fact.scope_id = $1"), 2)
	if err != nil {
		t.Fatalf("DeriveBaseQuery() error = %v", err)
	}
	if strings.Contains(derived, ActiveScopeJoin) || strings.Contains(derived, ActiveGeneration) {
		t.Fatalf("derived query still contains active fragments:\n%s", derived)
	}
	if !strings.Contains(derived, BaseJoin) || !strings.Contains(derived, BaseFull(2)) {
		t.Fatalf("derived query missing base join/predicate:\n%s", derived)
	}

	// Two-branch UNION ALL rewrites both branches.
	twoBranch := sampleActiveQuery("") + "UNION ALL\n" + sampleActiveQuery("")
	derivedTwo, err := DeriveBaseQuery(twoBranch, 3)
	if err != nil {
		t.Fatalf("two-branch DeriveBaseQuery() error = %v", err)
	}
	if strings.Count(derivedTwo, BaseJoin) != 2 || strings.Count(derivedTwo, BaseFull(3)) != 2 {
		t.Fatalf("expected 2 rewritten branches:\n%s", derivedTwo)
	}

	// Fail-closed shapes.
	cases := []struct {
		name  string
		sql   string
		param int
	}{
		{"zero branches", "SELECT 1 FROM other_table", 1},
		{"missing scope join", strings.ReplaceAll(sampleActiveQuery(""), ActiveScopeJoin, ""), 1},
		{"missing active gen", strings.ReplaceAll(sampleActiveQuery(""), ActiveGeneration, ""), 1},
		{"invalid param zero", sampleActiveQuery(""), 0},
		{"invalid param neg", sampleActiveQuery(""), -1},
		{"placeholder bound", sampleActiveQuery("AND fact.scope_id = $2"), 2},
		{"active_delta collision", sampleActiveQuery("AND active_delta.id = $1"), 2},
	}
	for _, tc := range cases {
		if _, err := DeriveBaseQuery(tc.sql, tc.param); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestCountFactBranchesPlaceholderAndIdentifierByte(t *testing.T) {
	t.Parallel()

	text := "FROM fact_records AS fact JOIN fact_records AS fact_row ON true JOIN xfact_records AS fact ON true JOIN fact_records AS fact ON true"
	if got := CountFactBranches(text); got != 2 {
		t.Fatalf("CountFactBranches = %d, want 2", got)
	}
	if PlaceholderUsed("WHERE a = $10", 1) {
		t.Fatal("PlaceholderUsed($1) must not match $10")
	}
	if !PlaceholderUsed("WHERE a = $10 AND b = $1", 1) {
		t.Fatal("PlaceholderUsed($1) must match standalone $1")
	}
	if !PlaceholderUsed("WHERE a = $10", 10) {
		t.Fatal("PlaceholderUsed($10) must match $10")
	}
	for _, b := range []byte{'_', '0', '9', 'a', 'z', 'A', 'Z'} {
		if !IsSQLIdentifierByte(b) {
			t.Errorf("IsSQLIdentifierByte(%q) = false, want true", b)
		}
	}
	for _, b := range []byte{' ', '.', ',', '\n', '-', '$', '(', ')'} {
		if IsSQLIdentifierByte(b) {
			t.Errorf("IsSQLIdentifierByte(%q) = true, want false", b)
		}
	}
}
