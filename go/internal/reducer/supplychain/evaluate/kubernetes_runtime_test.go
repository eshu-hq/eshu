// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"fmt"
	"slices"
	"testing"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
)

const (
	k8sRuntimeDigest      = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	k8sRuntimeOtherDigest = "sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	k8sRuntimeOCIRepo     = "oci-registry://registry.example/api"
	k8sRuntimeGitRepo     = "repository:r_api"
	k8sRuntimeOtherGit    = "repository:r_other"
	k8sRuntimeJoinDigest  = "digest"
	k8sRuntimeJoinOwned   = "owned_pod_cri_digest"
	k8sRuntimeJoinTag     = "repository_tag"
)

var (
	k8sExact      = string(kubernetescorrelation.KubernetesCorrelationExact)
	k8sDerived    = string(kubernetescorrelation.KubernetesCorrelationDerived)
	k8sAmbiguous  = string(kubernetescorrelation.KubernetesCorrelationAmbiguous)
	k8sStale      = string(kubernetescorrelation.KubernetesCorrelationStale)
	k8sRejected   = string(kubernetescorrelation.KubernetesCorrelationRejected)
	k8sUnresolved = string(kubernetescorrelation.KubernetesCorrelationUnresolved)
)

// k8sRuntimeEnvelope builds one reducer_kubernetes_correlation image decision
// as the writer persists it, with overrides applied on top of an exact
// digest-joined decision.
func k8sRuntimeEnvelope(factID string, overrides map[string]any) facts.Envelope {
	payload := map[string]any{
		"image_ref":     "registry.example/api@" + k8sRuntimeDigest,
		"source_digest": k8sRuntimeDigest,
		"outcome":       k8sExact,
		"join_mode":     k8sRuntimeJoinDigest,
	}
	for key, value := range overrides {
		payload[key] = value
	}
	return facts.Envelope{FactID: factID, FactKind: kubernetescorrelation.KubernetesCorrelationFactKind, Payload: payload}
}

