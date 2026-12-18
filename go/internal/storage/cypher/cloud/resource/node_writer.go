// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package resource

import (
	"context"
	"fmt"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
	"github.com/eshu-hq/eshu/go/internal/storage/cypher/infra/search"
)

// canonicalPhaseCloudResource names the AWS CloudResource node materialization
// phase for grouped-backend statement metadata and diagnostics.
const canonicalPhaseCloudResource = "cloud_resource"

// baseCloudResourceUpsertCypher batches CloudResource node upserts. MERGE
// is on the stable uid identity only; mutable properties are SET separately so
// duplicate input rows and reducer retries converge on one node rather than
// fabricating or duplicating graph state.
//
// scope_id is the source collector scope of the row's fact (#12427), which
// the scoped topology grant admits a CloudResource by. The CASE keeps the
// node's existing scope_id when a row carries none, so a replayed or partial
// row never erases it; a non-empty value replaces it. Row builders stamp it
// before the #5007 owner gate, which writes only the winning contributor's
// own row, so the node's scope_id is the deterministic winner's scope.
//
// The shape mirrors the proven
// TerraformResource canonical writer so it engages the same NornicDB
// schema-backed uid lookup and Neo4j planner path.
const baseCloudResourceUpsertCypher = `UNWIND $rows AS row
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
    r.service_anchor_status = row.service_anchor_status,
    r.service_anchor_source = row.service_anchor_source,
    r.service_anchor_reason = row.service_anchor_reason,
    r.service_anchor_names = row.service_anchor_names,
    r.service_anchor_name_tokens = row.service_anchor_name_tokens,
    r.workload_id = row.workload_id,
    r.service_name = row.service_name,
    r.running_image_ref = row.running_image_ref,
    r.running_image_digest = row.running_image_digest,
    r.source_fact_id = row.source_fact_id,
    r.stable_fact_key = row.stable_fact_key,
    r.source_system = row.source_system,
    r.source_record_id = row.source_record_id,
    r.source_confidence = row.source_confidence,
    r.collector_kind = row.collector_kind,
    r.scope_id = CASE WHEN coalesce(row.scope_id, '') = '' THEN r.scope_id ELSE row.scope_id END,
    r.evidence_source = row.evidence_source`

// canonicalCloudResourceUpsertCypher is the statement WriteCloudResourceNodes
// actually executes: baseCloudResourceUpsertCypher plus
// teethCloudResourceUpsertExtraSet, which is the empty string in every
// normal build (node_writer_teeth_off.go) and exactly one
// extra SET clause under the ifadeterminismteeth build tag
// (node_writer_teeth.go) — see that file's doc for why. Both
// operands are untyped string constants, so this concatenation is itself a
// compile-time constant; no normal build pays a runtime cost for the split.
const canonicalCloudResourceUpsertCypher = baseCloudResourceUpsertCypher + teethCloudResourceUpsertExtraSet

// cloudResourceRowKeyDefault pairs one row.<key> reference
// baseCloudResourceUpsertCypher's SET clause reads with its typed zero value.
type cloudResourceRowKeyDefault struct {
	key   string
	value any
}

// cloudResourceRowKeyDefaults is the single authoritative list of every
// row.<key> reference baseCloudResourceUpsertCypher's SET clause reads
// (excluding "uid", the MERGE identity every caller must already supply, and
// "evidence_source", which WriteCloudResourceNodes itself always injects
// below). WriteCloudResourceNodes uses it to default-fill any key a caller's
// row map omits — issue #5714/#5055's shared-writer backstop (Option A,
// chosen over an in-Cypher `coalesce` rewrite after both were measured live
// against the pinned NornicDB image: see
// (#5714)).
//
// Every present-and-set CloudResource row builder (AWS, Azure, GCP) already
// supplies all of these keys explicitly (the #4995/#5450/#5714 precedent), so
// this defaulting is normally a no-op; it exists so a FUTURE row builder that
// forgets one cannot reproduce the class of bug this issue fixed. The pinned
// NornicDB backend does not evaluate a key MISSING from one row of a
// heterogeneous UNWIND $rows batch as null in a SET clause — it persists a
// stringified representation of the row expression instead (e.g.
// "row.workload_id", a non-empty string a query/join consumer would treat as
// real data).
//
// A fixed-order slice, not a map: WriteCloudResourceNodes runs this over
// every row in a batch (up to DefaultBatchSize), and ranging a Go map costs
// measurably more per entry than a slice (hashing plus randomized iteration
// order) for no benefit here — see the Performance Evidence note in
// go/internal/storage/cypher/README.md. Keep this slice in lockstep with
// baseCloudResourceUpsertCypher's SET clause:
// TestCloudResourceRowKeyDefaultsCoversEverySetKey fails the build if a SET
// key has no matching default (or vice versa).
var cloudResourceRowKeyDefaults = []cloudResourceRowKeyDefault{
	{"arn", ""},
	{"resource_id", ""},
	{"resource_type", ""},
	{"name", ""},
	{"state", ""},
	{"account_id", ""},
	{"region", ""},
	{"service_kind", ""},
	{"correlation_anchors", []string{}},
	{"service_anchor_status", ""},
	{"service_anchor_source", ""},
	{"service_anchor_reason", ""},
	{"service_anchor_names", []string{}},
	{"service_anchor_name_tokens", ""},
	{"workload_id", ""},
	{"service_name", ""},
	{"running_image_ref", ""},
	{"running_image_digest", ""},
	{"source_fact_id", ""},
	{"stable_fact_key", ""},
	{"source_system", ""},
	{"source_record_id", ""},
	{"source_confidence", ""},
	{"collector_kind", ""},
	{"scope_id", ""},
}

