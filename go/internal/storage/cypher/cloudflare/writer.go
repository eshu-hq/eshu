// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package cloudflare

import (
	"context"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu/go/internal/graph/edgetype"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// Phase identifies the Cloudflare resource and origin-edge phase in statement metadata.
	Phase = "cloudflare_resource"

	// EvidenceSource stamps Cloudflare nodes and FRONTED_BY/ROUTES_TO edges owned by
	// DomainCloudflareResourceMaterialization so scoped retracts never disturb other writers.
	EvidenceSource = "reducer/cloudflare-resource"

	// CloudResourceLabel names the canonical Neo4j label updated by node property writes.
	CloudResourceLabel = "CloudResource"

	// ResolutionModeHostnameExact records exact hostname/CNAME/ALIAS origin resolution.
	ResolutionModeHostnameExact = "hostname_exact"

	// ResolutionModeIPUnique records unique IP-to-origin resolution when exactly one candidate shares the IP.
	ResolutionModeIPUnique = "ip_unique"

	cloudflareEdgeMetadataLabel = "FRONTED_BY|ROUTES_TO|IN_ZONE"
)

const (
	// CanonicalCloudflareEdgeUpsertCypherFormat is the MATCH-MATCH-MERGE edge upsert template
	// held by the cloudflare_origin_edges multi-type direct materialized-edge family.
	CanonicalCloudflareEdgeUpsertCypherFormat = canonicalCloudflareEdgeUpsertCypherFormat

	// RetractCloudflareEdgesCypher retracts all cloudflare_origin_edges for scope_ids owned by evidence_source.
	RetractCloudflareEdgesCypher = retractCloudflareEdgesCypher

	// RetractStaleCloudflareEdgesCypher retracts prior-generation cloudflare_origin_edges for one scope_id.
	RetractStaleCloudflareEdgesCypher = retractStaleCloudflareEdgesCypher
)

var cloudflareRelationshipTypeDescriptions = map[string]string{
	string(edgetype.FrontedBy): "Origin CloudResource fronted by proxied Cloudflare DNS record edge (CloudflareGraphWriter in cloudflare/writer.go)",
	string(edgetype.RoutesTo):  "Proxied Cloudflare DNS record routing edge to resolved origin CloudResource (CloudflareGraphWriter in cloudflare/writer.go)",
	string(edgetype.InZone):    "Zone-scoped Cloudflare WAF ruleset to parent Cloudflare zone CloudResource edge (CloudflareGraphWriter in cloudflare/writer.go)",
}

var cloudflareRelationshipVocabulary = map[string]struct{}{
	string(edgetype.FrontedBy): {},
	string(edgetype.RoutesTo):  {},
	string(edgetype.InZone):    {},
}

// CloudflareRelationshipTypes returns the closed set of graph relationship
// types the Cloudflare edge writer can emit.
func CloudflareRelationshipTypes() map[string]string {
	out := make(map[string]string, len(cloudflareRelationshipTypeDescriptions))
	for relType, desc := range cloudflareRelationshipTypeDescriptions {
		out[relType] = desc
	}
	return out
}

const canonicalCloudflareNodePropertiesUpsertCypher = `UNWIND $rows AS row
MATCH (r:CloudResource {uid: row.uid})
SET r.provider = row.provider,
    r.proxied = row.proxied,
    r.origin_bypass_state = row.origin_bypass_state,
    r.origin_bypass_risk = row.origin_bypass_risk,
    r.origin_bypass_reason = row.origin_bypass_reason,
    r.matched_origin_uid = row.matched_origin_uid,
    r.zone_id = row.zone_id,
    r.zone_name = row.zone_name,
    r.zone_uid = row.zone_uid,
    r.phase = row.phase,
    r.ruleset_kind = row.ruleset_kind,
    r.rule_count = row.rule_count,
    r.enabled_rule_count = row.enabled_rule_count,
    r.managed_ruleset_refs = row.managed_ruleset_refs,
    r.action_counts_json = row.action_counts_json,
    r.rule_summaries_json = row.rule_summaries_json,
    r.rule_summaries_truncated = row.rule_summaries_truncated,
    r.cloudflare_generation_id = row.generation_id,
    r.cloudflare_evidence_source = row.evidence_source`

