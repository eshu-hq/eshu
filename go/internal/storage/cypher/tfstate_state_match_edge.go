// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"
	"log/slog"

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
)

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
