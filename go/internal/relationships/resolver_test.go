// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"fmt"
	"math"
	"reflect"
	"testing"
)

func TestDedupeEvidenceFactsEmpty(t *testing.T) {
	t.Parallel()

	result := DedupeEvidenceFacts(nil)
	if result != nil {
		t.Errorf("got %v, want nil", result)
	}
}

func TestDedupeEvidenceFactsRemovesDuplicates(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-app",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at the target",
		},
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-app",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo points at the target",
		},
		{
			EvidenceKind:     EvidenceKindHelmChart,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-app",
			Confidence:       0.90,
			Rationale:        "Helm chart references target",
		},
	}

	result := DedupeEvidenceFacts(facts)
	if len(result) != 2 {
		t.Fatalf("len = %d, want 2", len(result))
	}
	if result[0].EvidenceKind != EvidenceKindTerraformAppRepo {
		t.Errorf("first = %q", result[0].EvidenceKind)
	}
	if result[1].EvidenceKind != EvidenceKindHelmChart {
		t.Errorf("second = %q", result[1].EvidenceKind)
	}
}

func TestResolveInferredOnly(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-payments",
			Confidence:       0.99,
			Rationale:        "Terraform app_repo",
		},
		{
			EvidenceKind:     EvidenceKindTerraformAppName,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-payments",
			Confidence:       0.94,
			Rationale:        "Terraform app_name",
		},
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(candidates))
	}
	if candidates[0].EvidenceCount != 2 {
		t.Errorf("evidence_count = %d, want 2", candidates[0].EvidenceCount)
	}
	if candidates[0].Confidence <= 0.99 || candidates[0].Confidence >= 1.0 {
		t.Errorf("confidence = %f, want corroboration uplift above 0.99 and below 1.0", candidates[0].Confidence)
	}

	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1", len(resolved))
	}
	if resolved[0].ResolutionSource != ResolutionSourceInferred {
		t.Errorf("resolution_source = %q", resolved[0].ResolutionSource)
	}
	if resolved[0].Confidence != candidates[0].Confidence {
		t.Errorf("confidence = %f, want candidate confidence %f", resolved[0].Confidence, candidates[0].Confidence)
	}
}

func TestResolveBelowThresholdFiltered(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformConfigPath,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			Confidence:       0.50,
			Rationale:        "Low confidence match",
		},
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(candidates))
	}
	if len(resolved) != 0 {
		t.Fatalf("resolved = %d, want 0 (below threshold)", len(resolved))
	}
}

func TestResolveWithRejection(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-app",
			Confidence:       0.99,
			Rationale:        "strong match",
		},
	}
	assertions := []Assertion{
		{
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-app",
			RelationshipType: RelProvisionsDependencyFor,
			Decision:         "reject",
			Reason:           "false positive",
			Actor:            "admin",
		},
	}

	_, resolved := Resolve(facts, assertions, DefaultConfidenceThreshold)

	if len(resolved) != 0 {
		t.Fatalf("resolved = %d, want 0 (rejected)", len(resolved))
	}
}

func TestResolveWithExplicitAssertion(t *testing.T) {
	t.Parallel()

	assertions := []Assertion{
		{
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-api",
			RelationshipType: RelDeploysFrom,
			Decision:         "assert",
			Reason:           "known deployment link",
			Actor:            "platform-team",
		},
	}

	_, resolved := Resolve(nil, assertions, DefaultConfidenceThreshold)

	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1", len(resolved))
	}
	if resolved[0].ResolutionSource != ResolutionSourceAssertion {
		t.Errorf("resolution_source = %q", resolved[0].ResolutionSource)
	}
	if resolved[0].Confidence != 1.0 {
		t.Errorf("confidence = %f, want 1.0", resolved[0].Confidence)
	}
	if resolved[0].Rationale != "known deployment link" {
		t.Errorf("rationale = %q", resolved[0].Rationale)
	}
}

func TestResolveAssertionOverridesInferred(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindHelmChart,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-api",
			Confidence:       0.90,
			Rationale:        "Helm chart match",
		},
	}
	assertions := []Assertion{
		{
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-api",
			RelationshipType: RelDeploysFrom,
			Decision:         "assert",
			Reason:           "confirmed by team",
			Actor:            "ops-team",
		},
	}

	_, resolved := Resolve(facts, assertions, DefaultConfidenceThreshold)

	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1", len(resolved))
	}
	if resolved[0].Confidence != 1.0 {
		t.Errorf("confidence = %f, want 1.0 (assertion override)", resolved[0].Confidence)
	}
	if resolved[0].ResolutionSource != ResolutionSourceAssertion {
		t.Errorf("resolution_source = %q", resolved[0].ResolutionSource)
	}
	if resolved[0].Rationale != "confirmed by team" {
		t.Errorf("rationale = %q", resolved[0].Rationale)
	}
}

