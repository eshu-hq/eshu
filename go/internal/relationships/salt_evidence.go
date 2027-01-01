// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import "strings"

// discoverSaltEvidence extracts DEPENDS_ON evidence from parser-emitted
// salt_gitfs_remotes rows. Structured Salt extraction covers YAML-admitted
// Salt configs (*.yaml / *.yml). Non-YAML master.d/*.conf and extensionless
// master files remain raw_text in eshu-parser and never populate this bucket.
func discoverSaltEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["salt_gitfs_remotes"]) {
		gitURL := strings.TrimSpace(firstNonEmptyString(stringValue(row["git_source"]), stringValue(row["name"])))
		if gitURL == "" {
			continue
		}
		repositoryName := normalizeRepositoryURLName(gitURL)
		details := withFirstPartyRefDetails(
			map[string]any{
				"git_source":      gitURL,
				"repository_name": repositoryName,
			},
			"salt_gitfs_remote",
			repositoryName,
			"",
			"",
			"",
			repositoryName,
		)
		evidence = append(evidence, matchCatalog(
			sourceRepoID,
			gitURL,
			filePath,
			EvidenceKindSaltFormulaReference,
			RelDependsOn,
			DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindSaltFormulaReference),
			"Salt gitfs formula source references the target repository",
			"salt",
			matcher,
			seen,
			details,
		)...)
	}
	return evidence
}
