// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	payloadcore "github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evidence"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

func TestProductVersionRangeMegaWildcardPreRound2Filter(t *testing.T) {
	t.Parallel()

	const (
		ownScope       = "scope:sbom:kernel-host"
		nvdScope       = "scope:nvd:2026"
		kernelWildcard = "cpe:2.3:o:linux:linux_kernel:*:*:*:*:*:*:*:*"
		kernelPinned   = "cpe:2.3:o:linux:linux_kernel:6.1.50:*:*:*:*:*:*:*"
		digest         = "sha256:kernel-image-digest"
		repoID         = "repo://example/kernel-image"
		outOfRangeN    = 5000
	)

	inRangeCVEs := []string{"CVE-2026-9001", "CVE-2026-9002"}
	var universeProducts []facts.Envelope
	cveByID := make(map[string]facts.Envelope, outOfRangeN+len(inRangeCVEs)+1)

	for i := 0; i < outOfRangeN; i++ {
		cveID := fmt.Sprintf("CVE-2020-%05d", i)
		p := testutil.VulnerabilityAffectedProductWithRangeFact(
			fmt.Sprintf("prod-oor-%d", i), cveID, kernelWildcard, fmt.Sprintf("mc-oor-%d", i), true,
			"5.4.0", "", "", "5.15.0",
		)
		p.ScopeID = nvdScope
		universeProducts = append(universeProducts, p)
		c := testutil.VulnerabilityCVEFact(fmt.Sprintf("cve-oor-%d", i), cveID, 7.5)
		c.ScopeID = nvdScope
		cveByID[cveID] = c
	}
	// One unbounded wildcard candidate that must fail closed and be counted.
	unboundedProd := testutil.VulnerabilityAffectedProductFact("prod-unbounded", "CVE-2026-9999", kernelWildcard, "mc-unbounded", true)
	unboundedProd.ScopeID = nvdScope
	universeProducts = append(universeProducts, unboundedProd)
	unboundedCVE := testutil.VulnerabilityCVEFact("cve-unbounded", "CVE-2026-9999", 8.0)
	unboundedCVE.ScopeID = nvdScope
	cveByID["CVE-2026-9999"] = unboundedCVE

	for idx, cveID := range inRangeCVEs {
		p := testutil.VulnerabilityAffectedProductWithRangeFact(
			fmt.Sprintf("prod-hit-%d", idx), cveID, kernelWildcard, fmt.Sprintf("mc-hit-%d", idx), true,
			"6.1.0", "", "", "6.1.60",
		)
		p.ScopeID = nvdScope
		universeProducts = append(universeProducts, p)
		c := testutil.VulnerabilityCVEFact(fmt.Sprintf("cve-hit-%d", idx), cveID, 8.8)
		c.ScopeID = nvdScope
		cveByID[cveID] = c
	}

	comp := testutil.SBOMComponentCPEWithVersionFact("comp-kernel", "doc-kernel", kernelPinned, "6.1.50", "")
	comp.ScopeID = ownScope
	att := testutil.SBOMAttachmentImpactFact("att-kernel", "doc-kernel", digest)
	att.ScopeID = ownScope
	img := testutil.ContainerImageIdentityImpactFact("img-kernel", digest, repoID)
	img.ScopeID = ownScope
	// Include 200 unrelated owned SBOM components (C = 201) to prove O(W + C)
	// identity-indexed filtering stays fast at multi-component image scale (#11098).
	initial := make([]facts.Envelope, 0, 203)
	initial = append(initial, comp, att, img)
	for i := 0; i < 200; i++ {
		c := testutil.SBOMComponentCPEWithVersionFact(
			fmt.Sprintf("comp-other-%d", i), "doc-kernel",
			fmt.Sprintf("cpe:2.3:a:vendor%d:pkg%d:1.0.0:*:*:*:*:*:*:*", i, i), "1.0.0", "",
		)
		c.ScopeID = ownScope
		initial = append(initial, c)
	}

	runArm := func(boundOn bool) ([]SupplyChainImpactFinding, *stubSupplyChainImpactFactLoader, evidence.SupplyChainImpactBoundsOutcome, evidence.SupplyChainImpactTruncation) {
		stub := &stubSupplyChainImpactFactLoader{
			activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
				var out []facts.Envelope
				if slices.Contains(filter.ProductCriteria, kernelWildcard) {
					out = append(out, universeProducts...)
				}
				for _, cveID := range filter.CVEIDs {
					if c, ok := cveByID[cveID]; ok {
						out = append(out, c)
					}
				}
				return out
			},
		}
		h := SupplyChainImpactHandler{FactLoader: stub}
		if boundOn {
			h.CriteriaExpansionBound = &SupplyChainImpactCriteriaExpansionBound{}
		}
		loaded, trunc, bounds, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
			context.Background(),
			initial,
			evidence.SupplyChainImpactFilter(initial),
			evidence.NewSupplyChainImpactEvidenceBudget(0),
			nil,
			ownScope,
		)
		if err != nil {
			t.Fatalf("loadActiveSupplyChainImpactFactsUntilStableBounded(bound=%v) error = %v", boundOn, err)
		}
		return BuildSupplyChainImpactFindings(loaded), stub, bounds, trunc
	}

	findingsOn, stubOn, boundsOn, truncOn := runArm(true)
	findingsOff, stubOff, boundsOff, truncOff := runArm(false)

	for _, pair := range []struct {
		name     string
		findings []SupplyChainImpactFinding
		stub     *stubSupplyChainImpactFactLoader
		bounds   evidence.SupplyChainImpactBoundsOutcome
		trunc    evidence.SupplyChainImpactTruncation
	}{
		{"bound_on", findingsOn, stubOn, boundsOn, truncOn},
		{"bound_off", findingsOff, stubOff, boundsOff, truncOff},
	} {
		if pair.trunc.Partial() {
			t.Fatalf("%s: expected non-partial convergence, got %+v", pair.name, pair.trunc)
		}
		if len(pair.stub.filters) > 3 {
			t.Fatalf("%s: expected <= 3 loads, got %d", pair.name, len(pair.stub.filters))
		}
		var requestedCVEs []string
		for _, f := range pair.stub.filters {
			requestedCVEs = append(requestedCVEs, f.CVEIDs...)
		}
		requestedCVEs = payloadcore.UniqueSortedStrings(requestedCVEs)
		if !slices.Equal(requestedCVEs, inRangeCVEs) {
			t.Fatalf("%s: requested CVEIDs = %v, want only in-range %v", pair.name, requestedCVEs, inRangeCVEs)
		}
		gotCVEs := findingCVEIDs(pair.findings)
		slices.Sort(gotCVEs)
		if !slices.Equal(gotCVEs, inRangeCVEs) {
			t.Fatalf("%s: finding CVEs = %v, want %v", pair.name, gotCVEs, inRangeCVEs)
		}
		if pair.bounds.ProductRange.WildcardProbes == 0 {
			t.Fatalf("%s: expected WildcardProbes > 0", pair.name)
		}
		if pair.bounds.ProductRange.FilteredCVEs < outOfRangeN {
			t.Fatalf("%s: FilteredCVEs = %d, want >= %d", pair.name, pair.bounds.ProductRange.FilteredCVEs, outOfRangeN)
		}
		if pair.bounds.ProductRange.UnboundedWildcardsSkipped == 0 {
			t.Fatalf("%s: expected UnboundedWildcardsSkipped > 0", pair.name)
		}
	}
}

