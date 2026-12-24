// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package truth

import (
	"testing"

	sdktruth "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
)

var (
	_ *Citation            = (*sdktruth.Citation)(nil)
	_ *Contract            = (*sdktruth.Contract)(nil)
	_ *DeploymentTruthTier = (*sdktruth.DeploymentTruthTier)(nil)
	_ *Evidence            = (*sdktruth.Evidence)(nil)
	_ *Layer               = (*sdktruth.Layer)(nil)
	_ *Provenance          = (*sdktruth.Provenance)(nil)
	_ *ProvenanceBasis     = (*sdktruth.ProvenanceBasis)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic wire literals from base commit 93fdea6fba alongside SDK
	// alias-identity checks so SDK constant drift fails this test.
	layers := []struct {
		name string
		got  Layer
		sdk  sdktruth.Layer
		want Layer
	}{
		{"LayerSourceDeclaration", LayerSourceDeclaration, sdktruth.LayerSourceDeclaration, "source_declaration"},
		{"LayerAppliedDeclaration", LayerAppliedDeclaration, sdktruth.LayerAppliedDeclaration, "applied_declaration"},
		{"LayerObservedResource", LayerObservedResource, sdktruth.LayerObservedResource, "observed_resource"},
		{"LayerCanonicalAsset", LayerCanonicalAsset, sdktruth.LayerCanonicalAsset, "canonical_asset"},
	}
	for _, tc := range layers {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	tiers := []struct {
		name string
		got  DeploymentTruthTier
		sdk  sdktruth.DeploymentTruthTier
		want DeploymentTruthTier
	}{
		{"TierRuntimeConfirmed", TierRuntimeConfirmed, sdktruth.TierRuntimeConfirmed, "runtime_confirmed"},
		{"TierProvenanceCIDeclared", TierProvenanceCIDeclared, sdktruth.TierProvenanceCIDeclared, "provenance_ci_declared"},
		{"TierDeclaredRef", TierDeclaredRef, sdktruth.TierDeclaredRef, "declared_ref"},
		{"TierConfigOnly", TierConfigOnly, sdktruth.TierConfigOnly, "config_only"},
	}
	for _, tc := range tiers {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	bases := []struct {
		name string
		got  ProvenanceBasis
		sdk  sdktruth.ProvenanceBasis
		want ProvenanceBasis
	}{
		{"ProvenanceBasisSourceContent", ProvenanceBasisSourceContent, sdktruth.ProvenanceBasisSourceContent, "source_content"},
		{"ProvenanceBasisGraphProjection", ProvenanceBasisGraphProjection, sdktruth.ProvenanceBasisGraphProjection, "graph_projection"},
		{"ProvenanceBasisAssertion", ProvenanceBasisAssertion, sdktruth.ProvenanceBasisAssertion, "assertion"},
		{"ProvenanceBasisDerived", ProvenanceBasisDerived, sdktruth.ProvenanceBasisDerived, "derived"},
	}
	for _, tc := range bases {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	gotLayer, err := ParseLayer("canonical_asset")
	wantLayer, wantErr := sdktruth.ParseLayer("canonical_asset")
	if err != nil || wantErr != nil || gotLayer != wantLayer || gotLayer != "canonical_asset" {
		t.Fatalf("ParseLayer() = (%q, %v), want (%q, %v)", gotLayer, err, wantLayer, wantErr)
	}
	gotTier, err := ParseDeploymentTruthTier("runtime_confirmed")
	wantTier, wantErr := sdktruth.ParseDeploymentTruthTier("runtime_confirmed")
	if err != nil || wantErr != nil || gotTier != wantTier || gotTier != "runtime_confirmed" {
		t.Fatalf("ParseDeploymentTruthTier() = (%q, %v), want (%q, %v)", gotTier, err, wantTier, wantErr)
	}
}
