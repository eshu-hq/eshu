// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

const (
	posturePhaseName = "cloud_resource_vulnerability_posture"
	postureNodeLabel = "ResourceVulnerabilityPosture"
)

// PostureNodeUpsertCypher upserts normalized :ResourceVulnerabilityPosture nodes
// keyed solely on deterministic uid.
const PostureNodeUpsertCypher = `UNWIND $rows AS row
MERGE (p:ResourceVulnerabilityPosture {uid: row.uid})
SET p.id = row.uid,
    p.provider = row.provider,
    p.source_service = row.source_service,
    p.account_id = row.account_id,
    p.region = row.region,
    p.resource_type = row.resource_type,
    p.resource_id = row.resource_id,
    p.resource_arn = row.resource_arn,
    p.image_digest = row.image_digest,
    p.image_tags = row.image_tags,
    p.repository_name = row.repository_name,
    p.platform = row.platform,
    p.scan_status = row.scan_status,
    p.scan_status_reason = row.scan_status_reason,
    p.truncated = row.truncated,
    p.critical_count = row.critical_count,
    p.high_count = row.high_count,
    p.medium_count = row.medium_count,
    p.low_count = row.low_count,
    p.informational_count = row.informational_count,
    p.total_findings_count = row.total_findings_count,
    p.public_exploit_count = row.public_exploit_count,
    p.critical_with_exploit_and_fix_count = row.critical_with_exploit_and_fix_count,
    p.fix_os_update = row.fix_os_update,
    p.fix_kernel_reboot = row.fix_kernel_reboot,
    p.fix_app_dep = row.fix_app_dep,
    p.no_fix_yet = row.no_fix_yet,
    p.last_scanned_at = row.last_scanned_at,
    p.observed_at = row.observed_at,
    p.collector_instance_id = row.collector_instance_id,
    p.scope_id = row.scope_id,
    p.generation_id = row.generation_id,
    p.evidence_source = row.evidence_source`

// PostureAffectsResourceEdgeUpsertCypher connects existing
// :ResourceVulnerabilityPosture nodes to existing :CloudResource nodes via
// :AFFECTS without fabricating placeholder resources.
const PostureAffectsResourceEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (p:ResourceVulnerabilityPosture {uid: row.posture_uid})
MATCH (r:CloudResource {uid: row.resource_uid})
MERGE (p)-[rel:AFFECTS]->(r)
SET rel.resource_type = row.resource_type,
    rel.resource_arn = row.resource_arn,
    rel.resource_id = row.resource_id,
    rel.platform = row.platform,
    rel.image_digest = row.image_digest,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// PostureAffectsContainerImageEdgeUpsertCypher connects existing
// :ResourceVulnerabilityPosture nodes to existing :ContainerImage nodes by
// exact uid and sha256: image_digest without fabricating placeholders.
const PostureAffectsContainerImageEdgeUpsertCypher = `UNWIND $rows AS row
MATCH (p:ResourceVulnerabilityPosture {uid: row.posture_uid})
MATCH (img:ContainerImage {uid: row.image_uid, digest: row.image_digest})
MERGE (p)-[rel:AFFECTS]->(img)
SET rel.image_digest = row.image_digest,
    rel.platform = row.platform,
    rel.repository_name = row.repository_name,
    rel.scope_id = row.scope_id,
    rel.source_service = row.source_service,
    rel.generation_id = row.generation_id,
    rel.evidence_source = row.evidence_source`

// ReconcileVulnerabilityPostureEdgesCypher removes stale :AFFECTS edges on
// :ResourceVulnerabilityPosture nodes whose active target set shrank (including
// same-generation refreshes where rel.generation_id matches $generation_id).
const ReconcileVulnerabilityPostureEdgesCypher = `MATCH (p:ResourceVulnerabilityPosture)-[rel:AFFECTS]->(target)
WHERE p.uid IN $uids
  AND rel.scope_id = $scope_id
  AND rel.evidence_source = $evidence_source
  AND NOT (p.uid + '|' + coalesce(target.uid, '')) IN $keepkeys
DELETE rel`

// RetractVulnerabilityPosturesCypher removes :ResourceVulnerabilityPosture
// nodes (and their edges) for a scope when they are absent from active_uids.
const RetractVulnerabilityPosturesCypher = `MATCH (p:ResourceVulnerabilityPosture)
WHERE p.scope_id IN $scope_ids
  AND p.evidence_source = $evidence_source
  AND NOT p.uid IN $active_uids
DETACH DELETE p`

