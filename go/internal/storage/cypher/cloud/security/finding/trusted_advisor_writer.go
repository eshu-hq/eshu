// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"slices"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	trustedAdvisorPhaseName = "cloud_trusted_advisor_check"
	trustedAdvisorNodeLabel = "TrustedAdvisorCheck"
)

// TrustedAdvisorCheckNodeUpsertCypher upserts deduplicated :TrustedAdvisorCheck
// nodes keyed solely on deterministic uid, preserving canonical Security Hub
// deduplication linkage when dedup_key matches a Security Hub finding/check.
const TrustedAdvisorCheckNodeUpsertCypher = `UNWIND $rows AS row
MERGE (c:TrustedAdvisorCheck {uid: row.uid})
SET c.id = row.uid,
    c.provider = row.provider,
    c.account_id = row.account_id,
    c.region = row.region,
    c.check_id = row.check_id,
    c.dedup_key = row.dedup_key,
    c.recommendation_arn = row.recommendation_arn,
    c.name = row.name,
    c.status = row.status,
    c.source = row.source,
    c.sources = row.sources,
    c.aws_service = row.aws_service,
    c.category = row.category,
    c.pillars = row.pillars,
    c.description = row.description,
    c.recommended_action = row.recommended_action,
    c.error_count = row.error_count,
    c.warning_count = row.warning_count,
    c.ok_count = row.ok_count,
    c.suppressed_count = row.suppressed_count,
    c.console_url = row.console_url,
    c.last_updated_at = row.last_updated_at,
    c.collector_instance_id = row.collector_instance_id,
    c.canonical_finding_uid = row.canonical_finding_uid,
    c.deduplicated_against_security_hub = row.deduplicated_against_security_hub,
    c.scope_id = row.scope_id,
    c.generation_id = row.generation_id,
    c.evidence_source = row.evidence_source`

// TrustedAdvisorAffectsResourceEdgeUpsertCypher connects existing
// :TrustedAdvisorCheck nodes to existing :CloudResource nodes via :AFFECTS
// without fabricating placeholder resources.
const TrustedAdvisorAffectsResourceEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (c:TrustedAdvisorCheck {uid: row.check_uid})
MATCH (r:CloudResource {uid: row.resource_uid})
MERGE (c)-[rel:AFFECTS]->(r)
SET rel.resource_type = row.resource_type,
    rel.resource_arn = row.resource_arn,
    rel.resource_id = row.resource_id,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// ReconcileTrustedAdvisorCheckEdgesCypher removes stale :AFFECTS edges on
// :TrustedAdvisorCheck nodes whose flagged resource set shrank (including
// same-generation refreshes where rel.generation_id matches $generation_id).
const ReconcileTrustedAdvisorCheckEdgesCypher = `MATCH (c:TrustedAdvisorCheck)-[rel:AFFECTS]->(target)
WHERE c.uid IN $uids
  AND rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND NOT (c.uid + '|' + coalesce(target.uid, '')) IN $keepkeys
DELETE rel`

// RetractTrustedAdvisorChecksCypher removes :TrustedAdvisorCheck nodes absent
// from active_uids for a scope.
const RetractTrustedAdvisorChecksCypher = `MATCH (c:TrustedAdvisorCheck)
WHERE c.scope_id IN $scope_ids
  AND c.evidence_source = $evidence_source
  AND NOT c.uid IN $active_uids
DETACH DELETE c`

