// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scversion "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

func TestProductVersionRangeRegressionPinnedSBOMMatchesWildcardNVD(t *testing.T) {
	t.Parallel()

	const (
		opensslWildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		opensslPinned   = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)
	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-ossl", "CVE-2026-8001", 7.5),
		testutil.VulnerabilityAffectedProductWithRangeFact(
			"prod-ossl", "CVE-2026-8001", opensslWildcard, "match-ossl-1", true,
			"3.0.0", "", "", "3.0.12",
		),
		testutil.SBOMComponentCPEWithVersionFact("comp-ossl", "doc-ossl", opensslPinned, "3.0.11-r4", ""),
		testutil.SBOMAttachmentImpactFact("att-ossl", "doc-ossl", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("img-ossl", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedDerived)
	if got.CVEID != "CVE-2026-8001" || got.Confidence != "derived_product" || got.ObservedVersion != "3.0.11-r4" {
		t.Fatalf("unexpected finding: %+v", got)
	}
}

func TestProductVersionRangeMatrixPositiveNegativeAmbiguous(t *testing.T) {
	t.Parallel()

	type row struct {
		name string
		comp supplychainmodel.SBOMComponent
		prod supplychainmodel.AffectedProduct
		want bool
	}
	cases := []row{
		{
			name: "openssl 3.0.11 in [3.0.0, 3.0.12) prefers CPE version over distro suffix",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*", Version: "3.0.11-r4"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionStartIncluding: "3.0.0", VersionEndExcluding: "3.0.12", Vulnerable: true},
			want: true,
		},
		{
			name: "openssl 1.1.1k < 1.1.1w letter patch",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:1.1.1k:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionStartIncluding: "1.1.1", VersionEndExcluding: "1.1.1w", Vulnerable: true},
			want: true,
		},
		{
			name: "openssl 1.1.1w excluded at exclusive upper bound",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:1.1.1w:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionStartIncluding: "1.1.1", VersionEndExcluding: "1.1.1w", Vulnerable: true},
			want: false,
		},
		{
			name: "curl 8.4.0 inclusive upper bound exact equality",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:haxx:curl:8.4.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:haxx:curl:*:*:*:*:*:*:*:*", VersionStartIncluding: "7.69.0", VersionEndIncluding: "8.4.0", Vulnerable: true},
			want: true,
		},
		{
			name: "python 3.11.4 exclusive lower bound",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:python:python:3.11.4:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:python:python:*:*:*:*:*:*:*:*", VersionStartExcluding: "3.11.0", VersionEndExcluding: "3.11.5", Vulnerable: true},
			want: true,
		},
		{
			name: "python 3.11.0 excluded at exclusive lower bound",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:python:python:3.11.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:python:python:*:*:*:*:*:*:*:*", VersionStartExcluding: "3.11.0", VersionEndExcluding: "3.11.5", Vulnerable: true},
			want: false,
		},
		{
			name: "postgresql 15.3 equals 15.3.0 and < 15.3.1",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:postgresql:postgresql:15.3:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:postgresql:postgresql:*:*:*:*:*:*:*:*", VersionStartIncluding: "15.3.0", VersionEndExcluding: "15.3.1", Vulnerable: true},
			want: true,
		},
		{
			name: "apache httpd 2.4.57 bounded",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:apache:http_server:2.4.57:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:apache:http_server:*:*:*:*:*:*:*:*", VersionStartIncluding: "2.4.0", VersionEndIncluding: "2.4.57", Vulnerable: true},
			want: true,
		},
		{
			name: "nodejs 20.5.0 bounded",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:nodejs:node.js:20.5.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:nodejs:node.js:*:*:*:*:*:*:*:*", VersionStartIncluding: "20.0.0", VersionEndExcluding: "20.8.1", Vulnerable: true},
			want: true,
		},
		{
			name: "chrome 130.0.6723.58 4-segment version",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:google:chrome:130.0.6723.58:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:google:chrome:*:*:*:*:*:*:*:*", VersionEndExcluding: "130.0.6723.116", Vulnerable: true},
			want: true,
		},
		{
			name: "kernel prerelease 6.1.0-rc1 < 6.1.0",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:o:linux:linux_kernel:6.1.0-rc1:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:o:linux:linux_kernel:*:*:*:*:*:*:*:*", VersionEndExcluding: "6.1.0", Vulnerable: true},
			want: true,
		},
		{
			name: "kernel 6.1.0 not below 6.1.0-rc2",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:o:linux:linux_kernel:6.1.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:o:linux:linux_kernel:*:*:*:*:*:*:*:*", VersionEndIncluding: "6.1.0-rc2", Vulnerable: true},
			want: false,
		},
		{
			name: "post-release patch 9.6p1 > 9.6",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openbsd:openssh:9.6p1:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openbsd:openssh:*:*:*:*:*:*:*:*", VersionStartExcluding: "9.6", VersionEndExcluding: "9.7", Vulnerable: true},
			want: true,
		},
		{
			name: "wildcard component CPE uses Version when PayloadVersion and PURLVersion agree",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", Version: "3.0.11", PayloadVersion: "3.0.11", PURLVersion: "3.0.11"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionStartIncluding: "3.0.0", VersionEndExcluding: "3.0.12", Vulnerable: true},
			want: true,
		},
		{
			name: "tail attr concrete match case-insensitive",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:vendor:plugin:2.1.0:*:*:*:*:WordPress:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:vendor:plugin:*:*:*:*:*:wordpress:*:*", VersionEndExcluding: "2.2.0", Vulnerable: true},
			want: true,
		},
		{
			name: "tail attr concrete on product fails closed when component has wildcard",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:vendor:plugin:2.1.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:vendor:plugin:*:*:*:*:*:wordpress:*:*", VersionEndExcluding: "2.2.0", Vulnerable: true},
			want: false,
		},
		{
			name: "tail attr NA on product accepts wildcard on component",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:vendor:app:2.1.0:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:vendor:app:*:-:*:*:*:*:*:*", VersionEndExcluding: "2.2.0", Vulnerable: true},
			want: true,
		},
		{
			name: "tail attr NA on product fails closed on concrete component attr",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:vendor:app:2.1.0:beta1:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:vendor:app:*:-:*:*:*:*:*:*", VersionEndExcluding: "2.2.0", Vulnerable: true},
			want: false,
		},
		{
			name: "escaped colon in CPE vendor and product",
			comp: supplychainmodel.SBOMComponent{CPE: `cpe:2.3:a:foo\:bar:baz\:qux:1.2.0:*:*:*:*:*:*:*`},
			prod: supplychainmodel.AffectedProduct{Criteria: `cpe:2.3:a:foo\:bar:baz\:qux:*:*:*:*:*:*:*:*`, VersionEndExcluding: "1.3.0", Vulnerable: true},
			want: true,
		},
		{
			name: "unbounded wildcard fails closed for pinned component",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:o:alpine:alpine_linux:3.19:*:*:*:*:*:*:*", Version: "3.19"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:o:alpine:alpine_linux:*:*:*:*:*:*:*:*", Vulnerable: true},
			want: false,
		},
		{
			name: "unbounded NA fails closed for pinned component",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:-:*:*:*:*:*:*:*", Vulnerable: true},
			want: false,
		},
		{
			name: "missing component version fails closed on bounded range",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionEndExcluding: "3.0.12", Vulnerable: true},
			want: false,
		},
		{
			name: "conflicting PayloadVersion and PURLVersion fails closed even on identical unbounded wildcard CPE",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", Version: "3.0.11", PayloadVersion: "3.0.11", PURLVersion: "3.0.12"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", Vulnerable: true},
			want: false,
		},
		{
			name: "conflicting PayloadVersion and PURLVersion fails closed when CPE version is wildcard",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", Version: "3.0.11", PayloadVersion: "3.0.11", PURLVersion: "3.0.12"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionEndExcluding: "3.0.12", Vulnerable: true},
			want: false,
		},
		{
			name: "unparseable bound fails closed",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionEndExcluding: "latest", Vulnerable: true},
			want: false,
		},
		{
			name: "contradictory bounds fail closed",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*", VersionStartIncluding: "3.1.0", VersionEndIncluding: "3.0.12", Vulnerable: true},
			want: false,
		},
		{
			name: "wildcard vendor fails closed",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:*:openssl:*:*:*:*:*:*:*:*", VersionEndExcluding: "3.0.12", Vulnerable: true},
			want: false,
		},
		{
			name: "legacy exact match pinned non-bounded preserved",
			comp: supplychainmodel.SBOMComponent{CPE: "CPE:2.3:A:EXAMPLE:SERVER:1.4.2:*:*:*:*:*:*:*"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:2.3:a:example:server:1.4.2:*:*:*:*:*:*:*", Vulnerable: true},
			want: true,
		},
		{
			name: "legacy exact match non-CPE-2.3 string preserved",
			comp: supplychainmodel.SBOMComponent{CPE: "cpe:/a:example:legacy:1.0"},
			prod: supplychainmodel.AffectedProduct{Criteria: "cpe:/a:example:legacy:1.0", Vulnerable: true},
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := scversion.ComponentMatchesAffectedProduct(tc.comp, tc.prod); got != tc.want {
				t.Fatalf("componentMatchesAffectedProduct(%+v, %+v) = %v, want %v", tc.comp, tc.prod, got, tc.want)
			}
		})
	}
}

