// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector_test

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/status/collector"
)

func awsCatalog() []collector.CatalogEntry {
	return []collector.CatalogEntry{{
		CollectorKind: "aws",
		DisplayName:   "AWS Cloud",
		ClaimDriven:   true,
		SourceScope:   "account",
	}}
}

func TestPromotionProofsActiveOnlyHasNoRetiredMetadata(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	evidence := collector.Evidence{
		AsOf: now,
		Instances: []collector.InstanceSummary{{
			InstanceID:     "ext-aws-satellite",
			CollectorKind:  "aws",
			Mode:           "claim",
			Enabled:        true,
			ClaimsEnabled:  true,
			LastObservedAt: now.Add(-2 * time.Minute),
			UpdatedAt:      now.Add(-time.Minute),
		}},
		FactEvidence: []collector.FactEvidence{{
			InstanceID:       "ext-aws-satellite",
			CollectorKind:    "aws",
			EvidenceSource:   "reducer_facts",
			SourceSystems:    []string{"aws"},
			ObservationCount: 20,
			LastObservedAt:   now.Add(-time.Minute),
			UpdatedAt:        now.Add(-time.Minute),
		}},
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    awsCatalog(),
		AsOf:       now,
		StaleAfter: 24 * time.Hour,
	})
	if len(proofs) != 1 {
		t.Fatalf("len(proofs) = %d, want 1: %#v", len(proofs), proofs)
	}
	if proofs[0].PromotionState != collector.PromotionImplemented {
		t.Fatalf("PromotionState = %q, want implemented", proofs[0].PromotionState)
	}
	if len(proofs[0].RetiredDisabledInstances) != 0 {
		t.Fatalf("RetiredDisabledInstances = %#v, want empty", proofs[0].RetiredDisabledInstances)
	}
}

func TestPromotionProofsAllDisabledPreservesPromotionDisabled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	retiredA := now.Add(-72 * time.Hour)
	retiredB := now.Add(-24 * time.Hour)

	cases := []struct {
		name      string
		instances []collector.InstanceSummary
	}{
		{
			name: "single disabled instance",
			instances: []collector.InstanceSummary{{
				InstanceID:     "collector-aws-legacy",
				CollectorKind:  "aws",
				Mode:           "claim",
				Enabled:        false,
				ClaimsEnabled:  false,
				DeactivatedAt:  retiredA,
				LastObservedAt: retiredA.Add(-time.Hour),
				UpdatedAt:      retiredA,
			}},
		},
		{
			name: "multiple disabled and deactivated instances",
			instances: []collector.InstanceSummary{
				{
					InstanceID:     "collector-aws-a",
					CollectorKind:  "aws",
					Mode:           "claim",
					Enabled:        false,
					ClaimsEnabled:  false,
					LastObservedAt: retiredA,
					UpdatedAt:      retiredA,
				},
				{
					InstanceID:     "collector-aws-b",
					CollectorKind:  "aws",
					Mode:           "claim",
					Enabled:        true,
					ClaimsEnabled:  true,
					DeactivatedAt:  retiredB,
					LastObservedAt: retiredB,
					UpdatedAt:      retiredB,
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proofs := collector.PromotionProofs(collector.Evidence{
				AsOf:      now,
				Instances: tc.instances,
			}, collector.PromotionOptions{
				Catalog:    awsCatalog(),
				AsOf:       now,
				StaleAfter: 24 * time.Hour,
			})
			if len(proofs) != len(tc.instances) {
				t.Fatalf("len(proofs) = %d, want %d", len(proofs), len(tc.instances))
			}
			for _, proof := range proofs {
				if proof.PromotionState != collector.PromotionDisabled {
					t.Errorf("%s PromotionState = %q, want disabled", proof.InstanceID, proof.PromotionState)
				}
				if len(proof.Blockers) != 1 || proof.Blockers[0] != "collector disabled or deactivated" {
					t.Errorf("%s Blockers = %v, want disabled blocker", proof.InstanceID, proof.Blockers)
				}
				if len(proof.RetiredDisabledInstances) != 0 {
					t.Errorf("%s RetiredDisabledInstances = %#v, want empty when family is disabled", proof.InstanceID, proof.RetiredDisabledInstances)
				}
			}

			families := collector.RollupFamilyProofs(proofs)
			if len(families) != 1 || families[0].PromotionState != collector.PromotionDisabled {
				t.Fatalf("rolled families = %#v, want single disabled family", families)
			}
			if len(families[0].RetiredDisabledInstances) != 0 {
				t.Fatalf("disabled family RetiredDisabledInstances = %#v, want empty", families[0].RetiredDisabledInstances)
			}
		})
	}
}

