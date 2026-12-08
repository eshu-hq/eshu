// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// EvidenceSource stamps :CloudSecurityFinding nodes and :AFFECTS edges.
	EvidenceSource = "reducer/cloud-security-finding"

	phaseName = "cloud_security_finding"
	nodeLabel = "CloudSecurityFinding"
	edgeLabel = "AFFECTS"
)

// NodeUpsertCypher upserts normalized :CloudSecurityFinding nodes keyed solely
// on uid, storing merged cross-source attributes and contribution provenance.
const NodeUpsertCypher = `UNWIND $rows AS row
MERGE (f:CloudSecurityFinding {uid: row.uid})
SET f.id = row.uid,
    f.provider = row.provider,
    f.source_service = row.source_service,
    f.source_services = row.source_services,
    f.account_id = row.account_id,
    f.region = row.region,
    f.finding_id = row.finding_id,
    f.dedup_key = row.dedup_key,
    f.finding_type = row.finding_type,
    f.severity_label = row.severity_label,
    f.severity_rank = row.severity_rank,
    f.record_state = row.record_state,
    f.collector_instance_id = row.collector_instance_id,
    f.product_name = row.product_name,
    f.finding_arn = row.finding_arn,
    f.detector_id = row.detector_id,
    f.category = row.category,
    f.title = row.title,
    f.severity_score = row.severity_score,
    f.workflow_status = row.workflow_status,
    f.first_seen_at = row.first_seen_at,
    f.last_seen_at = row.last_seen_at,
    f.event_count = row.event_count,
    f.action_type = row.action_type,
    f.action_summary_json = row.action_summary_json,
    f.actor_summary_json = row.actor_summary_json,
    f.affected_resources_json = row.affected_resources_json,
    f.console_url = row.console_url,
    f.scope_id = row.scope_id,
    f.scope_ids = row.scope_ids,
    f.source_contributions_json = row.source_contributions_json,
    f.generation_id = row.generation_id,
    f.evidence_source = row.evidence_source`

// AffectsEdgeUpsertCypher connects existing :CloudSecurityFinding nodes to
// existing :CloudResource nodes via :AFFECTS without fabricating placeholders.
const AffectsEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (f:CloudSecurityFinding {uid: row.finding_uid})
MATCH (r:CloudResource {uid: row.resource_uid})
MERGE (f)-[rel:AFFECTS]->(r)
SET rel.resource_type = row.resource_type,
    rel.resource_arn = row.resource_arn,
    rel.resource_id = row.resource_id,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// RetractAffectsEdgesCypher deletes prior-generation :AFFECTS edges owned by
// one (scope_id, source_service) pair without disturbing other source services.
const RetractAffectsEdgesCypher = `MATCH (f:CloudSecurityFinding)-[rel:AFFECTS]->(:CloudResource)
WHERE f.scope_id IN $scope_ids
  AND rel.scope_id IN $scope_ids
  AND rel.source_service = $source_service
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// RetractFindingsCypher removes prior-generation :CloudSecurityFinding nodes
// owned by (scope_id, source_service) when running without a read probe.
const RetractFindingsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
  AND f.source_service = $source_service
  AND f.evidence_source = $evidence_source
  AND coalesce(f.generation_id, '') <> $generation_id
DETACH DELETE f`

// RetractScopeFindingsCypher removes all :CloudSecurityFinding nodes owned by
// (scope_id, source_service) regardless of generation_id.
const RetractScopeFindingsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
  AND f.source_service = $source_service
  AND f.evidence_source = $evidence_source
DETACH DELETE f`

const lookupFindingsByUIDsCypher = `UNWIND $uids AS finding_uid
MATCH (f:CloudSecurityFinding {uid: finding_uid})
RETURN f.uid AS uid,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.generation_id, '') AS generation_id,
       coalesce(f.source_contributions_json, '') AS source_contributions_json`

const lookupFindingsByScopeIDsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
RETURN f.uid AS uid,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.generation_id, '') AS generation_id,
       coalesce(f.source_contributions_json, '') AS source_contributions_json`

const lookupFindingsByAccountIDsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.account_id IN $account_ids
RETURN f.uid AS uid,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.generation_id, '') AS generation_id,
       coalesce(f.source_contributions_json, '') AS source_contributions_json`

const retractByUIDsEdgesCypher = `UNWIND $uids AS finding_uid
MATCH (f:CloudSecurityFinding {uid: finding_uid})-[rel:AFFECTS]->(:CloudResource)
WHERE rel.scope_id IN $scope_ids
  AND rel.source_service = $source_service
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

const retractByUIDsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.uid IN $uids
  AND f.evidence_source = $evidence_source