func TestProductVersionRangeMultiComponentFindings(t *testing.T) {
	t.Parallel()

	const (
		wildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		digestA  = "sha256:image-a-digest"
		digestB  = "sha256:image-b-digest"
		repoA    = "repo://example/service-a"
		repoB    = "repo://example/service-b"
	)

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-multi", "CVE-2026-8002", 8.1),
		testutil.VulnerabilityAffectedProductWithRangeFact(
			"prod-multi", "CVE-2026-8002", wildcard, "match-multi", true,
			"3.0.0", "", "", "3.0.12",
		),
		testutil.SBOMComponentCPEWithVersionFact("comp-a", "doc-a", "cpe:2.3:a:openssl:openssl:3.0.10:*:*:*:*:*:*:*", "3.0.10", ""),
		testutil.SBOMComponentCPEWithVersionFact("comp-b", "doc-b", "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*", "3.0.11", ""),
		testutil.SBOMComponentCPEWithVersionFact("comp-safe", "doc-b", "cpe:2.3:a:openssl:openssl:3.0.13:*:*:*:*:*:*:*", "3.0.13", ""),
		testutil.SBOMAttachmentImpactFact("att-a", "doc-a", digestA),
		testutil.SBOMAttachmentImpactFact("att-b", "doc-b", digestB),
		testutil.ContainerImageIdentityImpactFact("img-a", digestA, repoA),
		testutil.ContainerImageIdentityImpactFact("img-b", digestB, repoB),
	})

	if got, want := len(findings), 2; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	var observed []string
	for _, f := range findings {
		observed = append(observed, f.SubjectDigest+"|"+f.RepositoryID+"|"+f.ObservedVersion)
	}
	slices.Sort(observed)
	want := []string{digestA + "|" + repoA + "|3.0.10", digestB + "|" + repoB + "|3.0.11"}
	if !slices.Equal(observed, want) {
		t.Fatalf("findings = %v, want %v", observed, want)
	}
}

