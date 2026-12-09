// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu-sdk/factschema"
	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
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

// ssmHostCrossScopeLoader wraps the scope-blind stub with a cross-scope SSM
// host reader, mirroring the production postgres.FactStore reader: it serves
// the fixture platform facts for any requested instance and records the
// requested keys.
type ssmHostCrossScopeLoader struct {
	*stubSBOMAttestationAttachmentFactLoader
	platformFacts []facts.Envelope
	instanceCalls [][]string
}

func (l *ssmHostCrossScopeLoader) ListSSMHostFactEnvelopes(
	_ context.Context,
	instanceIDs []string,
	_ int,
) ([]facts.Envelope, int, bool, error) {
	l.instanceCalls = append(l.instanceCalls, append([]string(nil), instanceIDs...))
	return append([]facts.Envelope(nil), l.platformFacts...), 0, false, nil
}

// TestSBOMAttestationAttachmentHandlerLoadsSSMHostFactsCrossScope proves the
// Handle path fetches the SSM host platform fact for an in-scope host-kind
// document subject from another scope and attaches through it. The scope
// batch carries no platform fact: without the cross-scope stage the same
// document fails closed as unknown_subject.
func TestSBOMAttestationAttachmentHandlerLoadsSSMHostFactsCrossScope(t *testing.T) {
	t.Parallel()

	loader := &ssmHostCrossScopeLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: []facts.Envelope{
				sbomHostDocumentFact("doc-host-live", "doc-host-live", "host", testSBOMHostInstanceID, "verified"),
			},
		},
		platformFacts: []facts.Envelope{
			ssmHostPlatformFact("platform-crossscope", testSBOMHostInstanceID),
		},
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-crossscope",
		ScopeID:      "sbom://ami-live",
		GenerationID: "generation-ami-live",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	if len(loader.instanceCalls) == 0 {
		t.Fatal("cross-scope SSM host reader was never called")
	}
	if got := loader.instanceCalls[0]; len(got) != 1 || got[0] != testSBOMHostInstanceID {
		t.Fatalf("SSM host targets = %#v, want [%q]", got, testSBOMHostInstanceID)
	}

	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)["doc-host-live"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 1)
	if got.AttachmentScope != "host_subject" {
		t.Fatalf("AttachmentScope = %q, want host_subject", got.AttachmentScope)
	}
	assertContainsString(t, got.EvidenceFactIDs, "platform-crossscope")
}

// TestSBOMAttestationAttachmentHandlerSkipsSSMHostStageWithoutReaderInterface
// proves the stage degrades to the pre-stage behavior when the loader does
// not implement the cross-scope reader: the host document fails closed as
// unknown_subject and the pass still succeeds.
func TestSBOMAttestationAttachmentHandlerSkipsSSMHostStageWithoutReaderInterface(t *testing.T) {
	t.Parallel()

	loader := &stubSBOMAttestationAttachmentFactLoader{
		scopeFacts: []facts.Envelope{
			sbomHostDocumentFact("doc-host-noreader", "doc-host-noreader", "host", testSBOMHostInstanceID, "verified"),
		},
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-noreader",
		ScopeID:      "sbom://ami-noreader",
		GenerationID: "generation-ami-noreader",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)["doc-host-noreader"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentUnknownSubject, 0)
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

// TestBuildSBOMAttestationAttachmentDecisionsQuarantinesNonStringSubjectID
// pins the typed contract: factschema rc.20 declares subject_id as a string,
// so a non-string value is a classified input_invalid dead-letter, not a
// silent unknown_subject decision.
func TestBuildSBOMAttestationAttachmentDecisionsQuarantinesNonStringSubjectID(t *testing.T) {
	t.Parallel()

	envelope := facts.Envelope{
		FactID:   "f9",
		FactKind: chain.SBOMDocumentFactKind,
		Payload: map[string]any{
			"document_id":  "doc-nonstring",
			"subject_kind": "ami",
			"subject_id":   12345,
			"parse_status": "parsed",
		},
	}
	decisions, quarantined, err := buildSBOMAttestationAttachmentDecisionsWithQuarantine([]facts.Envelope{envelope})
	if err != nil {
		t.Fatalf("buildSBOMAttestationAttachmentDecisionsWithQuarantine() error = %v, want nil", err)
	}
	if len(quarantined) != 1 || quarantined[0].FactID != "f9" {
		t.Fatalf("quarantined = %+v, want the f9 document", quarantined)
	}
	if got := quarantined[0].Classification; got != factschema.ClassificationInputInvalid {
		t.Fatalf("classification = %q, want %q", got, factschema.ClassificationInputInvalid)
	}
	if _, ok := sbomAttachmentDecisionsByDocument(decisions)["doc-nonstring"]; ok {
		t.Fatal("quarantined document still produced an attachment decision")
	}
}
