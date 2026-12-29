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

// TestDSNForDeferredPartitionMemoProofPrefersFirstDSN pins the proof-DSN
// precedence: the deferred-partition DSN wins when both are set. It kills
// the dsn.go:18 cond mutant (!= to ==), which would fall through and return
// the second DSN instead. The probe runs in a subtest whose completion the
// parent records, so a mutant that diverts to t.Skip fails the parent
// instead of passing vacuously.
func TestDSNForDeferredPartitionMemoProofPrefersFirstDSN(t *testing.T) {
	t.Setenv("ESHU_DEFERRED_PARTITION_PROOF_DSN", "deferred-proof")
	t.Setenv("ESHU_LATEST_GENERATION_PROOF_DSN", "latest-proof")

	returned := false
	t.Run("probe", func(t *testing.T) {
		if got := DSNForDeferredPartitionMemoProof(t); got != "deferred-proof" {
			t.Fatalf("DSN = %q, want %q (first DSN wins)", got, "deferred-proof")
		}
		returned = true
	})
	if !returned {
		t.Fatal("helper skipped instead of returning the first DSN")
	}
}

// TestDSNForDeferredPartitionMemoProofFallsBackToSecondDSN pins the
// fallback: with only the latest-generation DSN set the helper returns it
// and never skips. It kills the dsn.go:21 cond mutant (!= to ==), which
// would skip; the parent fails when the probe never returns.
func TestDSNForDeferredPartitionMemoProofFallsBackToSecondDSN(t *testing.T) {
	t.Setenv("ESHU_DEFERRED_PARTITION_PROOF_DSN", "")
	t.Setenv("ESHU_LATEST_GENERATION_PROOF_DSN", "latest-proof")

	returned := false
	t.Run("probe", func(t *testing.T) {
		if got := DSNForDeferredPartitionMemoProof(t); got != "latest-proof" {
			t.Fatalf("DSN = %q, want %q (fallback DSN)", got, "latest-proof")
		}
		returned = true
	})
	if !returned {
		t.Fatal("helper skipped instead of returning the fallback DSN")
	}
}
