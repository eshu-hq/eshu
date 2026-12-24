// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package selection

import (
	"testing"

	sdkselection "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/selection"
)

var (
	_ *Aggregate              = (*sdkselection.Aggregate)(nil)
	_ *Observation            = (*sdkselection.Observation)(nil)
	_ *PageSelections         = (*sdkselection.PageSelections)(nil)
	_ *State                  = (*sdkselection.State)(nil)
	_ *Summary                = (*sdkselection.Summary)(nil)
	_ *UpstreamClassification = (*sdkselection.UpstreamClassification)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	if AggregateSelected != sdkselection.AggregateSelected ||
		ConfirmationMinSpan != sdkselection.ConfirmationMinSpan {
		t.Fatal("selection constant alias diverged from pinned runtimecontract SDK")
	}
	if got, want := Confirmed(Observation{}), sdkselection.Confirmed(sdkselection.Observation{}); got != want {
		t.Fatalf("Confirmed(zero) = %v, want %v", got, want)
	}
}
