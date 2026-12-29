// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

func TestStaticImpactLoadShape(t *testing.T) {
	t.Parallel()

	load := AuthorizedStaticSupplyChainImpactLoad{
		Envelopes:            []facts.Envelope{{FactID: "f1"}},
		SuppressionEnvelopes: []facts.Envelope{{FactID: "s1"}},
		Complete:             true,
		CoverageReason:       "",
	}
	if len(load.Envelopes) != 1 || load.Envelopes[0].FactID != "f1" {
		t.Fatalf("Envelopes = %+v, want one f1", load.Envelopes)
	}
	if len(load.SuppressionEnvelopes) != 1 || load.SuppressionEnvelopes[0].FactID != "s1" {
		t.Fatalf("SuppressionEnvelopes = %+v, want one s1", load.SuppressionEnvelopes)
	}
	if !load.Complete || load.CoverageReason != "" {
		t.Fatalf("Complete/CoverageReason = %v/%q, want true/empty", load.Complete, load.CoverageReason)
	}
}

func TestAuthorizedImpactLoadShape(t *testing.T) {
	t.Parallel()

	load := AuthorizedSupplyChainImpactLoad{
		ProtectionEngaged: true,
		StaticEnvelopes:   []facts.Envelope{{FactID: "f1"}},
		Targets: []AuthorizedScanImpactEvidence{{
			ScanTargetID:     "t1",
			ScanGenerationID: "g1",
			OSPackages:       []facts.Envelope{{FactID: "o1"}},
			AuthorityDependencies: []contractsupply.AdvisoryAuthorityDependency{
				{ID: "a1"},
			},
			Complete: true,
		}},
		ScanPublications:                 []contractsupply.ScanImpactPublicationWitness{{ScanTargetID: "t1"}},
		StaticAdvisoryEvidence:           []contractsupply.ProtectedStaticImpactPublicAdvisoryEvidence{{EvidenceFactID: "e1"}},
		StaticNonAdvisoryEvidenceFactIDs: []string{"f1"},
		SuppressionEnvelopes:             []facts.Envelope{{FactID: "s1"}},
		Complete:                         true,
		CoverageReason:                   "",
	}
	if !load.ProtectionEngaged || !load.Complete {
		t.Fatalf("ProtectionEngaged/Complete = %v/%v, want true/true", load.ProtectionEngaged, load.Complete)
	}
	if len(load.Targets) != 1 || load.Targets[0].ScanTargetID != "t1" {
		t.Fatalf("Targets = %+v, want one t1", load.Targets)
	}
	if len(load.Targets[0].OSPackages) != 1 || len(load.Targets[0].AuthorityDependencies) != 1 {
		t.Fatalf("Target evidence = %+v, want one package and one dependency", load.Targets[0])
	}
	if len(load.ScanPublications) != 1 || len(load.StaticAdvisoryEvidence) != 1 {
		t.Fatalf("Publications/AdvisoryEvidence = %d/%d, want 1/1",
			len(load.ScanPublications), len(load.StaticAdvisoryEvidence))
	}
	if len(load.StaticNonAdvisoryEvidenceFactIDs) != 1 || load.StaticNonAdvisoryEvidenceFactIDs[0] != "f1" {
		t.Fatalf("StaticNonAdvisoryEvidenceFactIDs = %v, want [f1]", load.StaticNonAdvisoryEvidenceFactIDs)
	}
}

func TestManifestDependencyGenerationShape(t *testing.T) {
	t.Parallel()

	gen := ManifestDependencyGeneration{
		Activation: contractsupply.ManifestGenerationActive,
		Current: ManifestDependencyView{
			GenerationID: "g2",
			Rows:         []facts.Envelope{{FactID: "r1"}},
			Base:         []facts.Envelope{{FactID: "b1"}},
		},
		Baseline:    ManifestDependencyView{GenerationID: "g1"},
		HasBaseline: true,
		Chain:       []ManifestDependencyView{{GenerationID: "g1", BaseMissing: true}},
		Degraded:    false,
	}
	if gen.Activation != contractsupply.ManifestGenerationActive {
		t.Fatalf("Activation = %q, want active", gen.Activation)
	}
	if gen.Current.GenerationID != "g2" || len(gen.Current.Rows) != 1 || len(gen.Current.Base) != 1 {
		t.Fatalf("Current = %+v, want g2 with one row and one base", gen.Current)
	}
	if !gen.HasBaseline || len(gen.Chain) != 1 || !gen.Chain[0].BaseMissing {
		t.Fatalf("Baseline/Chain = %v/%+v, want true/one missing-base", gen.HasBaseline, gen.Chain)
	}
	if gen.Degraded {
		t.Fatal("Degraded = true, want false")
	}
}

type foldAddStub struct {
	added []facts.Envelope
}

func (s *foldAddStub) Clone() contractsupply.FileFoldSnapshot      { return &foldAddStub{} }
func (s *foldAddStub) ReplaceFrom(contractsupply.FileFoldSnapshot) {}
func (s *foldAddStub) Add(envelope facts.Envelope) bool {
	s.added = append(s.added, envelope)
	return true
}

type foldNoAddStub struct{}

func (foldNoAddStub) Clone() contractsupply.FileFoldSnapshot      { return foldNoAddStub{} }
func (foldNoAddStub) ReplaceFrom(contractsupply.FileFoldSnapshot) {}

func TestFoldAddSeam(t *testing.T) {
	t.Parallel()

	t.Run("adder snapshot folds the envelope", func(t *testing.T) {
		t.Parallel()
		stub := &foldAddStub{}
		ok, err := FoldAdd(stub, facts.Envelope{FactID: "f1"})
		if err != nil {
			t.Fatalf("FoldAdd() error = %v, want nil", err)
		}
		if !ok || len(stub.added) != 1 || stub.added[0].FactID != "f1" {
			t.Fatalf("FoldAdd() = %v/%+v, want true/one f1", ok, stub.added)
		}
	})

	t.Run("non-adder snapshot fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := FoldAdd(foldNoAddStub{}, facts.Envelope{FactID: "f1"}); err == nil {
			t.Fatal("FoldAdd() error = nil, want fail-closed adder-seam error")
		}
	})
}

func TestPayloadBudgetSpentBounds(t *testing.T) {
	t.Parallel()

	stats := &contractsupply.SupplyChainImpactActiveEvidenceLoadStats{RetainedPayloadBytes: 100}
	if PayloadBudgetSpent(stats, 0) {
		t.Fatal("PayloadBudgetSpent(100, 0) = true, want false (zero is unlimited)")
	}
	if PayloadBudgetSpent(stats, 100) {
		t.Fatal("PayloadBudgetSpent(100, 100) = true, want false (boundary is kept)")
	}
	if !PayloadBudgetSpent(stats, 99) {
		t.Fatal("PayloadBudgetSpent(100, 99) = false, want true")
	}
}
