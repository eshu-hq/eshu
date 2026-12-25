// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import "testing"

func TestImpactRouteForCallParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		gate     bool
		granted  bool
		imageRef string
		profile  string
		want     impactReadRoute
	}{
		{name: "gate off unscoped", gate: false, want: routeLegacy},
		{name: "gate off granted with image and precise", gate: false, granted: true, imageRef: "registry.example/app:1", profile: impactProfilePrecise, want: routeLegacy},
		{name: "granted wins over image and precise", gate: true, granted: true, imageRef: "registry.example/app:1", profile: impactProfilePrecise, want: routeSupportsGrant},
		{name: "granted bare", gate: true, granted: true, want: routeSupportsGrant},
		{name: "ungranted image wins over precise", gate: true, imageRef: "registry.example/app:1", profile: impactProfilePrecise, want: routeSupportsImage},
		{name: "ungranted whitespace image counts as non-empty", gate: true, imageRef: " ", want: routeSupportsImage},
		{name: "ungranted exact precise profile", gate: true, profile: impactProfilePrecise, want: routeWinnersSupplement},
		{name: "ungranted uppercase PRECISE is not precise", gate: true, profile: "PRECISE", want: routeWinners},
		{name: "ungranted padded precise is not precise", gate: true, profile: " precise ", want: routeWinners},
		{name: "ungranted comprehensive profile", gate: true, profile: impactProfileComprehensive, want: routeWinners},
		{name: "ungranted default", gate: true, want: routeWinners},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := impactRouteForCall(tc.gate, tc.granted, tc.imageRef, tc.profile); got != tc.want {
				t.Fatalf("impactRouteForCall(%v, %v, %q, %q) = %q, want %q",
					tc.gate, tc.granted, tc.imageRef, tc.profile, got, tc.want)
			}
		})
	}
}

func TestImpactExplainRoutesForCallParity(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name         string
		gate         bool
		granted      bool
		imageRef     string
		cveID        string
		advisoryID   string
		findingID    string
		wantPublicID impactReadRoute
		wantSelector impactReadRoute
	}{
		{
			name:         "gate off",
			gate:         false,
			granted:      true,
			imageRef:     "registry.example/app:1",
			cveID:        "CVE-2026-00001",
			wantPublicID: routeLegacy,
			wantSelector: routeLegacy,
		},
		{
			name:         "granted bare",
			gate:         true,
			granted:      true,
			wantPublicID: routeSupportsGrant,
			wantSelector: routeSupportsGrant,
		},
		{
			name:         "granted with image and selectors",
			gate:         true,
			granted:      true,
			imageRef:     "registry.example/app:1",
			cveID:        "CVE-2026-00001",
			findingID:    "finding-1",
			wantPublicID: routeSupportsGrant,
			wantSelector: routeSupportsGrant,
		},
		{
			name:         "ungranted image only keeps publicID on supports_finding_id",
			gate:         true,
			imageRef:     "registry.example/app:1",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsImage,
		},
		{
			name:         "ungranted image with cve and findingID overrides selector only",
			gate:         true,
			imageRef:     "registry.example/app:1",
			cveID:        "CVE-2026-00001",
			findingID:    "finding-1",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsImage,
		},
		{
			name:         "ungranted whitespace image counts as non-empty",
			gate:         true,
			imageRef:     " ",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsImage,
		},
		{
			name:         "ungranted cve only",
			gate:         true,
			cveID:        "CVE-2026-00001",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsSelector,
		},
		{
			name:         "ungranted advisory only",
			gate:         true,
			advisoryID:   "GHSA-xxxx-yyyy-zzzz",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsSelector,
		},
		{
			name:         "ungranted findingID only",
			gate:         true,
			findingID:    "finding-1",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsSelector,
		},
		{
			name:         "ungranted whitespace cve counts as non-empty",
			gate:         true,
			cveID:        " ",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsSelector,
		},
		{
			name:         "ungranted whitespace findingID counts as non-empty",
			gate:         true,
			findingID:    " ",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsSelector,
		},
		{
			name:         "ungranted empty filter keeps legacy selector",
			gate:         true,
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeLegacy,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			gotPublicID, gotSelector := impactExplainRoutesForCall(
				tc.gate, tc.granted, tc.imageRef, tc.cveID, tc.advisoryID, tc.findingID,
			)
			if gotPublicID != tc.wantPublicID || gotSelector != tc.wantSelector {
				t.Fatalf("impactExplainRoutesForCall(%v, %v, %q, %q, %q, %q) = (%q, %q), want (%q, %q)",
					tc.gate, tc.granted, tc.imageRef, tc.cveID, tc.advisoryID, tc.findingID,
					gotPublicID, gotSelector, tc.wantPublicID, tc.wantSelector)
			}
		})
	}
}
