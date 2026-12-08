// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package sbomattest

import (
	"context"
	"fmt"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// ssmHostLimitHonoringLoader mirrors the production postgres reader's
// limit/truncated contract: it serves the first limit rows of the fixture in
// fact_id order and reports truncated exactly when rows remain. alwaysTruncate
// keeps reporting a cut set so a test can prove the stage surfaces a
// truncation it cannot page past.
type ssmHostLimitHonoringLoader struct {
	*stubSBOMAttestationAttachmentFactLoader
	platformFacts  []facts.Envelope
	alwaysTruncate bool
	instanceCalls  [][]string
	limits         []int
}

func (l *ssmHostLimitHonoringLoader) ListSSMHostFactEnvelopes(
	_ context.Context,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	l.instanceCalls = append(l.instanceCalls, append([]string(nil), instanceIDs...))
	l.limits = append(l.limits, limit)
	kept := l.platformFacts
	if len(kept) > limit {
		kept = kept[:limit]
	}
	truncated := len(l.platformFacts) > limit || l.alwaysTruncate
	return append([]facts.Envelope(nil), kept...), 0, truncated, nil
}

// TestSBOMAttestationAttachmentHandlerPagesSSMHostReadsToCompletion proves
// the cross-scope host stage pages past one reader limit instead of dropping
// the platform row a host subject needs: 300 platform rows for one instance
// need two reads (256, then 512), every row lands in the attachment evidence,
// and the pass reports no truncation.
func TestSBOMAttestationAttachmentHandlerPagesSSMHostReadsToCompletion(t *testing.T) {
	t.Parallel()

	const rows = 300
	platformFacts := make([]facts.Envelope, 0, rows)
	for i := range rows {
		platformFacts = append(platformFacts, ssmHostPlatformFact(
			fmt.Sprintf("platform-page-%03d", i), testSBOMHostInstanceID,
		))
	}
	loader := &ssmHostLimitHonoringLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: []facts.Envelope{
				sbomHostDocumentFact("doc-host-paged", "doc-host-paged", "host", testSBOMHostInstanceID, "verified"),
			},
		},
		platformFacts: platformFacts,
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-paged",
		ScopeID:      "sbom://ami-paged",
		GenerationID: "generation-ami-paged",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.instanceCalls) < 2 {
		t.Fatalf("reader calls = %d, want at least 2 to page 300 rows past a 256-row limit", len(loader.instanceCalls))
	}
	for _, call := range loader.instanceCalls {
		if len(call) != 1 || call[0] != testSBOMHostInstanceID {
			t.Fatalf("SSM host targets call = %#v, want one per-target read of [%q]", call, testSBOMHostInstanceID)
		}
	}
	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)["doc-host-paged"]
	assertSBOMAttachmentDecision(t, got, SBOMAttachmentAttachedVerified, 1)
	// The decision carries the document plus every platform row: a dropped
	// page would surface as 257 rows (one 256-row page plus the document).
	present := make(map[string]struct{}, len(got.EvidenceFactIDs))
	for _, id := range got.EvidenceFactIDs {
		present[id] = struct{}{}
	}
	for _, fact := range platformFacts {
		if _, ok := present[fact.FactID]; !ok {
			t.Fatalf("evidence missing %s: the stage dropped the page past the reader limit", fact.FactID)
		}
	}
	if len(got.EvidenceFactIDs) != rows+1 {
		t.Fatalf("evidence rows = %d, want %d (300 platform rows plus the document)", len(got.EvidenceFactIDs), rows+1)
	}
	if value := result.SubSignals["ssm_host_targets_truncated"]; value != 0 {
		t.Fatalf("SubSignals[ssm_host_targets_truncated] = %v, want 0 on a completed page", value)
	}
	if value, ok := result.SubSignals["ssm_host_targets_skipped"]; !ok || value != 0 {
		t.Fatalf("SubSignals[ssm_host_targets_skipped] = (%v, %v), want (0, true): a clean pass must carry the zero key", value, ok)
	}
}

// TestSBOMAttestationAttachmentHandlerSurfacesSSMHostTruncation proves a
// truncation the stage cannot page past surfaces on the pass instead of
// failing silently closed: the documents still decide, but the
// ssm_host_targets_truncated sub-signal marks the host evidence incomplete.
func TestSBOMAttestationAttachmentHandlerSurfacesSSMHostTruncation(t *testing.T) {
	t.Parallel()

	loader := &ssmHostLimitHonoringLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: []facts.Envelope{
				sbomHostDocumentFact("doc-host-cut", "doc-host-cut", "host", testSBOMHostInstanceID, "verified"),
			},
		},
		platformFacts: []facts.Envelope{
			ssmHostPlatformFact("platform-cut", testSBOMHostInstanceID),
		},
		alwaysTruncate: true,
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-cut",
		ScopeID:      "sbom://ami-cut",
		GenerationID: "generation-ami-cut",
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
	if value := result.SubSignals["ssm_host_targets_truncated"]; value != 1 {
		t.Fatalf("SubSignals[ssm_host_targets_truncated] = %v, want 1: a cut host read must surface, not stay silent", value)
	}
}
