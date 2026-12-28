// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

const impactRoutesGoldenPath = "testdata/impact_routes_golden.json"

type impactRouteSourceProvenance struct {
	Repo   string `json:"repo"`
	Commit string `json:"commit"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type impactRouteCallGolden struct {
	Gate     bool            `json:"gate"`
	Granted  bool            `json:"granted"`
	ImageRef string          `json:"image_ref"`
	Profile  string          `json:"profile"`
	Want     impactReadRoute `json:"want"`
}

type impactExplainRoutesCallGolden struct {
	Gate         bool            `json:"gate"`
	Granted      bool            `json:"granted"`
	ImageRef     string          `json:"image_ref"`
	CVEID        string          `json:"cve_id"`
	AdvisoryID   string          `json:"advisory_id"`
	FindingID    string          `json:"finding_id"`
	WantPublicID impactReadRoute `json:"want_public_id"`
	WantSelector impactReadRoute `json:"want_selector"`
}

type impactRoutesGoldenFixture struct {
	Provenance struct {
		Description      string                        `json:"description"`
		CanonicalSources []impactRouteSourceProvenance `json:"canonical_sources"`
	} `json:"provenance"`
	AllRoutes            []impactReadRoute               `json:"all_routes"`
	RouteForCall         []impactRouteCallGolden         `json:"route_for_call"`
	ExplainRoutesForCall []impactExplainRoutesCallGolden `json:"explain_routes_for_call"`
}

func loadImpactRoutesGolden(t *testing.T) impactRoutesGoldenFixture {
	t.Helper()
	raw, err := os.ReadFile(filepath.Clean(impactRoutesGoldenPath))
	if err != nil {
		t.Fatalf("read %s: %v", impactRoutesGoldenPath, err)
	}
	var fixture impactRoutesGoldenFixture
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatalf("decode %s: %v", impactRoutesGoldenPath, err)
	}
	if len(fixture.Provenance.CanonicalSources) < 2 {
		t.Fatalf("%s: provenance canonical_sources = %d, want >= 2 (eshu + eshu-api)",
			impactRoutesGoldenPath, len(fixture.Provenance.CanonicalSources))
	}
	for i, src := range fixture.Provenance.CanonicalSources {
		if src.Repo == "" || src.Commit == "" || src.Path == "" || len(src.SHA256) != 64 {
			t.Fatalf("%s: canonical_sources[%d] incomplete provenance: %+v", impactRoutesGoldenPath, i, src)
		}
	}
	if len(fixture.RouteForCall) != 32 {
		t.Fatalf("%s: route_for_call count = %d, want 32 (full 2x2x2x4 Cartesian table)",
			impactRoutesGoldenPath, len(fixture.RouteForCall))
	}
	if len(fixture.ExplainRoutesForCall) != 64 {
		t.Fatalf("%s: explain_routes_for_call count = %d, want 64 (full 2^6 Cartesian table)",
			impactRoutesGoldenPath, len(fixture.ExplainRoutesForCall))
	}
	return fixture
}

func diffImpactRoutesAgainstGolden(fixture impactRoutesGoldenFixture) []string {
	var diffs []string
	if got := allImpactReadRoutes(); !slices.Equal(got, fixture.AllRoutes) {
		diffs = append(diffs, fmt.Sprintf("allImpactReadRoutes() = %v, golden = %v", got, fixture.AllRoutes))
	}
	for i, tc := range fixture.RouteForCall {
		got := impactRouteForCall(tc.Gate, tc.Granted, tc.ImageRef, tc.Profile)
		if got != tc.Want {
			diffs = append(diffs, fmt.Sprintf("route_for_call[%d](%v,%v,%q,%q) = %q, golden = %q",
				i, tc.Gate, tc.Granted, tc.ImageRef, tc.Profile, got, tc.Want))
		}
	}
	for i, tc := range fixture.ExplainRoutesForCall {
		gotPub, gotSel := impactExplainRoutesForCall(
			tc.Gate, tc.Granted, tc.ImageRef, tc.CVEID, tc.AdvisoryID, tc.FindingID,
		)
		if gotPub != tc.WantPublicID || gotSel != tc.WantSelector {
			diffs = append(diffs, fmt.Sprintf("explain_routes_for_call[%d](%v,%v,%q,%q,%q,%q) = (%q,%q), golden = (%q,%q)",
				i, tc.Gate, tc.Granted, tc.ImageRef, tc.CVEID, tc.AdvisoryID, tc.FindingID,
				gotPub, gotSel, tc.WantPublicID, tc.WantSelector))
		}
	}
	return diffs
}

func TestImpactRoutesDifferentialGolden(t *testing.T) {
	t.Parallel()
	fixture := loadImpactRoutesGolden(t)
	if diffs := diffImpactRoutesAgainstGolden(fixture); len(diffs) > 0 {
		t.Fatalf("inlined impact routes drifted from golden %s:\n%v", impactRoutesGoldenPath, diffs)
	}
}

func TestImpactRoutesDifferentialGoldenCatchesMutation(t *testing.T) {
	t.Parallel()
	fixture := loadImpactRoutesGolden(t)
	// Mutate one route_for_call expectation and one explain expectation; the
	// differential check must report both drifts instead of silently passing.
	fixture.RouteForCall[len(fixture.RouteForCall)-1].Want = routeLegacy
	fixture.ExplainRoutesForCall[len(fixture.ExplainRoutesForCall)-1].WantSelector = routeLegacy
	diffs := diffImpactRoutesAgainstGolden(fixture)
	if len(diffs) != 2 {
		t.Fatalf("diffImpactRoutesAgainstGolden on 2 mutated golden rows returned %d diffs (%v), want 2",
			len(diffs), diffs)
	}
}

func TestImpactRouteForCallEdgeInputs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		gate     bool
		granted  bool
		imageRef string
		profile  string
		want     impactReadRoute
	}{
		{name: "ungranted whitespace image counts as non-empty", gate: true, imageRef: " ", want: routeSupportsImage},
		{name: "ungranted uppercase PRECISE is not precise", gate: true, profile: "PRECISE", want: routeWinners},
		{name: "ungranted padded precise is not precise", gate: true, profile: " precise ", want: routeWinners},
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

func TestImpactExplainRoutesForCallEdgeInputs(t *testing.T) {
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
			name:         "ungranted whitespace image counts as non-empty",
			gate:         true,
			imageRef:     " ",
			wantPublicID: routeSupportsFindingID,
			wantSelector: routeSupportsImage,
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
