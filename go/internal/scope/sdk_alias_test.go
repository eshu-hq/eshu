// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scope

import (
	"testing"

	sdkscope "github.com/eshu-hq/eshu-sdk/runtimecontract/scope"
)

var (
	_ *CollectorKind          = (*sdkscope.CollectorKind)(nil)
	_ *GenerationStatus       = (*sdkscope.GenerationStatus)(nil)
	_ *IngestionScope         = (*sdkscope.IngestionScope)(nil)
	_ *ScopeGeneration        = (*sdkscope.ScopeGeneration)(nil)
	_ *ScopeKind              = (*sdkscope.ScopeKind)(nil)
	_ *SecurityAlertTargetSet = (*sdkscope.SecurityAlertTargetSet)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if CollectorTerraformState != sdkscope.CollectorTerraformState ||
		KindStateSnapshot != sdkscope.KindStateSnapshot ||
		GenerationStatusActive != sdkscope.GenerationStatusActive {
		t.Fatal("scope constant alias diverged from pinned runtimecontract SDK")
	}
	if len(AllCollectorKinds()) != len(sdkscope.AllCollectorKinds()) {
		t.Fatalf("AllCollectorKinds() len = %d, want %d", len(AllCollectorKinds()), len(sdkscope.AllCollectorKinds()))
	}
	got, err := NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	want, wantErr := sdkscope.NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	if err != nil || wantErr != nil || got.ScopeID != want.ScopeID {
		t.Fatalf("NewTerraformStateSnapshotScope() = (%q, %v), want (%q, %v)", got.ScopeID, err, want.ScopeID, wantErr)
	}
}
