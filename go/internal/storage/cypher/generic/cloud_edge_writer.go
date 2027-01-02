// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package generic

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// CloudResourceEdgeUpsertCypherFormat batches provider relationship edge
// upserts between two already-materialized CloudResource nodes. Two MATCHes
// precede the MERGE so a missing endpoint produces no edge and no fabricated
// node.
const CloudResourceEdgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:%s]->(target)
SET rel.relationship_type = row.relationship_type,
    rel.target_type = row.target_type,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CloudResourceSupportedEdgeUpsertCypherFormat extends
// CloudResourceEdgeUpsertCypherFormat with rel.support_state for providers
// (GCP, Azure) whose resolved relationship rows carry provider support state.
const CloudResourceSupportedEdgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:%s]->(target)
SET rel.relationship_type = row.relationship_type,
    rel.target_type = row.target_type,
    rel.support_state = row.support_state,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CloudResourceRetractEdgesCypher removes reducer-owned dynamic cloud
// relationship edges for a set of scopes before a fresh generation reprojects
// them. It filters on the edge's own scope_id and evidence_source and deletes
// relationships only, never endpoint CloudResource nodes.
const CloudResourceRetractEdgesCypher = `MATCH (source:CloudResource)-[rel]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// CloudResourceRetractEdgesByUIDsCypher is the ledger-anchored counterpart of
// CloudResourceRetractEdgesCypher: it seeds the CloudResource.uid index via
// `WHERE source.uid IN $source_uids` instead of scanning the full
// :CloudResource label, while scoping deletes by scope_id and evidence_source.
const CloudResourceRetractEdgesByUIDsCypher = `MATCH (source:CloudResource)-[rel]->()
WHERE source.uid IN $source_uids
  AND rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

// CloudEdgeWriterConfig parameterizes CloudEdgeWriter for one cloud provider's
// dynamic prefixed CloudResource -> CloudResource edge family (AWS_, GCP_,
// AZURE_).
type CloudEdgeWriterConfig struct {
	// Provider names the cloud provider for error messages (for example "aws",
	// "gcp", or "azure").
	Provider string
	// ExecutorRequiredMessage overrides the nil-executor error message when
	// non-empty; defaults to "<Provider> cloud resource edge writer executor is required".
	ExecutorRequiredMessage string
	// Phase populates StatementMetadataPhaseKey.
	Phase string
	// EntityLabel populates StatementMetadataEntityLabelKey and summary prefixes.
	EntityLabel string
	// TypePrefix is prepended to validated relationship_type tokens by the
	// default resolver (for example "AWS_", "GCP_", "AZURE_").
	TypePrefix string
	// RetractCypher defaults to CloudResourceRetractEdgesCypher when empty.
	RetractCypher string
	// RetractByUIDsCypher defaults to CloudResourceRetractEdgesByUIDsCypher when empty.
	RetractByUIDsCypher string
	// RetractUIDBatchSize bounds $source_uids per anchored retract statement;
	// <= 0 defaults to storage/cypher.DefaultBatchSize (500).
	RetractUIDBatchSize int
	// ResolveCypherType optionally overrides default prefix + charset validation.
	ResolveCypherType func(row map[string]any) (string, error)
}

// CloudEdgeWriter is the parameterized GenericEdgeWriter wrapper shared by the
// AWS, GCP, and Azure dynamic CloudResource relationship edge writers. It
// preserves open provider-prefixed Cypher relationship types, atomic grouped
// upserts, and sequential autocommit retracts through GenericEdgeWriter's
// Executor and dispatch helpers.
type CloudEdgeWriter struct {
	edges *GenericEdgeWriter
	cfg   CloudEdgeWriterConfig
}

// NewCloudEdgeWriter wraps edges with provider-specific cloud relationship
// edge configuration.
func NewCloudEdgeWriter(edges *GenericEdgeWriter, cfg CloudEdgeWriterConfig) *CloudEdgeWriter {
	if cfg.RetractCypher == "" {
		cfg.RetractCypher = CloudResourceRetractEdgesCypher
	}
	if cfg.RetractByUIDsCypher == "" {
		cfg.RetractByUIDsCypher = CloudResourceRetractEdgesByUIDsCypher
	}
	if cfg.RetractUIDBatchSize <= 0 {
		cfg.RetractUIDBatchSize = sourcecypher.DefaultBatchSize
	}
	return &CloudEdgeWriter{edges: edges, cfg: cfg}
}

func (w *CloudEdgeWriter) executorError() error {
	if w == nil {
		return fmt.Errorf("cloud resource edge writer executor is required")
	}
	if w.cfg.ExecutorRequiredMessage != "" {
		return fmt.Errorf("%s", w.cfg.ExecutorRequiredMessage)
	}
	if w.cfg.Provider != "" {
		return fmt.Errorf("%s cloud resource edge writer executor is required", w.cfg.Provider)
	}
	return fmt.Errorf("cloud resource edge writer executor is required")
}

