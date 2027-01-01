// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "strings"

// discoverChefEvidence extracts DEPENDS_ON evidence from parser-emitted
// chef_cookbooks rows. Only cookbooks with an explicit git_source emit
// evidence, matching the retired Berksfile git: / :git => extractor.
func discoverChefEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["chef_cookbooks"]) {
		gitURL := strings.TrimSpace(stringValue(row["git_source"]))
		if gitURL == "" {
			continue
		}
		cookbookName := strings.TrimSpace(stringValue(row["name"]))
		repositoryName := normalizeRepositoryURLName(gitURL)
		details := withFirstPartyRefDetails(
			map[string]any{
				"cookbook_name":   cookbookName,
				"git_source":      gitURL,
				"repository_name": repositoryName,
			},
			"chef_cookbook_git_source",
			cookbookName,
			"",
			"",
			"",
			repositoryName,
		)
		evidence = append(evidence, matchCatalog(
			sourceRepoID,
			gitURL,
			filePath,
			EvidenceKindChefCookbookDependency,
			RelDependsOn,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindChefCookbookDependency),
			"Chef cookbook git source references the target repository",
			"chef",
			matcher,
			seen,
			details,
		)...)
	}
	return evidence
}
