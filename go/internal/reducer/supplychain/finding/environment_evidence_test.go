// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding_test

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/cicdrun"
	scevaluate "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/evaluate"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/findingtest"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/testutil"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/writer"
)

// testImpactOtherDigest and testImpactOtherImageRef are deployment-evidence
// identity values that deliberately do NOT match testImpactSubjectDigest or
// the SBOM-derived ImageRef, so a cicd_run_correlation fact built from them
// can only reach a finding through supplyChainDeploymentMatchesFinding's
// third (repository+environment+operational-anchor) branch, never through the
// digest or image-ref identity branches.

// Test 1: supplyChainDeploymentContextFromEnvelope decodes environment_evidence,
// mapping an absent key to "declared" and preserving the "deploy_event" value
// #5425 publishes. An unrecognized value also maps to "declared": a producer
// disagreement about the vocabulary must never be read as corroboration.
func TestSupplyChainDeploymentContextFromEnvelopeDecodesEnvironmentEvidence(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  any
		want string
	}{
		{name: "absent", raw: nil, want: finding.SupplyChainEnvironmentEvidenceDeclared},
		{name: "deploy_event", raw: "deploy_event", want: finding.SupplyChainEnvironmentEvidenceDeployEvent},
		{name: "declared", raw: "declared", want: finding.SupplyChainEnvironmentEvidenceDeclared},
		{name: "unrecognized", raw: "something_else", want: finding.SupplyChainEnvironmentEvidenceDeclared},
		// Padding is already stripped by payloadcore.PayloadStr before normalize sees it,
		// so this case pins the envelope path end to end rather than
		// normalize's own trim -- that one is pinned directly in
		// TestNormalizeSupplyChainEnvironmentEvidenceTrimsPadding.
		{name: "padded deploy_event", raw: "  deploy_event  ", want: finding.SupplyChainEnvironmentEvidenceDeployEvent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			payload := map[string]any{
				"repository_id": testutil.RepositoryID,
				"environment":   testutil.ImpactEnv,
			}
			if tc.raw != nil {
				payload["environment_evidence"] = tc.raw
			}
			got := finding.SupplyChainDeploymentContextFromEnvelope(facts.Envelope{
				FactID:   "deploy-1",
				FactKind: cicdrun.CICDRunCorrelationFactKind,
				Payload:  payload,
			})
			if got.EnvironmentEvidence != tc.want {
				t.Fatalf("environmentEvidence = %q, want %q", got.EnvironmentEvidence, tc.want)
			}
		})
	}
}

// Test 6: the persisted typed payload carries per-environment evidence state,
// including an absent producer value mapping to "declared" -- exercised
// end-to-end through BuildSupplyChainImpactFindings and
// supplyChainImpactTypedPayload rather than by constructing the map by hand,
// so the test proves the whole decode -> record -> persist path, not just one
// link.
func TestSupplyChainImpactTypedPayloadPersistsEnvironmentEvidence(t *testing.T) {
	t.Parallel()

	deployment := testutil.CICDRunCorrelationImpactFact(
		"deploy-1",
		testutil.ImpactSubjectDigest,
		"registry.example/api@"+testutil.ImpactSubjectDigest,
		testutil.RepositoryID,
		testutil.ImpactEnv,
		string(cicdrun.CICDRunCorrelationExact),
	)
	findings := scevaluate.BuildSupplyChainImpactFindings(testutil.Branch3TestFindingFacts("CVE-2026-5430", deployment))
	got := findingtest.SupplyChainImpactFindingsByCVE(findings)["CVE-2026-5430"]

	payload := writer.SupplyChainImpactTypedPayload(writer.SupplyChainImpactWrite{
		ScopeID:      "scope-1",
		GenerationID: "generation-1",
	}, got)
	if payload.EnvironmentEvidence == nil {
		t.Fatal("EnvironmentEvidence = nil, want the recorded evidence map")
	}
	if got, want := payload.EnvironmentEvidence[testutil.ImpactEnv], finding.SupplyChainEnvironmentEvidenceDeclared; got != want {
		t.Fatalf("payload.EnvironmentEvidence[%q] = %q, want %q for a deployment fact predating #5425", testutil.ImpactEnv, got, want)
	}
}

