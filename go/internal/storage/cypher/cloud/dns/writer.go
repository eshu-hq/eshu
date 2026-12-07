// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package dns

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// Phase identifies the multi-cloud DNS record projection phase in statement metadata.
	Phase = "cloud_dns_record"

	// EvidenceSource stamps nodes and edges owned by the DNS record materializer so
	// scoped retracts never disturb other canonical writers.
	EvidenceSource = "reducer/cloud-dns"

	// DNSRecordLabel names the canonical Neo4j label for cloud DNS records.
	DNSRecordLabel = "DNSRecord"

	dnsEdgeMetadataLabel = "IN_ZONE|ROUTES_TO"
)

const (
	// CanonicalDNSRecordNodeUpsertCypher upserts canonical :DNSRecord nodes keyed by uid.
	CanonicalDNSRecordNodeUpsertCypher = canonicalDNSRecordNodeUpsertCypher
	// CanonicalDNSRecordEdgeUpsertCypherFormat is the MATCH-MATCH-MERGE edge upsert template
	// held by the cloud_dns multi-type direct materialized-edge family.
	CanonicalDNSRecordEdgeUpsertCypherFormat = canonicalDNSRecordEdgeUpsertCypherFormat
	// RetractDNSRecordEdgesCypher retracts all cloud_dns edges for scope_ids owned by evidence_source.
	RetractDNSRecordEdgesCypher = retractDNSRecordEdgesCypher
	// RetractStaleDNSRecordEdgesCypher retracts prior-generation cloud_dns edges for one scope_id.
	RetractStaleDNSRecordEdgesCypher = retractStaleDNSRecordEdgesCypher
	// RetractDNSRecordEdgesByUIDsCypher retracts cloud_dns edges for specific :DNSRecord uids.
	RetractDNSRecordEdgesByUIDsCypher = retractDNSRecordEdgesByUIDsCypher
	// RetractStaleDNSRecordNodesCypher detach-deletes prior-generation :DNSRecord nodes for one scope_id.
	RetractStaleDNSRecordNodesCypher = retractStaleDNSRecordNodesCypher
	// RetractScopeDNSRecordNodesCypher detach-deletes all :DNSRecord nodes for scope_ids owned by evidence_source.
	RetractScopeDNSRecordNodesCypher = retractScopeDNSRecordNodesCypher
)

var dnsRelationshipTypeDescriptions = map[string]string{
	string(edgetype.InZone):   "DNS record to hosting cloud zone edge (Writer in cloud/dns/writer.go)",
	string(edgetype.RoutesTo): "Exact-only DNS record routing edge to target CloudResource (Writer in cloud/dns/writer.go)",
}

var dnsRelationshipVocabulary = map[string]struct{}{
	string(edgetype.InZone):   {},
	string(edgetype.RoutesTo): {},
}

// DNSRelationshipTypes returns the closed set of graph relationship types the
// cloud DNS writer can emit.
func DNSRelationshipTypes() map[string]string {
	out := make(map[string]string, len(dnsRelationshipTypeDescriptions))
	for relType, desc := range dnsRelationshipTypeDescriptions {
		out[relType] = desc
	}
	return out
}

const canonicalDNSRecordNodeUpsertCypher = `UNWIND $rows AS row
MERGE (d:DNSRecord {uid: row.uid})
SET d.id = row.uid,
    d.provider = row.provider,
    d.account_id = row.account_id,
    d.region = row.region,
    d.hosted_zone_id = row.hosted_zone_id,
    d.hosted_zone_name = row.hosted_zone_name,
    d.name = row.record_name,
    d.record_name = row.record_name,
    d.normalized_record_name = row.normalized_record_name,
    d.record_type = row.record_type,
    d.ttl = row.ttl,
    d.targets = row.targets,
    d.alias_target_dns_name = row.alias_target_dns_name,
    d.alias_target_hosted_zone_id = row.alias_target_hosted_zone_id,
    d.target_cloud_resource_uid = row.target_cloud_resource_uid,
    d.zone_cloud_resource_uid = row.zone_cloud_resource_uid,
    d.is_fingerprinted = row.is_fingerprinted,
    d.owning_repo_id = row.owning_repo_id,
    d.scope_id = row.scope_id,
    d.generation_id = row.generation_id,
    d.evidence_source = row.evidence_source`

const canonicalDNSRecordEdgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:DNSRecord {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:%s]->(target)
SET rel.provider = row.provider,
    rel.account_id = row.account_id,
    rel.resolution_mode = row.resolution_mode,
    rel.scope_id = row.scope_id,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

