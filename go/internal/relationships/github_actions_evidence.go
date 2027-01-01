// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import (
	"strings"

	ghactionsref "github.com/eshu-hq/eshu/go/internal/contract/actions/ref"
)

func reusableWorkflowRepoRef(value string) string {
	return ghactionsref.ReusableWorkflowRepo(value)
}

func githubActionsActionRepoRef(value string) string {
	return ghactionsref.ActionRepo(value)
}

func githubActionsLocalReusableWorkflowPath(value string) string {
	return ghactionsref.LocalReusableWorkflowPath(value)
}

func discoverGitHubActionsEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["github_actions_references"]) {
		refKind := strings.TrimSpace(stringValue(row["ref_kind"]))
		rawRef := strings.TrimSpace(firstNonEmptyString(stringValue(row["raw_ref"]), stringValue(row["name"])))
		switch refKind {
		case "local_reusable_workflow":
			workflowPath := strings.TrimSpace(firstNonEmptyString(stringValue(row["workflow_path"]), rawRef))
			if workflowPath == "" {
				continue
			}
			_, normalizedPath, version := parseGitHubRefParts(workflowPath)
			key := evidenceKey{
				EvidenceKind: EvidenceKindGitHubActionsLocalReusableWorkflow,
				SourceRepoID: sourceRepoID,
				TargetRepoID: sourceRepoID,
				Path:         filePath,
				MatchedValue: workflowPath,
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			evidence = append(evidence, EvidenceFact{
				EvidenceKind:     EvidenceKindGitHubActionsLocalReusableWorkflow,
				RelationshipType: RelDeploysFrom,
				SourceRepoID:     sourceRepoID,
				TargetRepoID:     sourceRepoID,
				Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindGitHubActionsLocalReusableWorkflow),
				Rationale:        "GitHub Actions reuses deployment logic from a workflow file in the same repository",
				Details: map[string]any{
					"path":                       filePath,
					"matched_alias":              sourceRepoID,
					"matched_value":              workflowPath,
					"extractor":                  "github_actions",
					"local_workflow_path":        workflowPath,
					"first_party_ref_kind":       "github_actions_local_workflow",
					"first_party_ref_path":       normalizedPath,
					"first_party_ref_version":    version,
					"first_party_ref_normalized": normalizedPath,
				},
			})
		case "reusable_workflow":
			if rawRef == "" {
				continue
			}
			repo, workflowPath, version := parseGitHubRefParts(rawRef)
			evidence = append(evidence, matchCatalog(
				sourceRepoID, rawRef, filePath,
				EvidenceKindGitHubActionsReusableWorkflow, RelDeploysFrom, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindGitHubActionsReusableWorkflow),
				"GitHub Actions reusable workflow references deployment logic in the target repository",
				"github_actions", matcher, seen, map[string]any{
					"workflow_ref":               rawRef,
					"workflow_repo":              repo,
					"workflow_path":              workflowPath,
					"workflow_ref_name":          version,
					"first_party_ref_kind":       "github_actions_reusable_workflow",
					"first_party_ref_path":       workflowPath,
					"first_party_ref_version":    version,
					"first_party_ref_normalized": strings.TrimPrefix(rawRef, "./"),
				},
			)...)
		case "checkout_repository":
			if rawRef == "" {
				continue
			}
			evidence = append(evidence, matchCatalog(
				sourceRepoID, rawRef, filePath,
				EvidenceKindGitHubActionsCheckoutRepository, RelDiscoversConfigIn, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindGitHubActionsCheckoutRepository),
				"GitHub Actions explicitly checks out config or automation from the target repository",
				"github_actions", matcher, seen, map[string]any{
					"checkout_repository": rawRef,
				},
			)...)
		case "workflow_input_repository":
			if rawRef == "" {
				continue
			}
			evidence = append(evidence, matchCatalog(
				sourceRepoID, rawRef, filePath,
				EvidenceKindGitHubActionsWorkflowInputRepository, RelDiscoversConfigIn, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindGitHubActionsWorkflowInputRepository),
				"GitHub Actions passes an explicit automation or config repository through workflow inputs",
				"github_actions", matcher, seen, map[string]any{
					"workflow_input_repository": rawRef,
				},
			)...)
		case "action":
			if rawRef == "" {
				continue
			}
			repo, actionPath, version := parseGitHubRefParts(rawRef)
			evidence = append(evidence, matchCatalog(
				sourceRepoID, rawRef, filePath,
				EvidenceKindGitHubActionsActionRepository, RelDependsOn, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindGitHubActionsActionRepository),
				"GitHub Actions step uses the target repository as an action dependency",
				"github_actions", matcher, seen, map[string]any{
					"action_repository":          rawRef,
					"action_repo":                repo,
					"action_path":                actionPath,
					"action_ref_name":            version,
					"first_party_ref_kind":       "github_actions_action",
					"first_party_ref_path":       actionPath,
					"first_party_ref_version":    version,
					"first_party_ref_normalized": strings.TrimPrefix(rawRef, "./"),
				},
			)...)
		}
	}
	return evidence
}
