// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package selection

import (
	"testing"
	"time"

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

	// Pin historic wire literals from base commit 93fdea6fba alongside SDK
	// alias-identity checks so SDK constant drift fails this test.
	states := []struct {
		name string
		got  State
		sdk  sdkselection.State
		want State
	}{
		{"StateSelected", StateSelected, sdkselection.StateSelected, "selected"},
		{"StateArchivedExcluded", StateArchivedExcluded, sdkselection.StateArchivedExcluded, "archived_excluded"},
		{"StateRuleExcluded", StateRuleExcluded, sdkselection.StateRuleExcluded, "rule_excluded"},
		{"StateNotListed", StateNotListed, sdkselection.StateNotListed, "not_listed"},
	}
	for _, tc := range states {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	aggregates := []struct {
		name string
		got  Aggregate
		sdk  sdkselection.Aggregate
		want Aggregate
	}{
		{"AggregateSelected", AggregateSelected, sdkselection.AggregateSelected, "selected"},
		{"AggregateNotSelected", AggregateNotSelected, sdkselection.AggregateNotSelected, "not_selected"},
		{"AggregatePendingConfirmation", AggregatePendingConfirmation, sdkselection.AggregatePendingConfirmation, "pending_confirmation"},
		{"AggregateExcludedStillIngested", AggregateExcludedStillIngested, sdkselection.AggregateExcludedStillIngested, "excluded_still_ingested"},
		{"AggregateUnknown", AggregateUnknown, sdkselection.AggregateUnknown, "unknown"},
	}
	for _, tc := range aggregates {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	upstreams := []struct {
		name string
		got  UpstreamClassification
		sdk  sdkselection.UpstreamClassification
		want UpstreamClassification
	}{
		{"UpstreamTransferred", UpstreamTransferred, sdkselection.UpstreamTransferred, "transferred"},
		{"UpstreamRenamed", UpstreamRenamed, sdkselection.UpstreamRenamed, "renamed"},
		{"UpstreamStillPresent", UpstreamStillPresent, sdkselection.UpstreamStillPresent, "still_present"},
		{"UpstreamNotFoundOrInaccessible", UpstreamNotFoundOrInaccessible, sdkselection.UpstreamNotFoundOrInaccessible, "not_found_or_inaccessible"},
	}
	for _, tc := range upstreams {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	if ConfirmationMinSpan != sdkselection.ConfirmationMinSpan {
		t.Fatalf("ConfirmationMinSpan = %v, want sdk %v", ConfirmationMinSpan, sdkselection.ConfirmationMinSpan)
	}
	if ConfirmationMinSpan != 5*time.Minute {
		t.Fatalf("ConfirmationMinSpan = %v, want %v", ConfirmationMinSpan, 5*time.Minute)
	}
	if got, want := Confirmed(Observation{}), sdkselection.Confirmed(sdkselection.Observation{}); got != want || got {
		t.Fatalf("Confirmed(zero) = %v, want false (sdk=%v)", got, want)
	}
}