func TestResolveSkipsEmptyIdentities(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "",
			TargetRepoID:     "repo-app",
			Confidence:       0.99,
			Rationale:        "missing source",
		},
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	if len(candidates) != 0 {
		t.Errorf("candidates = %d, want 0 (empty source)", len(candidates))
	}
	if len(resolved) != 0 {
		t.Errorf("resolved = %d, want 0", len(resolved))
	}
}

func TestResolveMultipleGroups(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformAppRepo,
			RelationshipType: RelProvisionsDependencyFor,
			SourceRepoID:     "repo-infra",
			TargetRepoID:     "repo-api",
			Confidence:       0.99,
			Rationale:        "match 1",
		},
		{
			EvidenceKind:     EvidenceKindHelmChart,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-api",
			Confidence:       0.90,
			Rationale:        "match 2",
		},
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	if len(candidates) != 2 {
		t.Fatalf("candidates = %d, want 2", len(candidates))
	}
	if len(resolved) != 2 {
		t.Fatalf("resolved = %d, want 2", len(resolved))
	}
}

func TestResolveEntityIDTakesPrecedence(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindArgoCDAppSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-gitops",
			TargetRepoID:     "repo-app",
			SourceEntityID:   "platform:gitops:cluster",
			TargetEntityID:   "workload:app:prod",
			Confidence:       0.95,
			Rationale:        "ArgoCD Application source",
		},
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	if len(candidates) != 1 {
		t.Fatalf("candidates = %d, want 1", len(candidates))
	}
	if candidates[0].SourceEntityID != "platform:gitops:cluster" {
		t.Errorf("SourceEntityID = %q", candidates[0].SourceEntityID)
	}
	if candidates[0].TargetEntityID != "workload:app:prod" {
		t.Errorf("TargetEntityID = %q", candidates[0].TargetEntityID)
	}
	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1", len(resolved))
	}
}

// TestAggregateCandidateSourceRevisionHighestConfidenceWins proves the
// #5441 P0-follow-up winner rule: when two evidence facts in one candidate
// disagree on a value, the highest-confidence fact wins, not map order
// (which is randomized per process and would make the result
// nondeterministic).
func TestAggregateCandidateSourceRevisionHighestConfidenceWins(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindArgoCDAppSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-service",
			Confidence:       0.80,
			Rationale:        "lower-confidence fact",
			Details:          map[string]any{"source_revision": "stale-branch"},
		},
		{
			EvidenceKind:     EvidenceKindArgoCDAppSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-service",
			Confidence:       0.95,
			Rationale:        "higher-confidence fact",
			Details:          map[string]any{"source_revision": "main"},
		},
	}

	_, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)
	if got, want := len(resolved), 1; got != want {
		t.Fatalf("len(resolved) = %d, want %d", got, want)
	}
	if got, want := resolved[0].SourceRevision, "main"; got != want {
		t.Fatalf("SourceRevision = %q, want %q (the higher-confidence fact's value)", got, want)
	}
}

// TestAggregateCandidateSourceRevisionTiebreakIsContentOrdered proves the
// deterministic tiebreak: when two facts carry equal confidence, the winner
// is decided by the content sort key, not by input order. Input order is wall
// clock (Postgres observed_at), so a first-in-input-order rule makes the
// projected graph differ between runs (#6184). Both input orders must yield
// the same revision.
func TestAggregateCandidateSourceRevisionTiebreakIsContentOrdered(t *testing.T) {
	t.Parallel()

	buildFacts := func(firstRevision, secondRevision string) []EvidenceFact {
		return []EvidenceFact{
			{
				EvidenceKind:     EvidenceKindArgoCDAppSource,
				RelationshipType: RelDeploysFrom,
				SourceRepoID:     "repo-deploy",
				TargetRepoID:     "repo-service",
				Confidence:       0.90,
				Rationale:        "first fact",
				Details:          map[string]any{"source_revision": firstRevision},
			},
			{
				EvidenceKind:     EvidenceKindArgoCDAppSource,
				RelationshipType: RelDeploysFrom,
				SourceRepoID:     "repo-deploy",
				TargetRepoID:     "repo-service",
				Confidence:       0.90,
				Rationale:        "second fact",
				Details:          map[string]any{"source_revision": secondRevision},
			},
		}
	}

	_, resolvedZFirst := Resolve(buildFacts("zzz-later-alphabetically", "aaa-earlier-alphabetically"), nil, DefaultConfidenceThreshold)
	if got, want := len(resolvedZFirst), 1; got != want {
		t.Fatalf("len(resolved) = %d, want %d", got, want)
	}
	if got, want := resolvedZFirst[0].SourceRevision, "aaa-earlier-alphabetically"; got != want {
		t.Fatalf("SourceRevision = %q, want %q (content order, independent of input order)", got, want)
	}

	_, resolvedAFirst := Resolve(buildFacts("aaa-earlier-alphabetically", "zzz-later-alphabetically"), nil, DefaultConfidenceThreshold)
	if got, want := len(resolvedAFirst), 1; got != want {
		t.Fatalf("len(resolved) = %d, want %d", got, want)
	}
	if got, want := resolvedAFirst[0].SourceRevision, "aaa-earlier-alphabetically"; got != want {
		t.Fatalf("SourceRevision = %q, want %q (content order, independent of input order)", got, want)
	}
}