// RetractTrustedAdvisorCheckEdgesCypher removes stale :AFFECTS edges on
// surviving :TrustedAdvisorCheck nodes from prior generations.
const RetractTrustedAdvisorCheckEdgesCypher = `MATCH (c:TrustedAdvisorCheck)-[rel:AFFECTS]->()
WHERE c.scope_id IN $scope_ids
  AND rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// WriteTrustedAdvisorChecks upserts deduplicated :TrustedAdvisorCheck nodes and
// verified :AFFECTS edges to existing :CloudResource nodes.
func (w *GraphWriter) WriteTrustedAdvisorChecks(
	ctx context.Context,
	rows []TrustedAdvisorCheckRow,
	scopeID string,
	generationID string,
) error {
	if len(rows) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	nodeParams := make([]map[string]any, 0, len(rows))
	var edgeParams []map[string]any
	uidsByScope := make(map[string][]string)
	keepKeysByUID := make(map[string][]string, len(rows))
	for _, r := range rows {
		rowScope := strings.TrimSpace(r.ScopeID)
		if rowScope == "" {
			rowScope = scopeID
		}
		rowGen := strings.TrimSpace(r.GenerationID)
		if rowGen == "" {
			rowGen = generationID
		}
		uidsByScope[rowScope] = append(uidsByScope[rowScope], r.UID)
		sources := slices.Clone(r.Sources)
		if len(sources) == 0 && strings.TrimSpace(r.Source) != "" {
			sources = []string{strings.ToLower(strings.TrimSpace(r.Source))}
		}
		pillars := slices.Clone(r.Pillars)
		if pillars == nil {
			pillars = []string{}
		}
		nodeParams = append(nodeParams, map[string]any{
			"uid":                               r.UID,
			"provider":                          r.Provider,
			"account_id":                        r.AccountID,
			"region":                            r.Region,
			"check_id":                          r.CheckID,
			"dedup_key":                         r.DedupKey,
			"recommendation_arn":                optStringParam(r.RecommendationARN),
			"name":                              r.Name,
			"status":                            r.Status,
			"source":                            r.Source,
			"sources":                           sources,
			"aws_service":                       optStringParam(r.AWSService),
			"category":                          optStringParam(r.Category),
			"pillars":                           pillars,
			"description":                       optStringParam(r.Description),
			"recommended_action":                optStringParam(r.RecommendedAction),
			"error_count":                       r.ErrorCount,
			"warning_count":                     r.WarningCount,
			"ok_count":                          r.OKCount,
			"suppressed_count":                  r.SuppressedCount,
			"console_url":                       optStringParam(r.ConsoleURL),
			"last_updated_at":                   optStringParam(r.LastUpdatedAt),
			"collector_instance_id":             optStringParam(r.CollectorInstanceID),
			"canonical_finding_uid":             r.CanonicalFindingUID,
			"deduplicated_against_security_hub": r.DeduplicatedAgainstSecurityHub,
			"scope_id":                          rowScope,
			"generation_id":                     rowGen,
			"evidence_source":                   EvidenceSource,
		})
		for _, e := range r.AffectedResourceEdges {
			resUID := strings.TrimSpace(e.ResourceUID)
			if resUID == "" {
				continue
			}
			keepKeysByUID[r.UID] = append(keepKeysByUID[r.UID], r.UID+"|"+resUID)
			edgeParams = append(edgeParams, map[string]any{
				"check_uid":       r.UID,
				"resource_uid":    resUID,
				"resource_type":   e.ResourceType,
				"resource_arn":    e.ResourceARN,
				"resource_id":     e.ResourceID,
				"scope_id":        rowScope,
				"source_service":  "trusted_advisor",
				"generation_id":   rowGen,
				"evidence_source": EvidenceSource,
			})
		}
	}

	reconcileStmts := buildScopedEdgeReconcileStatements(
		ReconcileTrustedAdvisorCheckEdgesCypher,
		uidsByScope,
		keepKeysByUID,
		w.batchSize,
		trustedAdvisorPhaseName,
		"edge=AFFECTS reconcile ta",
	)
	if len(reconcileStmts) > 0 {
		if err := w.dispatchRetract(ctx, reconcileStmts); err != nil {
			return err
		}
	}

	stmts := buildPhaseBatchStatements(TrustedAdvisorCheckNodeUpsertCypher, nodeParams, w.batchSize, trustedAdvisorPhaseName, trustedAdvisorNodeLabel, "node=TrustedAdvisorCheck")
	if len(edgeParams) > 0 {
		stmts = append(stmts, buildPhaseBatchStatements(TrustedAdvisorAffectsResourceEdgeUpsertCypher, edgeParams, w.batchSize, trustedAdvisorPhaseName, edgeLabel, "edge=AFFECTS(ta->resource)")...)
	}
	return w.dispatchWrite(ctx, stmts)
}

// RetractTrustedAdvisorChecks removes stale :TrustedAdvisorCheck nodes and
// prior-generation :AFFECTS edges for scopeIDs.
func (w *GraphWriter) RetractTrustedAdvisorChecks(
	ctx context.Context,
	scopeIDs []string,
	generationID string,
	activeUIDs []string,
) error {
	if len(scopeIDs) == 0 {
		return nil
	}
	if w.executor == nil {
		return fmt.Errorf("cloud security finding writer executor is required")
	}
	if activeUIDs == nil {
		activeUIDs = []string{}
	}

	w.mu.Lock()
	defer w.mu.Unlock()

	return w.dispatchRetract(ctx, []sourcecypher.Statement{
		{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    RetractTrustedAdvisorCheckEdgesCypher,
			Parameters: map[string]any{
				"scope_ids":                                  scopeIDs,
				"generation_id":                              generationID,
				"evidence_source":                            EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey:       trustedAdvisorPhaseName,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s retract ta scopes=%d generation=%s", edgeLabel, len(scopeIDs), generationID,
				),
			},
		},
		{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    RetractTrustedAdvisorChecksCypher,
			Parameters: map[string]any{
				"scope_ids":                            scopeIDs,
				"generation_id":                        generationID,
				"active_uids":                          activeUIDs,
				"evidence_source":                      EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey: trustedAdvisorPhaseName,
				sourcecypher.StatementMetadataEntityLabelKey: trustedAdvisorNodeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"node=%s detach_delete scopes=%d generation=%s", trustedAdvisorNodeLabel, len(scopeIDs), generationID,
				),
			},
		},
	})
}