const retractDNSRecordEdgesCypher = `MATCH (d:DNSRecord)
WHERE d.scope_id IN $scope_ids
CALL {
  WITH d
  WITH d
  MATCH (d)-[rel:IN_ZONE|ROUTES_TO]->(:CloudResource)
  WHERE rel.scope_id IN $scope_ids
    AND rel.evidence_source = $evidence_source
  DELETE rel
}`

const retractStaleDNSRecordEdgesCypher = `MATCH (d:DNSRecord)
WHERE d.scope_id = $scope_id
CALL {
  WITH d
  WITH d
  MATCH (d)-[rel:IN_ZONE|ROUTES_TO]->(:CloudResource)
  WHERE rel.scope_id = $scope_id
    AND rel.evidence_source = $evidence_source
    AND coalesce(rel.generation_id, '') <> $generation_id
  DELETE rel
}`

const retractDNSRecordEdgesByUIDsCypher = `MATCH (d:DNSRecord)
WHERE d.uid IN $uids
CALL {
  WITH d
  WITH d
  MATCH (d)-[rel:IN_ZONE|ROUTES_TO]->(:CloudResource)
  WHERE rel.scope_id IN $scope_ids
    AND rel.evidence_source = $evidence_source
  DELETE rel
}`

const retractStaleDNSRecordNodesCypher = `MATCH (d:DNSRecord)
WHERE d.scope_id = $scope_id
CALL {
  WITH d
  WITH d
  WHERE d.evidence_source = $evidence_source
    AND coalesce(d.generation_id, '') <> $generation_id
  DETACH DELETE d
}`

const retractScopeDNSRecordNodesCypher = `MATCH (d:DNSRecord)
WHERE d.scope_id IN $scope_ids
CALL {
  WITH d
  WITH d
  WHERE d.evidence_source = $evidence_source
  DETACH DELETE d
}`

// Writer persists and retracts canonical :DNSRecord nodes and edges via Cypher Executor.
type Writer struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewWriter constructs a DNS record Cypher writer using DefaultBatchSize when batchSize <= 0.
func NewWriter(executor sourcecypher.Executor, batchSize int) *Writer {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &Writer{executor: executor, batchSize: batchSize}
}

// WriteDNSRecordNodes upserts canonical :DNSRecord nodes tagged with scopeID, generationID, and evidenceSource.
func (w *Writer) WriteDNSRecordNodes(
	ctx context.Context,
	nodes []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(nodes) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("dns record writer executor is required")
	}

	rows := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		uid, _ := n["uid"].(string)
		if uid == "" {
			return fmt.Errorf("dns node requires non-empty uid")
		}
		row := maps.Clone(n)
		row["scope_id"] = scopeID
		row["generation_id"] = generationID
		row["evidence_source"] = evidenceSource
		if targets, ok := row["targets"].([]string); !ok || targets == nil {
			row["targets"] = []string{}
		} else {
			row["targets"] = slices.Clone(targets)
		}
		rows = append(rows, row)
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalDNSRecordNodeUpsertCypher, rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = DNSRecordLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"node=%s rows=%d", DNSRecordLabel, len(batchRows),
		)
	}
	return w.dispatch(ctx, stmts)
}

// WriteDNSRecordEdges upserts closed-vocabulary IN_ZONE and ROUTES_TO edges via MATCH-MATCH-MERGE.
func (w *Writer) WriteDNSRecordEdges(
	ctx context.Context,
	edges []map[string]any,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if len(edges) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("dns record writer executor is required")
	}

	grouped := make(map[string][]map[string]any, len(dnsRelationshipVocabulary))
	for _, edge := range edges {
		relType, _ := edge["relationship_type"].(string)
		if _, ok := dnsRelationshipVocabulary[relType]; !ok {
			return fmt.Errorf("unsupported cloud dns relationship_type %q", relType)
		}
		sourceUID, _ := edge["source_uid"].(string)
		targetUID, _ := edge["target_uid"].(string)
		if sourceUID == "" || targetUID == "" {
			return fmt.Errorf("dns edge %s requires non-empty source_uid and target_uid", relType)
		}
		row := maps.Clone(edge)
		row["scope_id"] = scopeID
		row["generation_id"] = generationID
		row["evidence_source"] = evidenceSource
		grouped[relType] = append(grouped[relType], row)
	}

	relTypes := make([]string, 0, len(grouped))
	for relType := range grouped {
		relTypes = append(relTypes, relType)
	}
	sort.Strings(relTypes)

	stmts := make([]sourcecypher.Statement, 0, len(relTypes))
	for _, relType := range relTypes {
		cypher := fmt.Sprintf(canonicalDNSRecordEdgeUpsertCypherFormat, relType)
		batchStmts := sourcecypher.BuildBatchedStatements(cypher, grouped[relType], w.batchSize)
		for index := range batchStmts {
			batchRows := batchStmts[index].Parameters["rows"].([]map[string]any)
			batchStmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
			batchStmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = relType
			batchStmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
				"edge=%s rows=%d", relType, len(batchRows),
			)
		}
		stmts = append(stmts, batchStmts...)
	}
	return w.dispatch(ctx, stmts)
}

