// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package crossplane

import (
	"context"
	"fmt"

	"github.com/eshu-hq/eshu/go/internal/reducer/payloadcore"
)

// crossplaneSatisfiedByEdgeExistsCypher confirms, per (claim_uid, xrd_uid)
// pair, whether a SATISFIED_BY edge actually exists in the graph (issue
// #5476 P1-b). cypher.CrossplaneSatisfiedByEdgeWriter's MATCH-MATCH-MERGE
// deliberately no-ops -- returning nil, not an error -- when either endpoint
// node is absent (self-healing by design: the edge commits on a later
// generation once both endpoints exist), so WriteCrossplaneSatisfiedByEdges
// returning nil does NOT prove every row actually got an edge. This read
// re-confirms the concrete fact after the write.
//
// The UNWIND-bound variable ("candidate") is deliberately distinct from both
// RETURN aliases, per the NornicDB UNWIND variable-shadowing pitfall
// (docs/internal/nornicdb/pitfalls.md): reusing the UNWIND binding
// name as a RETURN alias silently returns zero rows with no error on the
// pinned backends. This statement is read-only (RETURN, no SET), so it is
// not subject to the separate bare-MATCH SET no-op (issue #5652) that
// motivated the analogous postureCloudResourceExistingUIDsCypher pattern
// this mirrors.
const crossplaneSatisfiedByEdgeExistsCypher = `UNWIND $rows AS candidate
MATCH (claim:K8sResource {uid: candidate.claim_uid})-[:SATISFIED_BY]->(xrd:CrossplaneXRD {uid: candidate.xrd_uid})
RETURN candidate.claim_uid AS confirmed_claim_uid, candidate.xrd_uid AS confirmed_xrd_uid`

// crossplaneImplementsEdgeExistsCypher confirms, per (claim_uid, xrd_uid)
// pair, whether an IMPLEMENTS edge owned by this scope and evidence source
// actually exists in the graph post-write. Uses the same distinct UNWIND
// variable ("candidate") as crossplaneSatisfiedByEdgeExistsCypher.
const crossplaneImplementsEdgeExistsCypher = `UNWIND $rows AS candidate
MATCH (comp:CrossplaneComposition {uid: candidate.claim_uid})-[:IMPLEMENTS {scope_id: $scope_id, evidence_source: $evidence_source}]->(xrd:CrossplaneXRD {uid: candidate.xrd_uid})
RETURN candidate.claim_uid AS confirmed_claim_uid, candidate.xrd_uid AS confirmed_xrd_uid`

func crossplaneEdgePairKey(row map[string]any) string {
	return payloadcore.AnyToString(row["claim_uid"]) + "->" + payloadcore.AnyToString(row["xrd_uid"])
}

// confirmWrittenCrossplaneSatisfiedByEdges filters rows down to the subset
// whose SATISFIED_BY edge is confirmed present in the graph, post-write
// (issue #5476 P1-b). Recording an unconfirmed row into the redrive ledger
// would permanently fence a target this handler never actually satisfied --
// the exact silent false-negative the ledger exists to prevent -- so a row
// whose edge cannot be confirmed is simply dropped, never fenced: the next
// cross-scope redrive sweep re-enqueues it (correct, if wasteful), matching
// this file's own "never under-inclusion, but also never a false positive"
// ledger doctrine (see recordRedriveLedger's doc comment).
//
// h.EdgeExistenceReader nil returns (nil, nil) -- no rows confirmed, no
// graph read attempted -- so the caller's ledger write is skipped entirely
// for every row rather than assuming success. This is the safe default: an
// unwired reader must never let this handler blindly re-adopt the
// pre-#5476-P1-b behavior of trusting a nil write error as proof of a
// committed edge.
func (h CrossplaneSatisfiedByMaterializationHandler) confirmWrittenCrossplaneSatisfiedByEdges(
	ctx context.Context,
	rows []map[string]any,
) ([]map[string]any, error) {
	return h.confirmWrittenCrossplaneEdges(
		ctx,
		rows,
		crossplaneSatisfiedByRelType,
		crossplaneSatisfiedByEdgeExistsCypher,
		nil,
		"confirm written crossplane satisfied-by edges",
	)
}

// confirmWrittenCrossplaneImplementsEdges filters rows down to the subset
// whose scope-owned IMPLEMENTS edge is confirmed present in the graph,
// post-write. Mirrors confirmWrittenCrossplaneSatisfiedByEdges: a nil
// EdgeExistenceReader returns (nil, nil) conservatively.
func (h CrossplaneSatisfiedByMaterializationHandler) confirmWrittenCrossplaneImplementsEdges(
	ctx context.Context,
	targetScopeID string,
	rows []map[string]any,
) ([]map[string]any, error) {
	return h.confirmWrittenCrossplaneEdges(
		ctx,
		rows,
		crossplaneImplementsRelType,
		crossplaneImplementsEdgeExistsCypher,
		map[string]any{
			"scope_id":        targetScopeID,
			"evidence_source": crossplaneSatisfiedByEdgeEvidenceSource,
		},
		"confirm written crossplane implements edges",
	)
}

func (h CrossplaneSatisfiedByMaterializationHandler) confirmWrittenCrossplaneEdges(
	ctx context.Context,
	rows []map[string]any,
	relType string,
	cypher string,
	extraParams map[string]any,
	errPrefix string,
) ([]map[string]any, error) {
	if h.EdgeExistenceReader == nil || len(rows) == 0 {
		return nil, nil
	}

	matchingRows := make([]map[string]any, 0, len(rows))
	candidates := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if payloadcore.AnyToString(row["rel_type"]) != relType {
			continue
		}
		matchingRows = append(matchingRows, row)
		candidates = append(candidates, map[string]any{
			"claim_uid": row["claim_uid"],
			"xrd_uid":   row["xrd_uid"],
		})
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	params := make(map[string]any)
	for key, value := range extraParams {
		params[key] = value
	}
	params["rows"] = candidates

	confirmed, err := h.EdgeExistenceReader.Run(ctx, cypher, params)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", errPrefix, err)
	}

	confirmedPairs := make(map[string]struct{}, len(confirmed))
	for _, record := range confirmed {
		claimUID := payloadcore.AnyToString(record["confirmed_claim_uid"])
		xrdUID := payloadcore.AnyToString(record["confirmed_xrd_uid"])
		if claimUID == "" || xrdUID == "" {
			continue
		}
		confirmedPairs[claimUID+"->"+xrdUID] = struct{}{}
	}

	filtered := make([]map[string]any, 0, len(matchingRows))
	for _, row := range matchingRows {
		if _, ok := confirmedPairs[crossplaneEdgePairKey(row)]; ok {
			filtered = append(filtered, row)
		}
	}
	return filtered, nil
}
