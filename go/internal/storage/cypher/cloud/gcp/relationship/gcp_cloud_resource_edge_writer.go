// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// canonicalPhaseGCPCloudResourceEdge names the GCP relationship edge projection
// phase for grouped-backend statement metadata and diagnostics.
const canonicalPhaseGCPCloudResourceEdge = "gcp_cloud_resource_edge"

// GCPRelationshipCypherTypePrefix is the relationship-type prefix every GCP
// cloud-resource edge type carries. The Ifá predicate-scoped family registry
// (#8358) holds this const rather than a copy of the literal.
const GCPRelationshipCypherTypePrefix = "GCP_"

// Exported aliases of the production templates executed by
// GCPCloudResourceEdgeWriter, held by the Ifá materialized-edge family
// registry (#8358).
const (
	// CanonicalGCPCloudResourceEdgeUpsertCypherFormat is the batched GCP
	// relationship edge upsert template.
	CanonicalGCPCloudResourceEdgeUpsertCypherFormat = generic.CloudResourceSupportedEdgeUpsertCypherFormat
	// RetractGCPCloudResourceEdgesCypher is the whole-scope GCP relationship
	// edge retract template.
	RetractGCPCloudResourceEdgesCypher = generic.CloudResourceRetractEdgesCypher
	// RetractGCPCloudResourceEdgesByUIDsCypher is the ledger-anchored GCP
	// relationship edge retract template.
	RetractGCPCloudResourceEdgesByUIDsCypher = generic.CloudResourceRetractEdgesByUIDsCypher
)

// GCPCloudResourceEdgeWriter materializes resolved gcp_cloud_relationship facts
// into canonical GCP relationship edges between CloudResource nodes. It
// delegates batching, provenance stamping, grouped upserts, and sequential
// retracts to the shared parameterized GenericEdgeWriter wrapper.
type GCPCloudResourceEdgeWriter struct {
	writer *generic.CloudEdgeWriter
}

// NewGCPCloudResourceEdgeWriter returns a GCPCloudResourceEdgeWriter backed by
// the given Executor. A batchSize of 0 or less uses DefaultBatchSize (500).
func NewGCPCloudResourceEdgeWriter(executor sourcecypher.Executor, batchSize int) *GCPCloudResourceEdgeWriter {
	return &GCPCloudResourceEdgeWriter{
		writer: generic.NewCloudEdgeWriter(
			generic.NewGenericEdgeWriter(executor, batchSize),
			generic.CloudEdgeWriterConfig{
				Provider:            "gcp",
				Phase:               canonicalPhaseGCPCloudResourceEdge,
				EntityLabel:         "GCP_RELATIONSHIP",
				TypePrefix:          GCPRelationshipCypherTypePrefix,
				RetractCypher:       RetractGCPCloudResourceEdgesCypher,
				RetractByUIDsCypher: RetractGCPCloudResourceEdgesByUIDsCypher,
			},
		),
	}
}

// WriteCloudResourceEdges upserts GCP relationship edges for the given resolved
// rows using batched MATCH-MATCH-MERGE statements through the shared
// GenericEdgeWriter wrapper.
func (w *GCPCloudResourceEdgeWriter) WriteCloudResourceEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Write(ctx, CanonicalGCPCloudResourceEdgeUpsertCypherFormat, rows, scopeID, generationID, evidenceSource)
}

// RetractCloudResourceEdges removes this reducer's GCP relationship edges for
// the given scopes before a fresh generation reprojects them.
func (w *GCPCloudResourceEdgeWriter) RetractCloudResourceEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Retract(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractCloudResourceEdgesByUIDs removes this reducer's GCP relationship
// edges anchored on source CloudResource uids from the projected-source ledger.
func (w *GCPCloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(
	ctx context.Context,
	sourceUIDs []string,
	scopeIDs []string,
	evidenceSource string,
) error {
	return w.writer.RetractByUIDs(ctx, sourceUIDs, scopeIDs, evidenceSource)
}