func TestPromotionProofsMixedActiveAndDisabledLegacySurfacesRetiredMetadata(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	retiredAt := now.Add(-48 * time.Hour)
	retiredObservedAt := retiredAt.Add(-time.Hour)
	evidence := collector.Evidence{
		AsOf: now,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:     "collector-aws",
				CollectorKind:  "aws",
				Mode:           "claim",
				Enabled:        false,
				ClaimsEnabled:  false,
				DeactivatedAt:  retiredAt,
				LastObservedAt: retiredObservedAt,
				UpdatedAt:      retiredAt,
			},
			{
				InstanceID:     "ext-aws-satellite",
				CollectorKind:  "aws",
				Mode:           "claim",
				Enabled:        true,
				ClaimsEnabled:  true,
				LastObservedAt: now.Add(-2 * time.Minute),
				UpdatedAt:      now.Add(-time.Minute),
			},
		},
		FactEvidence: []collector.FactEvidence{
			{
				InstanceID:       "ext-aws-satellite",
				CollectorKind:    "aws",
				EvidenceSource:   "source_facts",
				SourceSystems:    []string{"aws"},
				ObservationCount: 25,
				LastObservedAt:   now.Add(-2 * time.Minute),
				UpdatedAt:        now.Add(-2 * time.Minute),
			},
			{
				InstanceID:       "ext-aws-satellite",
				CollectorKind:    "aws",
				EvidenceSource:   "reducer_facts",
				SourceSystems:    []string{"aws"},
				ObservationCount: 20,
				LastObservedAt:   now.Add(-time.Minute),
				UpdatedAt:        now.Add(-time.Minute),
			},
		},
	}

	// Raw runtime inventory keeps both instances visible.
	runtimes := collector.RuntimeStatuses(evidence)
	if len(runtimes) != 2 {
		t.Fatalf("len(RuntimeStatuses) = %d, want 2: %#v", len(runtimes), runtimes)
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    awsCatalog(),
		AsOf:       now,
		StaleAfter: 24 * time.Hour,
	})
	if len(proofs) != 1 {
		t.Fatalf("len(proofs) = %d, want 1 active proof without blocking disabled legacy row: %#v", len(proofs), proofs)
	}
	proof := proofs[0]
	if proof.InstanceID != "ext-aws-satellite" || proof.PromotionState != collector.PromotionImplemented {
		t.Fatalf("proof = %#v, want ext-aws-satellite implemented", proof)
	}
	if len(proof.Blockers) != 0 {
		t.Fatalf("Blockers = %v, want empty", proof.Blockers)
	}
	if len(proof.RetiredDisabledInstances) != 1 {
		t.Fatalf("RetiredDisabledInstances = %#v, want 1 retired instance", proof.RetiredDisabledInstances)
	}
	retired := proof.RetiredDisabledInstances[0]
	if retired.InstanceID != "collector-aws" ||
		!retired.DeactivatedAt.Equal(retiredAt) ||
		!retired.LastObservedAt.Equal(retiredObservedAt) ||
		!retired.UpdatedAt.Equal(retiredAt) {
		t.Fatalf("retired metadata = %#v, want collector-aws with timestamps", retired)
	}

	jsonRows := collector.PromotionProofsJSON(proofs)
	if len(jsonRows) != 1 || len(jsonRows[0].RetiredDisabledInstances) != 1 ||
		jsonRows[0].RetiredDisabledInstances[0].InstanceID != "collector-aws" {
		t.Fatalf("PromotionProofsJSON = %#v, want retired_disabled_instances populated", jsonRows)
	}

	lines := collector.RenderPromotionProofLines(proofs)
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "ext-aws-satellite kind=aws state=implemented") ||
		!strings.Contains(joined, "retired_disabled=1") {
		t.Fatalf("RenderPromotionProofLines = %q, want implemented with retired_disabled=1", joined)
	}
}

