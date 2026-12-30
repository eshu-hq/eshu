// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/facts/supply/chain"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	scwriter "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

func TestSupplyChainImpactHandlerEvaluatesSuppressionAndPersistsDecision(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0001", 9.8),
			testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0001", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
			suppressionFactEnvelope(
				"suppression-1",
				chain.VulnerabilitySuppressionSourceVEX,
				chain.VulnerabilitySuppressionJustificationNotAffected,
				"vex:openvex/operator@example.com",
				"2026-05-10T00:00:00Z",
				"",
				map[string]any{
					"cve_id":        "CVE-2026-0001",
					"package_id":    testutil.PackageID,
					"repository_id": testutil.RepositoryID,
				},
			),
		},
		active: []facts.Envelope{
			testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
		FactLoader:         loader,
		Writer:             writer,
		Now:                func() time.Time { return time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC) },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-impact",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if writer.calls != 1 {
		t.Fatalf("Writer calls = %d, want 1", writer.calls)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	finding := writer.write.Findings[0]
	if got, want := finding.Suppression.State, SupplyChainSuppressionStateNotAffected; got != want {
		t.Fatalf("Suppression.State = %q, want %q", got, want)
	}
	if finding.Suppression.SuppressionID != "suppression-1" {
		t.Fatalf("Suppression.SuppressionID = %q, want suppression-1", finding.Suppression.SuppressionID)
	}
	if !strings.Contains(result.EvidenceSummary, "suppression_not_affected=1") {
		t.Fatalf("EvidenceSummary = %q, want suppression count surfaced", result.EvidenceSummary)
	}
}

func TestSupplyChainImpactHandlerKeepsExpiredSuppressionVisible(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0030", 7.5),
			testutil.VulnerabilityAffectedPackageFact("affected-1", "CVE-2026-0030", testutil.PackageID, "npm", "example", "1.2.3", "1.3.0"),
			suppressionFactEnvelope(
				"suppression-expired",
				chain.VulnerabilitySuppressionSourcePolicy,
				chain.VulnerabilitySuppressionJustificationIgnored,
				"eshu:policy/operator@example.com",
				"2026-04-01T00:00:00Z",
				"2026-05-14T00:00:00Z",
				map[string]any{
					"cve_id":        "CVE-2026-0030",
					"package_id":    testutil.PackageID,
					"repository_id": testutil.RepositoryID,
				},
			),
		},
		active: []facts.Envelope{
			testutil.PackageConsumptionFactWithRange("consume-1", testutil.PackageID, testutil.RepositoryID, "1.2.3"),
		},
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
		FactLoader:         loader,
		Writer:             writer,
		Now:                func() time.Time { return time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC) },
	}

	if _, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-expired",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	}); err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	finding := writer.write.Findings[0]
	if finding.Suppression.State != SupplyChainSuppressionStateExpired {
		t.Fatalf("Suppression.State = %q, want %q", finding.Suppression.State, SupplyChainSuppressionStateExpired)
	}
	if finding.Suppression.ExpiresAt.IsZero() {
		t.Fatalf("Suppression.ExpiresAt = zero, want expiration preserved")
	}
}

