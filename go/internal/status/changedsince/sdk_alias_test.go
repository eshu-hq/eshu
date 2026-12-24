// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package changedsince

import (
	"slices"
	"testing"

	sdkchangedsince "github.com/eshu-hq/eshu-sdk/runtimecontract/status/changedsince"
)

var (
	_ *Category          = (*sdkchangedsince.Category)(nil)
	_ *CategoryDelta     = (*sdkchangedsince.CategoryDelta)(nil)
	_ *Classification    = (*sdkchangedsince.Classification)(nil)
	_ *Counts            = (*sdkchangedsince.Counts)(nil)
	_ *Filter            = (*sdkchangedsince.Filter)(nil)
	_ *Summary           = (*sdkchangedsince.Summary)(nil)
	_ *UnavailableReason = (*sdkchangedsince.UnavailableReason)(nil)
)

func TestSDKAliasParity(t *testing.T) {
	t.Parallel()

	// Pin historic wire literals and bounds from base commit 93fdea6fba
	// alongside SDK alias-identity checks.
	classifications := []struct {
		name string
		got  Classification
		sdk  sdkchangedsince.Classification
		want Classification
	}{
		{"Added", Added, sdkchangedsince.Added, "added"},
		{"Updated", Updated, sdkchangedsince.Updated, "updated"},
		{"Unchanged", Unchanged, sdkchangedsince.Unchanged, "unchanged"},
		{"Retired", Retired, sdkchangedsince.Retired, "retired"},
		{"Superseded", Superseded, sdkchangedsince.Superseded, "superseded"},
	}
	for _, tc := range classifications {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	categories := []struct {
		name string
		got  Category
		sdk  sdkchangedsince.Category
		want Category
	}{
		{"CategoryFiles", CategoryFiles, sdkchangedsince.CategoryFiles, "files"},
		{"CategoryContentEntities", CategoryContentEntities, sdkchangedsince.CategoryContentEntities, "content_entities"},
		{"CategoryFacts", CategoryFacts, sdkchangedsince.CategoryFacts, "facts"},
	}
	for _, tc := range categories {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	unavailable := []struct {
		name string
		got  UnavailableReason
		sdk  sdkchangedsince.UnavailableReason
		want UnavailableReason
	}{
		{"UnavailableRetentionExpired", UnavailableRetentionExpired, sdkchangedsince.UnavailableRetentionExpired, "retention_expired"},
		{"UnavailableBaselineNotComparable", UnavailableBaselineNotComparable, sdkchangedsince.UnavailableBaselineNotComparable, "baseline_not_comparable"},
	}
	for _, tc := range unavailable {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %q (sdk=%q), want %q", tc.name, tc.got, tc.sdk, tc.want)
		}
	}

	limits := []struct {
		name string
		got  int
		sdk  int
		want int
	}{
		{"DefaultSampleLimit", DefaultSampleLimit, sdkchangedsince.DefaultSampleLimit, 25},
		{"MaxSampleLimit", MaxSampleLimit, sdkchangedsince.MaxSampleLimit, 200},
		{"MaxSampleOffset", MaxSampleOffset, sdkchangedsince.MaxSampleOffset, 10000},
		{"MaxServiceScopeCandidates", MaxServiceScopeCandidates, sdkchangedsince.MaxServiceScopeCandidates, 20},
	}
	for _, tc := range limits {
		if tc.got != tc.sdk || tc.got != tc.want {
			t.Fatalf("%s = %d (sdk=%d), want %d", tc.name, tc.got, tc.sdk, tc.want)
		}
	}
	wantCategories := []Category{"files", "content_entities", "facts"}
	if !slices.Equal(Categories, sdkchangedsince.Categories) || !slices.Equal(Categories, wantCategories) {
		t.Fatalf("Categories = %v (sdk=%v), want %v", Categories, sdkchangedsince.Categories, wantCategories)
	}
}