func TestKubernetesRuntimeContextFromEnvelope(t *testing.T) {
	t.Parallel()

	tombstone := k8sRuntimeEnvelope("k8s-1", nil)
	tombstone.IsTombstone = true

	cases := []struct {
		name     string
		envelope facts.Envelope
		wantOK   bool
		want     kubernetesRuntimeContext
	}{
		{
			name:     "exact image decision decodes every field",
			envelope: k8sRuntimeEnvelope("k8s-1", map[string]any{"provenance_only": true}),
			wantOK:   true,
			want: kubernetesRuntimeContext{
				FactID: "k8s-1", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact,
				JoinMode: k8sRuntimeJoinDigest, ProvenanceOnly: true,
			},
		},
		{
			name: "candidate digests alone are enough to speak about a digest",
			envelope: k8sRuntimeEnvelope("k8s-2", map[string]any{
				"source_digest":            "",
				"outcome":                  k8sAmbiguous,
				"candidate_source_digests": []any{k8sRuntimeDigest, k8sRuntimeOtherDigest},
			}),
			wantOK: true,
			want: kubernetesRuntimeContext{
				FactID: "k8s-2", Outcome: k8sAmbiguous, JoinMode: k8sRuntimeJoinDigest,
				CandidateSourceDigests: []string{k8sRuntimeDigest, k8sRuntimeOtherDigest},
			},
		},
		{name: "tombstone is dropped", envelope: tombstone},
		{name: "missing fact id is dropped", envelope: k8sRuntimeEnvelope("", nil)},
		{name: "no image ref is dropped", envelope: k8sRuntimeEnvelope("k8s-3", map[string]any{"image_ref": ""})},
		{
			name:     "identity edge decision is dropped",
			envelope: k8sRuntimeEnvelope("k8s-4", map[string]any{"identity_edge_key": "owner_reference:abc"}),
		},
		{
			name:     "no source or candidate digest is dropped",
			envelope: k8sRuntimeEnvelope("k8s-5", map[string]any{"source_digest": "", "outcome": k8sUnresolved}),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := kubernetesRuntimeContextFromEnvelope(tc.envelope)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v (got %+v)", ok, tc.wantOK, got)
			}
			if got.FactID != tc.want.FactID || got.SourceDigest != tc.want.SourceDigest ||
				got.Outcome != tc.want.Outcome || got.JoinMode != tc.want.JoinMode ||
				got.ProvenanceOnly != tc.want.ProvenanceOnly ||
				!slices.Equal(got.CandidateSourceDigests, tc.want.CandidateSourceDigests) {
				t.Fatalf("context = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestMatchingKubernetesRuntime(t *testing.T) {
	t.Parallel()

	exact := kubernetesRuntimeContext{FactID: "exact", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinDigest}
	owned := kubernetesRuntimeContext{FactID: "owned", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinOwned}
	withOutcome := func(outcome string) kubernetesRuntimeContext {
		return kubernetesRuntimeContext{FactID: outcome, SourceDigest: k8sRuntimeDigest, Outcome: outcome, JoinMode: k8sRuntimeJoinDigest}
	}

	cases := []struct {
		name        string
		digest      string
		contexts    []kubernetesRuntimeContext
		wantMatches []string
		wantMissing []string
	}{
		{name: "exact digest join proves runtime", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{exact}, wantMatches: []string{"exact"}},
		{name: "exact owned pod CRI digest join proves runtime", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{owned}, wantMatches: []string{"owned"}},
		{name: "subject digest is trimmed", digest: "  " + k8sRuntimeDigest + " ", contexts: []kubernetesRuntimeContext{exact}, wantMatches: []string{"exact"}},
		{name: "empty subject digest matches nothing", digest: "  ", contexts: []kubernetesRuntimeContext{exact, withOutcome(k8sStale)}},
		{name: "decision about another digest leaves no trace", digest: k8sRuntimeOtherDigest, contexts: []kubernetesRuntimeContext{exact, withOutcome(k8sStale)}},
		{
			name:   "provenance-only exact is withheld",
			digest: k8sRuntimeDigest,
			contexts: []kubernetesRuntimeContext{{
				FactID: "p", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinDigest, ProvenanceOnly: true,
			}},
			wantMissing: []string{"kubernetes runtime evidence provenance-only"},
		},
		{
			name:   "exact through a tag join is withheld",
			digest: k8sRuntimeDigest,
			contexts: []kubernetesRuntimeContext{{
				FactID: "t", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinTag,
			}},
			wantMissing: []string{"kubernetes runtime evidence unsupported"},
		},
		{
			name:   "exact naming the digest only as a candidate is withheld",
			digest: k8sRuntimeDigest,
			contexts: []kubernetesRuntimeContext{{
				FactID: "c", SourceDigest: k8sRuntimeOtherDigest, CandidateSourceDigests: []string{k8sRuntimeDigest},
				Outcome: k8sExact, JoinMode: k8sRuntimeJoinDigest,
			}},
			wantMissing: []string{"kubernetes runtime evidence unsupported"},
		},
		{name: "derived is withheld", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{withOutcome(k8sDerived)}, wantMissing: []string{"kubernetes runtime evidence derived"}},
		{
			name:   "ambiguous candidate set is withheld",
			digest: k8sRuntimeDigest,
			contexts: []kubernetesRuntimeContext{{
				FactID: "a", CandidateSourceDigests: []string{k8sRuntimeOtherDigest, k8sRuntimeDigest}, Outcome: k8sAmbiguous,
			}},
			wantMissing: []string{"kubernetes runtime evidence ambiguous"},
		},
		{name: "stale is withheld", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{withOutcome(k8sStale)}, wantMissing: []string{"kubernetes runtime evidence stale"}},
		{name: "rejected is withheld", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{withOutcome(k8sRejected)}, wantMissing: []string{"kubernetes runtime evidence rejected"}},
		{name: "unresolved is withheld", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{withOutcome(k8sUnresolved)}, wantMissing: []string{"kubernetes runtime evidence unresolved"}},
		{name: "unknown outcome is withheld", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{withOutcome("surprise")}, wantMissing: []string{"kubernetes runtime evidence unsupported"}},
		{
			name:        "exact wins beside a stale sibling which stays named",
			digest:      k8sRuntimeDigest,
			contexts:    []kubernetesRuntimeContext{withOutcome(k8sStale), exact, withOutcome(k8sStale)},
			wantMatches: []string{"exact"},
			wantMissing: []string{"kubernetes runtime evidence stale"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			matches, missing := matchingKubernetesRuntime(scfinding.SupplyChainImpactFinding{SubjectDigest: tc.digest}, tc.contexts)
			var gotIDs []string
			for _, match := range matches {
				gotIDs = append(gotIDs, match.FactID)
			}
			if !slices.Equal(gotIDs, tc.wantMatches) {
				t.Fatalf("matches = %v, want %v", gotIDs, tc.wantMatches)
			}
			if !slices.Equal(missing, tc.wantMissing) {
				t.Fatalf("missing = %v, want %v", missing, tc.wantMissing)
			}
		})
	}
}

// k8sRuntimeImage builds an image identity the way index_build decodes it.
func k8sRuntimeImage(sourceRepositoryIDs []any, buildProvenanceRepositoryIDs []any) advisory.SupplyChainImageIdentity {
	payload := map[string]any{
		"digest":        k8sRuntimeDigest,
		"repository_id": k8sRuntimeOCIRepo,
	}
	if sourceRepositoryIDs != nil {
		payload["source_repository_ids"] = sourceRepositoryIDs
	}
	if buildProvenanceRepositoryIDs != nil {
		payload["build_provenance_repository_ids"] = buildProvenanceRepositoryIDs
	}
	return advisory.SupplyChainImageIdentityFromEnvelope(facts.Envelope{FactID: "image-1", Payload: payload})
}

func TestApplyKubernetesRuntimeProof(t *testing.T) {
	t.Parallel()

	exact := kubernetesRuntimeContext{FactID: "k8s-exact", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinDigest}
	stale := kubernetesRuntimeContext{FactID: "k8s-stale", SourceDigest: k8sRuntimeDigest, Outcome: k8sStale, JoinMode: k8sRuntimeJoinDigest}
	unresolvedRepo := "kubernetes runtime image source repository unresolved"
	singleGit := map[string]advisory.SupplyChainImageIdentity{k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeGitRepo}, nil)}

	cases := []struct {
		name         string
		repositoryID string
		contexts     []kubernetesRuntimeContext
		images       map[string]advisory.SupplyChainImageIdentity
		wantProven   bool
		wantJoin     string
		wantMissing  []string
		wantEvidence []string
	}{
		{
			name: "no proof joins through the finding's own repository", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{stale}, images: singleGit, wantJoin: k8sRuntimeOCIRepo,
			wantMissing: []string{"kubernetes runtime evidence stale"},
		},
		{
			name: "git repository id is kept as the join", repositoryID: k8sRuntimeGitRepo,
			contexts: []kubernetesRuntimeContext{exact}, wantProven: true, wantJoin: k8sRuntimeGitRepo,
			images:       map[string]advisory.SupplyChainImageIdentity{k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeOtherGit}, nil)},
			wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "OCI repository joins through the single git source", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{exact, stale}, images: singleGit, wantProven: true, wantJoin: k8sRuntimeGitRepo,
			wantMissing:  []string{"kubernetes runtime evidence stale"},
			wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "empty repository joins through the single git source", repositoryID: "",
			contexts: []kubernetesRuntimeContext{exact}, images: singleGit, wantProven: true, wantJoin: k8sRuntimeGitRepo,
			wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "build provenance outranks a broader two-repository source set", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{exact}, wantProven: true, wantJoin: k8sRuntimeGitRepo,
			images: map[string]advisory.SupplyChainImageIdentity{
				k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeGitRepo, k8sRuntimeOtherGit}, []any{k8sRuntimeGitRepo}),
			},
			wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "two source repositories guess nothing", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{exact}, wantProven: true, wantJoin: k8sRuntimeOCIRepo,
			images: map[string]advisory.SupplyChainImageIdentity{
				k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeGitRepo, k8sRuntimeOtherGit}, nil),
			},
			wantMissing: []string{unresolvedRepo}, wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "zero source repositories guess nothing", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{exact}, wantProven: true, wantJoin: k8sRuntimeOCIRepo,
			images:      map[string]advisory.SupplyChainImageIdentity{k8sRuntimeDigest: k8sRuntimeImage(nil, nil)},
			wantMissing: []string{unresolvedRepo}, wantEvidence: []string{"k8s-exact"},
		},
		{
			name: "missing image identity guesses nothing", repositoryID: k8sRuntimeOCIRepo,
			contexts: []kubernetesRuntimeContext{exact}, wantProven: true, wantJoin: k8sRuntimeOCIRepo,
			wantMissing: []string{unresolvedRepo}, wantEvidence: []string{"k8s-exact"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			finding := scfinding.SupplyChainImpactFinding{SubjectDigest: k8sRuntimeDigest, RepositoryID: tc.repositoryID}
			index := SupplyChainImpactIndex{Images: tc.images, kubernetesRuntime: tc.contexts}
			proven, join, missing := applyKubernetesRuntimeProof(&finding, index)
			if proven != tc.wantProven || join != tc.wantJoin {
				t.Fatalf("proven, join = %v, %q; want %v, %q", proven, join, tc.wantProven, tc.wantJoin)
			}
			if !slices.Equal(missing, tc.wantMissing) {
				t.Fatalf("missing = %v, want %v", missing, tc.wantMissing)
			}
			if !slices.Equal(finding.EvidenceFactIDs, tc.wantEvidence) {
				t.Fatalf("EvidenceFactIDs = %v, want %v", finding.EvidenceFactIDs, tc.wantEvidence)
			}
			if finding.RepositoryID != tc.repositoryID {
				t.Fatalf("RepositoryID rewritten to %q, want %q", finding.RepositoryID, tc.repositoryID)
			}
			hasHop := slices.Contains(finding.EvidencePath, kubernetescorrelation.KubernetesCorrelationFactKind)
			if hasHop != tc.wantProven {
				t.Fatalf("EvidencePath = %v, want kubernetes correlation hop = %v", finding.EvidencePath, tc.wantProven)
			}
		})
	}
}