// TestAggregateCandidateFirstPartyRefVersionSkipsFactsWithoutValue proves a
// lower-confidence fact that DOES carry a value still wins over a
// higher-confidence fact that carries none — the winner rule only compares
// facts that have a non-empty value for the field, so a stronger but silent
// fact never blanks out a weaker but informative one.
func TestAggregateCandidateFirstPartyRefVersionSkipsFactsWithoutValue(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindTerraformModuleSource,
			RelationshipType: RelUsesModule,
			SourceRepoID:     "repo-app",
			TargetRepoID:     "repo-module",
			Confidence:       0.99,
			Rationale:        "higher-confidence fact with no pin",
			Details:          map[string]any{"source_ref": "terraform-aws-modules/vpc/aws"},
		},
		{
			EvidenceKind:     EvidenceKindTerraformModuleSource,
			RelationshipType: RelUsesModule,
			SourceRepoID:     "repo-app",
			TargetRepoID:     "repo-module",
			Confidence:       0.80,
			Rationale:        "lower-confidence fact with a pin",
			Details:          map[string]any{"source_ref": "git::https://example.test/org/mod.git?ref=v3.0.0"},
		},
	}

	_, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)
	if got, want := len(resolved), 1; got != want {
		t.Fatalf("len(resolved) = %d, want %d", got, want)
	}
	if got, want := resolved[0].FirstPartyRefVersion, "v3.0.0"; got != want {
		t.Fatalf("FirstPartyRefVersion = %q, want %q (the only fact carrying a pin)", got, want)
	}
}

// TestAggregateCandidateSourceRevisionSettledWinnerSkipsLaterFacts proves the
// #5441 review round 2 P1-2 short-circuit optimization
// (evidenceFieldWinner.settled) does not change correctness: once a fact at
// confidence 1.0 wins a field, a later fact in the same bucket — even one
// that would otherwise win a plain confidence comparison — must not replace
// it, because clampConfidence never lets any value exceed 1.0.
func TestAggregateCandidateSourceRevisionSettledWinnerSkipsLaterFacts(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		{
			EvidenceKind:     EvidenceKindArgoCDAppSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-service",
			Confidence:       1.0,
			Rationale:        "first fact, already at max confidence",
			Details:          map[string]any{"source_revision": "main"},
		},
		{
			EvidenceKind:     EvidenceKindArgoCDAppSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-service",
			Confidence:       1.0,
			Rationale:        "second fact, same confidence, must not overwrite",
			Details:          map[string]any{"source_revision": "should-never-win"},
		},
	}

	_, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)
	if got, want := len(resolved), 1; got != want {
		t.Fatalf("len(resolved) = %d, want %d", got, want)
	}
	if got, want := resolved[0].SourceRevision, "main"; got != want {
		t.Fatalf("SourceRevision = %q, want %q (the first max-confidence fact must still win)", got, want)
	}
}

func TestResolveWeightsCorroboratingEquivalentEvidence(t *testing.T) {
	t.Parallel()

	singleFact := relationshipEvidenceFact("repo-api-single", EvidenceKindHelmChart, 0.70, 0)
	corroboratingFacts := relationshipEvidenceFacts("repo-api-corroborated", 5, 0.70)
	facts := append([]EvidenceFact{singleFact}, corroboratingFacts...)

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	singleCandidate := requireCandidateByTarget(t, candidates, "repo-api-single")
	corroboratedCandidate := requireCandidateByTarget(t, candidates, "repo-api-corroborated")
	if corroboratedCandidate.Confidence <= singleCandidate.Confidence {
		t.Fatalf(
			"corroborated confidence = %.6f, single confidence = %.6f; want corroborated higher",
			corroboratedCandidate.Confidence,
			singleCandidate.Confidence,
		)
	}
	if corroboratedCandidate.Confidence > 1.0 {
		t.Fatalf("corroborated confidence = %.6f, want bounded to 1.0", corroboratedCandidate.Confidence)
	}
	if corroboratedCandidate.EvidenceCount != 5 {
		t.Fatalf("evidence_count = %d, want 5", corroboratedCandidate.EvidenceCount)
	}

	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1 corroborated relationship", len(resolved))
	}
	if resolved[0].TargetEntityID != "repo-api-corroborated" {
		t.Fatalf("resolved target = %q, want repo-api-corroborated", resolved[0].TargetEntityID)
	}
}

