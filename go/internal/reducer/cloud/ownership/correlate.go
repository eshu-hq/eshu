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
// guards, and negative guards.
func Correlate(
	targets []TargetResource,
	workflowRecords []pgownership.WorkflowImageRecord,
	evidence GraphEvidenceSnapshot,
) []Decision {
	workflowByECRKey := indexWorkflowByPrivateECRKey(workflowRecords)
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
		if parsed.IsBareLibrary || !parsed.IsPrivateECR || IsThirdPartyHost(parsed.RegistryHost) {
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
	tier1Repos := workflowByECRKey[target.ECRRepoKey]
	tier2Repos := uniqueSortedStrings(evidence.OCIRepoBuiltFrom[target.OCIRepoUID])

	// Cross-tier consistency check on Tiers 1 & 2.
	if len(tier1Repos) > 0 && len(tier2Repos) > 0 {
		if len(tier1Repos) > 1 || len(tier2Repos) > 1 || tier1Repos[0] != tier2Repos[0] {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "cross_tier_conflict",
			}
		}
		return finalizeECRAdmission(target, evidence, Decision{
			Resource:     target,
			Outcome:      OutcomeAdmitted,
			MatchBasis:   MatchBasisWorkflowECRBuildPushTarget,
			MatchKey:     target.ECRRepoKey,
			Confidence:   MatchBasisWorkflowECRBuildPushTarget.Confidence(),
			RepositoryID: tier1Repos[0],
			EvidenceKinds: []string{
				string(MatchBasisOCIRepoExactBuiltFrom),
				string(MatchBasisWorkflowECRBuildPushTarget),
			},
		})
	}

	// Tier 1 alone: workflow_ecr_build_push_target (0.85).
	if len(tier1Repos) > 0 {
		if len(tier1Repos) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier1_multiple_workflow_repos",
			}
		}
		return finalizeECRAdmission(target, evidence, Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    MatchBasisWorkflowECRBuildPushTarget,
			MatchKey:      target.ECRRepoKey,
			Confidence:    MatchBasisWorkflowECRBuildPushTarget.Confidence(),
			RepositoryID:  tier1Repos[0],
			EvidenceKinds: []string{string(MatchBasisWorkflowECRBuildPushTarget)},
		})
	}

	// Tier 2 alone: oci_repo_exact_built_from (0.85).
	if len(tier2Repos) > 0 {
		if len(tier2Repos) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier2_multiple_built_from_repos",
			}
		}
		return finalizeECRAdmission(target, evidence, Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    MatchBasisOCIRepoExactBuiltFrom,
			MatchKey:      target.OCIRepoUID,
			Confidence:    MatchBasisOCIRepoExactBuiltFrom.Confidence(),
			RepositoryID:  tier2Repos[0],
			EvidenceKinds: []string{string(MatchBasisOCIRepoExactBuiltFrom)},
		})
	}

	// Tier 3: iac_resource_declaration_exact (0.75).
	tier3Repos, tier3MatchKey := collectIaCRepos(target, evidence)
	if len(tier3Repos) > 0 {
		if len(tier3Repos) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier3_multiple_iac_repos",
			}
		}
		return finalizeECRAdmission(target, evidence, Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    MatchBasisIaCResourceDeclarationExact,
			MatchKey:      tier3MatchKey,
			Confidence:    MatchBasisIaCResourceDeclarationExact.Confidence(),
			RepositoryID:  tier3Repos[0],
			EvidenceKinds: []string{string(MatchBasisIaCResourceDeclarationExact)},
		})
	}

	// Tier 4: gitops_workload_image_bridge (0.70), fenced by shared GitOps guard.
	tier4Candidates := collectECRGitOpsAndWorkloadRepos(target, evidence)
	if len(tier4Candidates) > 0 {
		nonShared, rejectedShared := filterSharedControlRepos(tier4Candidates, tier1Repos, evidence)
		if len(nonShared) == 0 && rejectedShared > 0 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeRejectedNegative,
				Reason:   string(RejectionReasonSharedGitOpsRepo),
			}
		}
		if len(nonShared) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier4_multiple_gitops_repos",
			}
		}
		if len(nonShared) == 1 {
			return finalizeECRAdmission(target, evidence, Decision{
				Resource:      target,
				Outcome:       OutcomeAdmitted,
				MatchBasis:    MatchBasisGitOpsWorkloadImageBridge,
				MatchKey:      firstNonEmpty(target.ECRRepoKey, target.ARN, target.UID),
				Confidence:    MatchBasisGitOpsWorkloadImageBridge.Confidence(),
				RepositoryID:  nonShared[0],
				EvidenceKinds: []string{string(MatchBasisGitOpsWorkloadImageBridge)},
			})
		}
	}

	return Decision{
		Resource: target,
		Outcome:  OutcomeUnresolved,
		Reason:   "no_evidence",
	}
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

	// Check graph AWS_lambda_function_uses_image -> ContainerImage -> BUILT_FROM links.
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

	// Tier 1: lambda_image_exact_built_from (0.90).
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
	var directWorkflowOwners []string
	if target.ParsedLambdaECR != nil {
		ecrKey := target.ParsedLambdaECR.CanonicalRepoKey()
		ociUID := target.ParsedLambdaECR.OCIRepoUID()
		wfRepos := workflowByECRKey[ecrKey]
		directWorkflowOwners = wfRepos
		ociBuiltFrom := uniqueSortedStrings(evidence.OCIRepoBuiltFrom[ociUID])

		repoID, subKinds, conflict, resolved := resolveECRTiersOneAndTwo(wfRepos, ociBuiltFrom)
		if conflict {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier2_lambda_ecr_owner_ambiguous",
			}
		}
		if resolved {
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

	// Tier 3: iac_resource_declaration_exact (0.75).
	tier3Repos, tier3MatchKey := collectIaCRepos(target, evidence)
	if len(tier3Repos) > 0 {
		if len(tier3Repos) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier3_multiple_iac_repos",
			}
		}
		return Decision{
			Resource:      target,
			Outcome:       OutcomeAdmitted,
			MatchBasis:    MatchBasisIaCResourceDeclarationExact,
			MatchKey:      tier3MatchKey,
			Confidence:    MatchBasisIaCResourceDeclarationExact.Confidence(),
			RepositoryID:  tier3Repos[0],
			EvidenceKinds: []string{string(MatchBasisIaCResourceDeclarationExact)},
		}
	}

	// Tier 4: gitops_workload_image_bridge (0.70) via WorkloadInstance-[:USES]->CloudResource.
	tier4Candidates := uniqueSortedStrings(evidence.WorkloadUsesByResourceUID[target.UID])
	if len(tier4Candidates) > 0 {
		nonShared, rejectedShared := filterSharedControlRepos(tier4Candidates, directWorkflowOwners, evidence)
		if len(nonShared) == 0 && rejectedShared > 0 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeRejectedNegative,
				Reason:   string(RejectionReasonSharedGitOpsRepo),
			}
		}
		if len(nonShared) > 1 {
			return Decision{
				Resource: target,
				Outcome:  OutcomeAmbiguous,
				Reason:   "tier4_multiple_workload_repos",
			}
		}
		if len(nonShared) == 1 {
			return Decision{
				Resource:      target,
				Outcome:       OutcomeAdmitted,
				MatchBasis:    MatchBasisGitOpsWorkloadImageBridge,
				MatchKey:      firstNonEmpty(target.ARN, target.Name, target.UID),
				Confidence:    MatchBasisGitOpsWorkloadImageBridge.Confidence(),
				RepositoryID:  nonShared[0],
				EvidenceKinds: []string{string(MatchBasisGitOpsWorkloadImageBridge)},
			}
		}
	}

	return Decision{
		Resource: target,
		Outcome:  OutcomeUnresolved,
		Reason:   "no_evidence",
	}
}

