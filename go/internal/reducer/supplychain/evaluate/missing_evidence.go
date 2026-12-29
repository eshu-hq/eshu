// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evaluate

import (
	"slices"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/facts"
	"github.com/eshu-hq/eshu/go/internal/reducer/kubernetescorrelation"
	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
	scfinding "github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/version"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychainmodel"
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

func applyPackageSupplyChainReachability(
	finding *scfinding.SupplyChainImpactFinding,
	consumption supplychainmodel.PackageConsumption,
	pkgs []supplychainmodel.AffectedPackage,
	index SupplyChainImpactIndex,
) []string {
	missing := applyGoSupplyChainReachability(finding, pkgs, index)
	missing = append(missing, applyJSTSPackageReachability(finding, index)...)
	missing = append(missing, applyPythonSupplyChainReachability(finding, pkgs, index)...)
	missing = append(missing, applyJVMSupplyChainReachability(finding, consumption, index)...)
	return payloadcore.UniqueSortedStrings(missing)
}

func applySupplyChainVersionDecision(
	finding *scfinding.SupplyChainImpactFinding,
	decision version.SupplyChainVersionMatchDecision,
) {
	finding.Status = decision.Status
	finding.Confidence = decision.Confidence
	finding.MatchReason = decision.Reason
	finding.RuntimeReachability = decision.RuntimeReachability
	if finding.RuntimeReachability == "" {
		finding.RuntimeReachability = "unknown"
	}
	finding.CanonicalWrites = 1
	finding.MissingEvidence = combinedMissingImpactEvidence(*finding, decision.MissingEvidence)
}

func supplyChainConsumptionMissingEvidence(consumption supplychainmodel.PackageConsumption) []string {
	if consumption.FactID == "" || !consumption.PartialEvidence {
		return nil
	}
	var missing []string
	if property := strings.TrimSpace(consumption.UnresolvedMSBuildProperty); property != "" {
		missing = append(missing, "msbuild property unresolved: "+property)
	}
	if property := strings.TrimSpace(consumption.AmbiguousMSBuildProperty); property != "" {
		missing = append(missing, "msbuild property ambiguous: "+property)
	}
	return payloadcore.UniqueSortedStrings(missing)
}

func combinedMissingImpactEvidence(finding scfinding.SupplyChainImpactFinding, extra []string) []string {
	missing := scfinding.MissingImpactEvidence(finding)
	missing = append(missing, extra...)
	missing = suppressGenericServiceMissingEvidence(missing)
	return payloadcore.UniqueSortedStrings(missing)
}

func suppressGenericServiceMissingEvidence(missing []string) []string {
	if !hasSpecificServiceCatalogMissingEvidence(missing) {
		return missing
	}
	out := make([]string, 0, len(missing))
	for _, value := range missing {
		switch value {
		case "service evidence missing", "service catalog correlation evidence missing":
			continue
		default:
			out = append(out, value)
		}
	}
	return out
}

func hasSpecificServiceCatalogMissingEvidence(missing []string) bool {
	for _, value := range missing {
		switch value {
		case "service/workload catalog anchor missing",
			"service catalog evidence provenance-only",
			"service catalog evidence stale",
			"service catalog evidence ambiguous",
			"service catalog evidence rejected",
			"service catalog evidence unresolved",
			"service catalog evidence unsupported":
			return true
		}
	}
	return false
}