// Test 7: recordSupplyChainEnvironmentEvidence never downgrades deploy_event
// back to declared for the same environment, regardless of which evidence
// state arrives first.
func TestRecordSupplyChainEnvironmentEvidenceDeployEventWinsOverDeclared(t *testing.T) {
	t.Parallel()

	t.Run("deploy_event_then_declared", func(t *testing.T) {
		t.Parallel()
		state := finding.RecordSupplyChainEnvironmentEvidence(nil, testutil.ImpactEnv, finding.SupplyChainEnvironmentEvidenceDeployEvent)
		state = finding.RecordSupplyChainEnvironmentEvidence(state, testutil.ImpactEnv, finding.SupplyChainEnvironmentEvidenceDeclared)
		if got, want := state[testutil.ImpactEnv], finding.SupplyChainEnvironmentEvidenceDeployEvent; got != want {
			t.Fatalf("state[%q] = %q, want %q (deploy_event must not be downgraded)", testutil.ImpactEnv, got, want)
		}
	})

	t.Run("declared_then_deploy_event", func(t *testing.T) {
		t.Parallel()
		state := finding.RecordSupplyChainEnvironmentEvidence(nil, testutil.ImpactEnv, finding.SupplyChainEnvironmentEvidenceDeclared)
		state = finding.RecordSupplyChainEnvironmentEvidence(state, testutil.ImpactEnv, finding.SupplyChainEnvironmentEvidenceDeployEvent)
		if got, want := state[testutil.ImpactEnv], finding.SupplyChainEnvironmentEvidenceDeployEvent; got != want {
			t.Fatalf("state[%q] = %q, want %q (deploy_event must win on arrival)", testutil.ImpactEnv, got, want)
		}
	})
}

// Test 7b: a blank or whitespace-only environment records nothing.
//
// Reachable in production: a run correlation carries Environment == "" when it
// has no environment evidence, and the digest and image-ref match branches
// impose no environment condition -- so an environment-less correlation reaches
// the recorder. Without the skip the map gains a "" key, while
// payloadcore.UniqueSortedStrings drops blanks from Environments, leaving the two
// structures disagreeing about their own keys.
func TestRecordSupplyChainEnvironmentEvidenceSkipsBlankEnvironment(t *testing.T) {
	t.Parallel()

	for _, environment := range []string{"", "   ", "\t"} {
		state := finding.RecordSupplyChainEnvironmentEvidence(
			nil, environment, finding.SupplyChainEnvironmentEvidenceDeployEvent,
		)
		if len(state) != 0 {
			t.Fatalf("recordSupplyChainEnvironmentEvidence(%q) = %#v, want no entry recorded", environment, state)
		}
	}

	existing := map[string]string{testutil.ImpactEnv: finding.SupplyChainEnvironmentEvidenceDeclared}
	if got := finding.RecordSupplyChainEnvironmentEvidence(existing, " ", finding.SupplyChainEnvironmentEvidenceDeployEvent); len(got) != 1 {
		t.Fatalf("recordSupplyChainEnvironmentEvidence(blank) = %#v, want the existing state untouched", got)
	}
}

// normalize does its own trimming even though payloadcore.PayloadStr already trims on the
// only production path that reaches it. Called directly, because going through
// the envelope cannot distinguish a trimming normalize from a non-trimming one:
// the value arrives pre-trimmed either way.
func TestNormalizeSupplyChainEnvironmentEvidenceTrimsPadding(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"  deploy_event", "deploy_event  ", "\tdeploy_event\n"} {
		if got := finding.NormalizeSupplyChainEnvironmentEvidence(raw); got != finding.SupplyChainEnvironmentEvidenceDeployEvent {
			t.Fatalf("normalizeSupplyChainEnvironmentEvidence(%q) = %q, want %q", raw, got, finding.SupplyChainEnvironmentEvidenceDeployEvent)
		}
	}
	if got := finding.NormalizeSupplyChainEnvironmentEvidence("  deploy event  "); got != finding.SupplyChainEnvironmentEvidenceDeclared {
		t.Fatalf("normalizeSupplyChainEnvironmentEvidence(near-miss) = %q, want %q", got, finding.SupplyChainEnvironmentEvidenceDeclared)
	}
}
