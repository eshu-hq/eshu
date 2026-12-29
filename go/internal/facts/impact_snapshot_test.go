// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package facts

import (
	"testing"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
)

type foldAddStub struct {
	added []Envelope
}

func (s *foldAddStub) Clone() contractsupply.FileFoldSnapshot      { return &foldAddStub{} }
func (s *foldAddStub) ReplaceFrom(contractsupply.FileFoldSnapshot) {}
func (s *foldAddStub) Add(envelope Envelope) bool {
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
		ok, err := FoldAdd(stub, Envelope{FactID: "f1"})
		if err != nil {
			t.Fatalf("FoldAdd() error = %v, want nil", err)
		}
		if !ok || len(stub.added) != 1 || stub.added[0].FactID != "f1" {
			t.Fatalf("FoldAdd() = %v/%+v, want true/one f1", ok, stub.added)
		}
	})

	t.Run("non-adder snapshot fails closed", func(t *testing.T) {
		t.Parallel()
		if _, err := FoldAdd(foldNoAddStub{}, Envelope{FactID: "f1"}); err == nil {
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
