// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package relationship

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

const canonicalPhaseAzureCloudResourceEdge = "azure_cloud_resource_edge"

// AzureRelationshipCypherTypePrefix is the relationship-type prefix every
// Azure cloud-resource edge type carries. The Ifá predicate-scoped family
// registry (#8358) holds this const rather than a copy of the literal.
const AzureRelationshipCypherTypePrefix = "AZURE_"

// Exported aliases of the production templates executed by
// AzureCloudResourceEdgeWriter, held by the Ifá materialized-edge family
// registry (#8358).
const (
	// CanonicalAzureCloudResourceEdgeUpsertCypherFormat is the batched Azure
	// relationship edge upsert template.
	CanonicalAzureCloudResourceEdgeUpsertCypherFormat = generic.CloudResourceSupportedEdgeUpsertCypherFormat
	// RetractAzureCloudResourceEdgesCypher is the whole-scope Azure
	// relationship edge retract template.
	RetractAzureCloudResourceEdgesCypher = generic.CloudResourceRetractEdgesCypher
	// RetractAzureCloudResourceEdgesByUIDsCypher is the ledger-anchored Azure
	// relationship edge retract template.
	RetractAzureCloudResourceEdgesByUIDsCypher = generic.CloudResourceRetractEdgesByUIDsCypher
)

const canonicalAzureRelationshipTypeManagedBy = "managed_by"

// AzureCloudResourceEdgeWriter materializes resolved azure_cloud_relationship
// facts into canonical Azure relationship edges between CloudResource nodes. It
// delegates batching, provenance stamping, grouped upserts, and sequential
// retracts to the shared parameterized GenericEdgeWriter wrapper.
type AzureCloudResourceEdgeWriter struct {
	writer *generic.CloudEdgeWriter
}

// NewAzureCloudResourceEdgeWriter returns an AzureCloudResourceEdgeWriter backed
// by the given Executor. A batchSize of 0 or less uses DefaultBatchSize.
func NewAzureCloudResourceEdgeWriter(executor sourcecypher.Executor, batchSize int) *AzureCloudResourceEdgeWriter {
	return &AzureCloudResourceEdgeWriter{
		writer: generic.NewCloudEdgeWriter(
			generic.NewGenericEdgeWriter(executor, batchSize),
			generic.CloudEdgeWriterConfig{
				Provider:            "azure",
				Phase:               canonicalPhaseAzureCloudResourceEdge,
				EntityLabel:         "AZURE_RELATIONSHIP",
				TypePrefix:          AzureRelationshipCypherTypePrefix,
				RetractCypher:       RetractAzureCloudResourceEdgesCypher,
				RetractByUIDsCypher: RetractAzureCloudResourceEdgesByUIDsCypher,
				ResolveCypherType:   canonicalAzureRelationshipCypherType,
			},
		),
	}
}

// WriteCloudResourceEdges upserts Azure relationship edges with MATCH-only
// endpoint resolution through the shared GenericEdgeWriter wrapper.
func (w *AzureCloudResourceEdgeWriter) WriteCloudResourceEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Write(ctx, CanonicalAzureCloudResourceEdgeUpsertCypherFormat, rows, scopeID, generationID, evidenceSource)
}

// RetractCloudResourceEdges removes Azure relationship edges owned by this
// reducer for the given scopes.
func (w *AzureCloudResourceEdgeWriter) RetractCloudResourceEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Retract(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractCloudResourceEdgesByUIDs removes Azure relationship edges anchored on
// source CloudResource uids from the projected-source ledger.
func (w *AzureCloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(
	ctx context.Context,
	sourceUIDs []string,
	scopeIDs []string,
	evidenceSource string,
) error {
	return w.writer.RetractByUIDs(ctx, sourceUIDs, scopeIDs, evidenceSource)
}

func canonicalAzureRelationshipCypherType(row map[string]any) (string, error) {
	prefixed, err := generic.ValidatePrefixedCloudRelationshipType(row, "azure", AzureRelationshipCypherTypePrefix)
	if err != nil {
		return "", err
	}
	if raw := row["relationship_type"].(string); raw != canonicalAzureRelationshipTypeManagedBy {
		return "", fmt.Errorf("azure relationship_type %q is not supported", raw)
	}
	return prefixed, nil
}
