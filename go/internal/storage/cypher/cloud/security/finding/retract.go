// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package finding

import (
	"context"
	"fmt"
	"sort"
	"strings"

	secfinding "github.com/eshu-hq/eshu/go/internal/security/finding"
	sourcecypher "github.com/eshu-hq/eshu/go/internal/storage/cypher"
)

// RetractAffectsEdgesCypher deletes prior-generation :AFFECTS edges owned by
// one (scope_id, source_service) pair without disturbing other source services.
const RetractAffectsEdgesCypher = `MATCH (f:CloudSecurityFinding)-[rel:AFFECTS]->()
WHERE (f.scope_id IN $scope_ids OR any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids))
  AND rel.scope_id IN $scope_ids
  AND rel.source_service = $source_service
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

// RetractFindingsCypher removes prior-generation :CloudSecurityFinding nodes
// owned by (scope_id, source_service) when running without a read probe.
// Primary-scope-only by design so no-reader fallback fails safe stale rather
// than DETACH DELETEing a coalesced node primary-owned by another scope.
const RetractFindingsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.scope_id IN $scope_ids
  AND f.source_service = $source_service
  AND f.evidence_source = $evidence_source
  AND coalesce(f.generation_id, '') <> $generation_id
DETACH DELETE f`

// RetractScopeFindingsCypher removes all :CloudSecurityFinding nodes owned by
// (scope_id, source_service) regardless of generation_id. Primary-scope-only
// by design so no-reader fallback never DETACH DELETEs a coalesced node
// primary-owned by another scope.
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

const lookupFindingsByContributingScopeIDsCypher = `MATCH (f:CloudSecurityFinding)
WHERE any(s IN coalesce(f.scope_ids, []) WHERE s IN $scope_ids)
RETURN f.uid AS uid,
       coalesce(f.scope_id, '') AS scope_id,
       coalesce(f.source_service, '') AS source_service,
       coalesce(f.generation_id, '') AS generation_id,
       coalesce(f.source_contributions_json, '') AS source_contributions_json`

const retractByUIDsEdgesCypher = `UNWIND $uids AS finding_uid
MATCH (f:CloudSecurityFinding {uid: finding_uid})-[rel:AFFECTS]->()
WHERE rel.scope_id IN $scope_ids
  AND rel.source_service = $source_service
  AND rel.evidence_source = $evidence_source
  AND coalesce(rel.generation_id, '') <> $generation_id
DELETE rel`

const retractByUIDsCypher = `MATCH (f:CloudSecurityFinding)
WHERE f.uid IN $uids
  AND f.evidence_source = $evidence_source
DETACH DELETE f`

const deleteStaleEdgePairsCypher = `UNWIND $rows AS row
MATCH (f:CloudSecurityFinding {uid: row.finding_uid})-[rel:AFFECTS]->(r:CloudResource {uid: row.resource_uid})
WHERE rel.evidence_source = $evidence_source
DELETE rel`

const deleteStaleImageEdgePairsCypher = `UNWIND $rows AS row
MATCH (f:CloudSecurityFinding {uid: row.finding_uid})-[rel:AFFECTS]->(img:ContainerImage {uid: row.image_uid, digest: row.image_digest})
WHERE rel.evidence_source = $evidence_source
DELETE rel`

const deleteDowngradeEdgesAllCypher = `MATCH (f:CloudSecurityFinding)-[rel:AFFECTS]->()
WHERE f.uid IN $uids
  AND rel.evidence_source = $evidence_source
DELETE rel`

const reconcileDowngradeEdgesByUIDsCypher = `MATCH (f:CloudSecurityFinding)-[rel:AFFECTS]->(target)
WHERE f.uid IN $uids
  AND rel.evidence_source = $evidence_source
  AND NOT (f.uid + '|' + coalesce(target.uid, '')) IN $keepkeys
DELETE rel`

