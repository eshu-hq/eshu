// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate_test

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

const (
	testHostSBOMInstanceID = "i-0abcdef1234567890"
)

func TestBuildSupplyChainImpactFindingsDerivesProductImpactFromHostAnchoredSBOM(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-host", "CVE-2026-0201", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-host",
			"CVE-2026-0201",
			testutil.HostSBOMCriteria,
			testutil.HostSBOMMatchID,
			true,
		),
		testutil.SBOMComponentCPEImpactFact("component-host", "doc-ami-1", testutil.HostSBOMCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-host", "doc-ami-1", testHostSBOMInstanceID),
		testutil.SSMHostPlatformImpactFact("platform-host", testHostSBOMInstanceID),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	findingtest.AssertSupplyChainImpactStatus(t, got, scfinding.SupplyChainImpactAffectedDerived)
	if got.Confidence != "derived_product" {
		t.Fatalf("Confidence = %q, want derived_product", got.Confidence)
	}
	if got.RuntimeReachability != "host_sbom" {
		t.Fatalf("RuntimeReachability = %q, want host_sbom", got.RuntimeReachability)
	}
	if got.SubjectDigest != testHostSBOMInstanceID {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, testHostSBOMInstanceID)
	}
	if got.ObservedVersion != "1.4.2" {
		t.Fatalf("ObservedVersion = %q, want 1.4.2 from the AMI SBOM component", got.ObservedVersion)
	}
	for _, want := range []string{
		chain.SBOMComponentFactKind,
		reducercontract.SBOMAttestationAttachmentFactKind,
		cloud.SSMHostPlatformFactKind,
	} {
		if !strings.Contains(strings.Join(got.EvidencePath, " -> "), want) {
			t.Fatalf("EvidencePath = %#v, want %q", got.EvidencePath, want)
		}
	}
	if strings.Contains(strings.Join(got.EvidencePath, " -> "), reducercontract.ContainerImageIdentityFactKind) {
		t.Fatalf("EvidencePath = %#v, must not claim a container image anchor for a host-anchored SBOM", got.EvidencePath)
	}
}

func TestBuildSupplyChainImpactFindingsSkipsHostSBOMWithoutPlatformAnchor(t *testing.T) {
	t.Parallel()

	findings := scevaluate.BuildSupplyChainImpactFindings([]facts.Envelope{
		testutil.VulnerabilityCVEFact("cve-host-orphan", "CVE-2026-0202", 8.6),
		testutil.VulnerabilityAffectedProductFact(
			"product-host-orphan",
			"CVE-2026-0202",
			testutil.HostSBOMCriteria,
			testutil.HostSBOMMatchID,
			true,
		),
		testutil.SBOMComponentCPEImpactFact("component-host-orphan", "doc-ami-2", testutil.HostSBOMCriteria),
		testutil.SBOMAttachmentImpactFact("attachment-host-orphan", "doc-ami-2", testHostSBOMInstanceID),
	})

	// Fail closed like product-only evidence without an owned anchor: the
	// component names a host no platform observation proves, so no finding
	// may claim it.
	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 without a host platform anchor: %#v", got, findings)
	}
}
