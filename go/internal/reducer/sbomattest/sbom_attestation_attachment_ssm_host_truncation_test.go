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

// ssmHostPerTargetLimitLoader serves a per-target row set with the
// production reader's limit/truncated contract: the first limit rows of the
// target's fixture in fact_id order, truncated exactly when rows remain.
// Unlike ssmHostLimitHonoringLoader it keys rows by instance ID, so a test
// can prove batch-wide bounds across many distinct targets.
type ssmHostPerTargetLimitLoader struct {
	*stubSBOMAttestationAttachmentFactLoader
	rowsByTarget  map[string][]facts.Envelope
	instanceCalls [][]string
}

func (l *ssmHostPerTargetLimitLoader) ListSSMHostFactEnvelopes(
	_ context.Context,
	instanceIDs []string,
	limit int,
) ([]facts.Envelope, int, bool, error) {
	l.instanceCalls = append(l.instanceCalls, append([]string(nil), instanceIDs...))
	var rows []facts.Envelope
	for _, id := range instanceIDs {
		rows = append(rows, l.rowsByTarget[id]...)
	}
	kept := rows
	if len(kept) > limit {
		kept = kept[:limit]
	}
	return append([]facts.Envelope(nil), kept...), 0, len(rows) > limit, nil
}

// ssmHostBatchTargetID names distinct host targets that sort in numeric
// order, so a test can tell which targets the stage served.
func ssmHostBatchTargetID(i int) string {
	return fmt.Sprintf("i-batch-%04d-target", i)
}

// TestSBOMAttestationAttachmentHandlerCapsSSMHostTargetsPerBatch proves the
// per-target paging loop has a batch-wide bound: a batch naming more hosts
// than one pass serves stops at the target cap and reports truncated, while
// the served hosts still attach and the unserved hosts fail closed as
// unknown_subject instead of attaching on partial evidence.
func TestSBOMAttestationAttachmentHandlerCapsSSMHostTargetsPerBatch(t *testing.T) {
	t.Parallel()

	const extraTargets = 8
	targetCount := ssmHostCrossScopeMaxBatchTargets + extraTargets
	scopeFacts := make([]facts.Envelope, 0, targetCount)
	rowsByTarget := make(map[string][]facts.Envelope, targetCount)
	for i := range targetCount {
		target := ssmHostBatchTargetID(i)
		scopeFacts = append(scopeFacts, sbomHostDocumentFact(
			fmt.Sprintf("doc-host-batch-%04d", i),
			fmt.Sprintf("doc-host-batch-%04d", i),
			"host", target, "verified",
		))
		rowsByTarget[target] = []facts.Envelope{ssmHostPlatformFact(fmt.Sprintf("platform-batch-%04d", i), target)}
	}
	loader := &ssmHostPerTargetLimitLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: scopeFacts,
		},
		rowsByTarget: rowsByTarget,
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-batch-cap",
		ScopeID:      "sbom://ami-batch-cap",
		GenerationID: "generation-ami-batch-cap",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if len(loader.instanceCalls) != ssmHostCrossScopeMaxBatchTargets {
		t.Fatalf("reader calls = %d, want %d: the batch-wide target cap must stop the per-target loop", len(loader.instanceCalls), ssmHostCrossScopeMaxBatchTargets)
	}
	if value := result.SubSignals["ssm_host_targets_truncated"]; value != 1 {
		t.Fatalf("SubSignals[ssm_host_targets_truncated] = %v, want 1: unserved targets must surface, not stay silent", value)
	}
	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)
	served := got[fmt.Sprintf("doc-host-batch-%04d", 0)]
	assertSBOMAttachmentDecision(t, served, SBOMAttachmentAttachedVerified, 1)
	unserved := got[fmt.Sprintf("doc-host-batch-%04d", targetCount-1)]
	assertSBOMAttachmentDecision(t, unserved, SBOMAttachmentUnknownSubject, 0)
}

