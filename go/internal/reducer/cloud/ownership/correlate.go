// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ownership

import (
	"sort"
	"strings"

	pgownership "github.com/eshu-hq/eshu/go/internal/storage/postgres/cloud/ownership"
)

var allowedWorkflowCommandKinds = map[string]struct{}{
	"docker_build":  {},
	"docker_buildx": {},
	"docker_push":   {},
	"docker_tag":    {},
}

// Correlate evaluates all extracted ECR and Lambda targets deterministically
// against bounded workflow-image evidence and graph evidence, enforcing all
// tier precedence rules, cross-tier consistency checks, ambiguity fail-closed
// guards, truncation fail-closed guards, and negative guards.
func Correlate(
	targets []TargetResource,
	workflowRecords []pgownership.WorkflowImageRecord,
	evidence GraphEvidenceSnapshot,
) []Decision {
	var workflowByECRKey map[string][]string
	if !evidence.Truncated.WorkflowLookup {
		workflowByECRKey = indexWorkflowByPrivateECRKey(workflowRecords)
	}
	decisions := make([]Decision, 0, len(targets))
	for _, target := range targets {
		switch target.ResourceType {
		case ResourceTypeECRRepository:
			decisions = append(decisions, correlateECR(target, workflowByECRKey, evidence))
		case ResourceTypeLambdaFunction:
			decisions = append(decisions, correlateLambda(target, workflowByECRKey, evidence))
		default:
			decisions = append(decisions, Decision{
				Resource: target,
				Outcome:  OutcomeUnresolved,
				Reason:   "unsupported_resource_type",
			})
		}
	}
	return decisions
}

func indexWorkflowByPrivateECRKey(records []pgownership.WorkflowImageRecord) map[string][]string {
	sets := make(map[string]map[string]struct{})
	for _, rec := range records {
		if strings.TrimSpace(rec.EvidenceClass) != "workflow_image_ref" {
			continue
		}
		if _, ok := allowedWorkflowCommandKinds[strings.TrimSpace(rec.CommandKind)]; !ok {
			continue
		}
		repoID := strings.TrimSpace(rec.RepositoryID)
		if repoID == "" {
			continue
		}
		parsed := ParseImageRef(rec.ImageRef)
		// ParseImageRef sets IsPrivateECR only for validated private AWS ECR hosts
		// (<12-digit-account>.dkr.ecr.<region>.amazonaws.com), which strictly excludes
		// bare library refs and third-party registries.
		if !parsed.IsPrivateECR {
			continue
		}
		key := parsed.CanonicalRepoKey()
		if key == "" {
			continue
		}
		if sets[key] == nil {
			sets[key] = make(map[string]struct{})
		}
		sets[key][repoID] = struct{}{}
	}
	out := make(map[string][]string, len(sets))
	for key, repoSet := range sets {
		out[key] = sortedMapKeys(repoSet)
	}
	return out
}

func correlateECR(
	target TargetResource,
	workflowByECRKey map[string][]string,
	evidence GraphEvidenceSnapshot,
) Decision {
	if evidence.Truncated.WorkflowLookup || evidence.Truncated.OCIRepoBuiltFrom {
		return truncatedDecision(target)
	}

	tier1Repos := workflowByECRKey[target.ECRRepoKey]
	tier2Repos := uniqueSortedStrings(evidence.OCIRepoBuiltFrom[target.OCIRepoUID])
	if repoID, kinds, reason, outcome := resolveECRTiersOneAndTwo(tier1Repos, tier2Repos); outcome == OutcomeAmbiguous {
		return Decision{Resource: target, Outcome: OutcomeAmbiguous, Reason: reason}
	} else if outcome == OutcomeAdmitted {
		basis := MatchBasisOCIRepoExactBuiltFrom
		matchKey := target.OCIRepoUID
		if len(tier1Repos) > 0 {
			basis = MatchBasisWorkflowECRBuildPushTarget
			matchKey = target.ECRRepoKey
		}
		return finalizeECRAdmission(target, evidence, Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    basis,
			MatchKey:      matchKey,
			Confidence:    basis.Confidence(),
			RepositoryID:  repoID,
			EvidenceKinds: kinds,
		})
	}

	// Tier 3: iac_resource_declaration_exact (0.75).
	if d, decided := evaluateTier3IaC(target, evidence); decided {
		return finalizeECRIfAdmitted(target, evidence, d)
	}

	// Tier 4: gitops_workload_image_bridge (0.70), fenced by shared GitOps guard.
	if evidence.Truncated.GitOpsECRBridges || evidence.Truncated.WorkloadUses {
		return truncatedDecision(target)
	}
	if d, decided := evaluateTier4Candidates(
		target,
		collectECRGitOpsAndWorkloadRepos(target, evidence),
		evidence,
		"tier4_multiple_gitops_repos",
		firstNonEmpty(target.ECRRepoKey, target.ARN, target.UID),
	); decided {
		return finalizeECRIfAdmitted(target, evidence, d)
	}

	return Decision{
		Resource: target,
		Outcome:  OutcomeUnresolved,
		Reason:   "no_evidence",
	}
}