func TestApplySupplyChainRuntimeContextKubernetesReachability(t *testing.T) {
	t.Parallel()

	exact := kubernetesRuntimeContext{FactID: "k8s-exact", SourceDigest: k8sRuntimeDigest, Outcome: k8sExact, JoinMode: k8sRuntimeJoinDigest}
	derived := kubernetesRuntimeContext{FactID: "k8s-derived", SourceDigest: k8sRuntimeDigest, Outcome: k8sDerived, JoinMode: k8sRuntimeJoinTag}
	images := map[string]advisory.SupplyChainImageIdentity{k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeGitRepo}, nil)}
	workloads := []supplychainmodel.WorkloadContext{{FactID: "workload-1", RepositoryID: k8sRuntimeGitRepo, WorkloadID: "workload:api"}}

	cases := []struct {
		name          string
		digest        string
		reachability  string
		contexts      []kubernetesRuntimeContext
		wantReach     string
		wantWorkloads []string
	}{
		{
			name: "exact proof promotes to deployed_image and joins workloads", digest: k8sRuntimeDigest,
			contexts: []kubernetesRuntimeContext{exact}, wantReach: "deployed_image", wantWorkloads: []string{"workload:api"},
		},
		{
			name: "known_fixed is never downgraded", digest: k8sRuntimeDigest, reachability: "known_fixed",
			contexts: []kubernetesRuntimeContext{exact}, wantReach: "known_fixed", wantWorkloads: []string{"workload:api"},
		},
		{name: "derived decision promotes nothing", digest: k8sRuntimeDigest, contexts: []kubernetesRuntimeContext{derived}},
		{name: "no Kubernetes evidence promotes nothing", digest: k8sRuntimeDigest},
		{name: "finding without a digest promotes nothing", contexts: []kubernetesRuntimeContext{exact}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			finding := scfinding.SupplyChainImpactFinding{
				SubjectDigest: tc.digest, RepositoryID: k8sRuntimeOCIRepo, RuntimeReachability: tc.reachability,
			}
			index := SupplyChainImpactIndex{Images: images, kubernetesRuntime: tc.contexts, workloads: workloads}
			applySupplyChainRuntimeContext(&finding, index)
			if finding.RuntimeReachability != tc.wantReach {
				t.Fatalf("RuntimeReachability = %q, want %q", finding.RuntimeReachability, tc.wantReach)
			}
			if !slices.Equal(finding.WorkloadIDs, tc.wantWorkloads) {
				t.Fatalf("WorkloadIDs = %v, want %v", finding.WorkloadIDs, tc.wantWorkloads)
			}
			if finding.RepositoryID != k8sRuntimeOCIRepo {
				t.Fatalf("RepositoryID rewritten to %q, want the OCI identity id", finding.RepositoryID)
			}
		})
	}
}

