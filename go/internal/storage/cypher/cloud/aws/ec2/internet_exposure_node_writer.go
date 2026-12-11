// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2

import (
	"context"
	"fmt"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const canonicalPhaseEC2InternetExposure = "ec2_internet_exposure"

const ec2InternetExposureNodeLabel = "CloudResource:EC2InternetExposure"

// CanonicalExposureSynthesisCypher synthesizes canonical exposure_tier and
// deduplicated open_internet_ports from disjoint direct (ec2_direct_*) and
// indirect (indirect_*) component properties using pure dialect-safe Cypher
// (no CALL {} correlated subquery).
const CanonicalExposureSynthesisCypher = `WITH resource,
     CASE resource.ec2_direct_exposure_tier
       WHEN 'PUBLIC-DIRECT+REACHABLE' THEN 6
       WHEN 'PUBLIC-VIA-LB+REACHABLE' THEN 5
       WHEN 'PUBLIC-VIA-LB' THEN 4
       WHEN 'PUBLIC-IP-NOT-OPEN' THEN 3
       WHEN 'PRIVATE' THEN 2
       WHEN 'UNUSED_IN_RUNTIME' THEN 1
       ELSE 0
     END AS direct_rank,
     CASE resource.indirect_exposure_tier
       WHEN 'PUBLIC-DIRECT+REACHABLE' THEN 6
       WHEN 'PUBLIC-VIA-LB+REACHABLE' THEN 5
       WHEN 'PUBLIC-VIA-LB' THEN 4
       WHEN 'PUBLIC-IP-NOT-OPEN' THEN 3
       WHEN 'PRIVATE' THEN 2
       WHEN 'UNUSED_IN_RUNTIME' THEN 1
       ELSE 0
     END AS indirect_rank
WITH resource,
     CASE
       WHEN direct_rank = 0 AND indirect_rank = 0 THEN null
       WHEN direct_rank >= indirect_rank THEN resource.ec2_direct_exposure_tier
       ELSE resource.indirect_exposure_tier
     END AS canonical_tier,
     reduce(acc = [], p IN coalesce(resource.ec2_direct_open_internet_ports, []) + coalesce(resource.indirect_open_internet_ports, []) |
       CASE WHEN p IS NULL OR p IN acc THEN acc ELSE acc + p END
     ) AS merged_ports
SET resource.exposure_tier = canonical_tier,
    resource.open_internet_ports = CASE WHEN canonical_tier IS NULL THEN null ELSE merged_ports END`

// canonicalEC2InternetExposureNodeUpsertCypher anchors with MERGE, not a bare
// MATCH. Issue #5652: on the pinned production NornicDB image
// (nornicdb-cpu-bge:v1.1.11) a bare-MATCH-anchored UNWIND SET silently drops
// its write (statement reports success; the property is never persisted).
// MERGE is not a blind substitute for this writer's never-create contract —
// WriteEC2InternetExposureNodes only ever MERGEs a uid that
// sourcecypher.FilterRowsToExistingCloudResourceUIDs already confirmed exists via a
// separate read, so MERGE always matches and never creates. See
// posture_node_existence.go and
// (#5652).
//
// Direct exposure writes only its disjoint ec2_direct_* component properties
// and synthesizes canonical exposure_tier and open_internet_ports from
// (ec2_direct_*, indirect_*) so concurrent or out-of-order direct/indirect
// writes and retracts remain rank-preserving and idempotent.
const canonicalEC2InternetExposureNodeUpsertCypher = `UNWIND $rows AS row
MERGE (resource:CloudResource {uid: row.uid})
SET resource.ec2_internet_exposure_state = row.state,
    resource.ec2_internet_exposed = row.internet_exposed,
    resource.ec2_internet_exposure_reason = row.reason,
    resource.ec2_direct_exposure_tier = CASE WHEN row.exposure_tier IS NULL OR row.exposure_tier = '' THEN null ELSE row.exposure_tier END,
    resource.ec2_direct_open_internet_ports = coalesce(row.open_internet_ports, []),
    resource.ec2_internet_exposure_scope_id = row.scope_id,
    resource.ec2_internet_exposure_generation_id = row.generation_id,
    resource.ec2_internet_exposure_evidence_source = row.evidence_source,
    resource.ec2_internet_exposure_source_fact_id = row.source_fact_id
` + CanonicalExposureSynthesisCypher

const retractEC2InternetExposureNodesCypher = `MATCH (candidate:CloudResource)
WHERE candidate.ec2_internet_exposure_scope_id IN $scope_ids
  AND candidate.ec2_internet_exposure_evidence_source = $evidence_source
WITH candidate.uid AS uid
MATCH (resource:CloudResource {uid: uid})
REMOVE resource.ec2_internet_exposure_state,
       resource.ec2_internet_exposed,
       resource.ec2_internet_exposure_reason,
       resource.ec2_direct_exposure_tier,
       resource.ec2_direct_open_internet_ports,
       resource.ec2_internet_exposure_scope_id,
       resource.ec2_internet_exposure_generation_id,
       resource.ec2_internet_exposure_evidence_source,
       resource.ec2_internet_exposure_source_fact_id
` + CanonicalExposureSynthesisCypher

// EC2InternetExposureNodeWriter writes reducer-owned EC2 internet-exposure
// properties onto already-materialized CloudResource nodes. It never creates
// CloudResource nodes: WriteEC2InternetExposureNodes reads which candidate
// uids already exist first and drops rows for uids that do not, so a missing
// uid is a no-op before the write ever runs.
type EC2InternetExposureNodeWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
}

