// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
)

const (
	testSBOMHostInstanceID = "i-0abcdef1234567890"
	testSBOMHostAMIID      = "ami-0abcdef1234567890"
)

// sbomHostDocumentFact builds an sbom.document envelope carrying an explicit
// subject_kind ("host", "ami", or "ec2") so the attachment classifier can
// resolve the subject against SSM host platform anchors instead of container
// image digests.
func sbomHostDocumentFact(factID, documentID, subjectKind, subject, verificationStatus string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: "sbom.document",
		Payload: map[string]any{
			"document_id":         documentID,
			"document_digest":     "sha256:2222222222222222222222222222222222222222222222222222222222222222",
			"subject_kind":        subjectKind,
			"subject_digest":      subject,
			"parse_status":        "parsed",
			"verification_status": verificationStatus,
			"format":              "cyclonedx",
			"spec_version":        "1.6",
		},
	}
}

// ssmHostPlatformFact builds an aws_ssm_host_platform envelope for one EC2
// managed node: the host anchor an AMI/EC2 SBOM subject resolves against.
func ssmHostPlatformFact(factID, instanceID string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: cloud.SSMHostPlatformFactKind,
		Payload: map[string]any{
			"partition":      "aws",
			"account_id":     "123456789012",
			"region":         "us-east-1",
			"instance_id":    instanceID,
			"resource_type":  "AWS::EC2::Instance",
			"source_type":    "ssm_inventory",
			"platform_name":  "Amazon Linux",
			"platform_type":  "Linux",
			"capture_time":   "2026-12-07T00:00:00Z",
			"schema_version": "1.0.0",
		},
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsAttachesHostSubjectThroughPlatformAnchor(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-host", "doc-host", "host", testSBOMHostInstanceID, "verified"),
		ssmHostPlatformFact("platform-host", testSBOMHostInstanceID),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-host"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 1)
	if got.AttachmentScope != "host_subject" {
		t.Fatalf("AttachmentScope = %q, want host_subject", got.AttachmentScope)
	}
	if got.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1 for a host-anchored attachment", got.CanonicalWrites)
	}
	assertContainsString(t, got.EvidenceFactIDs, "platform-host")
	if len(got.MissingEvidence) != 0 {
		t.Fatalf("MissingEvidence = %#v, want empty with a host platform anchor", got.MissingEvidence)
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsAttachesAMISubjectThroughPlatformAnchor(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-ami", "doc-ami", "ami", testSBOMHostInstanceID, "verified"),
		ssmHostPlatformFact("platform-ami", testSBOMHostInstanceID),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-ami"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 1)
	if got.AttachmentScope != "host_subject" {
		t.Fatalf("AttachmentScope = %q, want host_subject", got.AttachmentScope)
	}
	if got.CanonicalWrites != 1 {
		t.Fatalf("CanonicalWrites = %d, want 1 for an AMI-anchored attachment", got.CanonicalWrites)
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsMergesDuplicatePlatformAnchors(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-host-dup", "doc-host-dup", "ec2", testSBOMHostInstanceID, "verified"),
		ssmHostPlatformFact("platform-dup-a", testSBOMHostInstanceID),
		ssmHostPlatformFact("platform-dup-b", testSBOMHostInstanceID),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-host-dup"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 1)
	if got.AttachmentScope != "host_subject" {
		t.Fatalf("AttachmentScope = %q, want host_subject", got.AttachmentScope)
	}
	assertContainsString(t, got.EvidenceFactIDs, "platform-dup-a")
	assertContainsString(t, got.EvidenceFactIDs, "platform-dup-b")
}

func TestBuildSBOMAttestationAttachmentDecisionsRejectsUnrecognizedSubjectKind(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-kind-orphan", "doc-kind-orphan", "container", testSBOMSubjectDigest, "verified"),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-kind-orphan"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentUnknownSubject, 0)
	if got.AttachmentScope != "unanchored" {
		t.Fatalf("AttachmentScope = %q, want unanchored for an unrecognized kind", got.AttachmentScope)
	}
	assertContainsString(t, got.MissingEvidence, "subject_kind_evidence")
}

func TestBuildSBOMAttestationAttachmentDecisionsRejectsHostSubjectWithoutPlatformAnchor(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-host-orphan", "doc-host-orphan", "host", testSBOMHostInstanceID, "verified"),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-host-orphan"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentUnknownSubject, 0)
	if got.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 without a host platform anchor", got.CanonicalWrites)
	}
	assertContainsString(t, got.MissingEvidence, "host_platform_evidence")
}

func TestBuildSBOMAttestationAttachmentDecisionsRejectsUnmappedAMISubject(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostDocumentFact("doc-ami-orphan", "doc-ami-orphan", "ami", testSBOMHostAMIID, "verified"),
		ssmHostPlatformFact("platform-other", testSBOMHostInstanceID),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)["doc-ami-orphan"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentUnknownSubject, 0)
	if got.CanonicalWrites != 0 {
		t.Fatalf("CanonicalWrites = %d, want 0 for an AMI subject no host anchor names", got.CanonicalWrites)
	}
	assertContainsString(t, got.MissingEvidence, "host_platform_evidence")
}
