// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

import (
	"slices"
	"strings"
	"testing"
)

// TestKubernetesCorrelationKindIsScanned pins the #13543 census entry: the
// reducer published exact Kubernetes runtime digest decisions, but the
// production impact loader never scanned the kind, so supply_chain_impact
// could not see them outside unit fixtures.
func TestKubernetesCorrelationKindIsScanned(t *testing.T) {
	t.Parallel()

	var info KindInfo
	found := false
	for _, candidate := range Kinds() {
		if candidate.Kind == KindKubernetesCorrelation {
			info, found = candidate, true
		}
	}
	if !found {
		t.Fatalf("Kinds() does not scan %q", KindKubernetesCorrelation)
	}
	if info.Class != ClassGrowth {
		t.Fatalf("%s class = %v, want ClassGrowth (dedicated key probes, no guard cells)", info.Kind, info.Class)
	}
	if info.Reason == "" {
		t.Fatalf("%s has no census reason", info.Kind)
	}
	if !slices.Contains(KindsInRetiredOrder(), KindKubernetesCorrelation) {
		t.Fatalf("KindsInRetiredOrder() missing %q", KindKubernetesCorrelation)
	}
}

// TestKubernetesCorrelationSourceDigestBranch pins the indexed production
// load path: one key probe over payload source_digest against the existing
// fact_records_kubernetes_correlation_image_lookup_idx, gated on
// SubjectDigests.
func TestKubernetesCorrelationSourceDigestBranch(t *testing.T) {
	t.Parallel()

	var branch Branch
	found := false
	for _, candidate := range Branches() {
		if candidate.Name == BranchKubernetesCorrelationSourceDigest {
			branch, found = candidate, true
		}
	}
	if !found {
		t.Fatalf("Branches() has no %q branch", BranchKubernetesCorrelationSourceDigest)
	}
	if branch.Shape != ShapeKeyProbe || branch.ProbeKey != "source_digest" {
		t.Fatalf("branch shape/probe = %q/%q, want key_probe on source_digest", branch.Shape, branch.ProbeKey)
	}
	if branch.Anchor != IndexKubernetesCorrelationImage {
		t.Fatalf("branch anchor = %q, want %q", branch.Anchor, IndexKubernetesCorrelationImage)
	}
	if !slices.Equal(branch.Kinds, []string{KindKubernetesCorrelation}) {
		t.Fatalf("branch kinds = %v, want only %q", branch.Kinds, KindKubernetesCorrelation)
	}
	if !slices.Equal(branch.RunWhen, []Param{SubjectDigests}) {
		t.Fatalf("branch RunWhen = %v, want [SubjectDigests]", branch.RunWhen)
	}
	for _, want := range []string{
		"fact.payload->>'source_digest' = ANY($1::text[])",
		"fact.domain_family = 'reducer_derived'",
		"fact.fact_kind = 'reducer_kubernetes_correlation'",
		"fact.is_tombstone = FALSE",
	} {
		if !strings.Contains(branch.SQL, want) {
			t.Fatalf("branch SQL missing %q:\n%s", want, branch.SQL)
		}
	}
}

// TestKubernetesCorrelationAmbiguousBranch pins the ambiguous-decision load
// path (#13543): ambiguous decisions store source_digest="" with candidates
// in candidate_source_digests, so a dedicated probe anchored on the leading
// source_digest column of the existing image lookup index loads them --
// never the foreign-key guard, whose baseline leaf indexes carry no arm
// for this kind.
func TestKubernetesCorrelationAmbiguousBranch(t *testing.T) {
	t.Parallel()

	var branch Branch
	found := false
	for _, candidate := range Branches() {
		if candidate.Name == BranchKubernetesCorrelationCandidateDigest {
			branch, found = candidate, true
		}
	}
	if !found {
		t.Fatalf("Branches() has no %q branch", BranchKubernetesCorrelationCandidateDigest)
	}
	if branch.Shape != ShapeKeyProbe || branch.ProbeKey != "candidate_source_digests" {
		t.Fatalf("branch shape/probe = %q/%q, want key_probe on candidate_source_digests", branch.Shape, branch.ProbeKey)
	}
	if branch.Anchor != IndexKubernetesCorrelationImage {
		t.Fatalf("branch anchor = %q, want %q", branch.Anchor, IndexKubernetesCorrelationImage)
	}
	if !slices.Equal(branch.Kinds, []string{KindKubernetesCorrelation}) {
		t.Fatalf("branch kinds = %v, want only %q", branch.Kinds, KindKubernetesCorrelation)
	}
	if !slices.Equal(branch.RunWhen, []Param{SubjectDigests}) {
		t.Fatalf("branch RunWhen = %v, want [SubjectDigests]", branch.RunWhen)
	}
	for _, want := range []string{
		"fact.payload->>'source_digest' = ''",
		"fact.payload->'candidate_source_digests' ?| $1::text[]",
		"fact.domain_family = 'reducer_derived'",
		"fact.fact_kind = 'reducer_kubernetes_correlation'",
		"fact.is_tombstone = FALSE",
	} {
		if !strings.Contains(branch.SQL, want) {
			t.Fatalf("branch SQL missing %q:\n%s", want, branch.SQL)
		}
	}

	// Both identity keys are probe-served, so nothing is omitted to the
	// guard and GuardPredicate stays at its 17 baseline arms.
	if omitted := OmittedKeys(KindKubernetesCorrelation); len(omitted) != 0 {
		t.Fatalf("OmittedKeys(%s) = %v, want none: both arms are probe-served", KindKubernetesCorrelation, omitted)
	}
	if strings.Contains(GuardPredicate(), KindKubernetesCorrelation) {
		t.Fatalf("GuardPredicate() must not mention %s:\n%s", KindKubernetesCorrelation, GuardPredicate())
	}
	var guard Branch
	for _, candidate := range Branches() {
		if candidate.Name == BranchForeignKeyGuard {
			guard = candidate
		}
	}
	if slices.Contains(guard.Kinds, KindKubernetesCorrelation) {
		t.Fatalf("guard kinds must exclude %q", KindKubernetesCorrelation)
	}
	if strings.Contains(guard.SQL, "candidate_source_digests") || strings.Contains(guard.SQL, KindKubernetesCorrelation) {
		t.Fatalf("guard SQL must not reference %s or its candidate arm:\n%s", KindKubernetesCorrelation, guard.SQL)
	}
}
