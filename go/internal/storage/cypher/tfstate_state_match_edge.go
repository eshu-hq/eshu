// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cypher

import (
	"context"

	"github.com/eshu-hq/eshu/go/internal/projector/canonical"
	terraformstate "github.com/eshu-hq/eshu/go/internal/storage/cypher/canonical/terraform"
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
