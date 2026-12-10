// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector_test

import (
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func TestRuntimeAndPromotionAttributeCommittedAndBlankInstanceEvidence(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	k8sObserved := asOf.Add(-5 * time.Minute)
	cfObserved := asOf.Add(-4 * time.Minute)
	ociObserved := asOf.Add(-3 * time.Minute)

	evidence := collector.Evidence{
		AsOf: asOf,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:      "ext-kubernetes-live",
				CollectorKind:   "kubernetes_live",
				Mode:            "claim_driven",
				Enabled:         true,
				ClaimsEnabled:   true,
				ExtensionHosted: true,
				UpdatedAt:       asOf.Add(-time.Hour),
			},
			{
				InstanceID:      "ext-cloudflare",
				CollectorKind:   "cloudflare",
				Mode:            "claim_driven",
				Enabled:         true,
				ClaimsEnabled:   true,
				ExtensionHosted: true,
				UpdatedAt:       asOf.Add(-time.Hour),
			},
			{
				InstanceID:      "ext-oci-registry",
				CollectorKind:   "oci_registry",
				Mode:            "claim_driven",
				Enabled:         true,
				ClaimsEnabled:   true,
				ExtensionHosted: true,
				UpdatedAt:       asOf.Add(-time.Hour),
			},
		},
		// Real readCollectorFactEvidence output shapes: either the resolved
		// collector_instance_id or "" when no work item / scope instance_id exists.
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-kubernetes-live",
				CollectorKind:    "kubernetes_live",
				EvidenceSource:   "source_facts",
				SourceSystems:    []string{"kubernetes"},
				ObservationCount: 8351,
				LastObservedAt:   k8sObserved,
				UpdatedAt:        k8sObserved,
			},
			{
				InstanceID:       "ext-kubernetes-live",
				CollectorKind:    "kubernetes_live",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"kubernetes"},
				ObservationCount: 5115,
				LastObservedAt:   k8sObserved.Add(time.Minute),
				UpdatedAt:        k8sObserved.Add(time.Minute),
			},
			{
				InstanceID:       "ext-cloudflare",
				CollectorKind:    "cloudflare",
				EvidenceSource:   "source_facts",
				SourceSystems:    []string{"cloudflare"},
				ObservationCount: 4575,
				LastObservedAt:   cfObserved,
				UpdatedAt:        cfObserved,
			},
			{
				InstanceID:       "ext-cloudflare",
				CollectorKind:    "cloudflare",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"cloudflare"},
				ObservationCount: 3639,
				LastObservedAt:   cfObserved.Add(time.Minute),
				UpdatedAt:        cfObserved.Add(time.Minute),
			},
			{
				InstanceID:       "",
				CollectorKind:    "oci_registry",
				EvidenceSource:   "source_facts",
				SourceSystems:    []string{"oci_registry"},
				ObservationCount: 420,
				LastObservedAt:   ociObserved,
				UpdatedAt:        ociObserved,
			},
		},
	}

	statuses := collector.RuntimeStatuses(evidence)
	if len(statuses) != 3 {
		t.Fatalf("len(RuntimeStatuses) = %d, want 3 (no spurious unregistered rows): %+v", len(statuses), statuses)
	}
	byID := map[string]collector.RuntimeStatus{}
	for _, row := range statuses {
		byID[row.InstanceID] = row
	}
	if k8s := byID["ext-kubernetes-live"]; k8s.Health != "observed" || k8s.ObservationCount != 13466 {
		t.Fatalf("ext-kubernetes-live = %+v, want observed with 13466 observations", k8s)
	}
	if cf := byID["ext-cloudflare"]; cf.Health != "observed" || cf.ObservationCount != 8214 {
		t.Fatalf("ext-cloudflare = %+v, want observed with 8214 observations", cf)
	}
	if oci := byID["ext-oci-registry"]; oci.Health != "observed" || oci.ObservationCount != 420 || !oci.LastObservedAt.Equal(ociObserved) {
		t.Fatalf("ext-oci-registry = %+v, want observed with 420 observations at %v", oci, ociObserved)
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog: collector.PresentCatalog(evidence),
		AsOf:    asOf,
	})
	byKind := map[string]collector.PromotionProof{}
	for _, proof := range proofs {
		byKind[proof.CollectorKind] = proof
	}
	for _, kind := range []string{"kubernetes_live", "cloudflare"} {
		p := byKind[kind]
		if p.PromotionState != collector.PromotionImplemented || p.ReducerReadback != collector.ReadbackAvailable {
			t.Fatalf("%s proof = %+v, want implemented/available", kind, p)
		}
	}
	if p := byKind["oci_registry"]; p.PromotionState != collector.PromotionPartial || p.ReducerReadback != collector.ReadbackPending {
		t.Fatalf("oci_registry proof = %+v, want partial/pending", p)
	}
}