func finalizeECRIfAdmitted(target TargetResource, evidence GraphEvidenceSnapshot, d Decision) Decision {
	if d.Outcome == OutcomeAdmitted {
		return finalizeECRAdmission(target, evidence, d)
	}
	return d
}

func finalizeECRAdmission(target TargetResource, evidence GraphEvidenceSnapshot, d Decision) Decision {
	if target.OCIRepoUID != "" {
		if _, exists := evidence.ExistingOCIRepoUIDs[target.OCIRepoUID]; exists {
			d.MirrorOCIUID = target.OCIRepoUID
		}
	}
	return d
}

func correlateLambda(
	target TargetResource,
	workflowByECRKey map[string][]string,
	evidence GraphEvidenceSnapshot,
) Decision {
	// Third-party & cross-account image negative guard on fact attributes.
	if target.ImageRejected {
		return Decision{
			Resource: target,
			Outcome:  OutcomeRejectedNegative,
			Reason:   string(RejectionReasonThirdPartyOrCrossAccountImage),
		}
	}

	// Tier 1: lambda_image_exact_built_from (0.90).
	if evidence.Truncated.LambdaBuiltFrom {
		return truncatedDecision(target)
	}
	lambdaLinks := evidence.LambdaBuiltFrom[target.UID]
	tier1RepoSet := make(map[string]struct{}, len(lambdaLinks))
	tier1MatchKey := ""
	for _, link := range lambdaLinks {
		if strings.TrimSpace(link.ImageRepositoryID) != "" {
			if _, allowed := IsAllowedPrivateECRImage(link.ImageRepositoryID, target.AccountID, target.Region); !allowed {
				return Decision{
					Resource: target,
					Outcome:  OutcomeRejectedNegative,
					Reason:   string(RejectionReasonThirdPartyOrCrossAccountImage),
				}
			}
		}
		if repoID := strings.TrimSpace(link.RepositoryID); repoID != "" {
			tier1RepoSet[repoID] = struct{}{}
			candidateKey := firstNonEmpty(link.ImageDigest, link.ImageUID, target.ResolvedImageURI, target.ImageURI, target.UID)
			if tier1MatchKey == "" || candidateKey < tier1MatchKey {
				tier1MatchKey = candidateKey
			}
		}
	}

	tier1Repos := sortedMapKeys(tier1RepoSet)
	if len(tier1Repos) > 0 {
		if len(tier1Repos) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier1_multiple_lambda_built_from_repos",
			}
		}
		return Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    MatchBasisLambdaImageExactBuiltFrom,
			MatchKey:      tier1MatchKey,
			Confidence:    MatchBasisLambdaImageExactBuiltFrom.Confidence(),
			RepositoryID:  tier1Repos[0],
			EvidenceKinds: []string{string(MatchBasisLambdaImageExactBuiltFrom)},
		}
	}

	// Tier 2: lambda_ecr_image_repo_owner (0.80) via private ECR Tiers 1-2.
	if target.ParsedLambdaECR != nil {
		if evidence.Truncated.WorkflowLookup || evidence.Truncated.OCIRepoBuiltFrom {
			return truncatedDecision(target)
		}
		ecrKey := target.ParsedLambdaECR.CanonicalRepoKey()
		ociUID := target.ParsedLambdaECR.OCIRepoUID()
		wfRepos := workflowByECRKey[ecrKey]
		ociBuiltFrom := uniqueSortedStrings(evidence.OCIRepoBuiltFrom[ociUID])

		repoID, subKinds, _, outcome := resolveECRTiersOneAndTwo(wfRepos, ociBuiltFrom)
		if outcome == OutcomeAmbiguous {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier2_lambda_ecr_owner_ambiguous",
			}
		}
		if outcome == OutcomeAdmitted {
			kinds := uniqueSortedStrings(append([]string{string(MatchBasisLambdaECRImageRepoOwner)}, subKinds...))
			return Decision{
				Resource:      target,
				Outcome:       OutcomeAdmitted,
				MatchBasis:    MatchBasisLambdaECRImageRepoOwner,
				MatchKey:      ecrKey,
				Confidence:    MatchBasisLambdaECRImageRepoOwner.Confidence(),
				RepositoryID:  repoID,
				EvidenceKinds: kinds,
			}
		}
	}

	// Tier 2b: workflow_lambda_deploy_target (0.80) via a static
	// `aws lambda update-function-code` deploy target (zip-packaged Lambdas).
	if d, decided := evaluateWorkflowLambdaDeployTarget(target, evidence); decided {
		return d
	}

	// Tier 3: iac_resource_declaration_exact (0.75).
	if d, decided := evaluateTier3IaC(target, evidence); decided {
		return d
	}

	// Tier 4: gitops_workload_image_bridge (0.70) via WorkloadInstance-[:USES]->CloudResource.
	if evidence.Truncated.WorkloadUses {
		return truncatedDecision(target)
	}
	if d, decided := evaluateTier4Candidates(
		target,
		uniqueSortedStrings(evidence.WorkloadUsesByResourceUID[target.UID]),
		evidence,
		"tier4_multiple_workload_repos",
		firstNonEmpty(target.ARN, target.Name, target.UID),
	); decided {
		return d
	}

	return Decision{
		Resource: target,
		Outcome:  OutcomeUnresolved,
		Reason:   "no_evidence",
	}
}

