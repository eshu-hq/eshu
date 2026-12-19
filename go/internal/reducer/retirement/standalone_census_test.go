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
		if _, ok := StandaloneScopeTableDispositionFor(table); !ok {
			t.Errorf("StandaloneScopeTableDispositionFor(%q) returned false", table)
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
		{"sbom_components_current", StandaloneDispositionCascade},
		{"security_scanning_alerts_current", StandaloneDispositionCascade},
		{"content_files", StandaloneDispositionRepoOnly},
	}
	for _, tc := range cases {
		entry, ok := StandaloneScopeTableDispositionFor(tc.table)
		if !ok {
			t.Fatalf("missing standalone disposition for %q", tc.table)
		}
		if entry.Disposition != tc.want {
			t.Errorf("%s disposition = %q, want %q", tc.table, entry.Disposition, tc.want)
		}
	}
}