func TestPromotionProofsMixedPreservesNonDisabledActiveVerdicts(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	staleAt := now.Add(-48 * time.Hour)
	retired := collector.InstanceSummary{
		InstanceID:     "collector-aws-legacy",
		CollectorKind:  "aws",
		Mode:           "claim",
		Enabled:        false,
		ClaimsEnabled:  false,
		DeactivatedAt:  staleAt,
		LastObservedAt: staleAt,
		UpdatedAt:      staleAt,
	}

	cases := []struct {
		name      string
		active    collector.InstanceSummary
		facts     []collector.FactEvidence
		failures  []collector.TerminalFailure
		wantState string
	}{
		{
			name: "partial active not overridden to disabled",
			active: collector.InstanceSummary{
				InstanceID: "ext-aws", CollectorKind: "aws", Mode: "claim",
				Enabled: true, ClaimsEnabled: true, LastObservedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
			},
			facts: []collector.FactEvidence{{
				InstanceID: "ext-aws", CollectorKind: "aws", EvidenceSource: "source_facts",
				ObservationCount: 5, LastObservedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
			}},
			wantState: collector.PromotionPartial,
		},
		{
			name: "stale active not overridden to disabled",
			active: collector.InstanceSummary{
				InstanceID: "ext-aws", CollectorKind: "aws", Mode: "claim",
				Enabled: true, ClaimsEnabled: true, LastObservedAt: staleAt, UpdatedAt: staleAt,
			},
			facts: []collector.FactEvidence{{
				InstanceID: "ext-aws", CollectorKind: "aws", EvidenceSource: "reducer_facts",
				ObservationCount: 5, LastObservedAt: staleAt, UpdatedAt: staleAt,
			}},
			wantState: collector.PromotionStale,
		},
		{
			name: "gated active not overridden to disabled",
			active: collector.InstanceSummary{
				InstanceID: "ext-aws", CollectorKind: "aws", Mode: "direct",
				Enabled: true, ClaimsEnabled: false, LastObservedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
			},
			wantState: collector.PromotionGated,
		},
		{
			name: "failed active stays failed with retired sibling metadata",
			active: collector.InstanceSummary{
				InstanceID: "ext-aws", CollectorKind: "aws", Mode: "claim",
				Enabled: true, ClaimsEnabled: true, LastObservedAt: now.Add(-time.Minute), UpdatedAt: now.Add(-time.Minute),
			},
			failures: []collector.TerminalFailure{{
				CollectorKind: "aws", InstanceID: "ext-aws", FailureClass: "auth_denied",
				FailureOperation: "fetch", ObservedAt: now.Add(-time.Minute),
			}},
			wantState: collector.PromotionFailed,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proofs := collector.PromotionProofs(collector.Evidence{
				AsOf:             now,
				Instances:        []collector.InstanceSummary{retired, tc.active},
				FactEvidence:     tc.facts,
				TerminalFailures: tc.failures,
			}, collector.PromotionOptions{
				Catalog:    awsCatalog(),
				AsOf:       now,
				StaleAfter: 24 * time.Hour,
			})
			if len(proofs) != 1 {
				t.Fatalf("len(proofs) = %d, want 1: %#v", len(proofs), proofs)
			}
			if proofs[0].PromotionState != tc.wantState {
				t.Fatalf("PromotionState = %q, want %q (blockers=%v)", proofs[0].PromotionState, tc.wantState, proofs[0].Blockers)
			}
			if len(proofs[0].RetiredDisabledInstances) != 1 || proofs[0].RetiredDisabledInstances[0].InstanceID != "collector-aws-legacy" {
				t.Fatalf("RetiredDisabledInstances = %#v, want [collector-aws-legacy]", proofs[0].RetiredDisabledInstances)
			}
		})
	}
}

