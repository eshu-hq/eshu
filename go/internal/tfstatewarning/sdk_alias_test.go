// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstatewarning

import (
	"testing"

	sdktfstatewarning "github.com/eshu-hq/eshu-sdk/runtimecontract/tfstatewarning"
)

var _ *Classification = (*sdktfstatewarning.Classification)(nil)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if WarningKindProviderSchemaNotCovered != sdktfstatewarning.WarningKindProviderSchemaNotCovered ||
		ReasonProviderNotInSchemaBundle != sdktfstatewarning.ReasonProviderNotInSchemaBundle ||
		SeverityWarning != sdktfstatewarning.SeverityWarning {
		t.Fatal("tfstatewarning constant alias diverged from pinned runtimecontract SDK")
	}
	got, ok := Classify(WarningKindProviderSchemaNotCovered, ReasonProviderNotInSchemaBundle)
	want, wantOK := sdktfstatewarning.Classify(WarningKindProviderSchemaNotCovered, ReasonProviderNotInSchemaBundle)
	if ok != wantOK || got != want {
		t.Fatalf("Classify() = (%+v, %v), want (%+v, %v)", got, ok, want, wantOK)
	}
}