DETACH DELETE f`

// GraphWriter upserts and retracts :CloudSecurityFinding nodes and :AFFECTS
// relationships with cross-source coalescing and per-source retraction.
type GraphWriter struct {
	executor  sourcecypher.Executor
	reader    sourcecypher.PostureExistenceReader
	batchSize int
}

// NewGraphWriter constructs a GraphWriter backed by executor and optional reader.
func NewGraphWriter(
	executor sourcecypher.Executor,
	reader sourcecypher.PostureExistenceReader,
	batchSize int,
) *GraphWriter {
	if batchSize <= 0 {
		batchSize = sourcecypher.DefaultBatchSize
	}
	return &GraphWriter{
		executor:  executor,
		reader:    reader,
		batchSize: batchSize,
	}
}

// WriteCloudSecurityFindings upserts :CloudSecurityFinding nodes (coalescing across sources on
// matching UID when existing nodes are readable) and verified :AFFECTS edges.
func (w *GraphWriter) WriteCloudSecurityFindings(
	ctx context.Context,
	rows []Row,
	scopeID string,
	generationID string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}

	mergedRows, err := w.coalesceWithExisting(ctx, rows, scopeID, generationID)
	if err != nil {
		return err
	}

	nodeParams := make([]map[string]any, 0, len(mergedRows))
	edgeParams := make([]map[string]any, 0, len(mergedRows))
	for _, r := range mergedRows {
		params, err := buildNodeRowParams(r)
		if err != nil {
			return err
		}
		nodeParams = append(nodeParams, params)
		for _, edge := range r.AffectedResourceEdges {
			if strings.TrimSpace(edge.ResourceUID) == "" {
				continue
			}
			edgeParams = append(edgeParams, map[string]any{
				"finding_uid":     r.UID,
				"resource_uid":    edge.ResourceUID,
				"resource_type":   edge.ResourceType,
				"resource_arn":    edge.ResourceARN,
				"resource_id":     edge.ResourceID,
				"scope_id":        scopeID,
				"source_service":  r.SourceService,
				"generation_id":   generationID,
				"evidence_source": EvidenceSource,
			})
		}
	}

	stmts := buildBatchStatements(NodeUpsertCypher, nodeParams, w.batchSize, nodeLabel, "node=CloudSecurityFinding")
	if len(edgeParams) > 0 {
		stmts = append(stmts, buildBatchStatements(AffectsEdgeUpsertCypher, edgeParams, w.batchSize, edgeLabel, "edge=AFFECTS")...)
	}
	return w.dispatchWrite(ctx, stmts)
}

// RetractSourceRecords removes prior-generation :CloudSecurityFinding
// contributions for (scopeIDs, sourceService). If a coalesced node retains
// active contributions from another source service, that node is downgraded to
// the surviving contributions rather than deleted.
func (w *GraphWriter) RetractSourceRecords(
	ctx context.Context,
	scopeIDs []string,
	accountIDs []string,
	sourceService string,
	generationID string,
	activeUIDs []string,
) error {
	if len(scopeIDs) == 0 || strings.TrimSpace(sourceService) == "" {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}
	sourceNorm := strings.ToLower(strings.TrimSpace(sourceService))

	if w.reader == nil {
		return w.dispatchRetract(ctx, []sourcecypher.Statement{
			buildRetractEdgesStmt(RetractAffectsEdgesCypher, scopeIDs, nil, sourceNorm, generationID),
			{
				Operation: sourcecypher.OperationCanonicalRetract,
				Cypher:    RetractFindingsCypher,
				Parameters: map[string]any{
					"scope_ids":                                  scopeIDs,
					"source_service":                             sourceNorm,
					"generation_id":                              generationID,
					"evidence_source":                            EvidenceSource,
					sourcecypher.StatementMetadataPhaseKey:       phaseName,
					sourcecypher.StatementMetadataEntityLabelKey: nodeLabel,
					sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
						"node=%s detach_delete scopes=%d source=%s generation=%s",
						nodeLabel, len(scopeIDs), sourceNorm, generationID,
					),
				},
			},
		})
	}

	candidates, err := w.loadCandidateFindings(ctx, scopeIDs, accountIDs)
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		return nil
	}

	activeSet := make(map[string]struct{}, len(activeUIDs))
	for _, uid := range activeUIDs {
		activeSet[uid] = struct{}{}
	}
	scopeSet := make(map[string]struct{}, len(scopeIDs))
	for _, id := range scopeIDs {
		scopeSet[id] = struct{}{}
	}

	var edgeCandidateUIDs []string
	var downgradeRows []Row
	var deleteUIDs []string

	for _, c := range candidates {
		contribs := parseExistingContributions(c)
		if len(contribs) == 0 {
			continue
		}
		var hasTargetSource bool
		var matchedAny bool
		for key, item := range contribs {
			_, inScope := scopeSet[item.ScopeID]
			if !inScope || !strings.EqualFold(item.SourceService, sourceNorm) {
				continue
			}
			hasTargetSource = true
			_, isActiveInGen := activeSet[c.UID]
			if isActiveInGen && item.GenerationID == generationID {
				continue
			}
			delete(contribs, key)
			matchedAny = true
		}
		if hasTargetSource {
			edgeCandidateUIDs = append(edgeCandidateUIDs, c.UID)
		}
		if !matchedAny {
			continue
		}
		if len(contribs) == 0 {
			deleteUIDs = append(deleteUIDs, c.UID)
			continue
		}
		merged, err := MergeContributions(c.UID, contribs, nil)
		if err != nil {
			return err
		}
		downgradeRows = append(downgradeRows, merged)
	}

	if len(edgeCandidateUIDs) == 0 {
		return nil
	}
	sort.Strings(edgeCandidateUIDs)
	sort.Strings(deleteUIDs)

	var stmts []sourcecypher.Statement
	for _, uidBatch := range chunkStrings(edgeCandidateUIDs, w.batchSize) {
		stmts = append(stmts, buildRetractEdgesStmt(retractByUIDsEdgesCypher, scopeIDs, uidBatch, sourceNorm, generationID))
	}
	if len(downgradeRows) > 0 {
		nodeParams := make([]map[string]any, 0, len(downgradeRows))
		for _, r := range downgradeRows {
			params, err := buildNodeRowParams(r)
			if err != nil {
				return err
			}
			nodeParams = append(nodeParams, params)
		}
		stmts = append(stmts, buildBatchStatements(NodeUpsertCypher, nodeParams, w.batchSize, nodeLabel, "node=CloudSecurityFinding downgrade")...)
	}
	for _, uidBatch := range chunkStrings(deleteUIDs, w.batchSize) {
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    retractByUIDsCypher,
			Parameters: map[string]any{
				"uids":                                 uidBatch,
				"evidence_source":                      EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey: phaseName,
				sourcecypher.StatementMetadataEntityLabelKey: nodeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"node=%s detach_delete uids=%d source=%s generation=%s",
					nodeLabel, len(uidBatch), sourceNorm, generationID,
				),
			},
		})
	}
	return w.dispatchRetract(ctx, stmts)
}

func (w *GraphWriter) coalesceWithExisting(
	ctx context.Context,
	rows []Row,
	scopeID string,
	generationID string,
) ([]Row, error) {
	byUID := make(map[string]map[string]Contribution, len(rows))
	orderedUIDs := make([]string, 0, len(rows))
	for _, r := range rows {
		c := RowToContribution(r)
		if c.ScopeID == "" {
			c.ScopeID = scopeID
		}
		if c.GenerationID == "" {
			c.GenerationID = generationID
		}
		contribs := r.Contributions
		if len(contribs) == 0 {
			contribs = map[string]Contribution{ContributionKey(c.ScopeID, c.SourceService): c}
		}
		bucket, exists := byUID[r.UID]
		if !exists {
			bucket = make(map[string]Contribution, len(contribs))
			byUID[r.UID] = bucket
			orderedUIDs = append(orderedUIDs, r.UID)
		}
		for k, v := range contribs {
			bucket[k] = v
		}
	}

	existingByUID := make(map[string]map[string]Contribution)
	if w.reader != nil && len(orderedUIDs) > 0 {
		for _, batch := range chunkStrings(orderedUIDs, w.batchSize) {
			found, err := w.reader.Run(ctx, lookupFindingsByUIDsCypher, map[string]any{"uids": batch})
			if err != nil {
				return nil, sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("lookup existing cloud security findings: %w", err))
			}
			for _, rec := range found {
				cand := decodeCandidateRow(rec)
				existingByUID[cand.UID] = parseExistingContributions(cand)
			}
		}
	}

	out := make([]Row, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		merged, err := MergeContributions(uid, existingByUID[uid], byUID[uid])
		if err != nil {
			return nil, err
		}
		out = append(out, merged)
	}
	return out, nil
}

func (w *GraphWriter) loadCandidateBatch(
	ctx context.Context,
	seen map[string]existingCandidate,
	cypher string,
	params map[string]any,
) error {
	recs, err := w.reader.Run(ctx, cypher, params)
	if err != nil {
		return sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("probe existing cloud security findings: %w", err))
	}
	for _, rec := range recs {
		cand := decodeCandidateRow(rec)
		if cand.UID != "" {
			seen[cand.UID] = cand
		}
	}
	return nil
}

func (w *GraphWriter) loadCandidateFindings(
	ctx context.Context,
	scopeIDs []string,
	accountIDs []string,
) ([]existingCandidate, error) {
	seen := make(map[string]existingCandidate)
	if err := w.loadCandidateBatch(ctx, seen, lookupFindingsByScopeIDsCypher, map[string]any{"scope_ids": scopeIDs}); err != nil {
		return nil, err
	}
	if len(accountIDs) > 0 {
		if err := w.loadCandidateBatch(ctx, seen, lookupFindingsByAccountIDsCypher, map[string]any{"account_ids": accountIDs}); err != nil {
			return nil, err
		}
	}
	uids := make([]string, 0, len(seen))
	for uid := range seen {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	out := make([]existingCandidate, 0, len(uids))
	for _, uid := range uids {
		out = append(out, seen[uid])
	}
	return out, nil
}