func truncatedDecision(target TargetResource) Decision {
	return Decision{
		Resource: target,
		Outcome:  OutcomeRejectedNegative,
		Reason:   string(RejectionReasonLookupTruncated),
	}
}

func evaluateTier3IaC(target TargetResource, evidence GraphEvidenceSnapshot) (Decision, bool) {
	if evidence.Truncated.IaCStateMatched || evidence.Truncated.IaCByMatchName {
		return truncatedDecision(target), true
	}
	tier3Repos, tier3MatchKey := collectIaCRepos(target, evidence)
	if len(tier3Repos) == 0 {
		return Decision{}, false
	}
	if len(tier3Repos) > 1 {
		return Decision{
			Resource: target,
			Outcome:  OutcomeAmbiguous,
			Reason:   "tier3_multiple_iac_repos",
		}, true
	}
	return Decision{
		Resource:      target,
		Outcome:       OutcomeAdmitted,
		MatchBasis:    MatchBasisIaCResourceDeclarationExact,
		MatchKey:      tier3MatchKey,
		Confidence:    MatchBasisIaCResourceDeclarationExact.Confidence(),
		RepositoryID:  tier3Repos[0],
		EvidenceKinds: []string{string(MatchBasisIaCResourceDeclarationExact)},
	}, true
}

func evaluateTier4Candidates(
	target TargetResource,
	candidates []string,
	evidence GraphEvidenceSnapshot,
	ambiguousReason string,
	matchKey string,
) (Decision, bool) {
	if len(candidates) == 0 {
		return Decision{}, false
	}
	nonShared, rejectedShared, truncatedOrMissing := filterSharedControlRepos(candidates, evidence)
	if truncatedOrMissing > 0 {
		return truncatedDecision(target), true
	}
	if len(nonShared) == 0 && rejectedShared > 0 {
		return Decision{
			Resource: target,
			Outcome:  OutcomeRejectedNegative,
			Reason:   string(RejectionReasonSharedGitOpsRepo),
		}, true
	}
	if len(nonShared) > 1 {
		return Decision{
			Resource: target,
			Outcome:  OutcomeAmbiguous,
			Reason:   ambiguousReason,
		}, true
	}
	return Decision{
		Resource:      target,
		Outcome:       OutcomeAdmitted,
		MatchBasis:    MatchBasisGitOpsWorkloadImageBridge,
		MatchKey:      matchKey,
		Confidence:    MatchBasisGitOpsWorkloadImageBridge.Confidence(),
		RepositoryID:  nonShared[0],
		EvidenceKinds: []string{string(MatchBasisGitOpsWorkloadImageBridge)},
	}, true
}

