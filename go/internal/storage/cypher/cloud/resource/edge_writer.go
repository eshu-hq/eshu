// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resource

import (
	"context"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/generic"
)

// canonicalPhaseCloudResourceEdge names the AWS relationship edge projection
// phase for grouped-backend statement metadata and diagnostics.
const canonicalPhaseCloudResourceEdge = "cloud_resource_edge"

// AWSRelationshipCypherTypePrefix is the relationship-type prefix every AWS
// cloud-resource edge type carries: canonicalAWSRelationshipCypherType
// prepends it to the per-row relationship_type token. The Ifá
// predicate-scoped family registry (#8358) holds this const rather than a
// copy of the literal, so the prefix the gate scans for can never drift from
// the prefix this writer emits.
const AWSRelationshipCypherTypePrefix = "AWS_"

// Exported aliases of the production templates executed by
// CloudResourceEdgeWriter, held by the Ifá materialized-edge family registry
// so its drift guards read the executed Cypher rather than a copy (#8358).
const (
	// CanonicalCloudResourceEdgeUpsertCypherFormat is the batched AWS
	// relationship edge upsert template.
	CanonicalCloudResourceEdgeUpsertCypherFormat = generic.CloudResourceEdgeUpsertCypherFormat
	// RetractCloudResourceEdgesCypher is the whole-scope AWS relationship edge
	// retract template.
	RetractCloudResourceEdgesCypher = generic.CloudResourceRetractEdgesCypher
	// RetractCloudResourceEdgesByUIDsCypher is the ledger-anchored AWS
	// relationship edge retract template.
	RetractCloudResourceEdgesByUIDsCypher = generic.CloudResourceRetractEdgesByUIDsCypher
)

// CloudResourceEdgeWriter materializes resolved aws_relationship facts into
// canonical AWS relationship edges between CloudResource nodes. It delegates
// batching, provenance stamping, grouped upserts, and sequential retracts to
// the shared parameterized GenericEdgeWriter wrapper.
type CloudResourceEdgeWriter struct {
	writer *generic.CloudEdgeWriter
}

// NewCloudResourceEdgeWriter returns a CloudResourceEdgeWriter backed by the
// given Executor. A batchSize of 0 or less uses DefaultBatchSize (500).
func NewCloudResourceEdgeWriter(executor sourcecypher.Executor, batchSize int) *CloudResourceEdgeWriter {
	return &CloudResourceEdgeWriter{
		writer: generic.NewCloudEdgeWriter(
			generic.NewGenericEdgeWriter(executor, batchSize),
			generic.CloudEdgeWriterConfig{
				Provider:                "aws",
				ExecutorRequiredMessage: "cloud resource edge writer executor is required",
				Phase:                   canonicalPhaseCloudResourceEdge,
				EntityLabel:             "AWS_RELATIONSHIP",
				TypePrefix:              AWSRelationshipCypherTypePrefix,
				RetractCypher:           RetractCloudResourceEdgesCypher,
				RetractByUIDsCypher:     RetractCloudResourceEdgesByUIDsCypher,
				ResolveCypherType:       canonicalAWSRelationshipCypherType,
			},
		),
	}
}

// WriteCloudResourceEdges upserts AWS relationship edges for the given resolved
// rows using batched MATCH-MATCH-MERGE statements through the shared
// GenericEdgeWriter wrapper.
func (w *CloudResourceEdgeWriter) WriteCloudResourceEdges(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Write(ctx, CanonicalCloudResourceEdgeUpsertCypherFormat, rows, scopeID, generationID, evidenceSource)
}

// RetractCloudResourceEdges removes this reducer's AWS relationship edges for
// the given scopes before a fresh generation reprojects them.
func (w *CloudResourceEdgeWriter) RetractCloudResourceEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	return w.writer.Retract(ctx, scopeIDs, generationID, evidenceSource)
}

// RetractCloudResourceEdgesByUIDs removes this reducer's AWS relationship
// edges anchored on source CloudResource uids from the projected-source ledger.
func (w *CloudResourceEdgeWriter) RetractCloudResourceEdgesByUIDs(
	ctx context.Context,
	sourceUIDs []string,
	scopeIDs []string,
	evidenceSource string,
) error {
	return w.writer.RetractByUIDs(ctx, sourceUIDs, scopeIDs, evidenceSource)
}

func canonicalAWSRelationshipCypherType(row map[string]any) (string, error) {
	prefixed, err := generic.ValidatePrefixedCloudRelationshipType(row, "aws", AWSRelationshipCypherTypePrefix)
	if err != nil {
		return "", err
	}
	if row["relationship_type"] == "ecs_task_runs_on_ec2_instance" {
		if targetType, _ := row["target_type"].(string); strings.EqualFold(strings.TrimSpace(targetType), "aws_ec2_instance") {
			return string(edgetype.RunsOn), nil
		}
	}
	return prefixed, nil
}
