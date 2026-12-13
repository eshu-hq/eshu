// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package repository

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/query/manifest"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract"
	"github.com/eshu-hq/eshu/go/internal/query/querycontract/repository"
	artifacts "github.com/eshu-hq/eshu/go/internal/query/repositoryartifacts"
	runtimedeclaration "github.com/eshu-hq/eshu/go/internal/query/runtime/declaration"
	"github.com/eshu-hq/eshu/go/internal/query/tracing"
)

// repositoryManifestIncludeDev resolves the dev-inclusion opt-in flag for the
// repository context's manifest_dependencies section, defaulting to false
// (runtime dependencies only). An absent or unparseable value resolves to
// false here, so the section never answers a 400: unlike the paged read's
// handler, which answers 400 for a malformed non-empty value, the section is
// one field of a larger body and degrades in place.
func repositoryManifestIncludeDev(r *http.Request) bool {
	raw := strings.TrimSpace(r.URL.Query().Get("include_dev_dependencies"))
	includeDev, err := strconv.ParseBool(raw)
	return err == nil && includeDev
}

// GetRepositoryContext serves repository context. It forwards to getRepositoryContext; exported for
// #6060 so the cross-family graph-read sweep tests in package query can name
// it from outside this package.
func (h *Handler) GetRepositoryContext(w http.ResponseWriter, r *http.Request) {
	h.getRepositoryContext(w, r)
}