func TestPromotionProofsUnattributedFactsMapToSingleActiveCoordinatorInstance(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	evidence := collector.Evidence{
		AsOf: now,
		Instances: []collector.InstanceSummary{
			{
				InstanceID:     "collector-jira-legacy",
				CollectorKind:  "jira",
				Mode:           "claim",
				Enabled:        false,
				ClaimsEnabled:  false,
				DeactivatedAt:  now.Add(-24 * time.Hour),
				LastObservedAt: now.Add(-24 * time.Hour),
				UpdatedAt:      now.Add(-24 * time.Hour),
			},
			{
				InstanceID:     "ext-jira-satellite",
				CollectorKind:  "jira",
				Mode:           "claim",
				Enabled:        true,
				ClaimsEnabled:  true,
				LastObservedAt: now.Add(-2 * time.Minute),
				UpdatedAt:      now.Add(-2 * time.Minute),
			},
		},
		FactEvidence: []collector.FactEvidence{{
			CollectorKind:    "jira",
			EvidenceSource:   "reducer_facts",
			SourceSystems:    []string{"jira"},
			ObservationCount: 14,
			LastObservedAt:   now.Add(-time.Minute),
			UpdatedAt:        now.Add(-time.Minute),
		}},
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    []collector.CatalogEntry{{CollectorKind: "jira", DisplayName: "Jira", ClaimDriven: true, SourceScope: "jira_site"}},
		AsOf:       now,
		StaleAfter: 24 * time.Hour,
	})
	if len(proofs) != 1 {
		t.Fatalf("len(proofs) = %d, want 1: %#v", len(proofs), proofs)
	}
	if proofs[0].InstanceID != "ext-jira-satellite" || proofs[0].PromotionState != collector.PromotionImplemented {
		t.Fatalf("proof = %#v, want ext-jira-satellite implemented via unattributed facts", proofs[0])
	}
	if len(proofs[0].RetiredDisabledInstances) != 1 || proofs[0].RetiredDisabledInstances[0].InstanceID != "collector-jira-legacy" {
		t.Fatalf("RetiredDisabledInstances = %#v, want [collector-jira-legacy]", proofs[0].RetiredDisabledInstances)
	}
}

func TestPromotionProofsClonesRetiredInstancesAcrossActiveSiblingsAndUncatalogedKinds(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	evidence := collector.Evidence{
		AsOf: now,
		Instances: []collector.InstanceSummary{
			{InstanceID: "legacy-b", CollectorKind: "custom_ext", Mode: "claim", Enabled: false, UpdatedAt: now.Add(-time.Hour)},
			{InstanceID: "legacy-a", CollectorKind: "custom_ext", Mode: "claim", Enabled: false, UpdatedAt: now.Add(-2 * time.Hour)},
			{InstanceID: "active-1", CollectorKind: "custom_ext", Mode: "claim", Enabled: true, ClaimsEnabled: true, LastObservedAt: now, UpdatedAt: now},
			{InstanceID: "active-2", CollectorKind: "custom_ext", Mode: "claim", Enabled: true, ClaimsEnabled: true, LastObservedAt: now, UpdatedAt: now},
		},
		FactEvidence: []collector.FactEvidence{
			{InstanceID: "active-1", CollectorKind: "custom_ext", EvidenceSource: "reducer_facts", ObservationCount: 3, LastObservedAt: now, UpdatedAt: now},
			{InstanceID: "active-2", CollectorKind: "custom_ext", EvidenceSource: "reducer_facts", ObservationCount: 4, LastObservedAt: now, UpdatedAt: now},
		},
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    []collector.CatalogEntry{},
		AsOf:       now,
		StaleAfter: 24 * time.Hour,
	})
	if len(proofs) != 2 {
		t.Fatalf("len(proofs) = %d, want 2 active uncataloged proofs: %#v", len(proofs), proofs)
	}
	if len(proofs[0].RetiredDisabledInstances) != 2 ||
		proofs[0].RetiredDisabledInstances[0].InstanceID != "legacy-a" ||
		proofs[0].RetiredDisabledInstances[1].InstanceID != "legacy-b" {
		t.Fatalf("RetiredDisabledInstances = %#v, want sorted [legacy-a, legacy-b]", proofs[0].RetiredDisabledInstances)
	}
	// Mutating one proof's retired slice must not affect its active sibling.
	proofs[0].RetiredDisabledInstances[0].InstanceID = "MUTATED"
	if proofs[1].RetiredDisabledInstances[0].InstanceID != "legacy-a" {
		t.Fatalf("RetiredDisabledInstances aliases across sibling proofs: %#v", proofs[1].RetiredDisabledInstances)
	}
}