func TestResolveKeepsSingleEvidenceConfidence(t *testing.T) {
	t.Parallel()

	facts := []EvidenceFact{
		relationshipEvidenceFact("repo-api", EvidenceKindTerraformAppRepo, 0.99, 0),
	}

	candidates, resolved := Resolve(facts, nil, DefaultConfidenceThreshold)

	candidate := requireCandidateByTarget(t, candidates, "repo-api")
	if candidate.Confidence != 0.99 {
		t.Fatalf("candidate confidence = %.6f, want 0.99", candidate.Confidence)
	}
	if len(resolved) != 1 {
		t.Fatalf("resolved = %d, want 1", len(resolved))
	}
	if resolved[0].Confidence != 0.99 {
		t.Fatalf("resolved confidence = %.6f, want 0.99", resolved[0].Confidence)
	}
}

func TestResolveRejectSuppressesWeightedCandidate(t *testing.T) {
	t.Parallel()

	facts := relationshipEvidenceFacts("repo-api", 5, 0.70)
	assertions := []Assertion{
		{
			SourceRepoID:     "repo-deploy",
			TargetRepoID:     "repo-api",
			RelationshipType: RelDeploysFrom,
			Decision:         "reject",
			Reason:           "known false positive",
			Actor:            "platform-team",
		},
	}

	candidates, resolved := Resolve(facts, assertions, DefaultConfidenceThreshold)

	candidate := requireCandidateByTarget(t, candidates, "repo-api")
	if candidate.Confidence <= DefaultConfidenceThreshold {
		t.Fatalf("candidate confidence = %.6f, want above threshold before rejection", candidate.Confidence)
	}
	if len(resolved) != 0 {
		t.Fatalf("resolved = %d, want 0 after rejection", len(resolved))
	}
}

func TestResolveConfidenceConvergesAcrossEvidenceOrder(t *testing.T) {
	t.Parallel()

	forwardFacts := relationshipEvidenceFacts("repo-api", 5, 0.70)
	reversedFacts := reverseEvidenceFacts(forwardFacts)

	forwardCandidates, forwardResolved := Resolve(forwardFacts, nil, DefaultConfidenceThreshold)
	reversedCandidates, reversedResolved := Resolve(reversedFacts, nil, DefaultConfidenceThreshold)

	forwardCandidate := requireCandidateByTarget(t, forwardCandidates, "repo-api")
	reversedCandidate := requireCandidateByTarget(t, reversedCandidates, "repo-api")
	if math.Abs(forwardCandidate.Confidence-reversedCandidate.Confidence) > 0.000001 {
		t.Fatalf(
			"confidence changed with evidence order: forward %.6f, reversed %.6f",
			forwardCandidate.Confidence,
			reversedCandidate.Confidence,
		)
	}
	if len(forwardResolved) != len(reversedResolved) {
		t.Fatalf("resolved count changed with evidence order: forward %d, reversed %d", len(forwardResolved), len(reversedResolved))
	}
}

func TestResolveDoesNotLiftExactDuplicatesAfterDedupe(t *testing.T) {
	t.Parallel()

	duplicate := relationshipEvidenceFact("repo-api", EvidenceKindHelmChart, 0.70, 0)
	facts := []EvidenceFact{duplicate, duplicate, duplicate, duplicate, duplicate}

	candidates, resolved := Resolve(DedupeEvidenceFacts(facts), nil, DefaultConfidenceThreshold)

	candidate := requireCandidateByTarget(t, candidates, "repo-api")
	if candidate.EvidenceCount != 1 {
		t.Fatalf("evidence_count = %d, want 1 after dedupe", candidate.EvidenceCount)
	}
	if candidate.Confidence != 0.70 {
		t.Fatalf("candidate confidence = %.6f, want 0.70", candidate.Confidence)
	}
	if len(resolved) != 0 {
		t.Fatalf("resolved = %d, want 0 for deduped low-confidence evidence", len(resolved))
	}
}

