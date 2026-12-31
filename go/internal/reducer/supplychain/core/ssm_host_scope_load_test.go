// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
)

// ssmHostScopeLoader returns the fixture's SSM host envelopes from the
// cross-scope instance reader, mirroring the production
// factstore.FactStore.ListSSMHostFactEnvelopes reader the handler's
// factload.FactLoader is type-asserted against. The scope-partitioned fake
// below returns nothing for the intent's own scope, so a host finding proves
// the stage reached across scopes instead of reading the intent's batch.
func (l *scanScopedSupplyChainImpactFactLoader) ListSSMHostFactEnvelopes(
	_ context.Context,
	instanceIDs []string,
	_ int,
) ([]facts.Envelope, int, bool, error) {
	l.ssmHostInstanceCalls = append(l.ssmHostInstanceCalls, append([]string(nil), instanceIDs...))
	return append([]facts.Envelope(nil), l.ssmHostFactEnvelopes...), l.ssmHostSkipped, l.ssmHostTruncated, nil
}

// ssmHostDocumentFact builds an sbom.document envelope carrying an explicit
// host subject kind: the in-scope key the cross-scope SSM host stage derives
// its instance targets from.
func ssmHostDocumentFact(factID, documentID, subjectKind, subject string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: "sbom.document",
		Payload: map[string]any{
			"document_id":     documentID,
			"document_digest": "sha256:3333333333333333333333333333333333333333333333333333333333333333",
			"subject_kind":    subjectKind,
			"subject_digest":  subject,
			"parse_status":    "parsed",
			"format":          "cyclonedx",
			"spec_version":    "1.6",
		},
	}
}

// ssmHostAttachmentFact builds a reducer_sbom_attestation_attachment
// envelope carrying an explicit host subject kind: attachments are the
// primary in-scope key for the cross-scope SSM host stage, because the
// pass's own-scope load carries attachments (unlike sbom.document rows).
func ssmHostAttachmentFact(factID, documentID, subjectKind, subject string) facts.Envelope {
	return facts.Envelope{
		FactID:   factID,
		FactKind: reducercontract.SBOMAttestationAttachmentFactKind,
		Payload: map[string]any{
			"document_id":       documentID,
			"subject_digest":    subject,
			"subject_kind":      subjectKind,
			"attachment_status": "attached_verified",
			"canonical_writes":  1,
		},
	}
}

// TestSupplyChainImpactHandlerLoadsSSMHostFactsFromHostScope is the
// regression guard for the SSM host LOAD STAGE: it proves the pass fetches
// platform and application facts for an in-scope SBOM host subject from
// another scope (the AWS collector scope, which the intent's own batch can
// never carry) and forms a host-anchored finding from them. Before the stage
// existed, index.hosts stayed empty in this shape and the component fell
// through to no finding at all.
func TestSupplyChainImpactHandlerLoadsSSMHostFactsFromHostScope(t *testing.T) {
	t.Parallel()

	const (
		intentScopeID      = "sbom://ami-baked-legacy"
		intentGenerationID = "generation-ami-12310"
		instanceID         = "i-0abcdef1234567890"
	)

	loader := &scanScopedSupplyChainImpactFactLoader{
		factsByScope: map[string][]facts.Envelope{
			scanScopedFactLoaderKey(intentScopeID, intentGenerationID): {
				testutil.VulnerabilityCVEFact("cve-scope-host", "CVE-2026-0211", 8.6),
				testutil.VulnerabilityAffectedProductFact(
					"product-scope-host",
					"CVE-2026-0211",
					testutil.HostSBOMCriteria,
					testutil.HostSBOMMatchID,
					true,
				),
				ssmHostDocumentFact("doc-scope-host", "doc-ami-live", "host", instanceID),
				testutil.SBOMComponentCPEImpactFact("component-scope-host", "doc-ami-live", testutil.HostSBOMCriteria),
				ssmHostAttachmentFact("attachment-scope-host", "doc-ami-live", "host", instanceID),
			},
		},
		ssmHostFactEnvelopes: []facts.Envelope{
			testutil.SSMHostPlatformImpactFact("platform-crossscope", instanceID),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-crossscope",
		ScopeID:      intentScopeID,
		GenerationID: intentGenerationID,
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}

	if len(loader.ssmHostInstanceCalls) == 0 {
		t.Fatal("cross-scope SSM host reader was never called: the stage did not fire")
	}
	if got := loader.ssmHostInstanceCalls[0]; len(got) != 1 || got[0] != instanceID {
		t.Fatalf("SSM host targets = %#v, want [%q]", got, instanceID)
	}

	if got := len(writer.write.Findings); got != 1 {
		t.Fatalf("len(Findings) = %d, want 1: %#v", got, writer.write.Findings)
	}
	got := writer.write.Findings[0]
	if got.RuntimeReachability != evaluate.HostSBOMRuntimeReachability {
		t.Fatalf("RuntimeReachability = %q, want %q", got.RuntimeReachability, evaluate.HostSBOMRuntimeReachability)
	}
	if got.SubjectDigest != instanceID {
		t.Fatalf("SubjectDigest = %q, want %q", got.SubjectDigest, instanceID)
	}
	findingtest.AssertSupplyChainImpactStatus(t, got, SupplyChainImpactAffectedDerived)
}

// TestSupplyChainImpactHandlerSkipsSSMHostStageWithoutReaderInterface proves
// the stage degrades to the pre-stage behavior when the loader does not
// implement the cross-scope reader: no host evidence loads, no host finding
// forms, and the pass still succeeds.
func TestSupplyChainImpactHandlerSkipsSSMHostStageWithoutReaderInterface(t *testing.T) {
	t.Parallel()

	const (
		intentScopeID      = "sbom://ami-baked-legacy-noreader"
		intentGenerationID = "generation-ami-12310-noreader"
		instanceID         = "i-0abcdef1234567890"
	)

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-scope-host-nr", "CVE-2026-0212", 8.6),
			testutil.VulnerabilityAffectedProductFact(
				"product-scope-host-nr",
				"CVE-2026-0212",
				testutil.HostSBOMCriteria,
				testutil.HostSBOMMatchID,
				true,
			),
			ssmHostDocumentFact("doc-scope-host-nr", "doc-ami-nr", "host", instanceID),
			testutil.SBOMComponentCPEImpactFact("component-scope-host-nr", "doc-ami-nr", testutil.HostSBOMCriteria),
			ssmHostAttachmentFact("attachment-scope-host-nr", "doc-ami-nr", "host", instanceID),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{FencingTokenIssuer: newTestImpactFencingTokenIssuer(), FactLoader: loader, Writer: writer}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-ssm-noreader",
		ScopeID:      intentScopeID,
		GenerationID: intentGenerationID,
		SourceSystem: "sbom_attestation",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "AMI SBOM observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if result.Status != reducercontract.ResultStatusSucceeded {
		t.Fatalf("Status = %q, want %q", result.Status, reducercontract.ResultStatusSucceeded)
	}
	for _, finding := range writer.write.Findings {
		if finding.RuntimeReachability == evaluate.HostSBOMRuntimeReachability {
			t.Fatalf("host_sbom finding without a cross-scope reader: %#v", finding)
		}
	}
}