func TestRollupFamilyProofsIgnoresDisabledSiblingsRegardlessOfOrder(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	older := now.Add(-24 * time.Hour)
	healthy := collector.PromotionProof{
		CollectorKind:   "aws",
		InstanceID:      "ext-aws",
		DisplayName:     "AWS Cloud",
		PromotionState:  collector.PromotionImplemented,
		Health:          "observed",
		ClaimState:      collector.CollectorClaimDriven,
		ReducerReadback: collector.ReadbackAvailable,
		LastObservedAt:  now,
	}
	disabled := collector.PromotionProof{
		CollectorKind:   "aws",
		InstanceID:      "collector-aws",
		DisplayName:     "AWS Cloud",
		PromotionState:  collector.PromotionDisabled,
		Health:          "disabled",
		ClaimState:      collector.CollectorClaimRegistration,
		ReducerReadback: collector.ReadbackUnavailable,
		Blockers:        []string{"collector disabled or deactivated"},
		LastObservedAt:  older,
		UpdatedAt:       older,
	}

	for _, order := range [][]collector.PromotionProof{
		{healthy, disabled},
		{disabled, healthy},
	} {
		families := collector.RollupFamilyProofs(order)
		if len(families) != 1 {
			t.Fatalf("len(families) = %d, want 1", len(families))
		}
		fam := families[0]
		if fam.PromotionState != collector.PromotionImplemented {
			t.Fatalf("PromotionState = %q, want implemented (blockers=%v)", fam.PromotionState, fam.Blockers)
		}
		if fam.Health != "observed" || fam.ClaimState != collector.CollectorClaimDriven || fam.ReducerReadback != collector.ReadbackAvailable {
			t.Fatalf("family runtime fields = %+v, want active fields", fam)
		}
		if len(fam.Blockers) != 0 {
			t.Fatalf("Blockers = %v, want empty", fam.Blockers)
		}
		if !fam.LastObservedAt.Equal(now) {
			t.Fatalf("LastObservedAt = %v, want %v", fam.LastObservedAt, now)
		}
		if len(fam.RetiredDisabledInstances) != 1 || fam.RetiredDisabledInstances[0].InstanceID != "collector-aws" {
			t.Fatalf("RetiredDisabledInstances = %#v, want [collector-aws]", fam.RetiredDisabledInstances)
		}
	}
}

