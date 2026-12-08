// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

func TestBuildSBOMAttestationAttachmentDecisionsAttachesAMIAndHostSubjects(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		sbomHostSubjectDocumentFact("fact-ami", "doc-ami", SubjectKindAMI, "ami-0abc1234def567890", "parsed", "verified"),
		sbomComponentFact("comp-ami", "doc-ami", "pkg:deb/debian/openssl@3.0.11-1~deb12u2"),
		sbomHostSubjectDocumentFact("fact-ec2", "doc-ec2", SubjectKindEC2Instance, "i-0def1234567890abc", "parsed", ""),
		sbomHostSubjectDocumentFact("fact-ec2-syn", "doc-ec2-syn", "ec2", "i-0ec2synonym1234", "parsed", "verified"),
		{FactID: "fact-ec2-match-ref", FactKind: chain.SBOMDocumentFactKind, Payload: map[string]any{
			"document_id": "doc-ec2-match-ref", "subject_digest": "", "subject_kind": "ec2", "subject_id": "i-0ec2match1234",
			"subject_references": []any{"i-0ec2match1234", map[string]any{"subject_kind": "ec2", "subject_id": "i-0ec2match1234"}},
			"parse_status":       "parsed", "verification_status": "verified",
		}},
		{FactID: "fact-ref-ec2-obj", FactKind: chain.SBOMDocumentFactKind, Payload: map[string]any{
			"document_id": "doc-ref-ec2-obj", "subject_digest": "", "parse_status": "parsed",
			"subject_references": []any{map[string]any{"subject_kind": "ec2", "subject_id": "i-0refec21234"}},
		}},
		sbomHostSubjectDocumentFact("fact-vm", "doc-vm", SubjectKindVMHost, "vm-host-prod-01", "parsed", "failed"),
		sbomHostSubjectDocumentFact("fact-host", "doc-host", SubjectKindHost, "host-eu-west-1-04", "parsed", "passed"),
		{
			FactID:   "fact-corr-ami",
			FactKind: chain.SBOMDocumentFactKind,
			Payload: map[string]any{
				"document_id":         "doc-corr-ami",
				"document_digest":     "sha256:1212121212121212121212121212121212121212121212121212121212121212",
				"subject_digest":      "",
				"parse_status":        "parsed",
				"verification_status": "",
				"format":              "cyclonedx",
				"spec_version":        "1.6",
				"correlation_anchors": []any{"doc-corr-ami", "ami-0999888777666555"},
			},
		},
		{
			FactID:   "fact-corr-ec2-arn",
			FactKind: chain.SBOMDocumentFactKind,
			Payload: map[string]any{
				"document_id":         "doc-corr-ec2-arn",
				"subject_digest":      "",
				"parse_status":        "parsed",
				"verification_status": "verified",
				"format":              "spdx",
				"spec_version":        "2.3",
				"correlation_anchors": []any{
					"arn:aws:ec2:us-east-1:123456789012:instance/i-01112223334445556",
					"i-01112223334445556",
				},
			},
		},
		{
			FactID:   "fact-ref-str",
			FactKind: chain.SBOMDocumentFactKind,
			Payload: map[string]any{
				"document_id":        "doc-ref-str",
				"subject_digest":     "",
				"parse_status":       "parsed",
				"format":             "cyclonedx",
				"spec_version":       "1.6",
				"subject_references": []any{"ami-0fedcba9876543210"},
			},
		},
		{
			FactID:   "fact-ref-obj",
			FactKind: chain.SBOMDocumentFactKind,
			Payload: map[string]any{
				"document_id":    "doc-ref-obj",
				"subject_digest": "",
				"parse_status":   "parsed",
				"format":         "cyclonedx",
				"spec_version":   "1.6",
				"subject_references": []any{
					map[string]any{"subject_kind": "ec2_instance", "subject_id": "i-0fedcba9876543210"},
				},
			},
		},
		{
			FactID:   "fact-ami-matching-ref",
			FactKind: chain.SBOMDocumentFactKind,
			Payload: map[string]any{
				"document_id":         "doc-ami-matching-ref",
				"subject_digest":      "",
				"subject_kind":        SubjectKindAMI,
				"subject_id":          "ami-0abc1234",
				"subject_references":  []any{"ami-0abc1234"},
				"parse_status":        "parsed",
				"verification_status": "verified",
				"format":              "cyclonedx",
				"spec_version":        "1.6",
			},
		},
		ociImageReferrerFact("referrer-container", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "application/vnd.cyclonedx+json"),
		sbomDocumentFact("doc-container", "doc-container", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "parsed", "verified"),
	})

	got := sbomAttachmentDecisionsByDocument(decisions)

	assertHostDecision := func(docID string, status SBOMAttachmentStatus, kind, id, scope string) {
		t.Helper()
		d, ok := got[docID]
		if !ok {
			t.Fatalf("missing decision for %s", docID)
		}
		if d.AttachmentStatus != status {
			t.Fatalf("%s AttachmentStatus = %q, want %q (reason=%q)", docID, d.AttachmentStatus, status, d.Reason)
		}
		if d.SubjectKind != kind {
			t.Fatalf("%s SubjectKind = %q, want %q", docID, d.SubjectKind, kind)
		}
		if d.SubjectID != id {
			t.Fatalf("%s SubjectID = %q, want %q", docID, d.SubjectID, id)
		}
		if d.SubjectDigest != "" {
			t.Fatalf("%s SubjectDigest = %q, want empty for host/AMI subject", docID, d.SubjectDigest)
		}
		if d.AttachmentScope != scope {
			t.Fatalf("%s AttachmentScope = %q, want %q", docID, d.AttachmentScope, scope)
		}
		if len(d.MissingEvidence) != 0 {
			t.Fatalf("%s MissingEvidence = %#v, want empty", docID, d.MissingEvidence)
		}
	}

	assertHostDecision("doc-ami", SBOMAttachmentAttachedVerified, SubjectKindAMI, "ami-0abc1234def567890", "subject_only_unanchored")
	if got["doc-ami"].ComponentCount != 1 {
		t.Fatalf("doc-ami ComponentCount = %d, want 1", got["doc-ami"].ComponentCount)
	}
	assertHostDecision("doc-ec2", SBOMAttachmentAttachedParseOnly, SubjectKindEC2Instance, "i-0def1234567890abc", "parse_only_unanchored")
	assertHostDecision("doc-ec2-syn", SBOMAttachmentAttachedVerified, SubjectKindEC2Instance, "i-0ec2synonym1234", "subject_only_unanchored")
	assertHostDecision("doc-ec2-match-ref", SBOMAttachmentAttachedVerified, SubjectKindEC2Instance, "i-0ec2match1234", "subject_only_unanchored")
	assertHostDecision("doc-ref-ec2-obj", SBOMAttachmentAttachedParseOnly, SubjectKindEC2Instance, "i-0refec21234", "parse_only_unanchored")
	assertHostDecision("doc-vm", SBOMAttachmentAttachedUnverified, SubjectKindVMHost, "vm-host-prod-01", "subject_only_unanchored")
	assertHostDecision("doc-host", SBOMAttachmentAttachedVerified, SubjectKindHost, "host-eu-west-1-04", "subject_only_unanchored")
	assertHostDecision("doc-corr-ami", SBOMAttachmentAttachedParseOnly, SubjectKindAMI, "ami-0999888777666555", "parse_only_unanchored")
	assertHostDecision("doc-corr-ec2-arn", SBOMAttachmentAttachedVerified, SubjectKindEC2Instance, "i-01112223334445556", "subject_only_unanchored")
	assertHostDecision("doc-ref-str", SBOMAttachmentAttachedParseOnly, SubjectKindAMI, "ami-0fedcba9876543210", "parse_only_unanchored")
	assertHostDecision("doc-ref-obj", SBOMAttachmentAttachedParseOnly, SubjectKindEC2Instance, "i-0fedcba9876543210", "parse_only_unanchored")
	assertHostDecision("doc-ami-matching-ref", SBOMAttachmentAttachedVerified, SubjectKindAMI, "ami-0abc1234", "subject_only_unanchored")

	container := got["doc-container"]
	assertSBOMAttachmentDecision(t, container, SBOMAttachmentAttachedVerified, 1)
	if container.SubjectDigest != testSBOMSubjectDigest || container.SubjectKind != SubjectKindContainerImage || container.SubjectID != testSBOMSubjectDigest {
		t.Fatalf("container subject = (%q, %q, %q), want digest=%q kind=%q id=%q",
			container.SubjectDigest, container.SubjectKind, container.SubjectID,
			testSBOMSubjectDigest, SubjectKindContainerImage, testSBOMSubjectDigest)
	}
	if container.AttachmentScope != "image_subject" {
		t.Fatalf("container AttachmentScope = %q, want image_subject", container.AttachmentScope)
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsRejectsInvalidAndConflictingHostSubjects(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		envelopes  []facts.Envelope
		docID      string
		wantStatus SBOMAttachmentStatus
	}{
		{
			name: "conflicting digest and explicit AMI subject",
			envelopes: []facts.Envelope{{
				FactID:   "fact-conflict-ami",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":         "doc-conflict-ami",
					"subject_digest":      testSBOMSubjectDigest,
					"subject_kind":        "ami",
					"subject_id":          "ami-0abc1234",
					"parse_status":        "parsed",
					"verification_status": "verified",
				},
			}},
			docID:      "doc-conflict-ami",
			wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name: "conflicting digest and subject_references host",
			envelopes: []facts.Envelope{{
				FactID:   "fact-conflict-ref",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":        "doc-conflict-ref",
					"subject_digest":     testSBOMSubjectDigest,
					"parse_status":       "parsed",
					"subject_references": []any{"i-0def5678"},
				},
			}},
			docID:      "doc-conflict-ref",
			wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name: "explicit AMI subject conflicts with non-matching subject_references host",
			envelopes: []facts.Envelope{{
				FactID:   "fact-conflict-explicit-ami-ref",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":         "doc-conflict-explicit-ami-ref",
					"subject_digest":      "",
					"subject_kind":        SubjectKindAMI,
					"subject_id":          "ami-0abc1234",
					"subject_references":  []any{"i-0def5678"},
					"parse_status":        "parsed",
					"verification_status": "verified",
				},
			}},
			docID:      "doc-conflict-explicit-ami-ref",
			wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name: "multiple distinct AMIs in correlation anchors",
			envelopes: []facts.Envelope{{
				FactID:   "fact-multi-ami",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":         "doc-multi-ami",
					"subject_digest":      "",
					"parse_status":        "parsed",
					"correlation_anchors": []any{"ami-0111", "ami-0222"},
				},
			}},
			docID:      "doc-multi-ami",
			wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name: "mixed AMI and EC2 instance in correlation anchors",
			envelopes: []facts.Envelope{{
				FactID:   "fact-mixed-anchors",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":         "doc-mixed-anchors",
					"subject_digest":      "",
					"parse_status":        "parsed",
					"correlation_anchors": []any{"ami-0111", "i-0222"},
				},
			}},
			docID:      "doc-mixed-anchors",
			wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name:       "empty subject_id for ami",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f1", "doc-empty-ami", SubjectKindAMI, "   ", "parsed", "verified")},
			docID:      "doc-empty-ami",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "empty subject_id for ec2_instance",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f2", "doc-empty-ec2", SubjectKindEC2Instance, "", "parsed", "verified")},
			docID:      "doc-empty-ec2",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "invalid ec2 id under ami kind",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f3", "doc-mismatch-ami", SubjectKindAMI, "i-0def1234", "parsed", "verified")},
			docID:      "doc-mismatch-ami",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "invalid ami id under ec2_instance kind",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f4", "doc-mismatch-ec2", SubjectKindEC2Instance, "ami-0abc1234", "parsed", "verified")},
			docID:      "doc-mismatch-ec2",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "invalid ami id under ec2 synonym kind",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f4b", "doc-mismatch-ec2-syn", "ec2", "ami-0abc1234", "parsed", "verified")},
			docID:      "doc-mismatch-ec2-syn",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name: "explicit ec2 synonym conflicts with non-matching subject_references host",
			envelopes: []facts.Envelope{{FactID: "f4c", FactKind: chain.SBOMDocumentFactKind, Payload: map[string]any{
				"document_id": "doc-conflict-ec2-ref", "subject_digest": "", "subject_kind": "ec2", "subject_id": "i-0ec2conflict1",
				"subject_references": []any{"i-0other9999"}, "parse_status": "parsed", "verification_status": "verified",
			}}},
			docID: "doc-conflict-ec2-ref", wantStatus: SBOMAttachmentAmbiguousSubject,
		},
		{
			name:       "bare ami prefix without suffix",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f5", "doc-bare-ami", SubjectKindAMI, "ami-", "parsed", "verified")},
			docID:      "doc-bare-ami",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "sha256 digest disguised as host subject_id",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f6", "doc-digest-host", SubjectKindHost, testSBOMSubjectDigest, "parsed", "verified")},
			docID:      "doc-digest-host",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "whitespace in host subject_id",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f7", "doc-space-host", SubjectKindVMHost, "bad host id", "parsed", "verified")},
			docID:      "doc-space-host",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "unsupported subject_kind",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f8", "doc-bad-kind", "git_commit", "deadbeef", "parsed", "verified")},
			docID:      "doc-bad-kind",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name: "genuinely subjectless with non-host correlation anchors",
			envelopes: []facts.Envelope{{
				FactID:   "f10",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":         "doc-subjectless",
					"subject_digest":      "",
					"parse_status":        "parsed",
					"correlation_anchors": []any{"repo://example/api", "sha256:9999"},
				},
			}},
			docID:      "doc-subjectless",
			wantStatus: SBOMAttachmentUnknownSubject,
		},
		{
			name:       "unparseable host document stays unparseable",
			envelopes:  []facts.Envelope{sbomHostSubjectDocumentFact("f11", "doc-unparseable-ami", SubjectKindAMI, "ami-0abc1234", "unparseable", "not_configured")},
			docID:      "doc-unparseable-ami",
			wantStatus: SBOMAttachmentUnparseable,
		},
		{
			name: "host document conflicting with OCI referrer for same document digest",
			envelopes: []facts.Envelope{
				ociImageReferrerFact("ref-1", testSBOMSubjectDigest, "sha256:8888888888888888888888888888888888888888888888888888888888888888", "application/vnd.cyclonedx+json"),
				{
					FactID:   "f12",
					FactKind: chain.SBOMDocumentFactKind,
					Payload: map[string]any{
						"document_id":     "doc-oci-vs-host",
						"document_digest": "sha256:8888888888888888888888888888888888888888888888888888888888888888",
						"subject_kind":    "ami",
						"subject_id":      "ami-0abc1234",
						"parse_status":    "parsed",
					},
				},
			},
			docID:      "doc-oci-vs-host",
			wantStatus: SBOMAttachmentSubjectMismatch,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			decisions := BuildSBOMAttestationAttachmentDecisions(tc.envelopes)
			got, ok := sbomAttachmentDecisionsByDocument(decisions)[tc.docID]
			if !ok {
				t.Fatalf("missing decision for %s", tc.docID)
			}
			assertSBOMAttachmentDecision(t, got, tc.wantStatus, 0)
			if tc.wantStatus == SBOMAttachmentUnknownSubject || tc.wantStatus == SBOMAttachmentAmbiguousSubject {
				if got.SubjectDigest != "" || got.SubjectKind != "" || got.SubjectID != "" {
					t.Fatalf("unexpected non-empty subject (%q, %q, %q) for %s",
						got.SubjectDigest, got.SubjectKind, got.SubjectID, tc.wantStatus)
				}
				if slices.Contains(got.MissingEvidence, "host_platform_evidence") {
					t.Fatalf("unexpected host_platform_evidence in MissingEvidence %#v for non-digest host subject", got.MissingEvidence)
				}
			}
		})
	}
}

