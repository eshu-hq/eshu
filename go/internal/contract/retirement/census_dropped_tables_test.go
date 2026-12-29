// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"
)

// Migration 559 dropped the retired webhook trigger tables, so neither
// census may carry a disposition for them: a stale entry would make a
// retirement plan delete from (or keep) a table the schema no longer
// has. Neighbouring kept tables must stay classified. This mirrors the
// alias-level assertion in internal/reducer/retirement against the
// Layer 0 census tables that now own the data.
func TestCensusExcludesDroppedWebhookTriggerTables(t *testing.T) {
	t.Parallel()

	dropped := []string{
		"aws_freshness_triggers",
		"gcp_freshness_triggers",
		"incident_freshness_triggers",
		"cicd_actions_deliveries",
	}
	standalone := StandaloneScopeTableDispositions()
	explicit := make(map[string]struct{})
	for _, table := range StandaloneExplicitDeleteTables() {
		explicit[table] = struct{}{}
	}
	for _, table := range dropped {
		if _, ok := RetireTableDispositionFor(table); ok {
			t.Errorf("RetireTableDispositions still carries dropped table %q", table)
		}
		if _, ok := standalone[table]; ok {
			t.Errorf("StandaloneScopeTableDispositions still carries dropped table %q", table)
		}
		if _, ok := explicit[table]; ok {
			t.Errorf("StandaloneExplicitDeleteTables still carries dropped table %q", table)
		}
	}
	entry, ok := RetireTableDispositionFor("cicd_run_watermarks")
	if !ok || entry.Disposition != "kept" {
		t.Fatalf("cicd_run_watermarks disposition = (%+v, %v), want kept neighbour retained", entry, ok)
	}
	if _, ok := standalone["cicd_run_watermarks"]; !ok {
		t.Fatal("standalone census lost the kept cicd_run_watermarks neighbour")
	}
}

// TestCensusKubernetesOwnershipCitesCurrent003 pins the Wave 2A squash
// rename: the census reason must cite the shipped 003 migration file
// (renamed from 558), not the retired pre-squash path.
func TestCensusKubernetesOwnershipCitesCurrent003(t *testing.T) {
	t.Parallel()

	entry, ok := RetireTableDispositionFor("kubernetes_live_object_ownership_current")
	if !ok {
		t.Fatal("census lacks kubernetes_live_object_ownership_current entry")
	}
	if !strings.Contains(entry.Reason, "003_kubernetes_live_object_ownership_current.sql") {
		t.Fatalf("census reason = %q, want 003 migration citation", entry.Reason)
	}
	if strings.Contains(entry.Reason, "558_kubernetes") {
		t.Fatalf("census reason still cites retired 558 path: %q", entry.Reason)
	}
}
