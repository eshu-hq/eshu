// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/advisory"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// ociRegistryRepositoryPrefix marks a container_image_identity repository_id
// in the OCI registry namespace. Such an id can never equal a workload,
// service, or deployment-lane repository id (always a git repository id), so
// it cannot anchor a runtime join (see advisory.SupplyChainImageIdentity).
const ociRegistryRepositoryPrefix = "oci-registry://"

// kubernetesRuntimeContext is one reducer_kubernetes_correlation IMAGE
// decision: the kubernetescorrelation classifier's verdict on whether a live
// workload runs a given deployment-source digest.
type kubernetesRuntimeContext struct {
	FactID                 string
	SourceDigest           string
	CandidateSourceDigests []string
	Outcome                string
	JoinMode               string
	ProvenanceOnly         bool
}

// kubernetesRuntimeContextFromEnvelope decodes one Kubernetes correlation
// decision. It keeps only image decisions that name a digest: tombstones,
// workload identity-edge decisions (owner_reference / selector ownership,
// which name no image), and decisions with neither a source digest nor
// candidate digests (unresolved) cannot speak about any finding's digest.
func kubernetesRuntimeContextFromEnvelope(envelope facts.Envelope) (kubernetesRuntimeContext, bool) {
	if envelope.IsTombstone || envelope.FactID == "" {
		return kubernetesRuntimeContext{}, false
	}
	payload := envelope.Payload
	if payloadcore.PayloadStr(payload, "image_ref") == "" || payloadcore.PayloadStr(payload, "identity_edge_key") != "" {
		return kubernetesRuntimeContext{}, false
	}
	runtime := kubernetesRuntimeContext{
		FactID:                 envelope.FactID,
		SourceDigest:           payloadcore.PayloadStr(payload, "source_digest"),
		CandidateSourceDigests: payloadcore.PayloadOrderedStrings(payload, "candidate_source_digests"),
		Outcome:                payloadcore.PayloadStr(payload, "outcome"),
		JoinMode:               payloadcore.PayloadStr(payload, "join_mode"),
		ProvenanceOnly:         scfinding.PayloadBool(payload, "provenance_only"),
	}
	if runtime.SourceDigest == "" && len(runtime.CandidateSourceDigests) == 0 {
		return kubernetesRuntimeContext{}, false
	}
	return runtime, true
}

// matchingKubernetesRuntime returns the decisions that prove the finding's
// SubjectDigest is running, plus a missing-evidence entry for every decision
// about that digest that cannot prove it.
//
// A decision proves runtime only when it is exact, not provenance-only, and
// resolved through a join mode the RUNS_IMAGE edge slice also promotes
// (kubernetescorrelation.IsPromotableImageJoinMode). A tag-derived decision is
// withheld because a tag can move between digests; an ambiguous decision
// (a tag or CRI digest set naming several digests, this one among them) is
// withheld because it does not name one running image; stale, rejected, and
// unresolved decisions are not runtime truth. A decision about another digest
// says nothing about this finding and leaves no trace.
func matchingKubernetesRuntime(
	finding scfinding.SupplyChainImpactFinding,
	contexts []kubernetesRuntimeContext,
) ([]kubernetesRuntimeContext, []string) {
	digest := strings.TrimSpace(finding.SubjectDigest)
	if digest == "" {
		return nil, nil
	}
	var matches []kubernetesRuntimeContext
	var rejected []string
	for _, runtime := range contexts {
		if runtime.SourceDigest != digest && !slices.Contains(runtime.CandidateSourceDigests, digest) {
			continue
		}
		switch runtime.Outcome {
		case string(kubernetescorrelation.KubernetesCorrelationExact):
			switch {
			case runtime.ProvenanceOnly:
				rejected = append(rejected, "kubernetes runtime evidence provenance-only")
			case runtime.SourceDigest != digest || !kubernetescorrelation.IsPromotableImageJoinMode(runtime.JoinMode):
				rejected = append(rejected, "kubernetes runtime evidence unsupported")
			default:
				matches = append(matches, runtime)
			}
		case string(kubernetescorrelation.KubernetesCorrelationDerived):
			rejected = append(rejected, "kubernetes runtime evidence derived")
		case string(kubernetescorrelation.KubernetesCorrelationAmbiguous):
			rejected = append(rejected, "kubernetes runtime evidence ambiguous")
		case string(kubernetescorrelation.KubernetesCorrelationStale):
			rejected = append(rejected, "kubernetes runtime evidence stale")
		case string(kubernetescorrelation.KubernetesCorrelationRejected):
			rejected = append(rejected, "kubernetes runtime evidence rejected")
		case string(kubernetescorrelation.KubernetesCorrelationUnresolved):
			rejected = append(rejected, "kubernetes runtime evidence unresolved")
		default:
			rejected = append(rejected, "kubernetes runtime evidence unsupported")
		}
	}
	return matches, payloadcore.UniqueSortedStrings(rejected)
}

// kubernetesRuntimeJoinRepositoryID picks the git repository a runtime-proven
// finding joins workload, deployment-lane, and service evidence through.
//
// An image-SBOM finding keeps the identity row's OCI registry repository_id as
// its RepositoryID (part of the finding's logical identity, so it is not
// rewritten here). That id joins nothing. Once the digest is proven running,
// the image's single git source repository (build provenance first, see
// advisory.SingleSupplyChainImageSourceRepositoryID) is the repository whose
// workloads and services run it. When the image names zero or several source
// repositories, no repository is guessed: the join keeps RepositoryID and the
// gap is named.
func kubernetesRuntimeJoinRepositoryID(
	finding scfinding.SupplyChainImpactFinding,
	index SupplyChainImpactIndex,
) (string, []string) {
	repositoryID := strings.TrimSpace(finding.RepositoryID)
	if repositoryID != "" && !strings.HasPrefix(repositoryID, ociRegistryRepositoryPrefix) {
		return repositoryID, nil
	}
	if image, ok := index.Images[finding.SubjectDigest]; ok {
		if sourceRepositoryID := advisory.SingleSupplyChainImageSourceRepositoryID(image); sourceRepositoryID != "" {
			return sourceRepositoryID, nil
		}
	}
	return repositoryID, []string{"kubernetes runtime image source repository unresolved"}
}

// applyKubernetesRuntimeProof records the runtime-proving decisions on the
// finding and returns the repository id the rest of the runtime joins use,
// plus any missing evidence. Without proof the join repository is the
// finding's own RepositoryID, so findings with no Kubernetes evidence join
// exactly as before.
func applyKubernetesRuntimeProof(
	finding *scfinding.SupplyChainImpactFinding,
	index SupplyChainImpactIndex,
) (proven bool, joinRepositoryID string, missing []string) {
	matches, missing := matchingKubernetesRuntime(*finding, index.kubernetesRuntime)
	if len(matches) == 0 {
		return false, finding.RepositoryID, missing
	}
	for _, runtime := range matches {
		finding.EvidenceFactIDs = append(finding.EvidenceFactIDs, runtime.FactID)
		finding.EvidencePath = append(finding.EvidencePath, kubernetescorrelation.KubernetesCorrelationFactKind)
	}
	joinRepositoryID, repositoryMissing := kubernetesRuntimeJoinRepositoryID(*finding, index)
	return true, joinRepositoryID, append(missing, repositoryMissing...)
}