func TestPostgresSBOMAttestationAttachmentWriterPersistsSubjectKindAndID(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 7, 15, 0, 0, 0, time.UTC)
	db := &fakeWorkloadIdentityExecer{}
	writer := PostgresSBOMAttestationAttachmentWriter{
		DB:  db,
		Now: func() time.Time { return now },
	}

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		ociImageReferrerFact("referrer-container", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "application/vnd.cyclonedx+json"),
		sbomDocumentFact("doc-container", "doc-container", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "parsed", "verified"),
		sbomHostSubjectDocumentFact("doc-ami", "doc-ami", SubjectKindAMI, "ami-0abc1234def567890", "parsed", "verified"),
	})

	result, err := writer.WriteSBOMAttestationAttachments(context.Background(), SBOMAttestationAttachmentWrite{
		IntentID:     "intent-host-sbom",
		ScopeID:      "sbom://aws/ami-0abc1234def567890",
		GenerationID: "gen-1",
		SourceSystem: "sbom_attestation",
		Cause:        "host sbom observed",
		Decisions:    decisions,
	})
	if err != nil {
		t.Fatalf("WriteSBOMAttestationAttachments() error = %v", err)
	}
	if result.FactsWritten != 2 {
		t.Fatalf("FactsWritten = %d, want 2", result.FactsWritten)
	}

	rows := decodeBatchedFactCalls(t, db.execs)
	if len(rows) != 2 {
		t.Fatalf("decoded rows = %d, want 2", len(rows))
	}
	byDoc := map[string]map[string]any{}
	for _, row := range rows {
		p := unmarshalSBOMAttestationAttachmentPayload(t, row.Payload)
		byDoc[p["document_id"].(string)] = p
	}

	amiPayload := byDoc["doc-ami"]
	if amiPayload["subject_kind"] != SubjectKindAMI || amiPayload["subject_id"] != "ami-0abc1234def567890" || amiPayload["subject_digest"] != "" {
		t.Fatalf("ami payload subject = (%#v, %#v, %#v), want (%q, %q, %q)",
			amiPayload["subject_kind"], amiPayload["subject_id"], amiPayload["subject_digest"],
			SubjectKindAMI, "ami-0abc1234def567890", "")
	}
	if amiPayload["attachment_status"] != string(SBOMAttachmentAttachedVerified) {
		t.Fatalf("ami attachment_status = %#v, want %q", amiPayload["attachment_status"], SBOMAttachmentAttachedVerified)
	}

	containerPayload := byDoc["doc-container"]
	if containerPayload["subject_kind"] != SubjectKindContainerImage || containerPayload["subject_id"] != testSBOMSubjectDigest || containerPayload["subject_digest"] != testSBOMSubjectDigest {
		t.Fatalf("container payload subject = (%#v, %#v, %#v), want (%q, %q, %q)",
			containerPayload["subject_kind"], containerPayload["subject_id"], containerPayload["subject_digest"],
			SubjectKindContainerImage, testSBOMSubjectDigest, testSBOMSubjectDigest)
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsHostSubjectIsOrderInvariant(t *testing.T) {
	t.Parallel()

	base := []facts.Envelope{
		sbomHostSubjectDocumentFact("fact-ami", "doc-ami", SubjectKindAMI, "ami-0abc1234", "parsed", "verified"),
		sbomComponentFact("comp-1", "doc-ami", "pkg:deb/debian/curl@7.88.1-10"),
		sbomHostSubjectDocumentFact("fact-ec2", "doc-ec2", SubjectKindEC2Instance, "i-0def5678", "parsed", ""),
		sbomDocumentFact("fact-img", "doc-img", testSBOMSubjectDigest, "sha256:1111111111111111111111111111111111111111111111111111111111111111", "parsed", "verified"),
	}

	want := BuildSBOMAttestationAttachmentDecisions(base)
	for trial := 0; trial < 16; trial++ {
		shuffled := slices.Clone(base)
		// Deterministic Fisher-Yates shuffle over high LCG bits; avoids math/rand lint noise.
		seed := trial + 1
		for i := len(shuffled) - 1; i > 0; i-- {
			seed = (seed*1103515245 + 12345) & 0x7fffffff
			j := (seed >> 16) % (i + 1)
			shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
		}
		got := BuildSBOMAttestationAttachmentDecisions(shuffled)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("trial %d: decisions differed under shuffled input\nwant: %#v\ngot:  %#v", trial, want, got)
		}
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsQuarantinesNonStringSubjectFields(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		malformed facts.Envelope
	}{
		{
			name: "non-string subject_id on sbom.document",
			malformed: facts.Envelope{
				FactID:   "f9",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":  "doc-nonstring-id",
					"subject_kind": "ami",
					"subject_id":   12345,
					"parse_status": "parsed",
				},
			},
		},
		{
			name: "non-string subject_kind on sbom.document",
			malformed: facts.Envelope{
				FactID:   "f9b",
				FactKind: chain.SBOMDocumentFactKind,
				Payload: map[string]any{
					"document_id":  "doc-nonstring-kind",
					"subject_kind": 12345,
					"subject_id":   "ami-0abc1234",
					"parse_status": "parsed",
				},
			},
		},
		{
			name: "non-string subject_id on attestation.statement",
			malformed: facts.Envelope{
				FactID:   "f9c",
				FactKind: chain.AttestationStatementFactKind,
				Payload: map[string]any{
					"statement_id": "stmt-nonstring-id",
					"subject_kind": "ec2",
					"subject_id":   12345,
					"parse_status": "parsed",
				},
			},
		},
		{
			name: "non-string subject_kind on attestation.statement",
			malformed: facts.Envelope{
				FactID:   "f9d",
				FactKind: chain.AttestationStatementFactKind,
				Payload: map[string]any{
					"statement_id": "stmt-nonstring-kind",
					"subject_kind": true,
					"subject_id":   "i-0abc1234",
					"parse_status": "parsed",
				},
			},
		},
	}

	valid := sbomHostSubjectDocumentFact("doc-valid", "doc-valid", SubjectKindAMI, "ami-0abc1234", "parsed", "verified")
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			decisions, quarantined, err := buildSBOMAttestationAttachmentDecisionsWithQuarantine([]facts.Envelope{tc.malformed, valid})
			if err != nil {
				t.Fatalf("buildSBOMAttestationAttachmentDecisionsWithQuarantine() error = %v", err)
			}
			if len(quarantined) != 1 || quarantined[0].FactID != tc.malformed.FactID {
				t.Fatalf("quarantined = %+v, want 1 fact with FactID=%q", quarantined, tc.malformed.FactID)
			}
			if _, ok := sbomAttachmentDecisionsByDocument(decisions)["doc-valid"]; !ok {
				t.Fatalf("expected valid sibling decision doc-valid, got %+v", decisions)
			}
			if len(decisions) != 1 {
				t.Fatalf("decisions count = %d, want 1 (malformed fact must not emit a decision): %+v", len(decisions), decisions)
			}

			writer := &recordingSBOMAttestationAttachmentWriter{}
			handler := SBOMAttestationAttachmentHandler{
				FactLoader: &stubSBOMAttestationAttachmentFactLoader{scopeFacts: []facts.Envelope{tc.malformed, valid}},
				Writer:     writer,
			}
			res, err := handler.Handle(context.Background(), reducercontract.Intent{
				IntentID:     "intent-nonstring-subject-" + tc.malformed.FactID,
				ScopeID:      "sbom://aws/ami-0abc1234",
				GenerationID: "gen-nonstring",
				SourceSystem: "sbom_attestation",
				Domain:       reducercontract.DomainSBOMAttestationAttachment,
				Cause:        "non-string subject regression",
			})
			if err != nil {
				t.Fatalf("Handle() error = %v", err)
			}
			if got := res.SubSignals["input_invalid_facts"]; got != 1 {
				t.Fatalf("SubSignals[input_invalid_facts] = %v, want 1", got)
			}
		})
	}
}