func TestProductVersionRangeMultiRoundLateComponentConvergence(t *testing.T) {
	t.Parallel()

	const (
		ownScope       = "scope:image:multi-round"
		nvdScope       = "scope:nvd:2026"
		kernelWildcard = "cpe:2.3:o:linux:linux_kernel:*:*:*:*:*:*:*:*"
		digest1        = "sha256:digest-round-1"
		digest2        = "sha256:digest-round-2"
		repoID         = "repo://example/multi-kernel"
	)

	// Round 0 has owned comp1 (6.1.0) plus attachment for doc2 on an owned digest.
	// Round 1 loads wildcard affected_products (including 5.15.0 CVE) AND late comp2 (5.15.0) via doc2.
	// Round 2 must NOT re-request kernelWildcard, yet MUST widen CVE-2026-5150 from retained affected_product envelopes.
	comp1 := testutil.SBOMComponentCPEWithVersionFact("comp-610", "doc-1", "cpe:2.3:o:linux:linux_kernel:6.1.0:*:*:*:*:*:*:*", "6.1.0", "")
	comp1.ScopeID = ownScope
	att1 := testutil.SBOMAttachmentImpactFact("att-1", "doc-1", digest1)
	att1.ScopeID = ownScope
	img1 := testutil.ContainerImageIdentityImpactFact("img-1", digest1, repoID)
	img1.ScopeID = ownScope

	att2 := testutil.SBOMAttachmentImpactFact("att-2", "doc-2", digest2)
	att2.ScopeID = ownScope
	img2 := testutil.ContainerImageIdentityImpactFact("img-2", digest2, repoID)
	img2.ScopeID = ownScope

	comp2 := testutil.SBOMComponentCPEWithVersionFact("comp-515", "doc-2", "cpe:2.3:o:linux:linux_kernel:5.15.0:*:*:*:*:*:*:*", "5.15.0", "")
	comp2.ScopeID = "scope:sbom:doc-2"

	prod610 := testutil.VulnerabilityAffectedProductWithRangeFact("prod-610", "CVE-2026-6100", kernelWildcard, "mc-610", true, "6.0.0", "", "", "6.2.0")
	prod610.ScopeID = nvdScope
	prod515 := testutil.VulnerabilityAffectedProductWithRangeFact("prod-515", "CVE-2026-5150", kernelWildcard, "mc-515", true, "5.10.0", "", "", "5.16.0")
	prod515.ScopeID = nvdScope
	prodOOR := testutil.VulnerabilityAffectedProductWithRangeFact("prod-400", "CVE-2026-4000", kernelWildcard, "mc-400", true, "4.0.0", "", "", "4.19.0")
	prodOOR.ScopeID = nvdScope

	cve610 := testutil.VulnerabilityCVEFact("cve-610", "CVE-2026-6100", 7.8)
	cve610.ScopeID = nvdScope
	cve515 := testutil.VulnerabilityCVEFact("cve-515", "CVE-2026-5150", 8.2)
	cve515.ScopeID = nvdScope
	cve400 := testutil.VulnerabilityCVEFact("cve-400", "CVE-2026-4000", 6.5)
	cve400.ScopeID = nvdScope

	wildcardRequests := 0
	stub := &stubSupplyChainImpactFactLoader{
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			var out []facts.Envelope
			if slices.Contains(filter.ProductCriteria, kernelWildcard) {
				wildcardRequests++
				out = append(out, prod610, prod515, prodOOR)
			}
			if slices.Contains(filter.DocumentIDs, "doc-2") {
				out = append(out, comp2)
			}
			for _, id := range filter.CVEIDs {
				switch id {
				case "CVE-2026-6100":
					out = append(out, cve610)
				case "CVE-2026-5150":
					out = append(out, cve515)
				case "CVE-2026-4000":
					out = append(out, cve400)
				}
			}
			return out
		},
	}

	h := SupplyChainImpactHandler{
		FactLoader:             stub,
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}
	initial := []facts.Envelope{comp1, att1, img1, att2, img2}
	loaded, trunc, _, err := h.loadActiveSupplyChainImpactFactsUntilStableBounded(
		context.Background(),
		initial,
		evidence.SupplyChainImpactFilter(initial),
		evidence.NewSupplyChainImpactEvidenceBudget(0),
		nil,
		ownScope,
	)
	if err != nil {
		t.Fatalf("load error = %v", err)
	}
	if trunc.Partial() {
		t.Fatalf("expected non-partial convergence, got %+v", trunc)
	}
	if wildcardRequests != 1 {
		t.Fatalf("wildcard criteria requested %d times, want 1", wildcardRequests)
	}
	findings := BuildSupplyChainImpactFindings(loaded)
	gotCVEs := findingCVEIDs(findings)
	slices.Sort(gotCVEs)
	wantCVEs := []string{"CVE-2026-5150", "CVE-2026-6100"}
	if !slices.Equal(gotCVEs, wantCVEs) {
		t.Fatalf("finding CVEs = %v, want %v (late component must match retained affected_product)", gotCVEs, wantCVEs)
	}
}