// RetractStaleDNSRecordEdges deletes IN_ZONE and ROUTES_TO edges in scopeID owned by
// evidenceSource from prior generations via sequential Execute.
func (w *Writer) RetractStaleDNSRecordEdges(
	ctx context.Context,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if scopeID == "" {
		return nil
	}
	return w.executeRetract(ctx, retractStaleDNSRecordEdgesCypher, dnsEdgeMetadataLabel, map[string]any{
		"scope_id":        scopeID,
		"generation_id":   generationID,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("edge=%s retract_stale scope=%s generation=%s", dnsEdgeMetadataLabel, scopeID, generationID))
}

// RetractStaleDNSRecordNodes detach-deletes prior-generation :DNSRecord nodes in scopeID
// owned by evidenceSource via sequential Execute.
func (w *Writer) RetractStaleDNSRecordNodes(
	ctx context.Context,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if scopeID == "" {
		return nil
	}
	return w.executeRetract(ctx, retractStaleDNSRecordNodesCypher, DNSRecordLabel, map[string]any{
		"scope_id":        scopeID,
		"generation_id":   generationID,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("node=%s retract_stale scope=%s generation=%s", DNSRecordLabel, scopeID, generationID))
}

// RetractDNSRecordEdges deletes all IN_ZONE and ROUTES_TO edges for scopeIDs owned by
// evidenceSource via sequential Execute.
func (w *Writer) RetractDNSRecordEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	return w.executeRetract(ctx, retractDNSRecordEdgesCypher, dnsEdgeMetadataLabel, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("edge=%s retract scopes=%d generation=%s", dnsEdgeMetadataLabel, len(scopeIDs), generationID))
}

// RetractDNSRecordEdgesByUIDs deletes IN_ZONE and ROUTES_TO edges for the given :DNSRecord uids.
func (w *Writer) RetractDNSRecordEdgesByUIDs(
	ctx context.Context,
	scopeIDs []string,
	uids []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 || len(uids) == 0 {
		return nil
	}
	for start := 0; start < len(uids); start += w.batchSize {
		end := min(start+w.batchSize, len(uids))
		batchUIDs := uids[start:end]
		if err := w.executeRetract(ctx, retractDNSRecordEdgesByUIDsCypher, dnsEdgeMetadataLabel, map[string]any{
			"scope_ids":       scopeIDs,
			"uids":            batchUIDs,
			"evidence_source": evidenceSource,
		}, fmt.Sprintf("edge=%s retract uids=%d generation=%s", dnsEdgeMetadataLabel, len(batchUIDs), generationID)); err != nil {
			return err
		}
	}
	return nil
}

// RetractScopeDNSRecordNodes detach-deletes all :DNSRecord nodes for scopeIDs owned by evidenceSource.
func (w *Writer) RetractScopeDNSRecordNodes(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	return w.executeRetract(ctx, retractScopeDNSRecordNodesCypher, DNSRecordLabel, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("node=%s retract scopes=%d generation=%s", DNSRecordLabel, len(scopeIDs), generationID))
}

func (w *Writer) executeRetract(
	ctx context.Context,
	cypher string,
	label string,
	params map[string]any,
	summary string,
) error {
	if w.executor == nil {
		return fmt.Errorf("dns record writer executor is required")
	}
	params[sourcecypher.StatementMetadataPhaseKey] = Phase
	params[sourcecypher.StatementMetadataEntityLabelKey] = label
	params[sourcecypher.StatementMetadataSummaryKey] = summary
	if err := w.executor.Execute(ctx, sourcecypher.Statement{
		Operation:  sourcecypher.OperationCanonicalRetract,
		Cypher:     cypher,
		Parameters: params,
	}); err != nil {
		return sourcecypher.WrapRetryableNeo4jError(err)
	}
	return nil
}

func (w *Writer) dispatch(ctx context.Context, stmts []sourcecypher.Statement) error {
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
