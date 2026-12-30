// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factimpact

// BranchKubernetesCorrelationSourceDigest names the key probe that loads
// reducer_kubernetes_correlation decisions by their decided source_digest
// (#13543), backed by fact_records_kubernetes_correlation_image_lookup_idx.
const BranchKubernetesCorrelationSourceDigest = "kubernetes_correlation_source_digest"

// BranchKubernetesCorrelationCandidateDigest names the probe that loads
// ambiguous reducer_kubernetes_correlation decisions (#13543). The writer
// stores source_digest="" with the candidate set in
// candidate_source_digests on ambiguous rows, so the probe anchors on the
// leading source_digest column of the same image lookup index and then
// tests the candidate array -- no new index and no guard cell.
const BranchKubernetesCorrelationCandidateDigest = "kubernetes_correlation_candidate_digest"

// kubernetesCorrelationSourceDigestBranch loads exact Kubernetes correlation
// decisions whose decided digest is a subject digest.
func kubernetesCorrelationSourceDigestBranch() Branch {
	return keyProbe(BranchKubernetesCorrelationSourceDigest, IndexKubernetesCorrelationImage, "source_digest", SubjectDigests, KindKubernetesCorrelation)
}

// kubernetesCorrelationCandidateDigestBranch loads ambiguous Kubernetes
// correlation decisions whose candidate set names a subject digest. The
// source_digest=” equality matches the leading index column the writer
// guarantees on ambiguous rows, so the existing image lookup index serves
// the probe without a migration.
func kubernetesCorrelationCandidateDigestBranch() Branch {
	b := newBinder()
	sql := anchored(kindAnchor([]string{KindKubernetesCorrelation},
		"fact.payload->>'source_digest' = ''",
		"fact.payload->'candidate_source_digests' ?| "+b.list(SubjectDigests),
	))
	return Branch{
		Name: BranchKubernetesCorrelationCandidateDigest, Shape: ShapeKeyProbe,
		Kinds: []string{KindKubernetesCorrelation}, ProbeKey: "candidate_source_digests",
		Anchor: IndexKubernetesCorrelationImage, SQL: sql, Params: b.order,
		RunWhen: []Param{SubjectDigests},
	}
}