func resolveECRTiersOneAndTwo(tier1Repos, tier2Repos []string) (repoID string, kinds []string, conflictReason string, outcome OwnershipOutcome) {
	if len(tier1Repos) > 0 && len(tier2Repos) > 0 {
		if len(tier1Repos) > 1 || len(tier2Repos) > 1 || tier1Repos[0] != tier2Repos[0] {
			return "", nil, "cross_tier_conflict", OutcomeAmbiguous
		}
		return tier1Repos[0], []string{
			string(MatchBasisOCIRepoExactBuiltFrom),
			string(MatchBasisWorkflowECRBuildPushTarget),
		}, "", OutcomeAdmitted
	}
	if len(tier1Repos) > 0 {
		if len(tier1Repos) > 1 {
			return "", nil, "tier1_multiple_workflow_repos", OutcomeAmbiguous
		}
		return tier1Repos[0], []string{string(MatchBasisWorkflowECRBuildPushTarget)}, "", OutcomeAdmitted
	}
	if len(tier2Repos) > 0 {
		if len(tier2Repos) > 1 {
			return "", nil, "tier2_multiple_built_from_repos", OutcomeAmbiguous
		}
		return tier2Repos[0], []string{string(MatchBasisOCIRepoExactBuiltFrom)}, "", OutcomeAdmitted
	}
	return "", nil, "", OutcomeUnresolved
}

func collectIaCRepos(target TargetResource, evidence GraphEvidenceSnapshot) ([]string, string) {
	repoSet := make(map[string]struct{})
	matchKey := ""
	addDecl := func(decls []IaCDeclaration) {
		for _, d := range decls {
			repoID := strings.TrimSpace(d.RepositoryID)
			if repoID == "" {
				continue
			}
			repoSet[repoID] = struct{}{}
			candidateKey := firstNonEmpty(d.MatchKey, d.MatchName, target.ARN, target.Name, target.UID)
			if matchKey == "" || candidateKey < matchKey {
				matchKey = candidateKey
			}
		}
	}
	addDecl(evidence.IaCByResourceUID[target.UID])
	if target.Name != "" {
		addDecl(evidence.IaCByMatchName[IaCMatchKey{
			ResourceType: target.ResourceType,
			MatchName:    target.Name,
		}])
	}
	if target.ResourceType == ResourceTypeECRRepository && target.ECRRepoName != "" && target.ECRRepoName != target.Name {
		addDecl(evidence.IaCByMatchName[IaCMatchKey{
			ResourceType: target.ResourceType,
			MatchName:    target.ECRRepoName,
		}])
	}
	return sortedMapKeys(repoSet), matchKey
}

func collectECRGitOpsAndWorkloadRepos(target TargetResource, evidence GraphEvidenceSnapshot) []string {
	repoSet := make(map[string]struct{})
	for _, bridge := range evidence.GitOpsECRBridges[target.OCIRepoUID] {
		if repoID := strings.TrimSpace(bridge.RepositoryID); repoID != "" {
			repoSet[repoID] = struct{}{}
		}
	}
	for _, repoID := range evidence.WorkloadUsesByResourceUID[target.UID] {
		if trimmed := strings.TrimSpace(repoID); trimmed != "" {
			repoSet[trimmed] = struct{}{}
		}
	}
	return sortedMapKeys(repoSet)
}

func filterSharedControlRepos(
	candidates []string,
	evidence GraphEvidenceSnapshot,
) (nonShared []string, rejectedShared int, truncatedOrMissing int) {
	for _, repoID := range candidates {
		profile, ok := evidence.GitOpsRepoProfiles[repoID]
		if !ok || profile.Truncated {
			truncatedOrMissing++
			continue
		}
		if profile.IsSharedControlRepo() {
			rejectedShared++
			continue
		}
		nonShared = append(nonShared, repoID)
	}
	sort.Strings(nonShared)
	return nonShared, rejectedShared, truncatedOrMissing
}

func sortedMapKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
