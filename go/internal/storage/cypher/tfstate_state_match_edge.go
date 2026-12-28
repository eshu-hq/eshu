// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"fmt"
	"log/slog"

	neo4jdriver "github.com/neo4j/neo4j-go-driver/v5/neo4j"
	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
	"github.com/eshu-hq/eshu/go/internal/telemetry"
)

type (
	// TerraformStateOwnershipResolver resolves owning config repositories for
	// Terraform state backends.
	TerraformStateOwnershipResolver = terraformstate.TerraformStateOwnershipResolver
	// TerraformStateBackendOwnershipResolver resolves owning config repositories
	// and canonical TerraformBackend node UIDs for Terraform state backends.
	TerraformStateBackendOwnershipResolver = terraformstate.TerraformStateBackendOwnershipResolver
	// TerraformStateConfigMatchQuery identifies one MATCHES_STATE candidate
	// count lookup.
	TerraformStateConfigMatchQuery = terraformstate.TerraformStateConfigMatchQuery
	// TerraformStateConfigMatchResolver counts matching TerraformResource nodes
	// for MATCHES_STATE candidate queries.
	TerraformStateConfigMatchResolver = terraformstate.TerraformStateConfigMatchResolver
	// TerraformStateExternalModuleMatchQuery identifies one external-module
	// MATCHES_STATE fallback lookup.
	TerraformStateExternalModuleMatchQuery = terraformstate.TerraformStateExternalModuleMatchQuery
	// TerraformStateExternalModuleMatchResult describes one resolved external
	// module MATCHES_STATE target.
	TerraformStateExternalModuleMatchResult = terraformstate.TerraformStateExternalModuleMatchResult
	// TerraformStateExternalModuleMatchResolver optionally resolves external
	// module MATCHES_STATE targets when zero same-repo resources match.
	TerraformStateExternalModuleMatchResolver = terraformstate.TerraformStateExternalModuleMatchResolver
	// ExternalModuleSourceMatcher supplies pure module source classification
	// and git URL normalization hooks for external module MATCHES_STATE lookup.
	ExternalModuleSourceMatcher = terraformstate.ExternalModuleSourceMatcher
)

// ResolveTerraformStateExternalModuleMatchesBolt executes the deduplicated
// two-step external-module MATCHES_STATE read protocol over a read-only Bolt
// session shared by cmd/projector, cmd/ingester, and cmd/bootstrap-index.
func ResolveTerraformStateExternalModuleMatchesBolt(
	ctx context.Context,
	driver neo4jdriver.DriverWithContext,
	databaseName string,
	queries []TerraformStateExternalModuleMatchQuery,
	matcher ExternalModuleSourceMatcher,
) (map[string]TerraformStateExternalModuleMatchResult, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	session := driver.NewSession(ctx, neo4jdriver.SessionConfig{
		AccessMode:   neo4jdriver.AccessModeRead,
		DatabaseName: databaseName,
	})
	defer func() { _ = session.Close(ctx) }()

	runRead := func(ctx context.Context, query string, params map[string]any) ([]map[string]any, error) {
		result, err := session.Run(ctx, query, params)
		if err != nil {
			return nil, err
		}
		records, err := result.Collect(ctx)
		if err != nil {
			return nil, err
		}
		rows := make([]map[string]any, len(records))
		for i, rec := range records {
			rows[i] = rec.AsMap()
		}
		return rows, nil
	}
	return RunTerraformStateExternalModuleMatchQueries(ctx, runRead, queries, matcher)
}

