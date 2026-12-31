// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pgshared

import (
	"strings"
	"testing"
)

// TestRetentionHashIDPinsDigest pins the retention-event hashed identifier
// to independent SHA-256 digests of kind + NUL + value, so the retention
// writer and the changed-since reader can never drift apart.
func TestRetentionHashIDPinsDigest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind  string
		value string
		want  string
	}{
		{"scope", "scope-1", "79a4a35ec9774f530f2bb3c88e91a7dc7dbe73c53a8feadbe4ff0c8f7c68f780"},
		{"generation", "gen-9", "f0be9fd02da3f15cad8b032566c502257de6c0d633c62bc24153d60a2cdc9060"},
		{"", "", "6e340b9cffb37a989ca544e6bb780a2c78901d3fb33738768511a30617afa01d"},
	}
	for _, tc := range cases {
		if got := RetentionHashID(tc.kind, tc.value); got != tc.want {
			t.Errorf("RetentionHashID(%q, %q) = %q, want %q", tc.kind, tc.value, got, tc.want)
		}
	}
	if RetentionHashID("scope", "a") == RetentionHashID("generation", "a") {
		t.Error("RetentionHashID must separate kinds sharing one value")
	}
	if RetentionHashID("scope", "a") == RetentionHashID("scope", "b") {
		t.Error("RetentionHashID must separate values sharing one kind")
	}
}

// TestActiveFactWorkItemsFragmentsKeepStaleFilter pins the load-bearing
// fragments of the shared active fact-work-item filter: the materialized
// scope-state CTE, the stale-generation exclusion, and the live-lease
// visibility of claimed rows.
func TestActiveFactWorkItemsFragmentsKeepStaleFilter(t *testing.T) {
	t.Parallel()

	if !strings.Contains(ActiveFactWorkItemsScopeStateCTE, "active_fact_work_items_scope_state AS MATERIALIZED (") {
		t.Error("ActiveFactWorkItemsScopeStateCTE missing its materialized declaration")
	}
	if !strings.Contains(ActiveFactWorkItemsScopeStateCTE, "scope.scope_kind,") {
		t.Error("ActiveFactWorkItemsScopeStateCTE missing scope.scope_kind projection")
	}
	for _, want := range []string{
		"work.stage IN ('reducer', 'projector')",
		"work.status IN ('pending', 'retrying', 'failed', 'dead_letter')",
		"stale_generation.ingested_at < scope_state.active_ingested_at",
		"scope_state.active_generation_id IS NULL",
		"stale_generation.status = 'superseded'",
	} {
		if !strings.Contains(ActiveFactWorkItemsScopeJoinWhere, want) {
			t.Errorf("ActiveFactWorkItemsScopeJoinWhere missing %q", want)
		}
	}
	if !strings.Contains(ActiveFactWorkItemsCTE, ActiveFactWorkItemsScopeStateCTE) {
		t.Error("ActiveFactWorkItemsCTE must embed the scope-state CTE")
	}
	if !strings.Contains(ActiveFactWorkItemsCTE, ActiveFactWorkItemsScopeJoinWhere) {
		t.Error("ActiveFactWorkItemsCTE must embed the scope join filter")
	}
	if !strings.HasPrefix(ActiveFactWorkItemsFromWhere, "FROM fact_work_items AS work") {
		t.Errorf("ActiveFactWorkItemsFromWhere = %q", ActiveFactWorkItemsFromWhere)
	}
	if strings.Contains(ActiveFactWorkItemsPerRowCTE, "active_fact_work_items_scope_state") {
		t.Error("ActiveFactWorkItemsPerRowCTE must stay per-row, without materialized scope state")
	}
	if !strings.Contains(ActiveFactWorkItemsPerRowCTE, "LEFT JOIN scope_generations AS active_generation") {
		t.Error("ActiveFactWorkItemsPerRowCTE missing the per-row active generation join")
	}
}

// TestActiveCollectorScopesCTEKeepsFamilySet pins the collector family set
// and active-generation fence shared by the evidence summary writer and
// the status readiness read.
func TestActiveCollectorScopesCTEKeepsFamilySet(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"active_scopes AS (",
		"scope.active_generation_id IS NOT NULL",
		"'aws'",
		"'git'",
		"'vulnerability_intelligence'",
		"generation.status = 'active'",
	} {
		if !strings.Contains(ActiveCollectorScopesCTE, want) {
			t.Errorf("ActiveCollectorScopesCTE missing %q", want)
		}
	}
}

// TestAbandonedHistoricalFailedWorkItemsPredicateSQLPinsGuards pins the
// #13681 abandoned historical failed-generation work-item exclusion predicate:
// it applies only to unleased terminal failed/dead-letter rows on >7d
// never-activated failed generations with no live work on
// vulnerability_intelligence or strictly non-selected repository scopes.
func TestAbandonedHistoricalFailedWorkItemsPredicateSQLPinsGuards(t *testing.T) {
	t.Parallel()

	for _, want := range []string{
		"work.stage IN ('reducer', 'projector')",
		"work.status IN ('failed', 'dead_letter')",
		"scope_state.active_generation_id IS NULL",
		"stale_generation.status = 'failed'",
		"stale_generation.activated_at IS NULL",
		"stale_generation.ingested_at < $1::timestamptz - INTERVAL '7 days'",
		"scope_state.scope_kind = 'vulnerability_intelligence'",
		"scope_state.scope_kind = 'repository'",
		"AND sel.state <> 'selected'",
		"AND sel.state = 'selected'",
		"AND live.status IN ('pending', 'claimed', 'running', 'retrying')",
	} {
		if !strings.Contains(AbandonedHistoricalFailedWorkItemsPredicateSQL, want) {
			t.Errorf("AbandonedHistoricalFailedWorkItemsPredicateSQL missing %q", want)
		}
	}
}