func TestProductVersionRangeSubSignalsPresentOnHandle(t *testing.T) {
	t.Parallel()

	const (
		ownScope        = "scope:sbom:subsignals"
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslPinned   = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)
	comp := testutil.SBOMComponentCPEWithVersionFact("comp-1", "doc-1", opensslPinned, "3.0.11", "")
	comp.ScopeID = ownScope
	att := testutil.SBOMAttachmentImpactFact("att-1", "doc-1", testutil.ImpactSubjectDigest)
	att.ScopeID = ownScope
	img := testutil.ContainerImageIdentityImpactFact("img-1", testutil.ImpactSubjectDigest, testutil.RepositoryID)
	img.ScopeID = ownScope

	prodHit := testutil.VulnerabilityAffectedProductWithRangeFact("prod-hit", "CVE-2026-8101", opensslWildcard, "mc-1", true, "3.0.0", "", "", "3.0.12")
	prodHit.ScopeID = "scope:nvd:2026"
	// Second out-of-range row for the SAME CVE must NOT leave CVE-2026-8101 in product_range_filtered_cves (#11098).
	prodHitSameCVEOOR := testutil.VulnerabilityAffectedProductWithRangeFact("prod-hit-oor", "CVE-2026-8101", opensslWildcard, "mc-1b", true, "1.0.0", "", "", "1.1.0")
	prodHitSameCVEOOR.ScopeID = "scope:nvd:2026"
	prodMiss := testutil.VulnerabilityAffectedProductWithRangeFact("prod-miss", "CVE-2026-8102", opensslWildcard, "mc-2", true, "1.0.0", "", "", "1.1.0")
	prodMiss.ScopeID = "scope:nvd:2026"
	prodUnbounded := testutil.VulnerabilityAffectedProductFact("prod-unb", "CVE-2026-8103", opensslWildcard, "mc-3", true)
	prodUnbounded.ScopeID = "scope:nvd:2026"
	cveHit := testutil.VulnerabilityCVEFact("cve-hit", "CVE-2026-8101", 7.5)
	cveHit.ScopeID = "scope:nvd:2026"

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{comp, att, img},
		activeForFilter: func(filter SupplyChainImpactFactFilter) []facts.Envelope {
			var out []facts.Envelope
			if slices.Contains(filter.ProductCriteria, opensslWildcard) {
				out = append(out, prodHitSameCVEOOR, prodHit, prodMiss, prodUnbounded)
			}
			if slices.Contains(filter.CVEIDs, "CVE-2026-8101") {
				out = append(out, cveHit)
			}
			return out
		},
	}
	h := SupplyChainImpactHandler{
		FencingTokenIssuer:     newTestImpactFencingTokenIssuer(),
		FactLoader:             loader,
		Writer:                 &recordingSupplyChainImpactWriter{},
		Now:                    func() time.Time { return time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC) },
		CriteriaExpansionBound: &SupplyChainImpactCriteriaExpansionBound{},
	}
	res, err := h.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-product-range-subsignals",
		ScopeID:      ownScope,
		GenerationID: "gen-1",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "sbom observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if got := res.SubSignals["product_range_wildcard_probes"]; got != 1 {
		t.Fatalf("product_range_wildcard_probes = %v, want 1", got)
	}
	if got := res.SubSignals["product_range_filtered_cves"]; got != 2 {
		t.Fatalf("product_range_filtered_cves = %v, want 2 (only CVE-2026-8102 and CVE-2026-8103, not widened CVE-2026-8101)", got)
	}
	if got := res.SubSignals["product_range_unbounded_wildcards_skipped"]; got != 1 {
		t.Fatalf("product_range_unbounded_wildcards_skipped = %v, want 1", got)
	}
}

