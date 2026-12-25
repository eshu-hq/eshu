// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package selection

import (
	"testing"
	"time"

	sdkselection "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/selection"
	"github.com/eshu-hq/eshu/go/internal/testutil/sdklockstep"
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

	// Pin every exported wire constant against its historic literal from base
	// commit 93fdea6fba and assert SDK/local count lockstep.
	sdklockstep.Verify(t, sdklockstep.Spec{
		LocalPkg: "github.com/eshu-hq/eshu/go/internal/scope/selection",
		SDKPkg:   "github.com/eshu-hq/eshu-sdk/runtimecontract/scope/selection",
		Pins: map[string]sdklockstep.Pin{
			"AggregateExcludedStillIngested": {Local: AggregateExcludedStillIngested, SDK: sdkselection.AggregateExcludedStillIngested, Want: "excluded_still_ingested"},
			"AggregateNotSelected":           {Local: AggregateNotSelected, SDK: sdkselection.AggregateNotSelected, Want: "not_selected"},
			"AggregatePendingConfirmation":   {Local: AggregatePendingConfirmation, SDK: sdkselection.AggregatePendingConfirmation, Want: "pending_confirmation"},
			"AggregateSelected":              {Local: AggregateSelected, SDK: sdkselection.AggregateSelected, Want: "selected"},
			"AggregateUnknown":               {Local: AggregateUnknown, SDK: sdkselection.AggregateUnknown, Want: "unknown"},
			"ConfirmationMinSpan":            {Local: ConfirmationMinSpan, SDK: sdkselection.ConfirmationMinSpan, Want: 5 * time.Minute},
			"StateArchivedExcluded":          {Local: StateArchivedExcluded, SDK: sdkselection.StateArchivedExcluded, Want: "archived_excluded"},
			"StateNotListed":                 {Local: StateNotListed, SDK: sdkselection.StateNotListed, Want: "not_listed"},
			"StateRuleExcluded":              {Local: StateRuleExcluded, SDK: sdkselection.StateRuleExcluded, Want: "rule_excluded"},
			"StateSelected":                  {Local: StateSelected, SDK: sdkselection.StateSelected, Want: "selected"},
			"UpstreamNotFoundOrInaccessible": {Local: UpstreamNotFoundOrInaccessible, SDK: sdkselection.UpstreamNotFoundOrInaccessible, Want: "not_found_or_inaccessible"},
			"UpstreamRenamed":                {Local: UpstreamRenamed, SDK: sdkselection.UpstreamRenamed, Want: "renamed"},
			"UpstreamStillPresent":           {Local: UpstreamStillPresent, SDK: sdkselection.UpstreamStillPresent, Want: "still_present"},
			"UpstreamTransferred":            {Local: UpstreamTransferred, SDK: sdkselection.UpstreamTransferred, Want: "transferred"},
		},
	})

	if got, want := Confirmed(Observation{}), sdkselection.Confirmed(sdkselection.Observation{}); got != want || got {
		t.Fatalf("Confirmed(zero) = %v, want false (sdk=%v)", got, want)
	}
}