func collectStaleWriteEdgePairs(
	uid string,
	prevContribs map[string]Contribution,
	merged Row,
) []map[string]any {
	if len(prevContribs) == 0 {
		return nil
	}
	keepRes := make(map[string]struct{}, len(merged.AffectedResourceEdges))
	for _, e := range merged.AffectedResourceEdges {
		if resUID := strings.TrimSpace(e.ResourceUID); resUID != "" {
			keepRes[resUID] = struct{}{}
		}
	}
	seenStale := make(map[string]struct{})
	var staleRes []string
	for _, prev := range prevContribs {
		for _, e := range prev.AffectedResourceEdges {
			resUID := strings.TrimSpace(e.ResourceUID)
			if resUID == "" {
				continue
			}
			if _, kept := keepRes[resUID]; kept {
				continue
			}
			if _, dup := seenStale[resUID]; !dup {
				seenStale[resUID] = struct{}{}
				staleRes = append(staleRes, resUID)
			}
		}
	}
	sort.Strings(staleRes)
	out := make([]map[string]any, 0, len(staleRes))
	for _, resUID := range staleRes {
		out = append(out, map[string]any{
			"finding_uid":  uid,
			"resource_uid": resUID,
		})
	}
	return out
}

func collectStaleWriteImageEdgePairs(
	uid string,
	prevContribs map[string]Contribution,
	merged Row,
) []map[string]any {
	if len(prevContribs) == 0 {
		return nil
	}
	keepImgs := make(map[string]struct{}, len(merged.AffectedImageEdges))
	for _, img := range merged.AffectedImageEdges {
		key := strings.ToLower(strings.TrimSpace(img.ImageDigest)) + "|" + strings.TrimSpace(img.ImageUID)
		if key != "|" {
			keepImgs[key] = struct{}{}
		}
	}
	seenStale := make(map[string]ImageEdge)
	var staleKeys []string
	for _, prev := range prevContribs {
		for _, img := range prev.AffectedImageEdges {
			digest := strings.ToLower(strings.TrimSpace(img.ImageDigest))
			imgUID := strings.TrimSpace(img.ImageUID)
			if digest == "" || imgUID == "" {
				continue
			}
			key := digest + "|" + imgUID
			if _, kept := keepImgs[key]; kept {
				continue
			}
			if _, dup := seenStale[key]; !dup {
				seenStale[key] = ImageEdge{ImageDigest: digest, ImageUID: imgUID}
				staleKeys = append(staleKeys, key)
			}
		}
	}
	sort.Strings(staleKeys)
	out := make([]map[string]any, 0, len(staleKeys))
	for _, k := range staleKeys {
		img := seenStale[k]
		out = append(out, map[string]any{
			"finding_uid":  uid,
			"image_digest": img.ImageDigest,
			"image_uid":    img.ImageUID,
		})
	}
	return out
}

func classifyRetractCandidates(
	candidates []existingCandidate,
	scopeIDs []string,
	sourceNorm string,
	generationID string,
	activeUIDs []string,
) (keptEdgeCandidateUIDs []string, downgradeRows []Row, deleteUIDs []string, err error) {
	activeSet := make(map[string]struct{}, len(activeUIDs))
	for _, uid := range activeUIDs {
		activeSet[uid] = struct{}{}
	}
	scopeSet := make(map[string]struct{}, len(scopeIDs))
	for _, id := range scopeIDs {
		scopeSet[id] = struct{}{}
	}

	for _, c := range candidates {
		contribs := parseExistingContributions(c)
		if len(contribs) == 0 {
			continue
		}
		var hasTargetSource, matchedAny bool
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
		if !hasTargetSource {
			continue
		}
		if !matchedAny {
			keptEdgeCandidateUIDs = append(keptEdgeCandidateUIDs, c.UID)
			continue
		}
		if len(contribs) == 0 {
			deleteUIDs = append(deleteUIDs, c.UID)
			continue
		}
		merged, err := MergeContributions(c.UID, contribs, nil)
		if err != nil {
			return nil, nil, nil, err
		}
		downgradeRows = append(downgradeRows, merged)
	}
	sort.Strings(keptEdgeCandidateUIDs)
	sort.Strings(deleteUIDs)
	return keptEdgeCandidateUIDs, downgradeRows, deleteUIDs, nil
}