func relationshipEvidenceFacts(targetRepoID string, count int, confidence float64) []EvidenceFact {
	kinds := []EvidenceKind{
		EvidenceKindHelmChart,
		EvidenceKindArgoCDAppSource,
		EvidenceKindKustomizeImage,
		EvidenceKindGitHubActionsCheckoutRepository,
		EvidenceKindDockerComposeImage,
	}
	facts := make([]EvidenceFact, 0, count)
	for i := range count {
		facts = append(facts, relationshipEvidenceFact(targetRepoID, kinds[i%len(kinds)], confidence, i))
	}
	return facts
}

func relationshipEvidenceFact(targetRepoID string, kind EvidenceKind, confidence float64, ordinal int) EvidenceFact {
	return EvidenceFact{
		EvidenceKind:     kind,
		RelationshipType: RelDeploysFrom,
		SourceRepoID:     "repo-deploy",
		TargetRepoID:     targetRepoID,
		Confidence:       confidence,
		Rationale:        fmt.Sprintf("corroborating deploy signal %d", ordinal),
		Details: map[string]any{
			"path": fmt.Sprintf("deploy/%d.yaml", ordinal),
		},
	}
}

func requireCandidateByTarget(t *testing.T, candidates []Candidate, targetEntityID string) Candidate {
	t.Helper()

	for i := range candidates {
		if candidates[i].TargetEntityID == targetEntityID {
			return candidates[i]
		}
	}
	t.Fatalf("missing candidate with target %q in %#v", targetEntityID, candidates)
	return Candidate{}
}

func reverseEvidenceFacts(facts []EvidenceFact) []EvidenceFact {
	reversed := make([]EvidenceFact, len(facts))
	for i := range facts {
		reversed[len(facts)-1-i] = facts[i]
	}
	return reversed
}

// TestAggregateCandidateEvidencePreviewIsOrderIndependent is a known-failing
// regression test for the cross-run indexing nondeterminism found while proving
// the #4594 disaster-recovery rebuild. It is expected to fail until the ordering
// fix lands; it is committed now so whoever picks that fix up can prove it.
//
// What it pins: indexing the same corpus twice must produce the same graph. It
// does not today. Four runs of the same fixture corpus produced pre-wipe totals
// of 2,506/3,294, 2,504/3,289, 2,505/3,288, and 2,507/3,300 nodes/relationships,
// differing in the EvidenceArtifact, Module, and Environment families.
//
// The mechanism this test isolates: aggregateCandidate keeps the first five
// evidence facts it happens to see as the candidate's evidence_preview. Nothing
// sorts the facts first, so the preview — and therefore the candidate Details
// that flow into the projected graph — depends on the order rows came back from
// Postgres rather than on their content. Feed one candidate more than five facts
// in two different orders and the two runs disagree.
//
// The located fix is to sort a candidate's facts by a content key (confidence
// descending, then evidence kind, path, matched value) before the five-item cap
// in this file, and longer term to make relationship generation identity
// content-addressed. That touches projected graph truth and the golden snapshot,
// so it is deliberately a separate change from #4594.
//
// It runs un-skipped since #6184: aggregateCandidate sorts its facts by a
// content key before accumulating, so forward and reversed inputs must agree.
func TestAggregateCandidateEvidencePreviewIsOrderIndependent(t *testing.T) {
	t.Parallel()

	key := entityTriple{
		SourceEntityID:   "repo:source",
		TargetEntityID:   "repo:target",
		RelationshipType: RelationshipType("DEPENDS_ON"),
	}

	// Seven facts for one candidate, so the five-item preview cap has to choose.
	// Confidences differ so a content-ordered cap has an unambiguous answer.
	facts := []EvidenceFact{
		newOrderProbeFact("TERRAFORM_MODULE_SOURCE", "modules.tf", "a", 0.91),
		newOrderProbeFact("TERRAFORM_GITHUB_REPOSITORY", "main.tf", "b", 0.98),
		newOrderProbeFact("HELM_CHART_DEPENDENCY", "Chart.yaml", "c", 0.72),
		newOrderProbeFact("PACKAGE_MANIFEST", "package.json", "d", 0.65),
		newOrderProbeFact("GITHUB_WORKFLOW_USES", "ci.yml", "e", 0.55),
		newOrderProbeFact("DOCKERFILE_FROM", "Dockerfile", "f", 0.44),
		newOrderProbeFact("SUBMODULE_PIN", ".gitmodules", "g", 0.33),
	}

	shuffled := make([]EvidenceFact, len(facts))
	copy(shuffled, facts)
	// A deterministic reversal, not a random shuffle: a seeded shuffle would make
	// this test's own failure depend on the seed, and reversal is enough to prove
	// the aggregation reads order rather than content.
	for i, j := 0, len(shuffled)-1; i < j; i, j = i+1, j-1 {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	}

	forward := aggregateCandidate(key, facts)
	reversed := aggregateCandidate(key, shuffled)

	if !reflect.DeepEqual(forward.Details["evidence_preview"], reversed.Details["evidence_preview"]) {
		t.Fatalf("evidence_preview depends on input order, so two indexing runs of the same "+
			"facts produce different candidate details and a different graph.\n"+
			"forward:  %v\nreversed: %v",
			forward.Details["evidence_preview"], reversed.Details["evidence_preview"])
	}
	if !reflect.DeepEqual(forward, reversed) {
		t.Fatalf("aggregateCandidate is not a pure function of its fact set:\nforward:  %+v\nreversed: %+v",
			forward, reversed)
	}
}