// ValidatePrefixedCloudRelationshipType validates row["relationship_type"] as
// a non-empty, whitespace-free [A-Za-z0-9_] token and prepends prefix.
func ValidatePrefixedCloudRelationshipType(row map[string]any, provider, prefix string) (string, error) {
	raw, ok := row["relationship_type"].(string)
	if !ok || raw == "" || raw != strings.TrimSpace(raw) {
		return "", fmt.Errorf("%s relationship_type must be a non-empty string", provider)
	}
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_' {
			continue
		}
		return "", fmt.Errorf("%s relationship_type %q contains unsupported character %q", provider, raw, ch)
	}
	return prefix + raw, nil
}

// Write upserts dynamic cloud relationship edges between
// materialized CloudResource nodes using batched MATCH-MATCH-MERGE statements
// built from upsertCypherFormat, stamping scope_id, generation_id, and
// evidence_source onto every row.
func (w *CloudEdgeWriter) Write(
	ctx context.Context,
	upsertCypherFormat string,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w == nil || w.edges == nil || w.edges.executor == nil {
		return w.executorError()
	}
	if upsertCypherFormat == "" {
		upsertCypherFormat = CloudResourceEdgeUpsertCypherFormat
	}

	grouped := make(map[string][]map[string]any)
	cypherTypes := make([]string, 0, len(rows))
	resolve := w.cfg.ResolveCypherType
	for _, row := range rows {
		var (
			cypherType string
			err        error
		)
		if resolve != nil {
			cypherType, err = resolve(row)
		} else {
			cypherType, err = ValidatePrefixedCloudRelationshipType(row, w.cfg.Provider, w.cfg.TypePrefix)
		}
		if err != nil {
			return err
		}
		cloned := make(map[string]any, len(row)+3)
		for key, value := range row {
			cloned[key] = value
		}
		cloned["scope_id"] = scopeID
		cloned["generation_id"] = generationID
		cloned["evidence_source"] = evidenceSource
		if _, exists := grouped[cypherType]; !exists {
			cypherTypes = append(cypherTypes, cypherType)
		}
		grouped[cypherType] = append(grouped[cypherType], cloned)
	}
	sort.Strings(cypherTypes)

	var stmts []sourcecypher.Statement
	for _, cypherType := range cypherTypes {
		cypher := fmt.Sprintf(upsertCypherFormat, cypherType)
		batches := sourcecypher.BuildBatchedStatements(cypher, grouped[cypherType], w.edges.batchSize)
		for index := range batches {
			batchRows := batches[index].Parameters["rows"].([]map[string]any)
			batches[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = w.cfg.Phase
			batches[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = w.cfg.EntityLabel
			batches[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
				"edge=%s type=%s rows=%d",
				w.cfg.EntityLabel,
				cypherType,
				len(batchRows),
			)
		}
		stmts = append(stmts, batches...)
	}

	return dispatchUpsert(ctx, w.edges.executor, stmts)
}

// Retract removes reducer-owned cloud relationship edges for
// scopeIDs, dispatching sequentially via Execute (never ExecuteGroup).
func (w *CloudEdgeWriter) Retract(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w == nil || w.edges == nil || w.edges.executor == nil {
		return w.executorError()
	}

	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    w.cfg.RetractCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       w.cfg.Phase,
			sourcecypher.StatementMetadataEntityLabelKey: w.cfg.EntityLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"edge=%s retract scopes=%d generation=%s",
				w.cfg.EntityLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}

	return dispatchRetract(ctx, w.edges.executor, []sourcecypher.Statement{stmt})
}

// RetractByUIDs removes reducer-owned cloud relationship
// edges anchored on source CloudResource uids, chunked by RetractUIDBatchSize
// and dispatched sequentially via Execute (never ExecuteGroup).
func (w *CloudEdgeWriter) RetractByUIDs(
	ctx context.Context,
	sourceUIDs []string,
	scopeIDs []string,
	evidenceSource string,
) error {
	if len(sourceUIDs) == 0 {
		return nil
	}
	if w == nil || w.edges == nil || w.edges.executor == nil {
		return w.executorError()
	}

	batches := sourcecypher.ChunkStrings(sourceUIDs, w.cfg.RetractUIDBatchSize)
	stmts := make([]sourcecypher.Statement, 0, len(batches))
	for _, batch := range batches {
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    w.cfg.RetractByUIDsCypher,
			Parameters: map[string]any{
				"source_uids":                          batch,
				"scope_ids":                            scopeIDs,
				"evidence_source":                      evidenceSource,
				sourcecypher.StatementMetadataPhaseKey: w.cfg.Phase,
				sourcecypher.StatementMetadataEntityLabelKey: w.cfg.EntityLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s retract_by_uids scopes=%d uids=%d",
					w.cfg.EntityLabel,
					len(scopeIDs),
					len(batch),
				),
			},
		})
	}
	return dispatchRetract(ctx, w.edges.executor, stmts)
}
