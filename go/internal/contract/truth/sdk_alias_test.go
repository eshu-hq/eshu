// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package truth

import (
	"testing"

	sdktruth "github.com/eshu-hq/eshu-sdk/runtimecontract/truth"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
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

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/contract/truth",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/truth",
		Pins: map[string]sdklockstep.Pin{
			"LayerAppliedDeclaration":        {Local: LayerAppliedDeclaration, SDK: sdktruth.LayerAppliedDeclaration, Want: "applied_declaration"},
			"LayerCanonicalAsset":            {Local: LayerCanonicalAsset, SDK: sdktruth.LayerCanonicalAsset, Want: "canonical_asset"},
			"LayerObservedResource":          {Local: LayerObservedResource, SDK: sdktruth.LayerObservedResource, Want: "observed_resource"},
			"LayerSourceDeclaration":         {Local: LayerSourceDeclaration, SDK: sdktruth.LayerSourceDeclaration, Want: "source_declaration"},
			"ProvenanceBasisAssertion":       {Local: ProvenanceBasisAssertion, SDK: sdktruth.ProvenanceBasisAssertion, Want: "assertion"},
			"ProvenanceBasisDerived":         {Local: ProvenanceBasisDerived, SDK: sdktruth.ProvenanceBasisDerived, Want: "derived"},
			"ProvenanceBasisGraphProjection": {Local: ProvenanceBasisGraphProjection, SDK: sdktruth.ProvenanceBasisGraphProjection, Want: "graph_projection"},
			"ProvenanceBasisSourceContent":   {Local: ProvenanceBasisSourceContent, SDK: sdktruth.ProvenanceBasisSourceContent, Want: "source_content"},
			"TierConfigOnly":                 {Local: TierConfigOnly, SDK: sdktruth.TierConfigOnly, Want: "config_only"},
			"TierDeclaredRef":                {Local: TierDeclaredRef, SDK: sdktruth.TierDeclaredRef, Want: "declared_ref"},
			"TierProvenanceCIDeclared":       {Local: TierProvenanceCIDeclared, SDK: sdktruth.TierProvenanceCIDeclared, Want: "provenance_ci_declared"},
			"TierRuntimeConfirmed":           {Local: TierRuntimeConfirmed, SDK: sdktruth.TierRuntimeConfirmed, Want: "runtime_confirmed"},
		},
	})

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
