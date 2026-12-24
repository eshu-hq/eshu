// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package semantic

import (
	"testing"

	sdksemantic "github.com/eshu-hq/eshu-sdk/runtimecontract/status/semantic"
)

var (
	_ *ExtractionAuditSnapshot = (*sdksemantic.ExtractionAuditSnapshot)(nil)
	_ *ExtractionJSON          = (*sdksemantic.ExtractionJSON)(nil)
	_ *ExtractionStatus        = (*sdksemantic.ExtractionStatus)(nil)
	_ *ProviderProfileJSON     = (*sdksemantic.ProviderProfileJSON)(nil)
	_ *ProviderProfileStatus   = (*sdksemantic.ProviderProfileStatus)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if ExtractionAvailable != sdksemantic.ExtractionAvailable ||
		ExtractionDisabledByPolicy != sdksemantic.ExtractionDisabledByPolicy {
		t.Fatal("semantic constant alias diverged from pinned runtimecontract SDK")
	}
	got := DefaultExtractionStatus()
	want := sdksemantic.DefaultExtractionStatus()
	if got.State != want.State || RenderExtractionLine(got) != sdksemantic.RenderExtractionLine(want) {
		t.Fatalf("DefaultExtractionStatus() = %+v, want %+v", got, want)
	}
}
