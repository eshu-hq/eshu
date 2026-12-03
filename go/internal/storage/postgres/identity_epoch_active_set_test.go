// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package postgres

import (
	"strings"
	"testing"
)

// TestProbeIdentityEpochCountsActiveGenerationsOnly pins the #7805 and #12031
// contracts at the SQL-shape level: the epoch probe must restrict its rows to
// each scope's active generation via a direct JOIN (without the OR FALSE
// sublink pull-up blocker), so retention deletes of superseded-generation rows
// cannot move the epoch and PostgreSQL descends
// fact_records_identity_epoch_scope_gen_idx directly per active pair.
// TestIdentityEpochIgnoresSupersededGenerationRowsLive proves the behavior
// against real Postgres.
func TestProbeIdentityEpochCountsActiveGenerationsOnly(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"JOIN scope_generations AS generation",
		"scope.active_generation_id",
		"generation.status = 'active'",
		"JOIN fact_records AS fact",
		"fact.scope_id = scope.scope_id",
		"fact.generation_id = scope.active_generation_id",
	} {
		if !strings.Contains(probeIdentityEpochQuery, want) {
			t.Fatalf("epoch probe missing %q, so superseded generations still move the epoch or block index-seek pushdown:\n%s", want, probeIdentityEpochQuery)
		}
	}
	if strings.Contains(probeIdentityEpochQuery, "OR FALSE") {
		t.Fatalf("epoch probe carries OR FALSE, which blocks Nested Loop Index Only Scan pushdown on fact_records_identity_epoch_scope_gen_idx:\n%s", probeIdentityEpochQuery)
	}
}