// defaultFillCloudResourceRow ensures every key cloudResourceRowKeyDefaults
// names is present on row, filling any missing key with its typed zero value.
// A key row already carries (even if empty/zero-valued) is left untouched —
// this only fills OMITTED keys, never overwrites a caller-supplied value.
func defaultFillCloudResourceRow(row map[string]any) {
	for _, d := range cloudResourceRowKeyDefaults {
		if _, present := row[d.key]; !present {
			row[d.key] = d.value
		}
	}
	if raw, ok := row["scope_id"].(string); ok {
		row["scope_id"] = strings.TrimSpace(raw)
	}
}

// canonicalCloudResourceRetractCypher deletes CloudResource nodes for the
// #6887 generation-diff retract. MATCH anchors on the stable uid identity
// only — never a bare-label scan (a bare-label DETACH DELETE costs a
// whole-store scan on NornicDB even with zero matches, #6822) — and carries
// no evidence_source predicate: the caller (graphowner Gate) already proved
// via the global PG live-check that no family admits the uid, and predicating
// on last-writer evidence_source would strand nodes a sibling family
// rewrote. The statement is intentionally NOT marked for the bounded-drain
// rewrite: UNWIND batching already bounds every execution to batchSize point
// lookups, and the drain rewrite's ORDER BY elementId would add a sort over
// them for no benefit.
const canonicalCloudResourceRetractCypher = `UNWIND $rows AS row
MATCH (n:CloudResource {uid: row.uid})
DETACH DELETE n`

// CloudResourceNodeWriter materializes aws_resource facts into canonical
// CloudResource graph nodes. It satisfies the reducer-owned
// CloudResourceNodeWriter consumer interface and writes through the
// backend-neutral Executor seam.
type CloudResourceNodeWriter struct {
	executor  sourcecypher.Executor
	batchSize int
	// searchKey decides whether the upsert appends the #7245 infra search key
	// clause.
	searchKey search.Dialect
}

// NewCloudResourceNodeWriter returns a CloudResourceNodeWriter backed by the
// given Executor. A batchSize of 0 or less uses DefaultBatchSize (500).
//
// It emits the default Neo4j-keyed shape (search.On), for tests and fixtures;
// production wiring must use NewCloudResourceNodeWriterWithDialect.
func NewCloudResourceNodeWriter(executor sourcecypher.Executor, batchSize int) *CloudResourceNodeWriter {
	return newCloudResourceNodeWriter(executor, batchSize, search.On)
}

// NewCloudResourceNodeWriterWithDialect returns a CloudResourceNodeWriter
// whose upsert follows searchKey: search.On (Neo4j) appends the infra search
// key clause, search.Off (NornicDB) emits the statement byte for byte as
// before the key existed. It panics on an invalid dialect.
func NewCloudResourceNodeWriterWithDialect(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *CloudResourceNodeWriter {
	search.MustDialect(searchKey, "NewCloudResourceNodeWriterWithDialect")
	return newCloudResourceNodeWriter(executor, batchSize, searchKey)
}

func newCloudResourceNodeWriter(executor sourcecypher.Executor, batchSize int, searchKey search.Dialect) *CloudResourceNodeWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &CloudResourceNodeWriter{executor: executor, batchSize: batchSize, searchKey: searchKey}
}

// WriteCloudResourceNodes upserts CloudResource nodes for the given rows using
// batched UNWIND statements. When the executor implements GroupExecutor all
// batches are dispatched in a single atomic transaction; otherwise they run
// sequentially. The write is idempotent: the same uid converges on one node
// across batches, retries, and generations.
func (w *CloudResourceNodeWriter) WriteCloudResourceNodes(
	ctx context.Context,
	rows []map[string]any,
	evidenceSource string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud resource node writer executor is required")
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
		defaultFillCloudResourceRow(cloned)
		annotated = append(annotated, cloned)
	}

	stmts := sourcecypher.BuildBatchedStatements(
		search.Statement(w.searchKey, "CloudResource", "r", canonicalCloudResourceUpsertCypher),
		annotated,
		w.batchSize,
	)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalUpsert
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseCloudResource
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = "CloudResource"
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"label=CloudResource rows=%d",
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

// RetractCloudResourceNodes deletes the CloudResource nodes for the given
// uids in input order using batched UNWIND statements. The caller MUST have
// proved every uid dead across all scopes (the graphowner Gate's global PG
// live-check): the delete is unconditional once issued. Statements run
// sequentially through Execute, never ExecuteGroup — on NornicDB a retract
// inside a managed transaction can under-apply even as a single statement
// (#4367/#5128/#5146/#5152).
func (w *CloudResourceNodeWriter) RetractCloudResourceNodes(
	ctx context.Context,
	uids []string,
	evidenceSource string,
) error {
	if len(uids) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud resource node writer executor is required")
	}

	rows := make([]map[string]any, 0, len(uids))
	for _, uid := range uids {
		rows = append(rows, map[string]any{"uid": uid})
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalCloudResourceRetractCypher, rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Operation = sourcecypher.OperationCanonicalRetract
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = canonicalPhaseCloudResource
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