func BenchmarkApplySupplyChainRuntimeContext_KubernetesRuntime(b *testing.B) {
	images := map[string]advisory.SupplyChainImageIdentity{
		k8sRuntimeDigest: k8sRuntimeImage([]any{k8sRuntimeGitRepo}, nil),
	}
	workloads := []supplychainmodel.WorkloadContext{
		{FactID: "workload-1", RepositoryID: k8sRuntimeGitRepo, WorkloadID: "workload:api"},
	}
	for _, decisions := range []int{0, 250} {
		contexts := make([]kubernetesRuntimeContext, 0, decisions)
		for i := range decisions {
			digest := fmt.Sprintf("sha256:%064x", i+1)
			if i == decisions-1 {
				digest = k8sRuntimeDigest
			}
			contexts = append(contexts, kubernetesRuntimeContext{
				FactID:       fmt.Sprintf("k8s-%d", i),
				SourceDigest: digest,
				Outcome:      string(kubernetescorrelation.KubernetesCorrelationExact),
				JoinMode:     k8sRuntimeJoinDigest,
			})
		}
		index := SupplyChainImpactIndex{
			Images:            images,
			kubernetesRuntime: contexts,
			workloads:         workloads,
		}
		b.Run(fmt.Sprintf("decisions=%d", decisions), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				finding := scfinding.SupplyChainImpactFinding{
					SubjectDigest: k8sRuntimeDigest,
					RepositoryID:  k8sRuntimeOCIRepo,
				}
				applySupplyChainRuntimeContext(&finding, index)
			}
		})
	}
}