// RunTerraformStateExternalModuleMatchQueries runs the ordered, deduplicated
// external-module MATCHES_STATE lookups:
//  1. Query owning-repo :TerraformModule declarations deduplicated by
//     (owning_repo_id, module_name).
//  2. Resolve declarations first (failing closed on absent, local, or ambiguous
//     declarations) and query USES_MODULE cross-repo :TerraformResource
//     candidates ONLY for deduplicated (owning_repo_id, address) pairs backed
//     by a unique external git or cross-repo-local declaration.
func RunTerraformStateExternalModuleMatchQueries(
	ctx context.Context,
	runRead func(ctx context.Context, query string, params map[string]any) ([]map[string]any, error),
	queries []TerraformStateExternalModuleMatchQuery,
	matcher ExternalModuleSourceMatcher,
) (map[string]TerraformStateExternalModuleMatchResult, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	declRows := terraformstate.BuildExternalModuleDeclarationLookupRows(queries)
	if len(declRows) == 0 {
		return nil, nil
	}
	declRecords, err := runRead(
		ctx,
		terraformstate.TerraformStateExternalModuleDeclarationCandidatesCypher,
		map[string]any{"rows": declRows},
	)
	if err != nil {
		return nil, fmt.Errorf("lookup external module declarations: %w", err)
	}
	moduleCandidates := make([]terraformstate.ExternalModuleDeclarationCandidate, 0, len(declRecords))
	for _, rec := range declRecords {
		repoID, _ := rec["owning_repo_id"].(string)
		modName, _ := rec["module_name"].(string)
		targetUID, _ := rec["target_uid"].(string)
		modSource, _ := rec["module_source"].(string)
		modPath, _ := rec["module_path"].(string)
		if repoID != "" && modName != "" && targetUID != "" {
			moduleCandidates = append(moduleCandidates, terraformstate.ExternalModuleDeclarationCandidate{
				OwningRepoID: repoID,
				ModuleName:   modName,
				TargetUID:    targetUID,
				ModuleSource: modSource,
				ModulePath:   modPath,
			})
		}
	}

	plan := terraformstate.PlanExternalModuleMatchResolution(queries, moduleCandidates, matcher)
	resRows := plan.ResourceLookupRows()
	var resourceCandidates []terraformstate.ExternalModuleResourceCandidate
	if len(resRows) > 0 {
		resRecords, err := runRead(
			ctx,
			terraformstate.TerraformStateExternalModuleResourceCandidatesCypher,
			map[string]any{"rows": resRows},
		)
		if err != nil {
			return nil, fmt.Errorf("lookup external module cross-repo resources: %w", err)
		}
		resourceCandidates = make([]terraformstate.ExternalModuleResourceCandidate, 0, len(resRecords))
		for _, rec := range resRecords {
			repoID, _ := rec["owning_repo_id"].(string)
			addr, _ := rec["address"].(string)
			targetUID, _ := rec["target_uid"].(string)
			targetRepoID, _ := rec["target_repo_id"].(string)
			targetRelPath, _ := rec["target_relative_path"].(string)
			normRemote, _ := rec["target_repo_normalized_remote_url"].(string)
			rawRemote, _ := rec["target_repo_remote_url"].(string)
			repoSlug, _ := rec["target_repo_slug"].(string)
			repoName, _ := rec["target_repo_name"].(string)
			if repoID != "" && addr != "" && targetUID != "" {
				resourceCandidates = append(resourceCandidates, terraformstate.ExternalModuleResourceCandidate{
					OwningRepoID:               repoID,
					Address:                    addr,
					TargetUID:                  targetUID,
					TargetRepoID:               targetRepoID,
					TargetRelativePath:         targetRelPath,
					TargetRepoNormalizedRemote: normRemote,
					TargetRepoRemoteURL:        rawRemote,
					TargetRepoSlug:             repoSlug,
					TargetRepoName:             repoName,
				})
			}
		}
	}
	return terraformstate.CompleteExternalModuleMatchResolution(queries, plan, resourceCandidates, matcher), nil
}

func (w *CanonicalNodeWriter) resolveTerraformStateOwnership(ctx context.Context, rows []canonical.TerraformStateResourceRow) []canonical.TerraformStateResourceRow {
	return terraformstate.ResolveTerraformStateOwnership(ctx, rows, w.tfStateOwnershipResolver)
}

func (w *CanonicalNodeWriter) resolveTerraformStateConfigMatchAmbiguity(ctx context.Context, rows []canonical.TerraformStateResourceRow) []canonical.TerraformStateResourceRow {
	return terraformstate.ResolveTerraformStateConfigMatchAmbiguity(ctx, rows, w.tfStateConfigMatchResolver)
}

func (w *CanonicalNodeWriter) terraformStateMatchesConfigEdgeStatements(mat canonical.CanonicalMaterialization) []Statement {
	return wrapTerraformParts(terraformstate.TerraformStateMatchesConfigEdgeParts(mat, w.batchSize))
}

func (w *CanonicalNodeWriter) terraformStateTracksStateEdgeStatements(mat canonical.CanonicalMaterialization) []Statement {
	return wrapTerraformParts(terraformstate.TerraformStateTracksStateEdgeParts(mat, w.batchSize))
}

// recordTerraformStateTracksStateSkips emits bounded operator telemetry (one
// counter increment per non-zero closed skip reason and at most one structured
// batch summary log) when any TerraformStateResource row in mat did not emit a
// TRACKS_STATE edge (#12220). Emits nothing when mat has no Terraform state
// resources or when every row is eligible to emit a TRACKS_STATE edge.
func (w *CanonicalNodeWriter) recordTerraformStateTracksStateSkips(
	ctx context.Context,
	mat canonical.CanonicalMaterialization,
) {
	if len(mat.TerraformStateResources) == 0 {
		return
	}
	ownershipConfigured, _ := w.TerraformStateResolversConfigured()
	backendConfigured := w.TerraformStateBackendOwnershipConfigured()
	summary := terraformstate.SummarizeTerraformStateTracksStateSkips(
		mat.TerraformStateResources,
		ownershipConfigured,
		backendConfigured,
	)
	if summary.Total() == 0 {
		return
	}
	counts := summary.NonZeroCounts()
	if w.instruments != nil && w.instruments.CanonicalTerraformTracksStateSkipped != nil {
		for _, entry := range counts {
			w.instruments.CanonicalTerraformTracksStateSkipped.Add(
				ctx,
				int64(entry.Count),
				metric.WithAttributes(telemetry.AttrReason(entry.Reason)),
			)
		}
	}
	attrs := make([]any, 0, 8+len(counts)*2)
	attrs = append(attrs,
		"scope_id", mat.ScopeID,
		"generation_id", mat.GenerationID,
		"resource_count", len(mat.TerraformStateResources),
		"skipped_total", summary.Total(),
	)
	for _, entry := range counts {
		attrs = append(attrs, entry.Reason, entry.Count)
	}
	if summary.HasActionableSkips() {
		slog.WarnContext(ctx, "terraform state TRACKS_STATE edges skipped", attrs...)
		return
	}
	slog.InfoContext(ctx, "terraform state TRACKS_STATE edges skipped", attrs...)
}