func TestPromotionProofsAllDisabledWithHistoricalFactsPreservesDisabled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	retiredA := now.Add(-48 * time.Hour)
	retiredB := now.Add(-24 * time.Hour)

	cases := []struct {
		name      string
		catalog   []collector.CatalogEntry
		evidence  collector.Evidence
		wantCount int
	}{
		{
			name:    "two disabled aws instances with unattributed reducer_facts",
			catalog: awsCatalog(),
			evidence: collector.Evidence{
				AsOf: now,
				Instances: []collector.InstanceSummary{
					{
						InstanceID:     "collector-aws-a",
						CollectorKind:  "aws",
						Mode:           "claim",
						Enabled:        false,
						ClaimsEnabled:  false,
						DeactivatedAt:  retiredA,
						LastObservedAt: retiredA,
						UpdatedAt:      retiredA,
					},
					{
						InstanceID:     "collector-aws-b",
						CollectorKind:  "aws",
						Mode:           "claim",
						Enabled:        false,
						ClaimsEnabled:  false,
						DeactivatedAt:  retiredB,
						LastObservedAt: retiredB,
						UpdatedAt:      retiredB,
					},
				},
				FactEvidence: []collector.FactEvidence{{
					CollectorKind:    "aws",
					EvidenceSource:   "reducer_facts",
					SourceSystems:    []string{"aws"},
					ObservationCount: 42,
					LastObservedAt:   now.Add(-5 * time.Minute),
					UpdatedAt:        now.Add(-5 * time.Minute),
				}},
			},
			wantCount: 2,
		},
		{
			name: "two disabled git instances with unattributed reducer_facts",
			catalog: []collector.CatalogEntry{{
				CollectorKind: "git",
				DisplayName:   "Git",
				ClaimDriven:   false,
				SourceScope:   "repository",
			}},
			evidence: collector.Evidence{
				AsOf: now,
				Instances: []collector.InstanceSummary{
					{
						InstanceID:     "collector-git-a",
						CollectorKind:  "git",
						Mode:           "snapshot",
						Enabled:        false,
						ClaimsEnabled:  false,
						DeactivatedAt:  retiredA,
						LastObservedAt: retiredA,
						UpdatedAt:      retiredA,
					},
					{
						InstanceID:     "collector-git-b",
						CollectorKind:  "git",
						Mode:           "snapshot",
						Enabled:        false,
						ClaimsEnabled:  false,
						DeactivatedAt:  retiredB,
						LastObservedAt: retiredB,
						UpdatedAt:      retiredB,
					},
				},
				FactEvidence: []collector.FactEvidence{{
					CollectorKind:    "git",
					EvidenceSource:   "reducer_facts",
					SourceSystems:    []string{"git"},
					ObservationCount: 19,
					LastObservedAt:   now.Add(-5 * time.Minute),
					UpdatedAt:        now.Add(-5 * time.Minute),
				}},
			},
			wantCount: 2,
		},
		{
			name:    "single disabled aws instance with facts from deleted unregistered instance",
			catalog: awsCatalog(),
			evidence: collector.Evidence{
				AsOf: now,
				Instances: []collector.InstanceSummary{{
					InstanceID:     "collector-aws-legacy",
					CollectorKind:  "aws",
					Mode:           "claim",
					Enabled:        false,
					ClaimsEnabled:  false,
					DeactivatedAt:  retiredA,
					LastObservedAt: retiredA,
					UpdatedAt:      retiredA,
				}},
				FactEvidence: []collector.FactEvidence{{
					InstanceID:       "collector-aws-deleted",
					CollectorKind:    "aws",
					EvidenceSource:   "reducer_facts",
					SourceSystems:    []string{"aws"},
					ObservationCount: 11,
					LastObservedAt:   now.Add(-5 * time.Minute),
					UpdatedAt:        now.Add(-5 * time.Minute),
				}},
			},
			wantCount: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			proofs := collector.PromotionProofs(tc.evidence, collector.PromotionOptions{
				Catalog:    tc.catalog,
				AsOf:       now,
				StaleAfter: 24 * time.Hour,
			})
			if len(proofs) != tc.wantCount {
				t.Fatalf("len(proofs) = %d, want %d: %#v", len(proofs), tc.wantCount, proofs)
			}
			for _, proof := range proofs {
				if proof.PromotionState != collector.PromotionDisabled {
					t.Errorf("%s PromotionState = %q, want disabled (blockers=%v)", proof.InstanceID, proof.PromotionState, proof.Blockers)
				}
				if len(proof.RetiredDisabledInstances) != 0 {
					t.Errorf("%s RetiredDisabledInstances = %#v, want empty", proof.InstanceID, proof.RetiredDisabledInstances)
				}
			}

			families := collector.RollupFamilyProofs(proofs)
			if len(families) != 1 {
				t.Fatalf("len(families) = %d, want 1: %#v", len(families), families)
			}
			if families[0].PromotionState != collector.PromotionDisabled {
				t.Fatalf("family PromotionState = %q, want disabled (blockers=%v)", families[0].PromotionState, families[0].Blockers)
			}
			if len(families[0].RetiredDisabledInstances) != 0 {
				t.Fatalf("family RetiredDisabledInstances = %#v, want empty", families[0].RetiredDisabledInstances)
			}
		})
	}
}