// TestAggregateCandidateRationaleAndRepoOrderIndependent closes the F1 gap
// from the #6184 review: rationale join order and first-non-empty repo IDs
// are order-sensitive accumulations that live outside Details, so two facts
// identical on every preview-relevant field but differing in rationale or
// repo IDs must still aggregate identically in both input orders.
func TestAggregateCandidateRationaleAndRepoOrderIndependent(t *testing.T) {
	t.Parallel()

	key := entityTriple{
		SourceEntityID:   "repo:source",
		TargetEntityID:   "repo:target",
		RelationshipType: RelationshipType("DEPENDS_ON"),
	}
	twin := func(rationale, srcRepo, tgtRepo string) EvidenceFact {
		return EvidenceFact{
			EvidenceKind:     EvidenceKind("PACKAGE_MANIFEST"),
			RelationshipType: RelationshipType("DEPENDS_ON"),
			SourceRepoID:     srcRepo,
			TargetRepoID:     tgtRepo,
			SourceEntityID:   "repo:source",
			TargetEntityID:   "repo:target",
			Confidence:       0.65,
			Rationale:        rationale,
			Details: map[string]any{
				"path":          "package.json",
				"matched_value": "d",
			},
		}
	}
	forward := []EvidenceFact{
		twin("first rationale", "repo:a", "repo:x"),
		twin("second rationale", "repo:b", "repo:y"),
	}
	reversed := []EvidenceFact{forward[1], forward[0]}

	gotForward := aggregateCandidate(key, forward)
	gotReversed := aggregateCandidate(key, reversed)
	if !reflect.DeepEqual(gotForward, gotReversed) {
		t.Fatalf("aggregateCandidate depends on input order for rationale/repo twins:\nforward:  %+v\nreversed: %+v",
			gotForward, gotReversed)
	}
}

// TestAggregateCandidateNaNConfidenceOrderIndependent closes the P2 review
// from the #6184 review: the raw-confidence tie-break compares unclamped
// values with !=, which is always true for NaN, but NaN > x is always false,
// so a NaN fact short-circuits to arrival order without consulting the
// deeper content keys (Details, rationale, repo IDs). Two facts that differ
// only past the NaN must still aggregate identically in both input orders.
func TestAggregateCandidateNaNConfidenceOrderIndependent(t *testing.T) {
	t.Parallel()

	key := entityTriple{
		SourceEntityID:   "repo:source",
		TargetEntityID:   "repo:target",
		RelationshipType: RelationshipType("DEPENDS_ON"),
	}
	twin := func(confidence float64, rationale, srcRepo string) EvidenceFact {
		return EvidenceFact{
			EvidenceKind:     EvidenceKind("PACKAGE_MANIFEST"),
			RelationshipType: RelationshipType("DEPENDS_ON"),
			SourceRepoID:     srcRepo,
			TargetRepoID:     "repo:target",
			SourceEntityID:   "repo:source",
			TargetEntityID:   "repo:target",
			Confidence:       confidence,
			Rationale:        rationale,
			Details: map[string]any{
				"path":          "package.json",
				"matched_value": "d",
			},
		}
	}
	// NaN clamps to 0, tying with the 0.0 fact on clamped confidence, kind,
	// path, and matched value; rationale and repo differ past the raw
	// tie-break. A NaN/NaN pair exercises the same short-circuit with no
	// magnitude on either side.
	forward := []EvidenceFact{
		twin(math.NaN(), "nan rationale", "repo:nan"),
		twin(0, "zero rationale", "repo:zero"),
		twin(math.NaN(), "second nan rationale", "repo:nan2"),
	}
	reversed := []EvidenceFact{forward[2], forward[1], forward[0]}

	gotForward := aggregateCandidate(key, forward)
	gotReversed := aggregateCandidate(key, reversed)
	// %#v, not reflect.DeepEqual: DeepEqual(NaN, NaN) is always false, so
	// the preview's unclamped NaN confidences would fail a DeepEqual even
	// for identical orderings. %#v prints NaN deterministically, so this
	// still proves the aggregation is a pure function of the fact set.
	if fmt.Sprintf("%#v", gotForward) != fmt.Sprintf("%#v", gotReversed) {
		t.Fatalf("aggregateCandidate depends on input order for NaN-confidence facts:\nforward:  %+v\nreversed: %+v",
			gotForward, gotReversed)
	}
}

