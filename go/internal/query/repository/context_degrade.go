// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import "log/slog"

// Named limitations / partial_reasons / stage-log failure_class values for the
// auxiliary graph reads of the repository context, story, and workload/service
// context responses (#6810). A read that fails (graph deadline, unavailable
// backend) still answers 200 because each panel is auxiliary, but the failure
// must stay visible through a stable reason instead of rendering as an
// authoritative empty list. They follow InfrastructureReadDegradedReason
// (#5764), one per read so an operator can tell which panel degraded. Only
// the two reasons another package names are exported, matching the
// infrastructure pair.
const (
	// RelationshipsReadDegradedReason marks a failed outgoing dependencies
	// read; the entity package names it for workload and service context.
	RelationshipsReadDegradedReason = "relationships_read_degraded"
	// RelationshipsTruncatedReason marks an outgoing dependencies read that
	// landed past its LIMIT bound; entity and service context fold it into
	// limitations/partial_reasons and result_limits.truncated.
	RelationshipsTruncatedReason = "relationships_truncated"
	// APISurfaceReadDegradedReason marks a failed API surface read; the
	// service package names it for service enrichment.
	APISurfaceReadDegradedReason = "api_surface_read_degraded"
)

const (
	consumersReadDegradedReason                   = "consumers_read_degraded"
	consumersTruncatedReason                      = "consumers_truncated"
	relationshipOverviewReadDegradedReason        = "relationship_overview_read_degraded"
	relationshipOverviewTruncatedReason           = "relationship_overview_truncated"
	relationshipsReadDegradedReason               = RelationshipsReadDegradedReason
	relationshipsTruncatedReason                  = RelationshipsTruncatedReason
	languagesReadDegradedReason                   = "languages_read_degraded"
	languagesTruncatedReason                      = "languages_truncated"
	sourceToolBreakdownReadDegradedReason         = "source_tool_breakdown_read_degraded"
	sourceToolBreakdownTruncatedReason            = "source_tool_breakdown_truncated"
	entryPointsReadDegradedReason                 = "entry_points_read_degraded"
	entryPointsTruncatedReason                    = "entry_points_truncated"
	contextFileReadTruncatedReason                = "repository_context_file_read_truncated_at_5000"
	contextFileReadDegradedReason                 = "repository_context_file_read_degraded"
	contextCoverageDegradedReason                 = "repository_context_content_coverage_degraded"
	apiSurfaceReadDegradedReason                  = APISurfaceReadDegradedReason
	deployableUnitRelationshipsReadDegradedReason = "deployable_unit_relationships_read_degraded"
	deployableUnitRelationshipsTruncatedReason    = "deployable_unit_relationships_truncated"
	// runtimeDeclarationsReadDegradedReason marks a failed runtime declaration
	// section read (#8817); the section is then an empty placeholder, not an
	// authoritative "declares nothing".
	runtimeDeclarationsReadDegradedReason = "runtime_declarations_read_degraded"
	// runtimeDeclarationsReadTruncatedReason marks a repository that declares
	// more runtimes than the section lists.
	runtimeDeclarationsReadTruncatedReason = "runtime_declarations_truncated"
	// manifestDependenciesReadDegradedReason marks a failed declared manifest
	// dependency section read (#10660); the section is then an empty
	// placeholder, not an authoritative "declares nothing".
	manifestDependenciesReadDegradedReason = "manifest_dependencies_read_degraded"
	// manifestDependenciesReadTruncatedReason marks a repository that declares
	// more manifest dependencies than the section lists.
	manifestDependenciesReadTruncatedReason = "manifest_dependencies_truncated"
)

// degradedReadLogAttrs builds the stage-log attributes a query stage timer
// attaches after an auxiliary read: the row count, and the read's named
// reason as failure_class when the read failed, so the stage log carries the
// same attribution the response's partial_reasons does.
func degradedReadLogAttrs(rowCount int, degraded bool, reason string) []slog.Attr {
	attrs := []slog.Attr{slog.Int("row_count", rowCount)}
	if degraded {
		attrs = append(attrs, slog.String("failure_class", reason))
	}
	return attrs
}
