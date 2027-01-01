// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

func appendDiscoveryEvidence(
	controlRepoID string,
	configRepo CatalogEntry,
	filePath, discoveryPath string,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	key := evidenceKey{
		EvidenceKind: EvidenceKindArgoCDApplicationSetDiscovery,
		SourceRepoID: controlRepoID,
		TargetRepoID: configRepo.RepoID,
		Path:         filePath,
	}
	if _, ok := seen[key]; ok {
		return nil
	}
	seen[key] = struct{}{}

	return []EvidenceFact{{
		EvidenceKind:     EvidenceKindArgoCDApplicationSetDiscovery,
		RelationshipType: RelDiscoversConfigIn,
		SourceRepoID:     controlRepoID,
		TargetRepoID:     configRepo.RepoID,
		Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetDiscovery),
		Rationale:        "ArgoCD ApplicationSet discovers config in the target repository",
		Details: map[string]any{
			"path":           filePath,
			"discovery_path": discoveryPath,
			"matched_alias":  firstAlias(configRepo),
			"extractor":      "argocd",
		},
	}}
}

func appendDeploySourceEvidence(
	controlRepoID string,
	deployedRepo, configRepo CatalogEntry,
	filePath, discoveryPath, templateSource string,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	key := evidenceKey{
		EvidenceKind: EvidenceKindArgoCDApplicationSetDeploySource,
		SourceRepoID: deployedRepo.RepoID,
		TargetRepoID: configRepo.RepoID,
		Path:         filePath,
	}
	if _, ok := seen[key]; ok {
		return nil
	}
	seen[key] = struct{}{}

	return []EvidenceFact{{
		EvidenceKind:     EvidenceKindArgoCDApplicationSetDeploySource,
		RelationshipType: RelDeploysFrom,
		SourceRepoID:     deployedRepo.RepoID,
		TargetRepoID:     configRepo.RepoID,
		Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetDeploySource),
		Rationale:        "The deployed repository sources manifests or overlays from the config repository",
		Details: map[string]any{
			"path":                  filePath,
			"control_plane_repo_id": controlRepoID,
			"config_repo_id":        configRepo.RepoID,
			"discovery_path":        discoveryPath,
			"deploy_repo_url":       templateSource,
			"extractor":             "argocd",
			"matched_alias":         firstAlias(deployedRepo),
		},
	}}
}

// appendSelfReferenceEvidence records an ApplicationSet whose template source
// is the same repository its generator reads config from. A deploy-source fact
// would run from that repository to itself, so the deployed repository is
// recorded as a DEPLOYS_FROM from the control repository instead, together with
// the platform of each literal destination. Both the YAML and the structured
// ApplicationSet paths call it so the two cannot drift. The caller guarantees
// deployedRepo is not the control repository.
func appendSelfReferenceEvidence(
	controlRepoID string,
	deployedRepo CatalogEntry,
	filePath, discoveryPath, templateSource string,
	destinations []argocdDestination,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	key := evidenceKey{
		EvidenceKind: EvidenceKindArgoCDApplicationSetTemplateSource,
		SourceRepoID: controlRepoID,
		TargetRepoID: deployedRepo.RepoID,
		Path:         filePath,
	}
	if _, ok := seen[key]; !ok {
		seen[key] = struct{}{}
		stats.RecordApplicationSetTemplateSource(ApplicationSetTemplateSourceOutcomeSelfReference)
		evidence = append(evidence, EvidenceFact{
			EvidenceKind:     EvidenceKindArgoCDApplicationSetTemplateSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     controlRepoID,
			TargetRepoID:     deployedRepo.RepoID,
			Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetTemplateSource),
			Rationale:        "ArgoCD ApplicationSet template source is the repository its generator reads config from",
			Details: map[string]any{
				"path":                  filePath,
				"control_plane_repo_id": controlRepoID,
				"config_repo_id":        deployedRepo.RepoID,
				"discovery_path":        discoveryPath,
				// deploy_repo_url is the matched template-source string: a URL on
				// the repoURL path, or a bare service or release name on the
				// config-identity path (matched by alias, not parsed as a URL).
				"deploy_repo_url": templateSource,
				"extractor":       "argocd",
				"matched_alias":   firstAlias(deployedRepo),
				"self_reference":  true,
			},
		})
	}
	return append(evidence, appendApplicationSetPlatformEvidence(
		controlRepoID, deployedRepo.RepoID, filePath, destinations, seen, stats,
	)...)
}