func appendDowngradeStatements(
	stmts []sourcecypher.Statement,
	downgradeRows []Row,
	batchSize int,
	sourceNorm string,
	generationID string,
) ([]sourcecypher.Statement, error) {
	if len(downgradeRows) == 0 {
		return stmts, nil
	}
	downgradeUIDs := make([]string, 0, len(downgradeRows))
	keepKeysByUID := make(map[string][]string, len(downgradeRows))
	nodeParams := make([]map[string]any, 0, len(downgradeRows))
	edgeParams := make([]map[string]any, 0, len(downgradeRows))
	var imageEdgeParams []map[string]any
	for _, r := range downgradeRows {
		downgradeUIDs = append(downgradeUIDs, r.UID)
		for _, edge := range r.AffectedResourceEdges {
			if resUID := strings.TrimSpace(edge.ResourceUID); resUID != "" {
				keepKeysByUID[r.UID] = append(keepKeysByUID[r.UID], r.UID+"|"+resUID)
			}
		}
		for _, img := range r.AffectedImageEdges {
			if key := strings.TrimSpace(img.ImageUID); key != "" {
				keepKeysByUID[r.UID] = append(keepKeysByUID[r.UID], r.UID+"|"+key)
			}
		}
		params, err := buildNodeRowParams(r)
		if err != nil {
			return nil, err
		}
		nodeParams = append(nodeParams, params)
		edgeParams = append(edgeParams, buildEdgeRowParams(r, "", generationID)...)
		imageEdgeParams = append(imageEdgeParams, buildImageEdgeRowParams(r, "", generationID)...)
	}
	sort.Strings(downgradeUIDs)
	for _, uidBatch := range chunkStrings(downgradeUIDs, batchSize) {
		var batchKeepKeys []string
		for _, uid := range uidBatch {
			batchKeepKeys = append(batchKeepKeys, keepKeysByUID[uid]...)
		}
		sort.Strings(batchKeepKeys)
		if len(batchKeepKeys) == 0 {
			stmts = append(stmts, buildDowngradeEdgeRetractStmt(deleteDowngradeEdgesAllCypher, uidBatch, nil, sourceNorm, generationID))
		} else {
			stmts = append(stmts, buildDowngradeEdgeRetractStmt(reconcileDowngradeEdgesByUIDsCypher, uidBatch, batchKeepKeys, sourceNorm, generationID))
		}
	}
	stmts = append(stmts, buildBatchStatements(NodeUpsertCypher, nodeParams, batchSize, nodeLabel, "node=CloudSecurityFinding downgrade")...)
	if len(edgeParams) > 0 {
		stmts = append(stmts, buildBatchStatements(AffectsEdgeUpsertCypher, edgeParams, batchSize, edgeLabel, "edge=AFFECTS downgrade")...)
	}
	if len(imageEdgeParams) > 0 {
		stmts = append(stmts, buildBatchStatements(AffectsContainerImageEdgeUpsertCypher, imageEdgeParams, batchSize, edgeLabel, "edge=AFFECTS(ContainerImage) downgrade")...)
	}
	return stmts, nil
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
	if err := w.loadCandidateBatch(ctx, seen, lookupFindingsByContributingScopeIDsCypher, map[string]any{"scope_ids": scopeIDs}); err != nil {
		return nil, err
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

// ListScopeSourceServices returns the sorted, deduplicated set of source_service
// names currently contributing to :CloudSecurityFinding nodes owned by any of
// scopeIDs (including coalesced cross-scope nodes matched via accountIDs).
// When the writer has no reader, it falls back to secfinding.KnownFindingSourceServices
// so vanished feeds still undergo lifecycle retraction on zero-finding generations.
func (w *GraphWriter) ListScopeSourceServices(
	ctx context.Context,
	scopeIDs []string,
	accountIDs []string,
) ([]string, error) {
	if len(scopeIDs) == 0 {
		return nil, nil
	}
	if w.reader == nil {
		return secfinding.KnownFindingSourceServices(), nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	candidates, err := w.loadCandidateFindings(ctx, scopeIDs, accountIDs)
	if err != nil {
		return nil, err
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	scopeSet := make(map[string]struct{}, len(scopeIDs))
	for _, id := range scopeIDs {
		scopeSet[id] = struct{}{}
	}
	seen := make(map[string]struct{})
	for _, c := range candidates {
		contribs := parseExistingContributions(c)
		for _, item := range contribs {
			if _, ok := scopeSet[item.ScopeID]; !ok {
				continue
			}
			svc := strings.ToLower(strings.TrimSpace(item.SourceService))
			if svc != "" {
				seen[svc] = struct{}{}
			}
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(seen))
	for svc := range seen {
		out = append(out, svc)
	}
	sort.Strings(out)
	return out, nil
}
