// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/metric"

	"github.com/eshu-hq/eshu/go/internal/contract/canonical"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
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
)

// ResolveOwnership resolves owning config repositories for rows using resolver.
func ResolveOwnership(ctx context.Context, rows []canonical.TerraformStateResourceRow, resolver TerraformStateOwnershipResolver) []canonical.TerraformStateResourceRow {
	return terraformstate.ResolveTerraformStateOwnership(ctx, rows, resolver)
}

// ResolveConfigMatchAmbiguity resolves MATCHES_STATE ambiguity for rows using resolver.
func ResolveConfigMatchAmbiguity(ctx context.Context, rows []canonical.TerraformStateResourceRow, resolver TerraformStateConfigMatchResolver) []canonical.TerraformStateResourceRow {
	return terraformstate.ResolveTerraformStateConfigMatchAmbiguity(ctx, rows, resolver)
}

// BuildMatchesConfigEdgeStatements builds MATCHES_STATE edge upsert statements for mat.
func BuildMatchesConfigEdgeStatements(mat canonical.CanonicalMaterialization, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateMatchesConfigEdgeParts(mat, batchSize))
}

// BuildTracksStateEdgeStatements builds TRACKS_STATE edge upsert statements for mat.
func BuildTracksStateEdgeStatements(mat canonical.CanonicalMaterialization, batchSize int) []sourcecypher.Statement {
	return WrapParts(terraformstate.TerraformStateTracksStateEdgeParts(mat, batchSize))
}

// RecordTracksStateSkips emits bounded operator telemetry when any
// TerraformStateResource row in mat did not emit a TRACKS_STATE edge (#12220).
func RecordTracksStateSkips(
	ctx context.Context,
	instruments *telemetry.Instruments,
	mat canonical.CanonicalMaterialization,
	ownershipConfigured bool,
	backendConfigured bool,
) {
	if len(mat.TerraformStateResources) == 0 {
		return
	}
	summary := terraformstate.SummarizeTerraformStateTracksStateSkips(
		mat.TerraformStateResources,
		ownershipConfigured,
		backendConfigured,
	)
	if summary.Total() == 0 {
		return
	}
	counts := summary.NonZeroCounts()
	if instruments != nil && instruments.CanonicalTerraformTracksStateSkipped != nil {
		for _, entry := range counts {
			instruments.CanonicalTerraformTracksStateSkipped.Add(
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