// appendControlConfigEvidence records an ApplicationSet whose git generator
// reads config from the control repository itself (issue #7778). There is no
// discovery fact for it — control -> control would be a self-loop — but each
// template source that resolves to a non-control repository is recorded as a
// DEPLOYS_FROM from the control repository, together with the platform of each
// literal destination. Both the YAML and the structured ApplicationSet paths
// call it so the two cannot drift. The caller guarantees deployedRepo is not
// the control repository.
//
// Details name the control repository as the config repository and carry no
// self_reference flag: unlike appendSelfReferenceEvidence, the template source
// is not the generator's own config repository but a third repository the
// control repository deploys.
func appendControlConfigEvidence(
	controlRepoID string,
	deployedRepo CatalogEntry,
	filePath, discoveryPath, templateSource string,
	destinations []argocdDestination,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	key := evidenceKey{
		EvidenceKind: EvidenceKindArgoCDApplicationSetTemplateSource,
		SourceRepoID: controlRepoID,
		TargetRepoID: deployedRepo.RepoID,
		Path:         filePath,
	}
	if _, ok := seen[key]; !ok {
		seen[key] = struct{}{}
		stats.RecordApplicationSetTemplateSource(ApplicationSetTemplateSourceOutcomeControlConfig)
		evidence = append(evidence, EvidenceFact{
			EvidenceKind:     EvidenceKindArgoCDApplicationSetTemplateSource,
			RelationshipType: RelDeploysFrom,
			SourceRepoID:     controlRepoID,
			TargetRepoID:     deployedRepo.RepoID,
			Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDApplicationSetTemplateSource),
			Rationale:        "ArgoCD ApplicationSet template source is deployed from the control repository whose generator reads config from it",
			Details: map[string]any{
				"path":                  filePath,
				"control_plane_repo_id": controlRepoID,
				"config_repo_id":        controlRepoID,
				"discovery_path":        discoveryPath,
				// deploy_repo_url is the matched template-source string: a URL on
				// the repoURL path, or a bare service or release name on the
				// config-identity path (matched by alias, not parsed as a URL).
				"deploy_repo_url": templateSource,
				"extractor":       "argocd",
				"matched_alias":   firstAlias(deployedRepo),
			},
		})
	}
	return append(evidence, appendApplicationSetPlatformEvidence(
		controlRepoID, deployedRepo.RepoID, filePath, destinations, seen, stats,
	)...)
}

func appendDestinationPlatformEvidence(
	sourceRepoID, filePath string,
	destination argocdDestination,
	seen map[evidenceKey]struct{},
) []EvidenceFact {
	platformID := argocdDestinationPlatformID(destination)
	if platformID == "" {
		return nil
	}

	key := evidenceKey{
		EvidenceKind:   EvidenceKindArgoCDDestinationPlatform,
		SourceRepoID:   sourceRepoID,
		TargetEntityID: platformID,
		Path:           filePath,
	}
	if _, ok := seen[key]; ok {
		return nil
	}
	seen[key] = struct{}{}

	return []EvidenceFact{{
		EvidenceKind:     EvidenceKindArgoCDDestinationPlatform,
		RelationshipType: RelRunsOn,
		SourceRepoID:     sourceRepoID,
		TargetEntityID:   platformID,
		Confidence:       DefaultConfidenceRegistry.ConfidenceFor(EvidenceKindArgoCDDestinationPlatform),
		Rationale:        "ArgoCD destination points at the runtime platform where the deployed repository runs",
		Details: map[string]any{
			"path":                  filePath,
			"destination_name":      destination.name,
			"destination_namespace": destination.namespace,
			"destination_server":    destination.server,
			"extractor":             "argocd",
		},
	}}
}

func firstAlias(entry CatalogEntry) string {
	if len(entry.Aliases) == 0 {
		return ""
	}
	return entry.Aliases[0]
}
