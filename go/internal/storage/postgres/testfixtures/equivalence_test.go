// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package testfixtures

import (
	"reflect"
	"testing"
)

var (
	_ = ActivationRepositoryFact
	_ = AssertObligationStateToken
	_ = CatalogScope
	_ = CatalogGeneration
	_ = FactChannel
	_ = OpenDeferredPartitionMemoProofDB
	_ = ProvisionDeferredPartitionMemoSchema
	_ = SeedDeferredPartitionFixture
	_ = SeedMemoProofScopesAndFacts
	_ = DSNForDeferredPartitionMemoProof
	_ = SeedScope
	_ = SeedSupersededGeneration
	_ = TargetedMaintenanceProofDSN
	_ = NewTargetedDiffPair
	_ = DiffStates
	_ = ChangedRows
	_ = AssertPhaseCommittedAfterEvidence
	_ = PartitionSet
	_ = PartitionsOf
	_ = UnchangedTimestampOnly
	_ = SortedPartitions
	_ = WorkIDs
	_ = SeedTargetedCorpus
	_ = SeedTargetedArgoCD
	_ = SeedTargetedMonoGeneration
)

func TestExportedTypeSurface(t *testing.T) {
	tests := []struct {
		name string
		want reflect.Type
	}{
		{name: "MemoProofFixture", want: reflect.TypeOf((*MemoProofFixture)(nil)).Elem()},
		{name: "TargetedDiffPair", want: reflect.TypeOf((*TargetedDiffPair)(nil)).Elem()},
		{name: "TargetedDiffRow", want: reflect.TypeOf((*TargetedDiffRow)(nil)).Elem()},
		{name: "TargetedDiffState", want: reflect.TypeOf((*TargetedDiffState)(nil)).Elem()},
		{name: "TargetedDiffReport", want: reflect.TypeOf((*TargetedDiffReport)(nil)).Elem()},
		{name: "HookBeginner", want: reflect.TypeOf((*HookBeginner)(nil)).Elem()},
		{name: "HookTransaction", want: reflect.TypeOf((*HookTransaction)(nil)).Elem()},
	}
	for _, tt := range tests {
		if tt.want.Name() != tt.name {
			t.Errorf("type name = %q, want %q", tt.want.Name(), tt.name)
		}
	}
}

func TestExportedValueSurface(t *testing.T) {
	values := []any{
		DeferredPartitionProofSchemaSQL,
		DeferredPartitionMemoProofSchemaSQL,
		TargetedGCPScope,
		TargetedArgoAppSet,
		TargetedDiffBase,
		TargetedDiffArmsAt,
	}
	for i, v := range values {
		if v == nil {
			t.Errorf("values[%d] is nil", i)
		}
	}
}
