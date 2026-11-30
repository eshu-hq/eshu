// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package audit_test

import (
	"context"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/store/audit"
)

// usedByCapability unions the stores every probe of one capability reads.
func usedByCapability(t *testing.T, capability string) audit.Used {
	t.Helper()
	used := audit.Used{Stores: map[string]string{}}
	found := false
	for _, p := range probes() {
		if p.capability != capability {
			continue
		}
		found = true
		recorder := &audit.Recorder{}
		p.run(context.Background(), recorder)
		classified := classifyStatements(recorder.Statements()...)
		for store, evidence := range classified.Stores {
			used.Stores[store] = evidence
		}
		used = audit.Union(used, audit.Used{Structural: classified.Structural})
	}
	if !found {
		t.Fatalf("no probe drives %s", capability)
	}
	return used
}

// TestAuditCatchesTheFirstBatchDeclarations is the seeded RED/GREEN pair for the
// first Postgres-only probe batch (#11212). Before it, the matrix declared these
// capabilities as fact_records_reducer only, while their handlers also read the
// collector_instances registry (the empty-page collector readiness probe), the
// container image identity supports (the attachment missing-evidence probe), and
// the impact supports and winners tables (the reachability rows), the admission
// decision evidence table (include_evidence), and the OCI collector registry.
// The audit fails on the old declaration and passes on the corrected one.
func TestAuditCatchesTheFirstBatchDeclarations(t *testing.T) {
	declared := declaredStores(t)
	cases := map[string][]string{
		"ci_cd.run_correlations.list":                         {"read_table:collector_instances"},
		"supply_chain.sbom_attestation_attachments.list":      {"read_table:collector_instances", "read_table:container_image_identity_supports"},
		"supply_chain.sbom_attestation_attachments.aggregate": {"read_table:container_image_identity_supports"},
		"admission_decisions.list":                            {"read_table:admission_decision_evidence"},
		"supply_chain.container_image_identities.list":        {"read_table:collector_instances"},
		// Reachability rides the impact finding read, which serves from the
		// per-support and winners tables when the winners gate is on.
		"reachability.go.govulncheck": {
			"read_table:supply_chain_impact_finding_supports", "read_table:supply_chain_impact_canonical_winners",
		},
	}
	for capability, want := range cases {
		used := usedByCapability(t, capability)
		// The pre-batch declaration is the matrix declaration minus the stores this
		// batch added.
		var oldDeclaration []string
		for _, store := range declared[capability] {
			if !slices.Contains(want, store) {
				oldDeclaration = append(oldDeclaration, store)
			}
		}
		red := map[string]bool{}
		for _, violation := range audit.UndeclaredFor(capability, oldDeclaration, used) {
			red[violation.Store] = true
		}
		for _, store := range want {
			if !red[store] {
				t.Errorf("RED: %s under the reducer-only declaration did not fail on %s; got %v", capability, store, red)
			}
		}
		if got := audit.UndeclaredFor(capability, declared[capability], used); len(got) != 0 {
			t.Errorf("GREEN: %s still fails under the matrix declaration %v: %v", capability, declared[capability], got)
		}
	}
}

// TestEveryProbedCapabilityReadsAStore is G1: it keeps a probe from passing by
// classifying to nothing. The classifier records lifecycle tables
// (ingestion_scopes, scope_generations) as structural, with no store token, so
// a capability whose every store and handler probe reads only those proves
// nothing about the stores it declares, unless a structuralAnswers entry makes
// the structural table its answer. Such a capability stays waived instead. It
// covers handler probes too: a handler that stops at a 400 reads no store.
func TestEveryProbedCapabilityReadsAStore(t *testing.T) {
	for _, problem := range noAnswerProblems(declaredStores(t), noStoreCapabilities(), audit.StructuralAnswers(), probedOnce().used) {
		t.Error(problem)
	}
}
