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

	if LayerCanonicalAsset != sdktruth.LayerCanonicalAsset ||
		TierRuntimeConfirmed != sdktruth.TierRuntimeConfirmed {
		t.Fatal("truth constant alias diverged from pinned runtimecontract SDK")
	}
	gotLayer, err := ParseLayer(string(LayerCanonicalAsset))
	wantLayer, wantErr := sdktruth.ParseLayer(string(sdktruth.LayerCanonicalAsset))
	if err != nil || wantErr != nil || gotLayer != wantLayer {
		t.Fatalf("ParseLayer() = (%q, %v), want (%q, %v)", gotLayer, err, wantLayer, wantErr)
	}
	gotTier, err := ParseDeploymentTruthTier(string(TierRuntimeConfirmed))
	wantTier, wantErr := sdktruth.ParseDeploymentTruthTier(string(sdktruth.TierRuntimeConfirmed))
	if err != nil || wantErr != nil || gotTier != wantTier {
		t.Fatalf("ParseDeploymentTruthTier() = (%q, %v), want (%q, %v)", gotTier, err, wantTier, wantErr)
	}
}
