// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"strings"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

const (
	testHostSBOMInstanceID = "i-0abcdef1234567890"
	testHostSBOMCriteria   = "cpe:2.3:a:example:server:1.4.2:*:*:*:*:*:*:*"
	testHostSBOMMatchID    = "b5ec4c98-0000-4000-9000-0000000000b1"
)

// ssmHostPlatformImpactFact builds an aws_ssm_host_platform envelope for one
// EC2 managed node: the host identity an AMI-baked SBOM attachment resolves
// against when no container image identity names the subject.
func ssmHostPlatformImpactFact(factID, instanceID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: cloud.SSMHostPlatformFactKind,
		Payload: map[string]any{
			"partition":     "aws",
			"account_id":    "123456789012",
			"region":        "us-east-1",
			"instance_id":   instanceID,
			"resource_type": "AWS::EC2::Instance",
			"source_type":   "ssm_inventory",
		},
	}
}

func TestBuildSupplyChainImpactFindingsDerivesProductImpactFromHostAnchoredSBOM(t *testing.T) {
	t.Parallel()

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-host", "CVE-2026-0201", 8.6),
		vulnerabilityAffectedProductFact(
			"product-host",
			"CVE-2026-0201",
			testHostSBOMCriteria,
			testHostSBOMMatchID,
			true,
		),
		sbomComponentCPEImpactFact("component-host", "doc-ami-1", testHostSBOMCriteria),
		sbomAttachmentImpactFact("attachment-host", "doc-ami-1", testHostSBOMInstanceID),
		ssmHostPlatformImpactFact("platform-host", testHostSBOMInstanceID),
	})

	if got, want := len(findings), 1; got != want {
		t.Fatalf("len(findings) = %d, want %d: %#v", got, want, findings)
	}
	got := findings[0]
	assertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedDerived)
	if got.Confidence != "derived_product" {
		t.Fatalf("Confidence = %q, want derived_product", got.Confidence)
	}
	if got.RuntimeReachability != "host_sbom" {
		t.Fatalf("RuntimeReachability = %q, want host_sbom", got.RuntimeReachability)
	}
	const wantHostSBOMReason = "runtime, image, host, or SBOM evidence places the vulnerable component on an owned target"
	if got.Reachability.Reason != wantHostSBOMReason {
		t.Fatalf("Reachability.Reason = %q, want %q", got.Reachability.Reason, wantHostSBOMReason)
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

	findings := BuildSupplyChainImpactFindings([]facts.Envelope{
		vulnerabilityCVEFact("cve-host-orphan", "CVE-2026-0202", 8.6),
		vulnerabilityAffectedProductFact(
			"product-host-orphan",
			"CVE-2026-0202",
			testHostSBOMCriteria,
			testHostSBOMMatchID,
			true,
		),
		sbomComponentCPEImpactFact("component-host-orphan", "doc-ami-2", testHostSBOMCriteria),
		sbomAttachmentImpactFact("attachment-host-orphan", "doc-ami-2", testHostSBOMInstanceID),
	})

	// Fail closed like product-only evidence without an owned anchor: the
	// component names a host no platform observation proves, so no finding
	// may claim it.
	if got := len(findings); got != 0 {
		t.Fatalf("len(findings) = %d, want 0 without a host platform anchor: %#v", got, findings)
	}
}

func TestSupplyChainReachabilityTrimmedHostSBOMReason(t *testing.T) {
	t.Parallel()

	const (
		wantHostReason    = "runtime, image, host, or SBOM evidence places the vulnerable component on an owned target"
		wantNonHostReason = "runtime, image, or SBOM evidence places the vulnerable component on an owned target"
	)
	for _, token := range []string{"host_sbom", " host_sbom ", "\thost_sbom\n"} {
		got := supplyChainReachabilityForFinding(SupplyChainImpactFinding{RuntimeReachability: token})
		if got.Reason != wantHostReason {
			t.Fatalf("token %q: Reason = %q, want %q", token, got.Reason, wantHostReason)
		}
	}
	for _, token := range []string{"image_sbom", " image_os_package ", "deployed_image"} {
		got := supplyChainReachabilityForFinding(SupplyChainImpactFinding{RuntimeReachability: token})
		if got.Reason != wantNonHostReason {
			t.Fatalf("token %q: Reason = %q, want %q", token, got.Reason, wantNonHostReason)
		}
	}
}
