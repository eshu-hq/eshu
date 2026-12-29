// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package retirement

import (
	"strings"
	"testing"
)

func TestStandaloneScopeTableDispositionsAreWellFormed(t *testing.T) {
	t.Parallel()

	dispositions := StandaloneScopeTableDispositions()
	if len(dispositions) == 0 {
		t.Fatal("standalone scope census table is empty")
	}
	valid := map[StandaloneDisposition]struct{}{
		StandaloneDispositionCascade:             {},
		StandaloneDispositionSidecarBeforeScope:  {},
		StandaloneDispositionExplicitBeforeScope: {},
		StandaloneDispositionExplicitAfterScope:  {},
		StandaloneDispositionReaped:              {},
		StandaloneDispositionKept:                {},
		StandaloneDispositionNotAKey:             {},
		StandaloneDispositionRepoOnly:            {},
	}
	for table, entry := range dispositions {
		if entry.Table != table {
			t.Errorf("key %q carries table %q", table, entry.Table)
		}
		if _, ok := valid[entry.Disposition]; !ok {
			t.Errorf("table %q has unknown standalone disposition %q", table, entry.Disposition)
		}
		if strings.TrimSpace(entry.Reason) == "" {
			t.Errorf("table %q has empty reason", table)
		}
		if entry.Disposition == StandaloneDispositionKept {
			lower := strings.ToLower(entry.Reason)
			for _, inverted := range []string{"not repository scopes", "not repo data", "not repository data"} {
				if strings.Contains(lower, inverted) {
					t.Errorf("kept table %q inherits inverted repository-only reason: %q", table, entry.Reason)
				}
			}
		}
		if _, ok := dispositions[table]; !ok {
			t.Errorf("dispositions[%q] missing", table)
		}
	}
}

func TestMapBaseDispositionToStandaloneFailsClosed(t *testing.T) {
	t.Parallel()

	for _, unmapped := range []string{"", "2b", "2e", "deferred", "future_code"} {
		if got := mapBaseDispositionToStandalone(unmapped); got != StandaloneDispositionUnknown {
			t.Errorf("mapBaseDispositionToStandalone(%q) = %q, want %q", unmapped, got, StandaloneDispositionUnknown)
		}
	}
}

func TestStandaloneScopeCensusKeyDispositions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		table string
		want  StandaloneDisposition
	}{
		{"scope_retirements", StandaloneDispositionKept},
		{"aws_scan_status", StandaloneDispositionKept},
		{"vulnerability_source_states", StandaloneDispositionKept},
		{"scanner_image_targets", StandaloneDispositionKept},
		{"shared_projection_intents", StandaloneDispositionExplicitBeforeScope},
		{"shared_projection_unroutable_intents", StandaloneDispositionExplicitBeforeScope},
		{"collector_generation_dead_letters", StandaloneDispositionExplicitBeforeScope},
		{"supply_chain_impact_write_admission", StandaloneDispositionExplicitBeforeScope},
		{"supply_chain_impact_asset_dirty_triggers", StandaloneDispositionExplicitBeforeScope},
		{"reducer_readiness_waits", StandaloneDispositionExplicitBeforeScope},
		{"reducer_waiting_items", StandaloneDispositionExplicitBeforeScope},
		{"service_materialization_generations", StandaloneDispositionExplicitBeforeScope},
		{"relationship_evidence_facts", StandaloneDispositionExplicitBeforeScope},
		{"relationship_candidates", StandaloneDispositionExplicitBeforeScope},
		{"workflow_work_items", StandaloneDispositionExplicitBeforeScope},
		{"collector_terminal_failure_acknowledgements", StandaloneDispositionExplicitBeforeScope},
		{"relationship_reference_candidate_keys", StandaloneDispositionSidecarBeforeScope},
		{"package_manifest_consumption_keys", StandaloneDispositionSidecarBeforeScope},
		{"package_registry_identity_keys", StandaloneDispositionSidecarBeforeScope},
		{"security_alert_reconciliation_keys", StandaloneDispositionSidecarBeforeScope},
		{"supply_chain_impact_scope_pass_state", StandaloneDispositionExplicitAfterScope},
		{"package_manifest_consumption_key_dirty_scopes", StandaloneDispositionExplicitAfterScope},
		{"relationship_generations", StandaloneDispositionExplicitAfterScope},
		{"vulnerability_source_state_packages", StandaloneDispositionExplicitAfterScope},
		{"sbom_components_current", StandaloneDispositionCascade},
		{"security_scanning_alerts_current", StandaloneDispositionCascade},
		{"security_scanning_alert_coverage_current", StandaloneDispositionCascade},
		{"config_state_drift_repo_reopen_pending", StandaloneDispositionCascade},
		{"content_files", StandaloneDispositionRepoOnly},
	}
	dispositions := StandaloneScopeTableDispositions()
	for _, tc := range cases {
		entry, ok := dispositions[tc.table]
		if !ok {
			t.Fatalf("missing standalone disposition for %q", tc.table)
		}
		if entry.Disposition != tc.want {
			t.Errorf("%s disposition = %q, want %q", tc.table, entry.Disposition, tc.want)
		}
	}

	snap, ok := dispositions["service_evidence_snapshots"]
	if !ok || !snap.InvisibleToScan {
		t.Fatalf("service_evidence_snapshots InvisibleToScan = %v (ok=%v), want true", snap.InvisibleToScan, ok)
	}
}

func TestStandaloneExplicitDeleteTablesIncludesBeforeAndAfter(t *testing.T) {
	t.Parallel()

	tables := StandaloneExplicitDeleteTables()
	got := make(map[string]struct{}, len(tables))
	for _, table := range tables {
		got[table] = struct{}{}
	}
	for _, want := range []string{"shared_projection_intents", "vulnerability_source_state_packages"} {
		if _, ok := got[want]; !ok {
			t.Errorf("StandaloneExplicitDeleteTables() missing %q", want)
		}
	}
	for _, exclude := range []string{"scope_retirements", "sbom_components_current", "content_files"} {
		if _, ok := got[exclude]; ok {
			t.Errorf("StandaloneExplicitDeleteTables() unexpectedly includes %q", exclude)
		}
	}
}

// mapBaseDispositionToStandalone mirrors the Layer 0 derivation's mapping for
// the fail-closed census test above; the Layer 0 copy is unexported.
func mapBaseDispositionToStandalone(base string) StandaloneDisposition {
	switch base {
	case "2d", "3", "3+count":
		return StandaloneDispositionCascade
	case "reaped":
		return StandaloneDispositionReaped
	case "kept":
		return StandaloneDispositionKept
	case "not_a_key":
		return StandaloneDispositionNotAKey
	default:
		return StandaloneDispositionUnknown
	}
}

// Migration 559 dropped the retired webhook trigger tables, so neither
// census may carry a disposition for them: a stale entry would make a
// retirement plan delete from (or keep) a table the schema no longer
// has. Neighbouring kept tables must stay classified.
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
