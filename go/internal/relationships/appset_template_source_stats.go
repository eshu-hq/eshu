// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationships

import relcontract "github.com/eshu-hq/eshu/go/internal/contract/relationship"

// ApplicationSet template-source outcomes aliasing Layer 0 definitions.
const (
	ApplicationSetTemplateSourceOutcomeDeploySource                = relcontract.ApplicationSetTemplateSourceOutcomeDeploySource
	ApplicationSetTemplateSourceOutcomeSelfReference               = relcontract.ApplicationSetTemplateSourceOutcomeSelfReference
	ApplicationSetTemplateSourceOutcomeControlConfig               = relcontract.ApplicationSetTemplateSourceOutcomeControlConfig
	ApplicationSetTemplateSourceOutcomeSkippedControlRepo          = relcontract.ApplicationSetTemplateSourceOutcomeSkippedControlRepo
	ApplicationSetTemplateSourceOutcomeSkippedTemplatedDestination = relcontract.ApplicationSetTemplateSourceOutcomeSkippedTemplatedDestination
)

const (
	evidenceKeySkippedControlRepo          EvidenceKind = "STATS_SKIPPED_CONTROL_REPO"
	evidenceKeySkippedTemplatedDestination EvidenceKind = "STATS_SKIPPED_TEMPLATED_DESTINATION"
)

// ApplicationSetTemplateSourceStats aliases the Layer 0 stats record.
type ApplicationSetTemplateSourceStats = relcontract.ApplicationSetTemplateSourceStats

// recordApplicationSetSkipOnce tallies a skip outcome once per (control
// repository, deployed repository, file path), so many overlays that name the
// same repository count once. It dedupes through the discovery pass's seen map
// with a synthetic key and never emits an EvidenceFact.
func recordApplicationSetSkipOnce(
	stats *DiscoveryStats,
	seen map[evidenceKey]struct{},
	keyKind EvidenceKind,
	outcome, controlRepoID, deployedRepoID, filePath string,
) {
	key := evidenceKey{
		EvidenceKind: keyKind,
		SourceRepoID: controlRepoID,
		TargetRepoID: deployedRepoID,
		Path:         filePath,
	}
	if _, ok := seen[key]; ok {
		return
	}
	seen[key] = struct{}{}
	stats.RecordApplicationSetTemplateSource(outcome)
}

// appendApplicationSetPlatformEvidence emits a destination-platform fact for
// each literal destination of an ApplicationSet whose template source matched
// deployedRepoID. A destination that names a cluster or server only through a
// template string cannot become a platform fact; that is tallied once as
// skipped_templated_destination. A destination with neither field is simply
// absent and is not counted.
func appendApplicationSetPlatformEvidence(
	controlRepoID, deployedRepoID, filePath string,
	destinations []argocdDestination,
	seen map[evidenceKey]struct{},
	stats *DiscoveryStats,
) []EvidenceFact {
	var evidence []EvidenceFact
	for _, destination := range destinations {
		if destination.name == "" && destination.server == "" {
			continue
		}
		if argocdDestinationPlatformID(destination) == "" {
			recordApplicationSetSkipOnce(
				stats, seen, evidenceKeySkippedTemplatedDestination,
				ApplicationSetTemplateSourceOutcomeSkippedTemplatedDestination,
				controlRepoID, deployedRepoID, filePath,
			)
			continue
		}
		evidence = append(evidence, appendDestinationPlatformEvidence(
			deployedRepoID, filePath, destination, seen,
		)...)
	}
	return evidence
}