const canonicalCloudflareEdgeUpsertCypherFormat = `UNWIND $rows AS row
MATCH (source:CloudResource {uid: row.source_uid})
MATCH (target:CloudResource {uid: row.target_uid})
MERGE (source)-[rel:%s {scope_id: row.scope_id}]->(target)
SET rel.provider = row.provider,
    rel.account_id = row.account_id,
    rel.resolution_mode = row.resolution_mode,
    rel.origin_bypass_state = row.origin_bypass_state,
    rel.origin_bypass_risk = row.origin_bypass_risk,
    rel.origin_bypass_reason = row.origin_bypass_reason,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

const retractCloudflareEdgesCypher = `MATCH (:CloudResource)-[rel:FRONTED_BY|ROUTES_TO|IN_ZONE]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
DELETE rel`

const retractStaleCloudflareEdgesCypher = `MATCH (:CloudResource)-[rel:FRONTED_BY|ROUTES_TO|IN_ZONE]->(:CloudResource)
WHERE rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// CloudflareGraphWriter persists and retracts Cloudflare node properties and
// FRONTED_BY / ROUTES_TO edges through a Cypher Executor.
type CloudflareGraphWriter struct {
	executor  sourcecypher.Executor
	batchSize int
}

// NewCloudflareGraphWriter constructs a Cloudflare Cypher writer using DefaultBatchSize when batchSize <= 0.
func NewCloudflareGraphWriter(executor sourcecypher.Executor, batchSize int) *CloudflareGraphWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &CloudflareGraphWriter{executor: executor, batchSize: batchSize}
}

// WriteCloudflareNodeProperties stamps Cloudflare provider and origin-bypass
// posture attributes onto already-materialized :CloudResource nodes using
// idempotent batched MATCH-SET statements so absent or retracted nodes are
// never resurrected as stubs.
func (w *CloudflareGraphWriter) WriteCloudflareNodeProperties(
	ctx context.Context,
	nodes []map[string]any,
	_ string,
	generationID string,
	evidenceSource string,
) error {
	if len(nodes) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloudflare writer executor is required")
	}

	rows := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		uid, _ := n["uid"].(string)
		if uid == "" {
			return fmt.Errorf("cloudflare node property write requires non-empty uid")
		}
		row := map[string]any{
			"uid":                  uid,
			"provider":             "cloudflare",
			"proxied":              n["proxied"],
			"origin_bypass_state":  n["origin_bypass_state"],
			"origin_bypass_risk":   n["origin_bypass_risk"],
			"origin_bypass_reason": n["origin_bypass_reason"],
			"matched_origin_uid":   n["matched_origin_uid"],
			// WAF detail (#12491). Fixed keys on every row: a key missing from
			// one row of a heterogeneous UNWIND batch is not null on every
			// backend, and nil here clears stale properties on rewrite.
			"zone_id":                  n["zone_id"],
			"zone_name":                n["zone_name"],
			"zone_uid":                 n["zone_uid"],
			"phase":                    n["phase"],
			"ruleset_kind":             n["ruleset_kind"],
			"rule_count":               n["rule_count"],
			"enabled_rule_count":       n["enabled_rule_count"],
			"managed_ruleset_refs":     n["managed_ruleset_refs"],
			"action_counts_json":       n["action_counts_json"],
			"rule_summaries_json":      n["rule_summaries_json"],
			"rule_summaries_truncated": n["rule_summaries_truncated"],
			"generation_id":            generationID,
			"evidence_source":          evidenceSource,
		}
		if provider, ok := n["provider"].(string); ok && provider != "" {
			row["provider"] = provider
		}
		rows = append(rows, row)
	}

	stmts := sourcecypher.BuildBatchedStatements(canonicalCloudflareNodePropertiesUpsertCypher, rows, w.batchSize)
	for index := range stmts {
		batchRows := stmts[index].Parameters["rows"].([]map[string]any)
		stmts[index].Parameters[sourcecypher.StatementMetadataPhaseKey] = Phase
		stmts[index].Parameters[sourcecypher.StatementMetadataEntityLabelKey] = CloudResourceLabel
		stmts[index].Parameters[sourcecypher.StatementMetadataSummaryKey] = fmt.Sprintf(
			"node=%s rows=%d", CloudResourceLabel, len(batchRows),
		)
	}
	return w.dispatchCloudflare(ctx, stmts)
}