func TestProductVersionRangeForeignComponentDoesNotWidenUnderBound(t *testing.T) {
	t.Parallel()

	const (
		ownScope = "scope:sbom:own"
		foreign  = "scope:sbom:foreign"
		wildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
	)
	foreignComp := testutil.SBOMComponentCPEWithVersionFact("comp-foreign", "doc-foreign", wildcard, "3.0.11", "")
	foreignComp.ScopeID = foreign
	prodForeign := testutil.VulnerabilityAffectedProductFact("prod-foreign", "CVE-2026-8201", wildcard, "mc-f", true)
	prodForeign.ScopeID = "scope:nvd:2026"
	negated := testutil.VulnerabilityAffectedProductFact("prod-neg", "CVE-2026-8202", wildcard, "mc-neg", true)
	negated.ScopeID = "scope:nvd:2026"
	negated.Payload["source_configuration_negate"] = true

	envelopes := []facts.Envelope{foreignComp, prodForeign, negated}
	stats := evidence.NewProductRangeFilterStats()
	filter := evidence.SupplyChainImpactFilterForProductRange(envelopes, ownScope, map[string]struct{}{}, stats, true)
	if len(filter.CVEIDs) != 0 {
		t.Fatalf("foreign/negated wildcard rows widened CVEIDs under bound: %v", filter.CVEIDs)
	}
}