func TestBuildSBOMAttestationAttachmentDecisionsAttachesAttestationHostSubject(t *testing.T) {
	t.Parallel()

	decisions := BuildSBOMAttestationAttachmentDecisions([]facts.Envelope{
		{
			FactID:   "stmt-ec2",
			FactKind: chain.AttestationStatementFactKind,
			Payload: map[string]any{
				"statement_id":        "stmt-ec2",
				"subject_digest":      "",
				"subject_kind":        "ec2",
				"subject_id":          "i-0ec2attest1234",
				"parse_status":        "parsed",
				"verification_status": "verified",
				"attestation_format":  "in-toto",
			},
		},
	})
	got, ok := sbomAttachmentDecisionsByDocument(decisions)["stmt-ec2"]
	if !ok {
		t.Fatalf("missing decision for stmt-ec2")
	}
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 0)
	if got.SubjectKind != SubjectKindEC2Instance || got.SubjectID != "i-0ec2attest1234" {
		t.Fatalf("Subject = (%q, %q), want (%q, %q)", got.SubjectKind, got.SubjectID, SubjectKindEC2Instance, "i-0ec2attest1234")
	}
}

func sbomHostSubjectDocumentFact(factID, documentID, subjectKind, subjectID, parseStatus, verificationStatus string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: chain.SBOMDocumentFactKind,
		Payload: map[string]any{
			"document_id":         documentID,
			"subject_digest":      "",
			"subject_kind":        subjectKind,
			"subject_id":          subjectID,
			"parse_status":        parseStatus,
			"verification_status": verificationStatus,
			"format":              "cyclonedx",
			"spec_version":        "1.6",
		},
	}
}