func (h *Handler) getRepositoryContext(w http.ResponseWriter, r *http.Request) {
	if !querycontract.RequireContextOverview(w, r, h.profile(), "repository context requires authoritative platform context truth") {
		return
	}

	evidenceDetail, ok := readRepositoryContextEvidenceDetail(w, r)
	if !ok {
		return
	}

	ctx := r.Context()
	repoID, ok := h.resolveRepositoryPathSelector(w, r, "platform_impact.context_overview")
	if !ok {
		return
	}
	params := map[string]any{"repo_id": repoID}

	timer := startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "repository_lookup")
	baseRow, err := h.Neo4j.RunSingle(ctx, repositoryBaseCypher, params)
	timer.Done(ctx, slog.Bool("found", baseRow != nil), slog.Bool("error", err != nil))
	if err != nil {
		writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryContextLookupFailedMessage)
		return
	}
	if baseRow == nil {
		querycontract.WriteError(w, http.StatusNotFound, "repository not found")
		return
	}
	partialReasons := make([]string, 0)
	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "content_coverage")
	contentCoverage, coverageErr := loadRepositoryContentCoverage(ctx, h.Content, repoID)
	coverageAttrs := []slog.Attr{slog.Bool("available", contentCoverage != nil), slog.Bool("error", coverageErr != nil)}
	if tracing.ClientCanceled(ctx, coverageErr) {
		// A client cancel is not a coverage degrade: answer 499 rather than a
		// partial nobody reads. A reader fence or any other coverage fault
		// still degrades below, because file_count falls back to a graph count
		// whose own failure propagates (#7674 F2 ruling).
		timer.Done(ctx, coverageAttrs...)
		tracing.WriteServerFailure(w, r, coverageErr, http.StatusInternalServerError, repositoryContextCoverageFailedMessage)
		return
	}
	if coverageErr != nil {
		partialReasons = append(partialReasons, contextCoverageDegradedReason)
		coverageAttrs = append(coverageAttrs, slog.String("failure_class", contextCoverageDegradedReason))
	}
	timer.Done(ctx, coverageAttrs...)
	readModelCounts := repository.LoadRepositoryContextCounts(ctx, h.Content, repoID)
	relationshipReadModel := repository.LoadRepositoryRelationshipReadModel(ctx, h.Content, repoID)
	var readModelCaps relationshipReadModelCaps
	if relationshipReadModel != nil {
		timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "deployable_unit_relationships")
		deployableUnitRows, deployableUnitDegraded, deployableUnitTruncated := queryRepoDeployableUnitRelationshipOverview(ctx, h.Neo4j, params)
		timer.Done(ctx, append(degradedReadLogAttrs(len(deployableUnitRows), deployableUnitDegraded, deployableUnitRelationshipsReadDegradedReason), slog.Bool("truncated", deployableUnitTruncated))...)
		if deployableUnitDegraded {
			partialReasons = append(partialReasons, deployableUnitRelationshipsReadDegradedReason)
		}
		if deployableUnitTruncated {
			partialReasons = append(partialReasons, deployableUnitRelationshipsTruncatedReason)
		}
		relationshipReadModel = mergeRepositoryDeployableUnitRelationships(relationshipReadModel, deployableUnitRows)
		// #5167 W3 P0 (fourth vector): bind the merged read-model relationship
		// rows and consumers to the caller's grant before result["relationships"],
		// result["relationship_overview"], and result["consumers"] derive from
		// them. This is the production-primary path and it (plus the unfiltered
		// deployable-unit graph supplement merged just above) otherwise bypasses
		// the grant filter the graph helpers apply.
		relationshipReadModel = filterRepositoryRelationshipReadModelForAccess(
			relationshipReadModel,
			repoID,
			querycontract.RepositoryAccessFilterFromContext(ctx),
		)
		// Bound the read-model rows to the same per-set limits the graph path
		// enforces; the truncation flags feed the same partial_reasons below.
		relationshipReadModel, readModelCaps = capRepositoryRelationshipReadModel(relationshipReadModel)
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "summary_counts")
	counts, err := queryRepositoryContextCounts(ctx, h.Neo4j, params, baseRow, contentCoverage, readModelCounts)
	if err != nil {
		timer.Done(ctx, slog.Bool("error", true))
		writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryContextCountsFailedMessage)
		return
	}
	timer.Done(
		ctx,
		slog.Int("file_count", counts.fileCount),
		slog.Int("workload_count", counts.workloadCount),
		slog.Int("platform_count", counts.platformCount),
		slog.Int("dependency_count", counts.dependencyCount),
	)
	result := map[string]any{
		"repository":       repository.RepoRefFromRow(baseRow),
		"file_count":       counts.fileCount,
		"workload_count":   counts.workloadCount,
		"platform_count":   counts.platformCount,
		"dependency_count": counts.dependencyCount,
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "entry_points")
	entryPoints, entryPointsDegraded, entryPointsTruncated := QueryRepoEntryPoints(ctx, h.Neo4j, h.Content, params)
	result["entry_points"] = entryPoints
	timer.Done(ctx, append(degradedReadLogAttrs(len(entryPoints), entryPointsDegraded, entryPointsReadDegradedReason), slog.Bool("truncated", entryPointsTruncated))...)
	if entryPointsDegraded {
		partialReasons = append(partialReasons, entryPointsReadDegradedReason)
	}
	if entryPointsTruncated {
		partialReasons = append(partialReasons, entryPointsTruncatedReason)
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "infrastructure")
	infrastructure, infrastructureDegraded, infrastructureTruncated := queryRepoInfrastructure(ctx, h.Neo4j, h.Content, params)
	result["infrastructure"] = infrastructure
	timer.Done(ctx, infrastructureDegradeLogAttrs(len(infrastructure), infrastructureDegraded, infrastructureTruncated)...)
	if infrastructureDegraded {
		partialReasons = append(partialReasons, infrastructureReadDegradedReason)
	}
	if infrastructureTruncated {
		partialReasons = append(partialReasons, infrastructureTruncatedReason)
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "relationships")
	relationshipsDegraded, relationshipsTruncated := false, false
	if dependencies := repositoryReadModelDependencies(relationshipReadModel); dependencies != nil {
		result["relationships"] = dependencies
		relationshipsTruncated = readModelCaps.outgoingTruncated
	} else {
		result["relationships"], relationshipsDegraded, relationshipsTruncated = queryRepoDependenciesBounded(ctx, h.Neo4j, params)
	}
	timer.Done(ctx, append(degradedReadLogAttrs(len(result["relationships"].([]map[string]any)), relationshipsDegraded, relationshipsReadDegradedReason), slog.Bool("truncated", relationshipsTruncated))...)
	if relationshipsDegraded {
		partialReasons = append(partialReasons, relationshipsReadDegradedReason)
	}
	if relationshipsTruncated {
		partialReasons = append(partialReasons, relationshipsTruncatedReason)
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "relationship_overview")
	var relationshipRows []map[string]any
	relationshipOverviewDegraded, relationshipOverviewTruncated := false, false
	if relationshipReadModel != nil {
		relationshipRows = relationshipReadModel.Relationships
		relationshipOverviewTruncated = readModelCaps.outgoingTruncated || readModelCaps.incomingTruncated
	} else {
		relationshipRows, relationshipOverviewDegraded, relationshipOverviewTruncated = queryRepoRelationshipOverview(ctx, h.Neo4j, params)
	}
	timer.Done(ctx, append(degradedReadLogAttrs(len(relationshipRows), relationshipOverviewDegraded, relationshipOverviewReadDegradedReason), slog.Bool("truncated", relationshipOverviewTruncated))...)
	if relationshipOverviewDegraded {
		partialReasons = append(partialReasons, relationshipOverviewReadDegradedReason)
	}
	if relationshipOverviewTruncated {
		partialReasons = append(partialReasons, relationshipOverviewTruncatedReason)
	}
	if len(relationshipRows) == 0 {
		relationshipRows = result["relationships"].([]map[string]any)
	}
	if relationshipOverview := buildRepositoryRelationshipOverview(relationshipRows); relationshipOverview != nil {
		result["relationship_overview"] = relationshipOverview
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "consumers")
	consumersDegraded, consumersTruncated := false, false
	if relationshipReadModel != nil {
		result["consumers"] = relationshipReadModel.Consumers
		consumersTruncated = readModelCaps.consumersTruncated
	} else {
		result["consumers"], consumersDegraded, consumersTruncated = queryRepoConsumers(ctx, h.Neo4j, params)
	}
	timer.Done(ctx, append(degradedReadLogAttrs(len(result["consumers"].([]map[string]any)), consumersDegraded, consumersReadDegradedReason), slog.Bool("truncated", consumersTruncated))...)
	if consumersDegraded {
		partialReasons = append(partialReasons, consumersReadDegradedReason)
	}
	if consumersTruncated {
		partialReasons = append(partialReasons, consumersTruncatedReason)
	}
	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "api_surface")
	apiSurface, apiSurfaceDegraded := queryRepoAPISurface(ctx, h.Neo4j, params)
	if apiSurfaceDegraded {
		partialReasons = append(partialReasons, apiSurfaceReadDegradedReason)
	}
	if len(apiSurface) > 0 {
		result["api_surface"] = apiSurface
		timer.Done(ctx, degradedReadLogAttrs(len(apiSurface), apiSurfaceDegraded, apiSurfaceReadDegradedReason)...)
	} else {
		timer.Done(ctx, degradedReadLogAttrs(0, apiSurfaceDegraded, apiSurfaceReadDegradedReason)...)
	}
	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "deployment_evidence")
	deploymentEvidence, err := queryRepoDeploymentEvidence(ctx, h.Neo4j, h.Content, params)
	if err != nil {
		timer.Done(ctx, slog.Bool("error", true))
		writeReadFailure(w, r, err, "platform_impact.context_overview", repositoryContextDeploymentEvidenceFailedMessage)
		return
	}
	if len(deploymentEvidence) > 0 {
		result["deployment_evidence"] = deploymentEvidence
		timer.Done(ctx, slog.Int("row_count", len(deploymentEvidence)))
	} else {
		timer.Done(ctx, slog.Int("row_count", 0))
	}
	if h.Content != nil {
		timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "content_infrastructure_overview")
		const fileLimit = querycontract.RepositorySemanticEntityLimit
		var (
			deploymentStats artifacts.ConfigArtifactReadStats
			deploymentErr   error
			deploymentRan   bool
		)
		files, err := h.Content.ListRepoFiles(ctx, repoID, fileLimit+1)
		filesTruncated := err == nil && len(files) > fileLimit
		if err != nil {
			partialReasons = append(partialReasons, contextFileReadDegradedReason)
		}
		if err == nil {
			if filesTruncated {
				files = files[:fileLimit]
				partialReasons = append(partialReasons, contextFileReadTruncatedReason)
			}
			if files == nil {
				files = []querycontract.FileContent{}
			}
			overview := buildRepositoryInfrastructureOverview(result["infrastructure"].([]map[string]any), files)
			var deploymentOverview map[string]any
			deploymentRan = true
			deploymentOverview, deploymentStats, deploymentErr = artifacts.LoadDeploymentArtifactOverviewWithStats(
				ctx,
				h.Neo4j,
				h.Content,
				repoID,
				querycontract.StringVal(baseRow, "name"),
				files,
				result["infrastructure"].([]map[string]any),
				overview,
			)
			if deploymentOverview != nil {
				overview = deploymentOverview
			}
			if deploymentErr != nil {
				partialReasons = append(partialReasons, deploymentArtifactsReadDegradedReason)
				reportDeploymentArtifactsFailure(ctx, h.Logger, "repository_context", repoID, deploymentErr, deploymentStats)
			}
			partialReasons = append(partialReasons, deploymentStats.BoundReasons()...)
			RecordDeploymentArtifactCandidates(ctx, h.Instruments, deploymentStats)
			RecordDeploymentArtifactReads(ctx, h.Instruments, deploymentStats)
			if overview != nil {
				if deploymentArtifacts := querycontract.MapValue(overview, "deployment_artifacts"); len(deploymentArtifacts) > 0 {
					result["deployment_artifacts"] = deploymentArtifacts
				}
				result["infrastructure_overview"] = overview
			}
		}
		fileReadAttrs := []slog.Attr{slog.Bool("error", err != nil), slog.Int("file_count", len(files)), slog.Bool("truncated", filesTruncated)}
		if err != nil {
			fileReadAttrs = append(fileReadAttrs, slog.String("failure_class", contextFileReadDegradedReason))
		}
		if deploymentRan {
			// The deployment-artifact load runs inside this stage; carry its
			// read counts on the same line (#7126). It runs only when the file
			// read succeeded, so its failure cannot collide with the file
			// read's own failure_class.
			fileReadAttrs = append(fileReadAttrs, deploymentArtifactsReadCountAttrs(deploymentStats)...)
			fileReadAttrs = append(fileReadAttrs, slog.Bool("deployment_artifacts_error", deploymentErr != nil))
			if deploymentErr != nil {
				fileReadAttrs = append(fileReadAttrs, slog.String("failure_class", deploymentArtifactsReadDegradedReason))
			}
		}
		timer.Done(ctx, fileReadAttrs...)
	}
	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "languages")
	languagesDegraded, languagesTruncated := false, false
	if languages, ok := repositoryLanguageDistributionFromCoverage(contentCoverage); ok {
		result["languages"] = languages
	} else {
		result["languages"], languagesDegraded, languagesTruncated = queryRepoLanguageDistribution(ctx, h.Neo4j, params)
	}
	timer.Done(ctx, append(degradedReadLogAttrs(len(result["languages"].([]map[string]any)), languagesDegraded, languagesReadDegradedReason), slog.Bool("truncated", languagesTruncated))...)
	if languagesDegraded {
		partialReasons = append(partialReasons, languagesReadDegradedReason)
	}
	if languagesTruncated {
		partialReasons = append(partialReasons, languagesTruncatedReason)
	}

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "tech_fingerprint")
	languageBreakdown := buildLanguageBreakdownFromRows(result["languages"].([]map[string]any))
	if len(languageBreakdown) > 0 {
		result["language_breakdown"] = languageBreakdown
	}
	sourceToolRows, sourceToolDegraded, sourceToolTruncated := QueryRepoSourceToolBreakdown(ctx, h.Neo4j, params)
	sourceToolBreakdown := buildSourceToolBreakdownFromRows(sourceToolRows)
	if len(sourceToolBreakdown) > 0 {
		result["source_tool_breakdown"] = sourceToolBreakdown
	}
	if sourceToolDegraded {
		partialReasons = append(partialReasons, sourceToolBreakdownReadDegradedReason)
	}
	if sourceToolTruncated {
		partialReasons = append(partialReasons, sourceToolBreakdownTruncatedReason)
	}
	fingerprintAttrs := []slog.Attr{
		slog.Int("language_count", len(languageBreakdown)),
		slog.Int("source_tool_count", len(sourceToolBreakdown)),
		slog.Bool("truncated", sourceToolTruncated),
	}
	if sourceToolDegraded {
		fingerprintAttrs = append(fingerprintAttrs, slog.String("failure_class", sourceToolBreakdownReadDegradedReason))
	}
	timer.Done(ctx, fingerprintAttrs...)

	timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "runtime_declarations")
	runtimeSection, runtimeErr := runtimedeclaration.LoadSection(ctx, h.Neo4j, h.Instruments, repoID)
	result["runtime_declarations"] = runtimeSection
	timer.Done(ctx, degradedReadLogAttrs(runtimeSection.Count, runtimeErr != nil, runtimeDeclarationsReadDegradedReason)...)
	if runtimeErr != nil {
		partialReasons = append(partialReasons, runtimeDeclarationsReadDegradedReason)
	} else if runtimeSection.Truncated {
		partialReasons = append(partialReasons, runtimeDeclarationsReadTruncatedReason)
	}

	if h.ManifestDependencies != nil {
		timer = startRepositoryQueryStage(ctx, h.Logger, "repository_context", repoID, "manifest_dependencies")
		includeDev := repositoryManifestIncludeDev(r)
		manifestSection, manifestRefused, manifestErr := manifest.LoadContextSection(
			ctx, h.ManifestDependencies, repoID, includeDev)
		result["manifest_dependencies"] = manifestSection
		timer.Done(ctx, degradedReadLogAttrs(manifestSection.Count, manifestErr != nil || manifestRefused, manifestDependenciesReadDegradedReason)...)
		switch {
		case manifestErr != nil || manifestRefused:
			partialReasons = append(partialReasons, manifestDependenciesReadDegradedReason)
		case manifestSection.Truncated:
			partialReasons = append(partialReasons, manifestDependenciesReadTruncatedReason)
		}
	}

	result["partial_reasons"] = partialReasons

	h.writeRepositoryContextResponse(w, r, repoID, result, evidenceDetail)
}
