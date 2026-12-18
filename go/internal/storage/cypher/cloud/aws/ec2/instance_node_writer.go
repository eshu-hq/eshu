// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package ec2

import (
	"context"
	"fmt"
	"strings"

	awsv1 "github.com/eshu-hq/eshu-sdk/factschema/aws/v1"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// canonicalPhaseEC2Instance names the EC2 instance CloudResource node
// materialization phase for grouped-backend statement metadata and diagnostics.
const canonicalPhaseEC2Instance = "ec2_instance"

// canonicalEC2InstanceUpsertCypher batches EC2 instance CloudResource node
// upserts. MERGE is on the stable uid identity only; mutable properties are SET
// separately so duplicate input rows and reducer retries converge on one node
// rather than fabricating or duplicating graph state. The shape mirrors the
// proven CloudResource canonical writer (the node IS a CloudResource keyed by the
// same cloud_resource_uid identity) so it engages the same NornicDB schema-backed
// uid lookup, the same cloud_resource_uid_unique constraint, and the same Neo4j
// planner path. The only difference from canonicalCloudResourceUpsertCypher is
// the ten derived posture properties; they are SET, never part of the identity.
// scope_id follows the same non-clobbering CASE as the shared writer (#12427):
// a row with no scope_id keeps the node's existing one.
//
// The node carries metadata-only safe identifiers plus derived posture
// booleans/scalars. It NEVER carries user-data content (only the user_data_present
// boolean), the raw public IP, per-volume block-device maps, or any other
// instance payload. instance_profile_arn rides as a property here; the
// USES_PROFILE edge that consumes it is a later gated slice (#1146 PR-B).
const canonicalEC2InstanceUpsertCypher = `UNWIND $rows AS row
MERGE (r:CloudResource {uid: row.uid})
SET r.id = row.uid,
    r.arn = row.arn,
    r.resource_id = row.resource_id,
    r.resource_type = row.resource_type,
    r.name = row.name,
    r.state = row.state,
    r.account_id = row.account_id,
    r.region = row.region,
    r.service_kind = row.service_kind,
    r.correlation_anchors = row.correlation_anchors,
    r.imds_v2_required = row.imds_v2_required,
    r.imds_http_endpoint = row.imds_http_endpoint,
    r.imds_http_put_hop_limit = row.imds_http_put_hop_limit,
    r.user_data_present = row.user_data_present,
    r.detailed_monitoring_enabled = row.detailed_monitoring_enabled,
    r.ebs_optimized = row.ebs_optimized,
    r.public_ip_associated = row.public_ip_associated,
    r.instance_profile_arn = row.instance_profile_arn,
    r.tenancy = row.tenancy,
    r.nitro_enclave_enabled = row.nitro_enclave_enabled,
    r.source_fact_id = row.source_fact_id,
    r.stable_fact_key = row.stable_fact_key,
    r.source_system = row.source_system,
    r.source_record_id = row.source_record_id,
    r.source_confidence = row.source_confidence,
    r.collector_kind = row.collector_kind,
    r.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN r.scope_id ELSE row.scope_id END,
    r.evidence_source = row.evidence_source`

// canonicalEC2InstanceRetractCypher deletes EC2 instance CloudResource nodes
// for the #6887 generation-diff retract. It is the same uid-anchored
// MATCH-plus-DETACH-DELETE shape as canonicalCloudResourceRetractCypher:
// EC2 nodes share the cloud_resource_uid keyspace, the
// cloud_resource_uid_unique constraint, and the nornicdb lookup index, so one
// anchored shape serves both families with point lookups (never a bare-label
// scan, #6822) and no evidence_source predicate (the caller already proved no
// family admits the uid). Not marked for the bounded-drain rewrite: UNWIND
// batching already bounds every execution.
const canonicalEC2InstanceRetractCypher = `UNWIND $rows AS row
MATCH (n:CloudResource {uid: row.uid})
DETACH DELETE n`

// EC2InstanceNodeWriter materializes ec2_instance_posture facts into canonical
// :CloudResource graph nodes on the existing cloud_resource_uid keyspace. It
// satisfies the reducer-owned EC2InstanceNodeWriter consumer interface and writes
// through the backend-neutral Executor seam. EC2 instances are deliberately NOT
// emitted as aws_resource inventory facts by the scanner, so this writer is the
// only path that materializes an instance as a node; it never collides with the
// #805 aws_resource node writer on the same uid for the same instance.
type EC2InstanceNodeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
	// searchKey decides whether the upsert appends the #7245 infra search key
	// clause.
	searchKey search.Dialect
}