// NewEC2InternetExposureNodeWriter returns an EC2InternetExposureNodeWriter
// backed by the given Executor and PostureExistenceReader. A batchSize of 0 or
// less uses DefaultBatchSize.
func NewEC2InternetExposureNodeWriter(executor sourcecypher.Executor, reader sourcecypher.PostureExistenceReader, batchSize int) *EC2InternetExposureNodeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &EC2InternetExposureNodeWriter{executor: executor, reader: reader, batchSize: batchSize}
}

// WriteEC2InternetExposureNodes sets reducer-owned exposure properties on
// existing EC2 CloudResource nodes. Unknown exposure rows carry
// internet_exposed=nil; Cypher treats that as property removal while preserving
// the explicit state=unknown property.
func (w *EC2InternetExposureNodeWriter) WriteEC2InternetExposureNodes(
	ctx context.Context,
	rows []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("ec2 internet exposure node writer executor is required")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		annotated = append(annotated, sourcecypher.CloneRowWith(row, map[string]any{
			"scope_id":        scopeID,
			"generation_id":   generationID,
			"evidence_source": evidenceSource,
		}))
	}

	existing, err := sourcecypher.FilterRowsToExistingCloudResourceUIDs(ctx, w.reader, annotated)
	if err != nil {
		return fmt.Errorf("ec2 internet exposure node writer: %w", err)
	}
	if len(existing) == 0 {
		return nil
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalEC2InternetExposureNodeUpsertCypher, existing, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseEC2InternetExposure
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = ec2InternetExposureNodeLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"node_properties=%s rows=%d",
			ec2InternetExposureNodeLabel,
			len(batchRows),
		)
	}

	return w.dispatch(ctx, stmts)
}

// RetractEC2InternetExposureNodes removes reducer-owned exposure properties for
// the supplied scopes. It leaves CloudResource nodes and unrelated properties in
// place.
func (w *EC2InternetExposureNodeWriter) RetractEC2InternetExposureNodes(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("ec2 internet exposure node writer executor is required")
	}

	stmt := sourcecypher.Statement{
		Operation: sourcecypher.OperationCanonicalRetract,
		Cypher:    retractEC2InternetExposureNodesCypher,
		Parameters: map[string]any{
			"scope_ids":                                  scopeIDs,
			"evidence_source":                            evidenceSource,
			sourcecypher.StatementMetadataPhaseKey:       canonicalPhaseEC2InternetExposure,
			sourcecypher.StatementMetadataEntityLabelKey: ec2InternetExposureNodeLabel,
			sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
				"node_properties=%s retract scopes=%d generation=%s",
				ec2InternetExposureNodeLabel,
				len(scopeIDs),
				generationID,
			),
		},
	}

	return w.dispatchRetract(ctx, []sourcecypher.Statement{stmt})
}

func (w *EC2InternetExposureNodeWriter) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	if ge, ok := w.executor.(sourcecypher.GroupExecutor); ok {
		if err := ge.ExecuteGroup(ctx, stmts); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
		return nil
	}
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}

// dispatchRetract runs retract statements sequentially through Execute, each in
// its own auto-commit transaction — never ExecuteGroup. On NornicDB v1.1.11 a
// retract inside a managed transaction can under-apply even as a single
// statement (#4367/#5128/#5146/#5152). RetractEC2InternetExposureNodes routes
// through this so the internet-exposure property retract is never batched with a
// sibling write via ExecuteGroup.
func (w *EC2InternetExposureNodeWriter) dispatchRetract(ctx context.Context, stmts []sourcecypher.Statement) error {
	if len(stmts) == 0 {
		return nil
	}
	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