// TestAggregateCandidateUsesModulePreviewCoversDistinctSourceRefs is the
// Wave 1A (#13585) `//vpc` regression: a USES_MODULE candidate with >=6
// distinct `//subdir` source_refs to the same module repository must carry
// every distinct source_ref in evidence_preview (bounded at 64), sorted by
// source_ref, regardless of fact arrival order — the old five-row cap dropped
// the 6th+ subdir (`//vpc`, `//guardduty`, ...) so downstream
// resolved_repo_id enrichment never saw it. Other relationship types keep the
// five-row cap.
func TestAggregateCandidateUsesModulePreviewCoversDistinctSourceRefs(t *testing.T) {
	t.Parallel()

	subdirs := []string{"account_config", "backup", "cloudtrail", "config", "detective_standalone", "guardduty", "kms", "vpc"}
	key := entityTriple{
		SourceEntityID:   "repo:consumer",
		TargetEntityID:   "repo:net-modules",
		RelationshipType: RelUsesModule,
	}
	facts := make([]EvidenceFact, 0, len(subdirs)+1)
	for i, sub := range subdirs {
		facts = append(facts, EvidenceFact{
			EvidenceKind:     EvidenceKindTerraformModuleSource,
			RelationshipType: RelUsesModule,
			SourceRepoID:     "repo:consumer",
			TargetRepoID:     "repo:net-modules",
			SourceEntityID:   "repo:consumer",
			TargetEntityID:   "repo:net-modules",
			// Distinct descending confidences so the old cap kept an
			// order-dependent subset that excluded the last subdirs.
			Confidence: 0.98 - float64(i)*0.01,
			Rationale:  "module source",
			Details: map[string]any{
				"path":          "main.tf",
				"matched_value": "git@github.com:acme/net-modules.git//" + sub,
				"source_ref":    "git@github.com:acme/net-modules.git//" + sub + "?ref=v1.0.0",
			},
		})
	}
	// A duplicate source_ref must not displace a distinct one.
	facts = append(facts, EvidenceFact{
		EvidenceKind:     EvidenceKindTerraformModuleSource,
		RelationshipType: RelUsesModule,
		SourceRepoID:     "repo:consumer",
		TargetRepoID:     "repo:net-modules",
		SourceEntityID:   "repo:consumer",
		TargetEntityID:   "repo:net-modules",
		Confidence:       0.99,
		Rationale:        "module source duplicate",
		Details: map[string]any{
			"path":          "other.tf",
			"matched_value": "git@github.com:acme/net-modules.git//account_config",
			"source_ref":    "git@github.com:acme/net-modules.git//account_config?ref=v1.0.0",
		},
	})

	reversed := make([]EvidenceFact, len(facts))
	for i, f := range facts {
		reversed[len(facts)-1-i] = f
	}

	previewRefs := func(c Candidate) []string {
		preview, ok := c.Details["evidence_preview"].([]map[string]any)
		if !ok {
			t.Fatalf("evidence_preview type = %T, want []map[string]any", c.Details["evidence_preview"])
		}
		refs := make([]string, 0, len(preview))
		for _, entry := range preview {
			details, _ := entry["details"].(map[string]any)
			ref, _ := details["source_ref"].(string)
			refs = append(refs, ref)
		}
		return refs
	}

	forward := aggregateCandidate(key, facts)
	backward := aggregateCandidate(key, reversed)
	gotForward, gotBackward := previewRefs(forward), previewRefs(backward)
	if !reflect.DeepEqual(gotForward, gotBackward) {
		t.Fatalf("USES_MODULE preview depends on input order:\nforward:  %v\nreversed: %v", gotForward, gotBackward)
	}
	if len(gotForward) != len(subdirs) {
		t.Fatalf("preview source_refs = %v, want %d distinct refs", gotForward, len(subdirs))
	}
	for i, sub := range subdirs {
		want := "git@github.com:acme/net-modules.git//" + sub + "?ref=v1.0.0"
		if gotForward[i] != want {
			t.Fatalf("preview[%d] = %q, want %q (sorted distinct source_refs, //vpc must be present)", i, gotForward[i], want)
		}
	}

	// Non-USES_MODULE candidates keep the historical five-row cap.
	otherKey := entityTriple{
		SourceEntityID:   "repo:consumer",
		TargetEntityID:   "repo:net-modules",
		RelationshipType: RelDependsOn,
	}
	otherFacts := make([]EvidenceFact, len(facts))
	copy(otherFacts, facts)
	for i := range otherFacts {
		otherFacts[i].RelationshipType = RelDependsOn
	}
	other := aggregateCandidate(otherKey, otherFacts)
	if got := previewRefs(other); len(got) != 5 {
		t.Fatalf("non-USES_MODULE preview len = %d, want 5-row cap preserved", len(got))
	}
}

