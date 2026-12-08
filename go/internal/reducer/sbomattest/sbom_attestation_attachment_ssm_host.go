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

// ssmHostCrossScopeEnvelopesPerTargetPage bounds one per-target page of the
// cross-scope SSM host read. The targets are already narrowed to the
// instances this batch's host subjects name, so the page is a memory bound
// on one host's installed-application rows, not a tuning knob: the stage
// pages each target to completion instead of sharing one fixed row cap that
// could cut a host's platform row, while the batch-wide backstops below
// bound the total work one pass may do.
const ssmHostCrossScopeEnvelopesPerTargetPage = 256

// ssmHostCrossScopeMaxTargetRows bounds the per-target page loop: 256 rows
// doubling to 4096 covers any plausible installed-application set for one
// host, and a host past it reports truncated instead of looping forever on
// a concurrently growing capture.
const ssmHostCrossScopeMaxTargetRows = 4096

// ssmHostCrossScopeMaxBatchTargets bounds how many distinct host targets one
// pass serves. Targets derive from the pass's own envelopes, so the read
// stays proportional to the pass; this cap is the backstop against a corrupt
// batch naming thousands of hosts, not a tuning knob. A legitimate batch
// names a handful of hosts, so 32 leaves ample headroom while bounding the
// loop to 32 targets of at most 5 re-reads each.
const ssmHostCrossScopeMaxBatchTargets = 32

// ssmHostCrossScopeMaxBatchRows bounds the admitted cross-scope rows one
// pass keeps across all targets: four full per-target pages. A batch naming
// a single host can never trip it (one complete host keeps at most
// ssmHostCrossScopeMaxTargetRows rows), while a corrupt batch cannot
// accumulate full hosts without bound. Either bound binding stops the loop
// with truncated set, so the pass surfaces the existing
// ssm_host_targets_truncated signal instead of doing unbounded work.
// Served targets keep their complete pages; unserved targets fail closed as
// unknown_subject, so partial evidence is never presented as complete.
const ssmHostCrossScopeMaxBatchRows = 4 * ssmHostCrossScopeMaxTargetRows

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
//
// Each target pages to completion on its own: the reader returns the first
// limit rows in fact_id order with an exact truncated flag, so a cut page
// doubles the limit and re-reads until a complete page lands. Pages for one
// target are disjoint from every other target's (instance_id is a single
// value per row), and only the last page read counts. A target still cut at
// the max bound keeps its last page and reports truncated, so the pass
// surfaces the incomplete host evidence instead of failing its subjects
// closed as unknown_subject with no signal.
//
// The loop additionally stops at the batch-wide backstops
// (ssmHostCrossScopeMaxBatchTargets targets, ssmHostCrossScopeMaxBatchRows
// admitted rows kept): either bound binding leaves later targets unserved
// and reports truncated through the same flag, so the pass surfaces the
// existing ssm_host_targets_truncated signal instead of doing unbounded
// work.
func (h SBOMAttestationAttachmentHandler) loadSSMHostPlatformFacts(
	ctx context.Context,
	envelopes []facts.Envelope,
) ([]facts.Envelope, int, bool, error) {
	loader, ok := h.FactLoader.(ssmHostAttachmentLoader)
	if !ok {
		return nil, 0, false, nil
	}
	targets := sbomAttachmentSSMHostTargets(envelopes)
	if len(targets) == 0 {
		return nil, 0, false, nil
	}
	var (
		out       []facts.Envelope
		skipped   int
		truncated bool
	)
	for i, target := range targets {
		// Batch-wide backstop: either bound binding leaves later targets
		// unserved and reports truncated, so a corrupt batch naming
		// thousands of hosts cannot drive unbounded reads or memory.
		if i >= ssmHostCrossScopeMaxBatchTargets || len(out) >= ssmHostCrossScopeMaxBatchRows {
			truncated = true
			break
		}
		loaded, pageSkipped, pageTruncated, err := h.loadSSMHostTargetPlatformFacts(ctx, loader, target)
		if err != nil {
			return nil, 0, false, err
		}
		skipped += pageSkipped
		truncated = truncated || pageTruncated
		out = appendUniqueFactEnvelopes(out, loaded...)
	}
	return out, skipped, truncated, nil
}

// loadSSMHostTargetPlatformFacts pages one instance's host inventory to
// completion through the cross-scope reader, doubling the limit on every cut
// page up to ssmHostCrossScopeMaxTargetRows. Only the last page read counts:
// every re-read returns the same fact_id-ordered prefix grown to the new
// limit, so earlier pages are superseded, never accumulated. It returns the
// admitted rows, the rows dropped for a missing identity or schema major,
// and whether the target is still cut at the bound.
func (h SBOMAttestationAttachmentHandler) loadSSMHostTargetPlatformFacts(
	ctx context.Context,
	loader ssmHostAttachmentLoader,
	target string,
) ([]facts.Envelope, int, bool, error) {
	limit := ssmHostCrossScopeEnvelopesPerTargetPage
	for {
		loaded, skipped, pageTruncated, err := loader.ListSSMHostFactEnvelopes(ctx, []string{target}, limit)
		if err != nil {
			return nil, 0, false, factload.ClassifyFactLoadError(err)
		}
		out := make([]facts.Envelope, 0, len(loaded))
		for _, envelope := range loaded {
			if !admittedSSMHostEnvelope(envelope) {
				skipped++
				continue
			}
			out = append(out, envelope)
		}
		if !pageTruncated {
			return out, skipped, false, nil
		}
		if limit >= ssmHostCrossScopeMaxTargetRows {
			return out, skipped, true, nil
		}
		limit *= 2
	}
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
