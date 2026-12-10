// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"strings"
	"sync"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	// EvidenceSource stamps :CloudSecurityFinding, :ResourceVulnerabilityPosture,
	// :TrustedAdvisorCheck nodes and their :AFFECTS edges.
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
    f.fix_available = row.fix_available,
    f.exploit_available = row.exploit_available,
    f.epss_score = row.epss_score,
    f.cve_id = row.cve_id,
    f.package_name = row.package_name,
    f.installed_version = row.installed_version,
    f.fixed_version = row.fixed_version,
    f.remediation_action = row.remediation_action,
    f.archived_count = row.archived_count,
    f.platform = row.platform,
    f.image_digest = row.image_digest,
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
    rel.platform = row.platform,
    rel.image_digest = row.image_digest,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// AffectsContainerImageEdgeUpsertCypher connects existing :CloudSecurityFinding
// nodes to existing :ContainerImage nodes matched by exact uid and sha256:
// image_digest without fabricating placeholder :ContainerImage nodes.
const AffectsContainerImageEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (f:CloudSecurityFinding {uid: row.finding_uid})
MATCH (img:ContainerImage {uid: row.image_uid, digest: row.image_digest})
MERGE (f)-[rel:AFFECTS]->(img)
SET rel.image_digest = row.image_digest,
    rel.platform = row.platform,
    rel.repository_name = row.repository_name,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// CloudResourceRowLocker serializes :CloudResource property mutations on a
// per-uid advisory lock (backed by graphowner.LockOnlyGate in cmd/reducer).
type CloudResourceRowLocker interface {
	WriteLockedRows(ctx context.Context, family string, rows []map[string]any, write func(ctx context.Context, chunk []map[string]any) error) error
}

// GraphWriter upserts and retracts :CloudSecurityFinding,
// :ResourceVulnerabilityPosture, and :TrustedAdvisorCheck nodes and :AFFECTS
// relationships with cross-source coalescing and per-source retraction.
// A single non-reentrant mutex serializes read-modify-write coalescing and
// retraction calls on one writer instance so concurrent scope generations
// sharing a dedup_key cannot lose contributions or deadlock.
type GraphWriter struct {
	mu                  sync.Mutex
	executor            sourcecypher.Executor
	reader              sourcecypher.PostureExistenceReader
	batchSize           int
	cloudResourceLocker CloudResourceRowLocker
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

// WithCloudResourceLocker wires a per-uid lock gate (graphowner.LockOnlyGate)
// around :CloudResource property mutations such as GuardDuty detector archived
// summary updates.
func (w *GraphWriter) WithCloudResourceLocker(locker CloudResourceRowLocker) *GraphWriter {
	if w != nil {
		w.cloudResourceLocker = locker
	}
	return w
}

// WriteCloudSecurityFindings upserts :CloudSecurityFinding nodes (coalescing across sources on
// matching UID when existing nodes are readable) and verified :AFFECTS edges to
// existing :CloudResource and :ContainerImage nodes.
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

	w.mu.Lock()
	defer w.mu.Unlock()

	mergedRows, staleEdgePairs, staleImagePairs, err := w.coalesceWithExisting(ctx, rows, scopeID, generationID)
	if err != nil {
		return err
	}

	var staleStmts []sourcecypher.Statement
	for start := 0; start < len(staleEdgePairs); start += w.batchSize {
		end := min(start+w.batchSize, len(staleEdgePairs))
		batch := staleEdgePairs[start:end]
		staleStmts = append(staleStmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    deleteStaleEdgePairsCypher,
			Parameters: map[string]any{
				"rows":                                 batch,
				"evidence_source":                      EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey: phaseName,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s delete stale pairs=%d", edgeLabel, len(batch),
				),
			},
		})
	}
	for start := 0; start < len(staleImagePairs); start += w.batchSize {
		end := min(start+w.batchSize, len(staleImagePairs))
		batch := staleImagePairs[start:end]
		staleStmts = append(staleStmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    deleteStaleImageEdgePairsCypher,
			Parameters: map[string]any{
				"rows":                                 batch,
				"evidence_source":                      EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey: phaseName,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s delete stale image pairs=%d", edgeLabel, len(batch),
				),
			},
		})
	}
	if len(staleStmts) > 0 {
		if err := w.dispatchRetract(ctx, staleStmts); err != nil {
			return err
		}
	}

	nodeParams := make([]map[string]any, 0, len(mergedRows))
	edgeParams := make([]map[string]any, 0, len(mergedRows))
	var imageEdgeParams []map[string]any
	for _, r := range mergedRows {
		params, err := buildNodeRowParams(r)
		if err != nil {
			return err
		}
		nodeParams = append(nodeParams, params)
		edgeParams = append(edgeParams, buildEdgeRowParams(r, scopeID, generationID)...)
		imageEdgeParams = append(imageEdgeParams, buildImageEdgeRowParams(r, scopeID, generationID)...)
	}

	stmts := buildBatchStatements(NodeUpsertCypher, nodeParams, w.batchSize, nodeLabel, "node=CloudSecurityFinding")
	if len(edgeParams) > 0 {
		stmts = append(stmts, buildBatchStatements(AffectsEdgeUpsertCypher, edgeParams, w.batchSize, edgeLabel, "edge=AFFECTS")...)
	}
	if len(imageEdgeParams) > 0 {
		stmts = append(stmts, buildBatchStatements(AffectsContainerImageEdgeUpsertCypher, imageEdgeParams, w.batchSize, edgeLabel, "edge=AFFECTS(ContainerImage)")...)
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

	w.mu.Lock()
	defer w.mu.Unlock()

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

	keptEdgeCandidateUIDs, downgradeRows, deleteUIDs, err := classifyRetractCandidates(
		candidates, scopeIDs, sourceNorm, generationID, activeUIDs,
	)
	if err != nil {
		return err
	}
	if len(keptEdgeCandidateUIDs) == 0 && len(downgradeRows) == 0 && len(deleteUIDs) == 0 {
		return nil
	}

	var stmts []sourcecypher.Statement
	for _, uidBatch := range chunkStrings(keptEdgeCandidateUIDs, w.batchSize) {
		stmts = append(stmts, buildRetractEdgesStmt(retractByUIDsEdgesCypher, scopeIDs, uidBatch, sourceNorm, generationID))
	}
	stmts, err = appendDowngradeStatements(stmts, downgradeRows, w.batchSize, sourceNorm, generationID)
	if err != nil {
		return err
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
) ([]Row, []map[string]any, []map[string]any, error) {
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
				return nil, nil, nil, sourcecypher.WrapRetryableNeo4jError(fmt.Errorf("lookup existing cloud security findings: %w", err))
			}
			for _, rec := range found {
				cand := decodeCandidateRow(rec)
				existingByUID[cand.UID] = parseExistingContributions(cand)
			}
		}
	}

	out := make([]Row, 0, len(orderedUIDs))
	var staleEdgePairs []map[string]any
	var staleImagePairs []map[string]any
	for _, uid := range orderedUIDs {
		prevContribs := existingByUID[uid]
		merged, err := MergeContributions(uid, prevContribs, byUID[uid])
		if err != nil {
			return nil, nil, nil, err
		}
		out = append(out, merged)
		staleEdgePairs = append(staleEdgePairs, collectStaleWriteEdgePairs(uid, prevContribs, merged)...)
		staleImagePairs = append(staleImagePairs, collectStaleWriteImageEdgePairs(uid, prevContribs, merged)...)
	}
	return out, staleEdgePairs, staleImagePairs, nil
}