// TestAggregateCandidateUsesModulePreviewBoundedAt64DistinctSourceRefs pins
// the Wave 1A bound: more than 64 distinct source_refs keep the first 64 in
// source_ref order, deterministically.
func TestAggregateCandidateUsesModulePreviewBoundedAt64DistinctSourceRefs(t *testing.T) {
	t.Parallel()

	key := entityTriple{
		SourceEntityID:   "repo:consumer",
		TargetEntityID:   "repo:net-modules",
		RelationshipType: RelUsesModule,
	}
	facts := make([]EvidenceFact, 0, 70)
	for i := 0; i < 70; i++ {
		ref := fmt.Sprintf("git@github.com:acme/net-modules.git//mod%02d?ref=v1.0.0", i)
		facts = append(facts, EvidenceFact{
			EvidenceKind:     EvidenceKindTerraformModuleSource,
			RelationshipType: RelUsesModule,
			SourceRepoID:     "repo:consumer",
			TargetRepoID:     "repo:net-modules",
			SourceEntityID:   "repo:consumer",
			TargetEntityID:   "repo:net-modules",
			Confidence:       0.98,
			Rationale:        "module source",
			Details: map[string]any{
				"path":          "main.tf",
				"matched_value": ref,
				"source_ref":    ref,
			},
		})
	}
	candidate := aggregateCandidate(key, facts)
	preview, ok := candidate.Details["evidence_preview"].([]map[string]any)
	if !ok {
		t.Fatalf("evidence_preview type = %T", candidate.Details["evidence_preview"])
	}
	if len(preview) != 64 {
		t.Fatalf("preview len = %d, want bounded 64", len(preview))
	}
	lastDetails, _ := preview[63]["details"].(map[string]any)
	if got, want := lastDetails["source_ref"], "git@github.com:acme/net-modules.git//mod63?ref=v1.0.0"; got != want {
		t.Fatalf("preview[63].source_ref = %v, want %q (first 64 in source_ref order)", got, want)
	}
}

// newOrderProbeFact builds one evidence fact for the order-independence probe.
func newOrderProbeFact(kind, path, matched string, confidence float64) EvidenceFact {
	return EvidenceFact{
		EvidenceKind:     EvidenceKind(kind),
		RelationshipType: RelationshipType("DEPENDS_ON"),
		SourceRepoID:     "repo:source",
		TargetRepoID:     "repo:target",
		SourceEntityID:   "repo:source",
		TargetEntityID:   "repo:target",
		Confidence:       confidence,
		Rationale:        kind,
		Details: map[string]any{
			"path":          path,
			"matched_value": matched,
		},
	}
}

// TestAggregateCandidateSortsEvidenceKinds pins the Wave 2 migration of
// aggregateCandidate from the hand-rolled sortedKeys helper to
// slices.Sorted(maps.Keys(...)): the evidence_kinds detail must list the
// distinct evidence kinds in ascending order regardless of fact order.
func TestAggregateCandidateSortsEvidenceKinds(t *testing.T) {
	t.Parallel()

	key := entityTriple{SourceEntityID: "s", TargetEntityID: "t", RelationshipType: "depends_on"}
	facts := []EvidenceFact{
		{EvidenceKind: "zeta", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.5},
		{EvidenceKind: "alpha", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.9},
		{EvidenceKind: "mid", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.1},
		{EvidenceKind: "alpha", RelationshipType: "depends_on", SourceEntityID: "s", TargetEntityID: "t", Confidence: 0.4},
	}

	candidate := aggregateCandidate(key, facts)

	kinds, ok := candidate.Details["evidence_kinds"].([]string)
	if !ok {
		t.Fatalf("evidence_kinds = %#v, want []string", candidate.Details["evidence_kinds"])
	}
	if want := []string{"alpha", "mid", "zeta"}; !reflect.DeepEqual(kinds, want) {
		t.Fatalf("evidence_kinds = %q, want %q", kinds, want)
	}
	if candidate.EvidenceCount != len(facts) {
		t.Fatalf("EvidenceCount = %d, want %d", candidate.EvidenceCount, len(facts))
	}
}
