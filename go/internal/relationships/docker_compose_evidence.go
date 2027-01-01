// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

func discoverDockerComposeEvidence(
	sourceRepoID, filePath string,
	parsedFileData map[string]any,
	matcher *catalogMatcher,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, row := range payloadAnyMapSlice(parsedFileData["docker_compose_services"]) {
		if context := stringValue(row["build_context"]); context != "" {
			evidence = append(evidence, matchCatalog(
				sourceRepoID, context, filePath,
				EvidenceKindDockerComposeBuildContext, RelDeploysFrom, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindDockerComposeBuildContext),
				"Docker Compose build context deploys from the target repository",
				"docker_compose", matcher, seen, map[string]any{
					"build_context": context,
				},
			)...)
		}
		if image := stringValue(row["image"]); image != "" {
			evidence = append(evidence, matchCatalog(
				sourceRepoID, image, filePath,
				EvidenceKindDockerComposeImage, RelDeploysFrom, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindDockerComposeImage),
				"Docker Compose image reference deploys from artifacts owned by the target repository",
				"docker_compose", matcher, seen, map[string]any{
					"image_ref": image,
				},
			)...)
		}
		for _, dependency := range payloadAnyStringSlice(row["depends_on"]) {
			if dependency == "" {
				continue
			}
			evidence = append(evidence, matchCatalog(
				sourceRepoID, dependency, filePath,
				EvidenceKindDockerComposeDependsOn, RelDependsOn, DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindDockerComposeDependsOn),
				"Docker Compose service dependency refers to the target repository",
				"docker_compose", matcher, seen, map[string]any{
					"depends_on_service": dependency,
				},
			)...)
		}
	}
	return evidence
}