func TestProductVersionRangeDuplicatePathOrderIndependentEvidence(t *testing.T) {
	t.Parallel()

	const (
		wildcard = "cpe:2.3:a:openssl:openssl:*:*:*:*:*:*:*:*"
		pinned   = "cpe:2.3:a:openssl:openssl:3.0.11:*:*:*:*:*:*:*"
	)
	base := []facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-dup", "CVE-2026-8009", 7.5),
		testutil.VulnerabilityAffectedProductWithRangeFact("prod-dup", "CVE-2026-8009", wildcard, "mc-dup", true, "3.0.0", "", "", "3.0.12"),
		testutil.SBOMAttachmentImpactFact("att-1", "doc-1", testutil.ImpactSubjectDigest),
		testutil.SBOMAttachmentImpactFact("att-2", "doc-2", testutil.ImpactSubjectDigest),
		testutil.ContainerImageIdentityImpactFact("img-1", testutil.ImpactSubjectDigest, testutil.RepositoryID),
	}
	comp1 := testutil.SBOMComponentCPEWithVersionFact("comp-1", "doc-1", pinned, "3.0.11", "")
	comp2 := testutil.SBOMComponentCPEWithVersionFact("comp-2", "doc-2", pinned, "3.0.11", "")

	fA := scevaluate.BuildSupplyChainImpactFindings(append(slices.Clone(base), comp1, comp2))
	fB := scevaluate.BuildSupplyChainImpactFindings(append(slices.Clone(base), comp2, comp1))
	if len(fA) != 1 || len(fB) != 1 {
		t.Fatalf("expected 1 coalesced finding per order, got %d and %d", len(fA), len(fB))
	}
	if !slices.Equal(fA[0].EvidenceFactIDs, fB[0].EvidenceFactIDs) {
		t.Fatalf("EvidenceFactIDs differ by input order: %v vs %v", fA[0].EvidenceFactIDs, fB[0].EvidenceFactIDs)
	}
	for _, wantID := range []string{"comp-1", "comp-2", "att-1", "att-2"} {
		if !slices.Contains(fA[0].EvidenceFactIDs, wantID) {
			t.Fatalf("EvidenceFactIDs %v missing %q", fA[0].EvidenceFactIDs, wantID)
		}
	}
}