func TestRuntimeAndPromotionHandleCleanScanZeroFactGenerations(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	secObserved := asOf.Add(-6 * time.Minute)
	ociObserved := asOf.Add(-4 * time.Minute)

	evidence := collector.Evidence{
		AsOf: asOf,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:      "ext-security-alert-clean",
				CollectorKind:   "security_alert",
				Mode:            "claim_driven",
				Enabled:         true,
				ClaimsEnabled:   true,
				ExtensionHosted: true,
				UpdatedAt:       asOf.Add(-time.Hour),
			},
			{
				InstanceID:      "ext-oci-empty",
				CollectorKind:   "oci_registry",
				Mode:            "claim_driven",
				Enabled:         true,
				ClaimsEnabled:   true,
				ExtensionHosted: true,
				UpdatedAt:       asOf.Add(-time.Hour),
			},
		},
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-security-alert-clean",
				CollectorKind:    "security_alert",
				EvidenceSource:   collector.EvidenceSourceCleanScan,
				SourceSystems:    []string{"github"},
				ObservationCount: 0,
				LastObservedAt:   secObserved,
				UpdatedAt:        secObserved,
			},
			{
				InstanceID:       "",
				CollectorKind:    "oci_registry",
				EvidenceSource:   collector.EvidenceSourceCleanScan,
				SourceSystems:    []string{"oci_registry"},
				ObservationCount: 0,
				LastObservedAt:   ociObserved,
				UpdatedAt:        ociObserved,
			},
		},
	}

	statuses := collector.RuntimeStatuses(evidence)
	if len(statuses) != 2 {
		t.Fatalf("len(RuntimeStatuses) = %d, want 2: %+v", len(statuses), statuses)
	}
	for _, row := range statuses {
		if row.Health != "observed" || row.ObservationCount != 0 {
			t.Fatalf("%s runtime = %+v, want health=observed observation_count=0", row.InstanceID, row)
		}
		if !slices.Contains(row.EvidenceSources, collector.EvidenceSourceCleanScan) {
			t.Fatalf("%s evidence_sources = %v, want %q", row.InstanceID, row.EvidenceSources, collector.EvidenceSourceCleanScan)
		}
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog: collector.PresentCatalog(evidence),
		AsOf:    asOf,
	})
	for _, proof := range proofs {
		if proof.PromotionState != collector.PromotionPartial || proof.Health != "observed" {
			t.Fatalf("%s proof = %+v, want partial/observed", proof.CollectorKind, proof)
		}
		if !slices.Equal(proof.Blockers, []string{"clean scan completed with zero facts"}) {
			t.Fatalf("%s blockers = %v, want [clean scan completed with zero facts]", proof.CollectorKind, proof.Blockers)
		}
	}
}