func TestProductVersionRangeConcreteTailProbeEmission(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		cpe      string
		wantMax  int
		wantMust []string
	}{
		{
			name:     "no concrete tail emits all-star wildcard",
			cpe:      "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*",
			wantMax:  1,
			wantMust: []string{"cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"},
		},
		{
			name:    "one concrete tail emits all-star and concrete-tail",
			cpe:     "cpe:2.3:a:vendor:plugin:2.1.0:*:*:*:*:wordpress:*:*",
			wantMax: 2,
			wantMust: []string{
				"cpe:2.3:a:vendor:plugin:*:*:*:*:*:*:*:*",
				"cpe:2.3:a:vendor:plugin:*:*:*:*:*:wordpress:*:*",
			},
		},
		{
			name:    "two concrete tails stay <= 3 wildcard probes (<= 4 total with exact)",
			cpe:     "cpe:2.3:a:vendor:plugin:2.1.0:beta1:*:*:*:wordpress:*:*",
			wantMax: 3,
			wantMust: []string{
				"cpe:2.3:a:vendor:plugin:*:*:*:*:*:*:*:*",
				"cpe:2.3:a:vendor:plugin:*:beta1:*:*:*:wordpress:*:*",
				"cpe:2.3:a:vendor:plugin:*:*:*:*:*:wordpress:*:*",
			},
		},
		{
			name:    "more than two concrete tails cap at 2 wildcard probes (<= 3 total with exact)",
			cpe:     "cpe:2.3:a:vendor:plugin:2.1.0:beta1:pro:en:*:wordpress:*:*",
			wantMax: 2,
			wantMust: []string{
				"cpe:2.3:a:vendor:plugin:*:*:*:*:*:*:*:*",
				"cpe:2.3:a:vendor:plugin:*:beta1:pro:en:*:wordpress:*:*",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := evaluate.Cpe23WildcardProbes(tc.cpe)
			if len(got) > tc.wantMax {
				t.Fatalf("len(probes) = %d > %d: %v", len(got), tc.wantMax, got)
			}
			for _, want := range tc.wantMust {
				if !slices.Contains(got, want) {
					t.Fatalf("probes %v missing %q", got, want)
				}
			}
		})
	}
}