func TestPromotionProofsPureUnregisteredPreservedWhenNoDisabledInstances(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	evidence := collector.Evidence{
		AsOf: now,
		FactEvidence: []collector.FactEvidence{{
			InstanceID:       "collector-aws-orphaned",
			CollectorKind:    "aws",
			EvidenceSource:   "reducer_facts",
			SourceSystems:    []string{"aws"},
			ObservationCount: 7,
			LastObservedAt:   now.Add(-2 * time.Minute),
			UpdatedAt:        now.Add(-2 * time.Minute),
		}},
	}

	proofs := collector.PromotionProofs(evidence, collector.PromotionOptions{
		Catalog:    awsCatalog(),
		AsOf:       now,
		StaleAfter: 24 * time.Hour,
	})
	if len(proofs) != 1 {
		t.Fatalf("len(proofs) = %d, want 1: %#v", len(proofs), proofs)
	}
	if proofs[0].RuntimeCategory != collector.RuntimeUnregistered {
		t.Fatalf("RuntimeCategory = %q, want %q", proofs[0].RuntimeCategory, collector.RuntimeUnregistered)
	}
	if proofs[0].PromotionState != collector.PromotionPartial {
		t.Fatalf("PromotionState = %q, want partial", proofs[0].PromotionState)
	}
	if len(proofs[0].RetiredDisabledInstances) != 0 {
		t.Fatalf("RetiredDisabledInstances = %#v, want empty", proofs[0].RetiredDisabledInstances)
	}

	families := collector.RollupFamilyProofs(proofs)
	if len(families) != 1 || families[0].PromotionState != collector.PromotionPartial {
		t.Fatalf("families = %#v, want single partial unregistered family", families)
	}
	if len(families[0].RetiredDisabledInstances) != 0 {
		t.Fatalf("family RetiredDisabledInstances = %#v, want empty", families[0].RetiredDisabledInstances)
	}
}

func TestRollupFamilyProofsUnregisteredDoesNotOverrideDisabled(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
	older := now.Add(-24 * time.Hour)
	unregistered := collector.PromotionProof{
		CollectorKind:   "git",
		InstanceID:      "git-persisted-facts",
		DisplayName:     "Git",
		PromotionState:  collector.PromotionImplemented,
		RuntimeCategory: collector.RuntimeUnregistered,
		Health:          "observed",
		ClaimState:      collector.CollectorClaimDirect,
		ReducerReadback: collector.ReadbackAvailable,
		LastObservedAt:  now,
	}
	disabled := collector.PromotionProof{
		CollectorKind:   "git",
		InstanceID:      "collector-git-legacy",
		DisplayName:     "Git",
		PromotionState:  collector.PromotionDisabled,
		RuntimeCategory: collector.RuntimeDisabled,
		Health:          "disabled",
		ClaimState:      collector.CollectorClaimRegistration,
		ReducerReadback: collector.ReadbackUnavailable,
		Blockers:        []string{"collector disabled or deactivated"},
		LastObservedAt:  older,
		UpdatedAt:       older,
	}

	for _, order := range [][]collector.PromotionProof{
		{unregistered, disabled},
		{disabled, unregistered},
	} {
		families := collector.RollupFamilyProofs(order)
		if len(families) != 1 {
			t.Fatalf("len(families) = %d, want 1", len(families))
		}
		if families[0].PromotionState != collector.PromotionDisabled {
			t.Fatalf("PromotionState = %q, want disabled (blockers=%v)", families[0].PromotionState, families[0].Blockers)
		}
		if len(families[0].RetiredDisabledInstances) != 0 {
			t.Fatalf("RetiredDisabledInstances = %#v, want empty", families[0].RetiredDisabledInstances)
		}
	}
}