func TestUnattributedCleanScanDoesNotDowngradeMultiInstanceFamily(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	obsAt := asOf.Add(-5 * time.Minute)

	evidence := collector.Evidence{
		AsOf: asOf,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:    "ext-oci-east",
				CollectorKind: "oci_registry",
				Mode:          "claim_driven",
				Enabled:       true,
				ClaimsEnabled: true,
			},
			{
				InstanceID:    "ext-oci-west",
				CollectorKind: "oci_registry",
				Mode:          "claim_driven",
				Enabled:       true,
				ClaimsEnabled: true,
			},
		},
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-oci-east",
				CollectorKind:    "oci_registry",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"oci_registry"},
				ObservationCount: 50,
				LastObservedAt:   obsAt,
				UpdatedAt:        obsAt,
			},
			{
				InstanceID:       "ext-oci-west",
				CollectorKind:    "oci_registry",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"oci_registry"},
				ObservationCount: 40,
				LastObservedAt:   obsAt,
				UpdatedAt:        obsAt,
			},
			{
				// Unattributed zero-fact scope across 2 registered instances must
				// not synthesize oci_registry-persisted-facts and downgrade the
				// implemented family to partial.
				InstanceID:       "",
				CollectorKind:    "oci_registry",
				EvidenceSource:   collector.EvidenceSourceCleanScan,
				SourceSystems:    []string{"oci_registry"},
				ObservationCount: 0,
				LastObservedAt:   obsAt,
				UpdatedAt:        obsAt,
			},
		},
	}

	statuses := collector.RuntimeStatuses(evidence)
	if len(statuses) != 2 {
		t.Fatalf("len(RuntimeStatuses) = %d, want 2 (no phantom oci_registry-persisted-facts): %+v", len(statuses), statuses)
	}
	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog: collector.PresentCatalog(evidence),
		AsOf:    asOf,
	})
	families := collector.RollupFamilyProofs(proofs)
	if len(families) != 1 || families[0].PromotionState != collector.PromotionImplemented {
		t.Fatalf("family rollup = %+v, want single implemented oci_registry family", families)
	}
}

func TestNeverRunRegisteredInstanceStaysRegisteredWithNoFactEvidenceBlocker(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	evidence := collector.Evidence{
		AsOf: asOf,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:    "ext-vault-live",
				CollectorKind: "vault_live",
				Mode:          "claim_driven",
				Enabled:       true,
				ClaimsEnabled: true,
			},
		},
		// Zero-count row with zero timestamps or non-clean-scan source must be ignored.
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-vault-live",
				CollectorKind:    "vault_live",
				EvidenceSource:   collector.EvidenceSourceCleanScan,
				ObservationCount: 0,
			},
			{
				InstanceID:       "ext-vault-live",
				CollectorKind:    "vault_live",
				EvidenceSource:   "source_facts",
				ObservationCount: 0,
				LastObservedAt:   asOf.Add(-time.Minute),
				UpdatedAt:        asOf.Add(-time.Minute),
			},
		},
	}

	statuses := collector.RuntimeStatuses(evidence)
	if len(statuses) != 1 {
		t.Fatalf("len(RuntimeStatuses) = %d, want 1", len(statuses))
	}
	if statuses[0].Health != "registered" || statuses[0].ObservationCount != 0 {
		t.Fatalf("never-run status = %+v, want health=registered observation_count=0", statuses[0])
	}
	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog: collector.PresentCatalog(evidence),
		AsOf:    asOf,
	})
	if len(proofs) != 1 || !slices.Equal(proofs[0].Blockers, []string{"no fact evidence observed yet"}) {
		t.Fatalf("never-run proof = %+v, want [no fact evidence observed yet]", proofs)
	}
}

func TestMixedFactsAndCleanScanPreservesImplementedReadback(t *testing.T) {
	t.Parallel()

	asOf := time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	obsAt := asOf.Add(-5 * time.Minute)
	evidence := collector.Evidence{
		AsOf: asOf,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:    "ext-security-alert-org",
				CollectorKind: "security_alert",
				Mode:          "claim_driven",
				Enabled:       true,
				ClaimsEnabled: true,
			},
		},
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-security-alert-org",
				CollectorKind:    "security_alert",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"github"},
				ObservationCount: 226,
				LastObservedAt:   obsAt,
				UpdatedAt:        obsAt,
			},
			{
				InstanceID:       "ext-security-alert-org",
				CollectorKind:    "security_alert",
				EvidenceSource:   collector.EvidenceSourceCleanScan,
				SourceSystems:    []string{"github"},
				ObservationCount: 0,
				LastObservedAt:   obsAt.Add(time.Minute),
				UpdatedAt:        obsAt.Add(time.Minute),
			},
		},
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog: collector.PresentCatalog(evidence),
		AsOf:    asOf,
	})
	if len(proofs) != 1 || proofs[0].PromotionState != collector.PromotionImplemented || proofs[0].ObservationCount != 226 {
		t.Fatalf("mixed proof = %+v, want implemented with 226 observations", proofs)
	}
}