// NewEC2InstanceNodeWriter returns an EC2InstanceNodeWriter backed by the given
// Executor. A batchSize of 0 or less uses DefaultBatchSize (500).
//
// It emits the default Neo4j-keyed shape (search.On), for tests and fixtures;
// production wiring must use NewEC2InstanceNodeWriterWithDialect.
func NewEC2InstanceNodeWriter(executor sourcecypher.Executor, batchSize int) *EC2InstanceNodeWriter {
	return newEC2InstanceNodeWriter(executor, batchSize, search.On)
}

// NewEC2InstanceNodeWriterWithDialect returns an EC2InstanceNodeWriter whose
// upsert follows searchKey: search.On (Neo4j) appends the infra search key
// clause, search.Off (NornicDB) emits the statement byte for byte as before
// the key existed. It panics on an invalid dialect.
func NewEC2InstanceNodeWriterWithDialect(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *EC2InstanceNodeWriter {
	search.MustDialect(searchKey, "NewEC2InstanceNodeWriterWithDialect")
	return newEC2InstanceNodeWriter(executor, batchSize, searchKey)
}

func newEC2InstanceNodeWriter(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *EC2InstanceNodeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &EC2InstanceNodeWriter{executor: executor, batchSize: batchSize, searchKey: searchKey}
}

// WriteEC2InstanceNodes upserts EC2 instance CloudResource nodes for the given
// rows using batched UNWIND statements. When the executor implements
// GroupExecutor all batches are dispatched in a single atomic transaction;
// otherwise they run sequentially. The write is idempotent: the same uid
// converges on one node across batches, retries, and generations.
func (w *EC2InstanceNodeWriter) WriteEC2InstanceNodes(
	ctx context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("ec2 instance node writer executor is required")
	}

	annotated := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		cloned := make(map[string]any, len(row)+1)
		for key, value := range row {
			if key == "attributes" {
				// #12976: winning_row->'attributes' is a Postgres owner-ledger
				// map; Neo4j/NornicDB nodes do not store nested map properties.
				continue
			}
			cloned[key] = value
		}
		cloned["evidence_source"] = evidenceSource
		// A row without scope_id would reach a heterogeneous UNWIND batch
		// with the key missing; fill it with "" so the CASE in the SET keeps
		// the node's existing scope_id (#12427, the #5714 missing-key class).
		if raw, ok := cloned["scope_id"]; !ok {
			cloned["scope_id"] = ""
		} else if str, isStr := raw.(string); isStr {
			cloned["scope_id"] = strings.TrimSpace(str)
		}
		annotated = append(annotated, cloned)
	}

	stmts := sourcecypher.BuildBatchedStatements(
		search.Statement(w.searchKey, "CloudResource", "r", canonicalEC2InstanceUpsertCypher),
		annotated,
		w.batchSize,
	)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseEC2Instance
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = "CloudResource"
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=CloudResource resource_type=%s rows=%d",
			awsv1.ResourceTypeEC2Instance,
			len(batchRows),
		)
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

// RetractEC2InstanceNodes deletes the EC2 instance CloudResource nodes for
// the given uids in input order using batched UNWIND statements. The caller
// MUST have proved every uid dead across all scopes (the graphowner Gate's
// global PG live-check over the ec2_instance_posture family): the delete is
// unconditional once issued. Statements run sequentially through Execute,
// never ExecuteGroup — on NornicDB a retract inside a managed transaction can
// under-apply even as a single statement (#4367/#5128/#5146/#5152).
func (w *EC2InstanceNodeWriter) RetractEC2InstanceNodes(
	ctx context.Context,
	uids []string,
	evidenceSource string,
) error {
	if len(uids) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("ec2 instance node writer executor is required")
	}

	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, map[string]any{"uid": uid})
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalEC2InstanceRetractCypher, rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalRetract
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseEC2Instance
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = "CloudResource"
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=CloudResource retract rows=%d evidence_source=%s",
			len(batchRows),
			evidenceSource,
		)
	}

	for _, stmt := range stmts {
		if err := w.executor.Execute(ctx, stmt); err != nil {
			return sourcecypher.WrapRetryableNeo4jError(err)
		}
	}
	return nil
}
