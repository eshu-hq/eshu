// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package advisory

import (
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
)

func TestParseEvidenceDetail(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want string
		ok   bool
	}{
		{raw: "", want: EvidenceDetailFull, ok: true},
		{raw: "   ", want: EvidenceDetailFull, ok: true},
		{raw: "summary", want: EvidenceDetailSummary, ok: true},
		{raw: " handles ", want: EvidenceDetailHandles, ok: true},
		{raw: "full", want: EvidenceDetailFull, ok: true},
		{raw: "SUMMARY", want: "", ok: false},
		{raw: "compact", want: "", ok: false},
	}
	for _, tc := range cases {
		got, ok := ParseEvidenceDetail(tc.raw)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseEvidenceDetail(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}

func TestProjectEvidenceRowsSummaryHandlesAndFull(t *testing.T) {
	t.Parallel()

	pkgs := make([]AffectedPackage, 0, EvidenceHandlesMaxItems+3)
	prods := make([]AffectedProduct, 0, EvidenceHandlesMaxItems+2)
	refs := make([]ReferenceEvidence, 0, EvidenceHandlesMaxItems+1)
	factIDs := make([]string, 0, EvidenceHandlesMaxItems+4)
	for i := range EvidenceHandlesMaxItems + 3 {
		pkgs = append(pkgs, AffectedPackage{
			Source:        "ghsa",
			Ecosystem:     "npm",
			PackageID:     fmt.Sprintf("pkg-%02d", i),
			FixedVersions: []string{"1.2.3"},
			SourceFactID:  fmt.Sprintf("fact-pkg-%02d", i),
		})
	}
	for i := range EvidenceHandlesMaxItems + 2 {
		prods = append(prods, AffectedProduct{
			Source:     "nvd",
			Criteria:   fmt.Sprintf("cpe:2.3:a:vendor:prod:%d:*:*:*:*:*:*:*", i),
			Vulnerable: true,
		})
	}
	for i := range EvidenceHandlesMaxItems + 1 {
		refs = append(refs, ReferenceEvidence{
			Source:        "nvd",
			ReferenceType: "advisory",
			URL:           fmt.Sprintf("https://example.invalid/adv/%d", i),
		})
	}
	for i := range EvidenceHandlesMaxItems + 4 {
		factIDs = append(factIDs, fmt.Sprintf("fact-%02d", i))
	}

	row := EvidenceRow{
		Key:         "advisory:cve-2026-0001",
		CanonicalID: "CVE-2026-0001",
		CVEIDs:      []string{"CVE-2026-0001"},
		Sources: []SourceEvidence{{
			Source:        "nvd",
			ID:            "CVE-2026-0001",
			SeverityLabel: "critical",
			CVSSScore:     9.8,
			SourceFactIDs: []string{"f1", "f2"},
		}},
		AffectedPackages: pkgs,
		AffectedProducts: prods,
		EPSS: []EPSSObservation{{
			Source:      "first_epss",
			Probability: "0.91",
			Percentile:  "0.99",
			ScoreDate:   "2026-12-01",
		}},
		KEV: []KEVObservation{{
			DateAdded: "2026-11-15",
		}},
		References:      refs,
		EvidenceFactIDs: factIDs,
	}

	fullOut, fullOmissions := ProjectEvidenceRows([]EvidenceRow{row}, EvidenceDetailFull)
	if len(fullOmissions) != 0 {
		t.Fatalf("full omissions = %+v, want empty", fullOmissions)
	}
	fullRows, ok := fullOut.([]EvidenceRow)
	if !ok || len(fullRows) != 1 || fullRows[0].CanonicalID != row.CanonicalID {
		t.Fatalf("full projection returned %T len=%d", fullOut, len(fullRows))
	}

	sumOut, sumOmissions := ProjectEvidenceRows([]EvidenceRow{row}, EvidenceDetailSummary)
	sumRows, ok := sumOut.([]EvidenceSummaryRow)
	if !ok || len(sumRows) != 1 {
		t.Fatalf("summary projection returned %T", sumOut)
	}
	if sumRows[0].AffectedPackageCount != len(pkgs) || !sumRows[0].FixedVersionsAvailable {
		t.Fatalf("summary counts/fixed mismatch: %+v", sumRows[0])
	}
	if len(sumOmissions) != 7 || sumOmissions[0] != (querycontract.TruthOmission{Section: "advisories.sources", Detail: "omitted", Total: 1}) {
		t.Fatalf("summary omissions = %+v, want 7 omitted entries", sumOmissions)
	}

	handOut, handOmissions := ProjectEvidenceRows([]EvidenceRow{row}, EvidenceDetailHandles)
	handRows, ok := handOut.([]EvidenceHandleRow)
	if !ok || len(handRows) != 1 {
		t.Fatalf("handles projection returned %T", handOut)
	}
	h := handRows[0]
	if len(h.Sources) != 1 || len(h.AffectedPackages) != EvidenceHandlesMaxItems || !h.AffectedPackagesTruncated ||
		len(h.AffectedProducts) != EvidenceHandlesMaxItems || !h.AffectedProductsTruncated ||
		len(h.References) != EvidenceHandlesMaxItems || !h.ReferencesTruncated ||
		len(h.EvidenceFactIDs) != EvidenceHandlesMaxItems || !h.EvidenceFactIDsTruncated {
		t.Fatalf("handles caps/flags mismatch: %+v", h)
	}
	if len(handOmissions) != 5 {
		t.Fatalf("handles omissions = %+v, want 5 entries (sources/packages/products/references/evidence_fact_ids)", handOmissions)
	}
	if drill := EvidenceDetailDrilldown(); drill["http"] == "" || drill["mcp"] == "" {
		t.Fatalf("drilldown missing keys: %+v", drill)
	}
}