// TestSBOMAttestationAttachmentHandlerCapsSSMHostRowsPerBatch proves the
// batch-wide row bound stops the loop once the pass already keeps a full
// batch of host rows: each target pages to completion on its own, but the
// pass does not accumulate full hosts without bound, and the cut tail
// surfaces as truncated while the served hosts keep their complete pages.
func TestSBOMAttestationAttachmentHandlerCapsSSMHostRowsPerBatch(t *testing.T) {
	t.Parallel()

	targetCount := ssmHostCrossScopeMaxBatchRows/ssmHostCrossScopeMaxTargetRows + 1
	scopeFacts := make([]facts.Envelope, 0, targetCount)
	rowsByTarget := make(map[string][]facts.Envelope, targetCount)
	for i := range targetCount {
		target := ssmHostBatchTargetID(i)
		scopeFacts = append(scopeFacts, sbomHostDocumentFact(
			fmt.Sprintf("doc-host-rows-%04d", i),
			fmt.Sprintf("doc-host-rows-%04d", i),
			"host", target, "verified",
		))
		rows := make([]facts.Envelope, 0, ssmHostCrossScopeMaxTargetRows)
		for r := range ssmHostCrossScopeMaxTargetRows {
			rows = append(rows, ssmHostPlatformFact(fmt.Sprintf("platform-rows-%04d-%04d", i, r), target))
		}
		rowsByTarget[target] = rows
	}
	loader := &ssmHostPerTargetLimitLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: scopeFacts,
		},
		rowsByTarget: rowsByTarget,
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-rows-cap",
		ScopeID:      "sbom://ami-rows-cap",
		GenerationID: "generation-ami-rows-cap",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	servedTargets := ssmHostCrossScopeMaxBatchRows / ssmHostCrossScopeMaxTargetRows
	servedSet := map[string]struct{}{}
	for _, call := range loader.instanceCalls {
		if len(call) != 1 {
			t.Fatalf("SSM host targets call = %#v, want one per-target read", call)
		}
		servedSet[call[0]] = struct{}{}
	}
	if len(servedSet) != servedTargets {
		t.Fatalf("served targets = %d, want %d: the batch-wide row bound must stop the per-target loop", len(servedSet), servedTargets)
	}
	if value := result.SubSignals["ssm_host_targets_truncated"]; value != 1 {
		t.Fatalf("SubSignals[ssm_host_targets_truncated] = %v, want 1: the unserved target must surface, not stay silent", value)
	}
	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)
	served := got[fmt.Sprintf("doc-host-rows-%04d", 0)]
	assertSBOMAttachmentDecision(t, served, SBOMAttachmentAttachedVerified, 1)
	if len(served.EvidenceFactIDs) != ssmHostCrossScopeMaxTargetRows+1 {
		t.Fatalf("served evidence rows = %d, want %d: a served target keeps its complete page", len(served.EvidenceFactIDs), ssmHostCrossScopeMaxTargetRows+1)
	}
	unserved := got[fmt.Sprintf("doc-host-rows-%04d", targetCount-1)]
	assertSBOMAttachmentDecision(t, unserved, SBOMAttachmentUnknownSubject, 0)
}

// TestSBOMAttestationAttachmentHandlerSmallBatchBelowCapsUnchanged proves a
// normal batch that fits both batch-wide bounds behaves exactly as before:
// every target pages to completion and the pass reports no truncation.
func TestSBOMAttestationAttachmentHandlerSmallBatchBelowCapsUnchanged(t *testing.T) {
	t.Parallel()

	const (
		targets       = 3
		rowsPerTarget = 300
	)
	scopeFacts := make([]facts.Envelope, 0, targets)
	rowsByTarget := make(map[string][]facts.Envelope, targets)
	for i := range targets {
		target := ssmHostBatchTargetID(i)
		scopeFacts = append(scopeFacts, sbomHostDocumentFact(
			fmt.Sprintf("doc-host-small-%04d", i),
			fmt.Sprintf("doc-host-small-%04d", i),
			"host", target, "verified",
		))
		rows := make([]facts.Envelope, 0, rowsPerTarget)
		for r := range rowsPerTarget {
			rows = append(rows, ssmHostPlatformFact(fmt.Sprintf("platform-small-%04d-%04d", i, r), target))
		}
		rowsByTarget[target] = rows
	}
	loader := &ssmHostPerTargetLimitLoader{
		stubSBOMAttestationAttachmentFactLoader: &stubSBOMAttestationAttachmentFactLoader{
			scopeFacts: scopeFacts,
		},
		rowsByTarget: rowsByTarget,
	}
	writer := &recordingSBOMAttestationAttachmentWriter{}
	handler := SBOMAttestationAttachmentHandler{FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-small",
		ScopeID:      "sbom://ami-small",
		GenerationID: "generation-ami-small",
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSBOMAttestationAttachment,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if value := result.SubSignals["ssm_host_targets_truncated"]; value != 0 {
		t.Fatalf("SubSignals[ssm_host_targets_truncated] = %v, want 0 on a batch below both caps", value)
	}
	got := sbomAttachmentDecisionsByDocument(writer.write.Decisions)
	for i := range targets {
		decision := got[fmt.Sprintf("doc-host-small-%04d", i)]
		assertSBOMAttachmentDecision(t, decision, SBOMAttachmentAttachedVerified, 1)
		if len(decision.EvidenceFactIDs) != rowsPerTarget+1 {
			t.Fatalf("doc-host-small-%04d evidence rows = %d, want %d (complete per-target page plus the document)", i, len(decision.EvidenceFactIDs), rowsPerTarget+1)
		}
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
