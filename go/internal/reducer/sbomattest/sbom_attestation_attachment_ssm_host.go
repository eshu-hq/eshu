// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/cloud"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	"github.com/eshu-hq/eshu/go/internal/reducer/factload"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// ssmHostCrossScopeEnvelopeLimit bounds one cross-scope SSM host read. The
// targets are already narrowed to the instances this batch's host subjects
// name, so the limit is a backstop against a corrupt batch naming thousands
// of hosts, not a tuning knob.
const ssmHostCrossScopeEnvelopeLimit = 256

// ssmHostAttachmentLoader loads admitted SSM host envelopes cross-scope,
// keyed by EC2 instance ID. The interface is declared with only leaf types
// so this family never imports the postgres store: the production
// postgres.FactStore method (ListSSMHostFactEnvelopes) satisfies this
// signature, and a compile-time assertion in the sbomattest_test package
// pins that (the handler reaches the reader through a runtime type
// assertion, and a drifted signature would skip the stage silently and leave
// every host attachment unanchored).
type ssmHostAttachmentLoader interface {
	ListSSMHostFactEnvelopes(
		ctx context.Context,
		instanceIDs []string,
		limit int,
	) ([]facts.Envelope, int, bool, error)
}

// loadSSMHostPlatformFacts loads SSM host inventory evidence cross-scope
// for the AMI/EC2 host subjects this batch names, so a host-kind SBOM
// document can attach even though the platform observation lives in an AWS
// collector scope this intent never loads natively. Before this stage
// existed, index.hosts stayed empty in production and every host subject
// failed closed as unknown_subject even with the platform fact present
// elsewhere.
//
// Quarantine policy: the stage admits only rows naming a usable instance
// identity (and, for application rows, the supported schema major); anything
// else is dropped and counted, never triaged as this pass's input_invalid,
// because the owning ssm-host materialization pass owns that family's
// validation. A read error fails the intent closed like every other load
// stage, so a down reader degrades to no attachment rather than a guess.
func (h SBOMAttestationAttachmentHandler) loadSSMHostPlatformFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, int, error) {
	loader, ok := h.FactLoader.(ssmHostAttachmentLoader)
	if !ok {
		return nil, 0, nil
	}
	targets := sbomAttachmentSSMHostTargets(envelopes)
	if len(targets) == 0 {
		return nil, 0, nil
	}
	loaded, skipped, _, err := loader.ListSSMHostFactEnvelopes(ctx, targets, ssmHostCrossScopeEnvelopeLimit)
	if err != nil {
		return nil, 0, factload.ClassifyFactLoadError(err)
	}
	out := make([]facts.Envelope, 0, len(loaded))
	for _, envelope := range loaded {
		if !admittedSSMHostEnvelope(envelope) {
			skipped++
			continue
		}
		out = append(out, envelope)
	}
	return out, skipped, nil
}

// admittedSSMHostEnvelope reports whether a cross-scope SSM host envelope
// carries the identity this family's anchor join needs: a known inventory
// kind, a non-blank instance ID, and — for application rows, which carry a
// versioned contract — the supported schema major. Platform rows carry no
// schema_version key, so they pass on kind and identity alone.
func admittedSSMHostEnvelope(envelope facts.Envelope) bool {
	switch envelope.FactKind {
	case cloud.SSMHostPlatformFactKind:
	case cloud.SSMHostApplicationFactKind:
		if major := ssmHostSchemaMajor(payloadcore.PayloadStr(envelope.Payload, "schema_version")); major != "1" {
			return false
		}
	default:
		return false
	}
	return strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "instance_id")) != ""
}

// ssmHostSchemaMajor returns the major component of a dotted schema version,
// empty when absent.
func ssmHostSchemaMajor(version string) string {
	if cut := strings.Index(version, "."); cut >= 0 {
		return version[:cut]
	}
	return strings.TrimSpace(version)
}

// sbomAttachmentSSMHostTargets derives the EC2 instance IDs this batch's
// host subjects name: the subjects of sbom.document and attestation
// statement envelopes that declare a host surface ("ami", "host", "ec2").
// Sorted and deduped so the cross-scope read is deterministic.
func sbomAttachmentSSMHostTargets(envelopes []facts.Envelope) []string {
	var targets []string
	for _, envelope := range envelopes {
		switch envelope.FactKind {
		case chain.SBOMDocumentFactKind, chain.AttestationStatementFactKind:
		default:
			continue
		}
		kind := normalizeSubjectKind(payloadcore.PayloadStr(envelope.Payload, "subject_kind"))
		if isHostSBOMSubjectKind(kind) {
			if subject := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "subject_digest")); subject != "" && !isDigestToken(subject) {
				targets = append(targets, subject)
			}
			if subjectID := strings.TrimSpace(payloadcore.PayloadStr(envelope.Payload, "subject_id")); subjectID != "" && !isDigestToken(subjectID) {
				targets = append(targets, canonicalHostSubjectID(kind, subjectID))
			}
		} else if kind == "" {
			if inferredKind, canonicalID, ok := classifyHostSubjectRef(payloadcore.PayloadStr(envelope.Payload, "subject_id")); ok {
				if isHostSBOMSubjectKind(inferredKind) {
					targets = append(targets, canonicalID)
				}
			}
		}
		refHosts, _ := collectSubjectReferenceCandidates(envelope.Payload)
		for _, ref := range refHosts {
			targets = append(targets, canonicalHostSubjectID(ref.kind, ref.id))
		}
		for _, anchor := range payloadcore.PayloadStrings(envelope.Payload, "", "correlation_anchors") {
			if _, canonicalID, ok := classifyHostSubjectRef(anchor); ok {
				targets = append(targets, canonicalID)
			}
		}
	}
	return payloadcore.UniqueSortedStrings(targets)
}