func resolveECRTiersOneAndTwo(tier1Repos, tier2Repos []string) (repoID string, kinds []string, ambiguous bool, resolved bool) {
	if len(tier1Repos) > 0 && len(tier2Repos) > 0 {
		if len(tier1Repos) > 1 || len(tier2Repos) > 1 || tier1Repos[0] != tier2Repos[0] {
			return "", nil, true, false
		}
		return tier1Repos[0], []string{
			string(MatchBasisOCIRepoExactBuiltFrom),
			string(MatchBasisWorkflowECRBuildPushTarget),
		}, false, true
	}
	if len(tier1Repos) > 0 {
		if len(tier1Repos) > 1 {
			return "", nil, true, false
		}
		return tier1Repos[0], []string{string(MatchBasisWorkflowECRBuildPushTarget)}, false, true
	}
	if len(tier2Repos) > 0 {
		if len(tier2Repos) > 1 {
			return "", nil, true, false
		}
		return tier2Repos[0], []string{string(MatchBasisOCIRepoExactBuiltFrom)}, false, true
	}
	return "", nil, false, false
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
	if target.ARN != "" {
		addDecl(evidence.IaCByMatchName[target.ARN])
	}
	if target.Name != "" {
		addDecl(evidence.IaCByMatchName[target.Name])
	}
	if target.ECRRepoName != "" && target.ECRRepoName != target.Name {
		addDecl(evidence.IaCByMatchName[target.ECRRepoName])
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
	directWorkflowOwners []string,
	evidence GraphEvidenceSnapshot,
) (nonShared []string, rejectedShared int) {
	directSet := make(map[string]struct{}, len(directWorkflowOwners))
	for _, r := range directWorkflowOwners {
		directSet[r] = struct{}{}
	}
	for _, repoID := range candidates {
		if _, ownsDirect := directSet[repoID]; ownsDirect {
			nonShared = append(nonShared, repoID)
			continue
		}
		if profile, ok := evidence.GitOpsRepoProfiles[repoID]; ok && profile.IsSharedControlRepo() {
			rejectedShared++
			continue
		}
		nonShared = append(nonShared, repoID)
	}
	sort.Strings(nonShared)
	return nonShared, rejectedShared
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
