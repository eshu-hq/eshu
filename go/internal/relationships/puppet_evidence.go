// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "strings"

// discoverPuppetEvidence extracts DEPENDS_ON evidence from parser-emitted
// puppet_modules rows. Forge-only modules have no git_source and emit nothing.
func discoverPuppetEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["puppet_modules"]) {
		gitURL := strings.TrimSpace(stringValue(row["git_source"]))
		if gitURL == "" {
			continue
		}
		moduleName := strings.TrimSpace(stringValue(row["name"]))
		repositoryName := normalizeRepositoryURLName(gitURL)
		details := withFirstPartyRefDetails(
			map[string]any{
				"module_name":     moduleName,
				"git_source":      gitURL,
				"repository_name": repositoryName,
			},
			"puppet_module_git_source",
			moduleName,
			"",
			"",
			"",
			repositoryName,
		)
		evidence = append(evidence, matchCatalog(
			sourceRepoID,
			gitURL,
			filePath,
			EvidenceKindPuppetModuleReference,
			RelDependsOn,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindPuppetModuleReference),
			"Puppet module git source references the target repository",
			"puppet",
			matcher,
			seen,
			details,
		)...)
	}
	return evidence
}
