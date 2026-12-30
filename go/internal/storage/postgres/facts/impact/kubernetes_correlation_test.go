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
		t.Fatalf("%s class = %v, want ClassGrowth (one key probe, other cells guarded)", info.Kind, info.Class)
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

// TestKubernetesCorrelationAmbiguousDecisionsRideGuard pins the explicit
// candidate_source_digests decision (#13543): ambiguous decisions store
// source_digest="" with candidates in the array, so the source_digest probe
// cannot load them. They load through the foreign-key guard instead, which
// keeps attribution fail-closed in evaluate (ambiguous decisions only ever
// produce missing-evidence reporting, never runtime proof).
func TestKubernetesCorrelationAmbiguousDecisionsRideGuard(t *testing.T) {
	t.Parallel()

	omitted := OmittedKeys(KindKubernetesCorrelation)
	if slices.Contains(omitted, "source_digest") {
		t.Fatalf("source_digest must be served by the key probe, not the guard; omitted = %v", omitted)
	}
	if !slices.Contains(omitted, "candidate_source_digests") {
		t.Fatalf("candidate_source_digests must be a guard cell for %s; omitted = %v", KindKubernetesCorrelation, omitted)
	}
	if !strings.Contains(GuardPredicate(), "WHEN '"+KindKubernetesCorrelation+"'") {
		t.Fatalf("GuardPredicate() has no arm for %s:\n%s", KindKubernetesCorrelation, GuardPredicate())
	}

	var guard Branch
	for _, candidate := range Branches() {
		if candidate.Name == BranchForeignKeyGuard {
			guard = candidate
		}
	}
	// The guard evaluates the candidate array with the jsonb existence
	// operator against the same SubjectDigests list: a row whose candidates
	// name none of the subject digests does not load (negative case), and a
	// row naming one does (ambiguous reporting case).
	if !strings.Contains(guard.SQL, "fact.payload->'candidate_source_digests' ?| ") {
		t.Fatalf("guard SQL does not evaluate candidate_source_digests:\n%s", guard.SQL)
	}
	if !slices.Contains(guard.Kinds, KindKubernetesCorrelation) {
		t.Fatalf("guard kinds missing %q", KindKubernetesCorrelation)
	}
}