// RetractVulnerabilityPostureEdgesCypher removes stale :AFFECTS edges on
// surviving :ResourceVulnerabilityPosture nodes from prior generations.
const RetractVulnerabilityPostureEdgesCypher = `MATCH (p:ResourceVulnerabilityPosture)-[rel:AFFECTS]->()
WHERE p.scope_id IN $scope_ids
  AND rel.scope_id IN $scope_ids
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// WriteVulnerabilityPostures upserts :ResourceVulnerabilityPosture nodes and
// verified :AFFECTS edges to existing :CloudResource and :ContainerImage nodes.
func (w *GraphWriter) WriteVulnerabilityPostures(
	ctx context.Context,
	rows []PostureRow,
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
	var resEdgeParams []map[string]any
	var imgEdgeParams []map[string]any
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
		tags := slices.Clone(r.ImageTags)
		if tags == nil {
			tags = []string{}
		}
		nodeParams = append(nodeParams, map[string]any{
			"uid":                                 r.UID,
			"provider":                            r.Provider,
			"source_service":                      r.SourceService,
			"account_id":                          r.AccountID,
			"region":                              r.Region,
			"resource_type":                       r.ResourceType,
			"resource_id":                         r.ResourceID,
			"resource_arn":                        optStringParam(r.ResourceARN),
			"image_digest":                        optStringParam(r.ImageDigest),
			"image_tags":                          tags,
			"repository_name":                     optStringParam(r.RepositoryName),
			"platform":                            optStringParam(r.Platform),
			"scan_status":                         r.ScanStatus,
			"scan_status_reason":                  optStringParam(r.ScanStatusReason),
			"truncated":                           optBoolParam(r.Truncated),
			"critical_count":                      r.CriticalCount,
			"high_count":                          r.HighCount,
			"medium_count":                        r.MediumCount,
			"low_count":                           r.LowCount,
			"informational_count":                 r.InformationalCount,
			"total_findings_count":                r.TotalFindingsCount,
			"public_exploit_count":                r.PublicExploitCount,
			"critical_with_exploit_and_fix_count": r.CriticalWithExploitAndFixCount,
			"fix_os_update":                       r.FixOSUpdate,
			"fix_kernel_reboot":                   r.FixKernelReboot,
			"fix_app_dep":                         r.FixAppDep,
			"no_fix_yet":                          r.NoFixYet,
			"last_scanned_at":                     optStringParam(r.LastScannedAt),
			"observed_at":                         optStringParam(r.ObservedAt),
			"collector_instance_id":               optStringParam(r.CollectorInstanceID),
			"scope_id":                            rowScope,
			"generation_id":                       rowGen,
			"evidence_source":                     EvidenceSource,
		})
		for _, e := range r.AffectedResourceEdges {
			resUID := strings.TrimSpace(e.ResourceUID)
			if resUID == "" {
				continue
			}
			keepKeysByUID[r.UID] = append(keepKeysByUID[r.UID], r.UID+"|"+resUID)
			resEdgeParams = append(resEdgeParams, map[string]any{
				"posture_uid":     r.UID,
				"resource_uid":    resUID,
				"resource_type":   e.ResourceType,
				"resource_arn":    e.ResourceARN,
				"resource_id":     e.ResourceID,
				"platform":        e.Platform,
				"image_digest":    e.ImageDigest,
				"scope_id":        rowScope,
				"source_service":  r.SourceService,
				"generation_id":   rowGen,
				"evidence_source": EvidenceSource,
			})
		}
		for _, img := range r.AffectedImageEdges {
			digest := strings.ToLower(strings.TrimSpace(img.ImageDigest))
			imgUID := strings.TrimSpace(img.ImageUID)
			if digest == "" || imgUID == "" {
				continue
			}
			keepKeysByUID[r.UID] = append(keepKeysByUID[r.UID], r.UID+"|"+imgUID)
			imgEdgeParams = append(imgEdgeParams, map[string]any{
				"posture_uid":     r.UID,
				"image_digest":    digest,
				"image_uid":       imgUID,
				"platform":        strings.TrimSpace(img.Platform),
				"repository_name": strings.TrimSpace(img.RepositoryName),
				"scope_id":        rowScope,
				"source_service":  r.SourceService,
				"generation_id":   rowGen,
				"evidence_source": EvidenceSource,
			})
		}
	}

	reconcileStmts := buildScopedEdgeReconcileStatements(
		ReconcileVulnerabilityPostureEdgesCypher,
		uidsByScope,
		keepKeysByUID,
		w.batchSize,
		posturePhaseName,
		"edge=AFFECTS reconcile posture",
	)
	if len(reconcileStmts) > 0 {
		if err := w.dispatchRetract(ctx, reconcileStmts); err != nil {
			return err
		}
	}

	stmts := buildPhaseBatchStatements(PostureNodeUpsertCypher, nodeParams, w.batchSize, posturePhaseName, postureNodeLabel, "node=ResourceVulnerabilityPosture")
	if len(resEdgeParams) > 0 {
		stmts = append(stmts, buildPhaseBatchStatements(PostureAffectsResourceEdgeUpsertCypher, resEdgeParams, w.batchSize, posturePhaseName, edgeLabel, "edge=AFFECTS(posture->resource)")...)
	}
	if len(imgEdgeParams) > 0 {
		stmts = append(stmts, buildPhaseBatchStatements(PostureAffectsContainerImageEdgeUpsertCypher, imgEdgeParams, w.batchSize, posturePhaseName, edgeLabel, "edge=AFFECTS(posture->image)")...)
	}
	return w.dispatchWrite(ctx, stmts)
}

// RetractVulnerabilityPostures removes stale :ResourceVulnerabilityPosture
// nodes and prior-generation :AFFECTS edges for scopeIDs.
func (w *GraphWriter) RetractVulnerabilityPostures(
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
			Cypher:    RetractVulnerabilityPostureEdgesCypher,
			Parameters: map[string]any{
				"scope_ids":                                  scopeIDs,
				"generation_id":                              generationID,
				"evidence_source":                            EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey:       posturePhaseName,
				sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"edge=%s retract posture scopes=%d generation=%s", edgeLabel, len(scopeIDs), generationID,
				),
			},
		},
		{
			Operation: sourcecypher.OperationCanonicalRetract,
			Cypher:    RetractVulnerabilityPosturesCypher,
			Parameters: map[string]any{
				"scope_ids":                            scopeIDs,
				"generation_id":                        generationID,
				"active_uids":                          activeUIDs,
				"evidence_source":                      EvidenceSource,
				sourcecypher.StatementMetadataPhaseKey: posturePhaseName,
				sourcecypher.StatementMetadataEntityLabelKey: postureNodeLabel,
				sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
					"node=%s detach_delete scopes=%d generation=%s", postureNodeLabel, len(scopeIDs), generationID,
				),
			},
		},
	})
}

func buildScopedEdgeReconcileStatements(
	cypher string,
	uidsByScope map[string][]string,
	keepKeysByUID map[string][]string,
	batchSize int,
	phase string,
	summaryPrefix string,
) []sourcecypher.Statement {
	scopes := make([]string, 0, len(uidsByScope))
	for sc := range uidsByScope {
		if strings.TrimSpace(sc) != "" {
			scopes = append(scopes, sc)
		}
	}
	sort.Strings(scopes)
	var stmts []sourcecypher.Statement
	for _, sc := range scopes {
		uids := slices.Clone(uidsByScope[sc])
		sort.Strings(uids)
		uids = slices.Compact(uids)
		for _, uidBatch := range chunkStrings(uids, batchSize) {
			keepKeys := make([]string, 0)
			for _, uid := range uidBatch {
				keepKeys = append(keepKeys, keepKeysByUID[uid]...)
			}
			sort.Strings(keepKeys)
			keepKeys = slices.Compact(keepKeys)
			stmts = append(stmts, sourcecypher.Statement{
				Operation: sourcecypher.OperationCanonicalRetract,
				Cypher:    cypher,
				Parameters: map[string]any{
					"uids":                                 uidBatch,
					"scope_id":                             sc,
					"keepkeys":                             keepKeys,
					"evidence_source":                      EvidenceSource,
					sourcecypher.StatementMetadataPhaseKey: phase,
					sourcecypher.StatementMetadataEntityLabelKey: edgeLabel,
					sourcecypher.StatementMetadataSummaryKey: fmt.Sprintf(
						"%s uids=%d keep=%d", summaryPrefix, len(uidBatch), len(keepKeys),
					),
				},
			})
		}
	}
	return stmts
}

func buildPhaseBatchStatements(cypher string, rows []map[string]any, batchSize int, phase, label, summary string) []sourcecypher.Statement {
	var stmts []sourcecypher.Statement
	for start := 0; start < len(rows); start += batchSize {
		end := min(start+batchSize, len(rows))
		batch := rows[start:end]
		stmts = append(stmts, sourcecypher.Statement{
			Operation: sourcecypher.OperationCanonicalUpsert,
			Cypher:    cypher,
			Parameters: map[string]any{
				"rows":                                 batch,
				sourcecypher.StatementMetadataPhaseKey: phase,
				sourcecypher.StatementMetadataEntityLabelKey: label,
				sourcecypher.StatementMetadataSummaryKey:     fmt.Sprintf("%s batch=%d", summary, len(batch)),
			},
		})
	}
	return stmts
}