// WriteCloudflareEdges upserts closed-vocabulary FRONTED_BY and ROUTES_TO edges
// between existing :CloudResource nodes via MATCH-MATCH-MERGE without
// fabricating endpoint nodes.
func (w *CloudflareGraphWriter) WriteCloudflareEdges(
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
		return fmt.Errorf("cloudflare writer executor is required")
	}
	if strings.TrimSpace(scopeID) == "" {
		return fmt.Errorf("cloudflare edges require non-empty scope_id")
	}

	grouped := make(map[string][]map[string]any, len(cloudflareRelationshipVocabulary))
	for _, edge := range edges {
		relType, _ := edge["relationship_type"].(string)
		if _, ok := cloudflareRelationshipVocabulary[relType]; !ok {
			return fmt.Errorf("unsupported cloudflare relationship_type %q", relType)
		}
		sourceUID, _ := edge["source_uid"].(string)
		targetUID, _ := edge["target_uid"].(string)
		if sourceUID == "" || targetUID == "" {
			return fmt.Errorf("cloudflare edge %s requires non-empty source_uid and target_uid", relType)
		}
		row := maps.Clone(edge)
		if _, ok := row["provider"]; !ok {
			row["provider"] = "cloudflare"
		}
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
		cypher := fmt.Sprintf(canonicalCloudflareEdgeUpsertCypherFormat, relType)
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
	return w.dispatchCloudflare(ctx, stmts)
}

// RetractCloudflareEdges deletes all FRONTED_BY and ROUTES_TO edges for scopeIDs
// owned by evidenceSource via sequential Execute.
func (w *CloudflareGraphWriter) RetractCloudflareEdges(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	evidenceSource string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	return w.executeCloudflareRetract(ctx, retractCloudflareEdgesCypher, cloudflareEdgeMetadataLabel, map[string]any{
		"scope_ids":       scopeIDs,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("edge=%s retract scopes=%d generation=%s", cloudflareEdgeMetadataLabel, len(scopeIDs), generationID))
}

// RetractStaleCloudflareEdges deletes prior-generation FRONTED_BY and ROUTES_TO
// edges in scopeID owned by evidenceSource via sequential Execute.
func (w *CloudflareGraphWriter) RetractStaleCloudflareEdges(
	ctx context.Context,
	scopeID string,
	generationID string,
	evidenceSource string,
) error {
	if scopeID == "" {
		return nil
	}
	return w.executeCloudflareRetract(ctx, retractStaleCloudflareEdgesCypher, cloudflareEdgeMetadataLabel, map[string]any{
		"scope_id":        scopeID,
		"generation_id":   generationID,
		"evidence_source": evidenceSource,
	}, fmt.Sprintf("edge=%s retract_stale scope=%s generation=%s", cloudflareEdgeMetadataLabel, scopeID, generationID))
}

func (w *CloudflareGraphWriter) executeCloudflareRetract(
	ctx context.Context,
	cypher string,
	label string,
	params map[string]any,
	summary string,
) error {
	if w.executor == nil {
		return fmt.Errorf("cloudflare writer executor is required")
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

func (w *CloudflareGraphWriter) dispatchCloudflare(ctx context.Context, stmts []sourcecypher.Statement) error {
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