func TestSupplyChainImpactHandlerFailsOpenWhenSuppressionCandidatesAreTruncated(t *testing.T) {
	t.Parallel()

	loader := &stubSupplyChainImpactFactLoader{
		scopeFacts: []facts.Envelope{
			testutil.VulnerabilityCVEFact("cve-1", "CVE-2026-0042", 8.4),
			testutil.VulnerabilityAffectedPackageFact(
				"affected-1",
				"CVE-2026-0042",
				testutil.PackageID,
				"npm",
				"example",
				"1.2.3",
				"1.3.0",
			),
			testutil.PackageConsumptionFactWithRange(
				"consume-1",
				testutil.PackageID,
				testutil.RepositoryID,
				"1.2.3",
			),
		},
		active: []facts.Envelope{
			suppressionFactEnvelope(
				"suppression-older-loaded",
				chain.VulnerabilitySuppressionSourcePolicy,
				chain.VulnerabilitySuppressionJustificationNotAffected,
				"eshu:policy/operator@example.com",
				"2026-05-10T00:00:00Z",
				"",
				map[string]any{
					"cve_id":        "CVE-2026-0042",
					"package_id":    testutil.PackageID,
					"repository_id": testutil.RepositoryID,
				},
			),
		},
		// The active reader retained the older row above but omitted a newer
		// matching assertion after its bounded suppression prefix.
		activeTruncated: true,
	}
	writer := &recordingSupplyChainImpactWriter{}
	handler := SupplyChainImpactHandler{
		FencingTokenIssuer: newTestImpactFencingTokenIssuer(),
		FactLoader:         loader,
		Writer:             writer,
		Now:                func() time.Time { return time.Date(2026, 5, 24, 0, 0, 0, 0, time.UTC) },
	}

	result, err := handler.Handle(context.Background(), reducercontract.Intent{
		IntentID:     "intent-truncated-suppression",
		ScopeID:      "vuln-intel://osv/npm/example",
		GenerationID: "generation-impact",
		SourceSystem: "vulnerability_intelligence",
		Domain:       reducercontract.DomainSupplyChainImpact,
		Cause:        "vulnerability evidence observed",
	})
	if err != nil {
		t.Fatalf("Handle() error = %v, want nil", err)
	}
	if got, want := len(writer.write.Findings), 1; got != want {
		t.Fatalf("len(Findings) = %d, want %d", got, want)
	}
	decision := writer.write.Findings[0].Suppression
	if got, want := decision.State, SupplyChainSuppressionStateActive; got != want {
		t.Fatalf("Suppression.State = %q, want fail-open %q", got, want)
	}
	if decision.SuppressionID != "" {
		t.Fatalf("Suppression.SuppressionID = %q, want empty for incomplete candidate set", decision.SuppressionID)
	}
	// Only the suppression tail was bounded. Suppression is not part of a
	// finding's identity, so the finding set is still the complete function of
	// the evidence: the pass must stay eligible to retract (#7154), while the
	// suppression decision above stays fail-open.
	if writer.write.PartialEvidence {
		t.Fatal("PartialEvidence = true for a suppression-tail truncation; a scope whose suppression tail always exceeds the cap could never retract (#7154)")
	}
	if strings.Contains(result.EvidenceSummary, "active_evidence_truncated=true") {
		t.Fatalf("EvidenceSummary = %q, want no identity-affecting truncation marker for a suppression-only tail", result.EvidenceSummary)
	}
	if !strings.Contains(result.EvidenceSummary, "suppression_evidence_truncated=true") {
		t.Fatalf("EvidenceSummary = %q, want the suppression truncation marker", result.EvidenceSummary)
	}
	if got := result.SubSignals["suppression_evidence_truncated"]; got != 1 {
		t.Fatalf("SubSignals[suppression_evidence_truncated] = %v, want 1", got)
	}
	if got := result.SubSignals["active_evidence_truncated"]; got != 0 {
		t.Fatalf("SubSignals[active_evidence_truncated] = %v, want 0", got)
	}
}

func TestSupplyChainImpactPayloadIncludesSuppressionState(t *testing.T) {
	t.Parallel()

	write := SupplyChainImpactWrite{
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
	}
	finding := SupplyChainImpactFinding{
		CVEID:        "CVE-2026-0001",
		PackageID:    testutil.PackageID,
		RepositoryID: testutil.RepositoryID,
		Suppression: SupplyChainSuppressionDecision{
			State:         SupplyChainSuppressionStateAcceptedRisk,
			SuppressionID: "suppression-accepted",
			Source:        chain.VulnerabilitySuppressionSourcePolicy,
			Justification: chain.VulnerabilitySuppressionJustificationAcceptedRisk,
			Author:        "eshu:policy/operator@example.com",
			AuthoredAt:    time.Date(2026, 5, 10, 0, 0, 0, 0, time.UTC),
			Reason:        "compensating control",
		},
	}
	payload := scwriter.SupplyChainImpactPayload(write, finding)
	if got, want := payload["suppression_state"], string(SupplyChainSuppressionStateAcceptedRisk); got != want {
		t.Fatalf("suppression_state = %#v, want %#v", got, want)
	}
	suppression, ok := payload["suppression"].(map[string]any)
	if !ok {
		t.Fatalf("payload missing suppression block: %#v", payload)
	}
	if got, want := suppression["state"], string(SupplyChainSuppressionStateAcceptedRisk); got != want {
		t.Fatalf("suppression.state = %#v, want %#v", got, want)
	}
	if got, want := suppression["author"], "eshu:policy/operator@example.com"; got != want {
		t.Fatalf("suppression.author = %#v, want %#v", got, want)
	}
}

func suppressionFactEnvelope(
	id string,
	source string,
	justification string,
	author string,
	authoredAt string,
	expiresAt string,
	scope map[string]any,
) facts.Envelope {
	payload := map[string]any{
		"suppression_id": id,
		"source":         source,
		"justification":  justification,
		"author":         author,
		"authored_at":    authoredAt,
		"scope":          scope,
	}
	if expiresAt != "" {
		payload["expires_at"] = expiresAt
	}
	return facts.Envelope{
		FactID:   id,
		FactKind: chain.VulnerabilitySuppressionFactKind,
		Payload:  payload,
	}
}
