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

	// Pin historic wire literals from base commit 93fdea6fba alongside the
	// SDK alias-identity checks so SDK constant drift fails this test.
	kindLiterals := []struct {
		name string
		got  ScopeKind
		sdk  sdkscope.ScopeKind
		want ScopeKind
	}{
		{"KindRepository", KindRepository, sdkscope.KindRepository, "repository"},
		{"KindAccount", KindAccount, sdkscope.KindAccount, "account"},
		{"KindRegion", KindRegion, sdkscope.KindRegion, "region"},
		{"KindCluster", KindCluster, sdkscope.KindCluster, "cluster"},
		{"KindStateSnapshot", KindStateSnapshot, sdkscope.KindStateSnapshot, "state_snapshot"},
		{"KindRepositoryRef", KindRepositoryRef, sdkscope.KindRepositoryRef, "repository_ref"},
	}
	for _, tc := range kindLiterals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	collectorLiterals := []struct {
		name string
		got  CollectorKind
		sdk  sdkscope.CollectorKind
		want CollectorKind
	}{
		{"CollectorGit", CollectorGit, sdkscope.CollectorGit, "git"},
		{"CollectorAWS", CollectorAWS, sdkscope.CollectorAWS, "aws"},
		{"CollectorTerraformState", CollectorTerraformState, sdkscope.CollectorTerraformState, "terraform_state"},
		{"CollectorKubernetesLive", CollectorKubernetesLive, sdkscope.CollectorKubernetesLive, "kubernetes_live"},
		{"CollectorSecurityAlert", CollectorSecurityAlert, sdkscope.CollectorSecurityAlert, "security_alert"},
		{"CollectorCloudflare", CollectorCloudflare, sdkscope.CollectorCloudflare, "cloudflare"},
	}
	for _, tc := range collectorLiterals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	generationStatusLiterals := []struct {
		name string
		got  GenerationStatus
		sdk  sdkscope.GenerationStatus
		want GenerationStatus
	}{
		{"GenerationStatusPending", GenerationStatusPending, sdkscope.GenerationStatusPending, "pending"},
		{"GenerationStatusActive", GenerationStatusActive, sdkscope.GenerationStatusActive, "active"},
		{"GenerationStatusSuperseded", GenerationStatusSuperseded, sdkscope.GenerationStatusSuperseded, "superseded"},
		{"GenerationStatusCompleted", GenerationStatusCompleted, sdkscope.GenerationStatusCompleted, "completed"},
		{"GenerationStatusFailed", GenerationStatusFailed, sdkscope.GenerationStatusFailed, "failed"},
	}
	for _, tc := range generationStatusLiterals {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	if TriggerKindSnapshot != sdkscope.TriggerKindSnapshot {
		t.Fatalf("TriggerKindSnapshot = %q, want sdk %q", TriggerKindSnapshot, sdkscope.TriggerKindSnapshot)
	}
	if TriggerKindSnapshot != "snapshot" {
		t.Fatalf("TriggerKindSnapshot = %q, want %q", TriggerKindSnapshot, "snapshot")
	}
	if GitRepositoryScopePrefix != sdkscope.GitRepositoryScopePrefix {
		t.Fatalf("GitRepositoryScopePrefix = %q, want sdk %q", GitRepositoryScopePrefix, sdkscope.GitRepositoryScopePrefix)
	}
	if GitRepositoryScopePrefix != "git-repository-scope:" {
		t.Fatalf("GitRepositoryScopePrefix = %q, want %q", GitRepositoryScopePrefix, "git-repository-scope:")
	}
	if len(AllCollectorKinds()) != len(sdkscope.AllCollectorKinds()) || len(AllCollectorKinds()) == 0 {
		t.Fatalf("AllCollectorKinds() len = %d, want %d", len(AllCollectorKinds()), len(sdkscope.AllCollectorKinds()))
	}
	got, err := NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	want, wantErr := sdkscope.NewTerraformStateSnapshotScope("repo-1", "s3", "s3://bucket/state.tfstate", nil)
	if err != nil || wantErr != nil || got.ScopeID != want.ScopeID || got.ScopeKind != "state_snapshot" {
		t.Fatalf("NewTerraformStateSnapshotScope() = (%q, %q, %v), want (%q, %q, %v)", got.ScopeID, got.ScopeKind, err, want.ScopeID, "state_snapshot", wantErr)
	}
}
