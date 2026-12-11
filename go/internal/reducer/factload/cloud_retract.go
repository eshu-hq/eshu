// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package factload

import (
	"context"
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu/go/internal/facts"
	reducercontract "github.com/eshu-hq/eshu/go/internal/reducer/contract"
)

// CloudResourceRowUIDSet collects the non-blank row["uid"] values of extracted
// node rows so generation-diff node retraction compares stable CloudResource
// identities across providers without duplicating diff loops.
func CloudResourceRowUIDSet(rows []map[string]any) map[string]struct{} {
	set := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if uid, _ := row["uid"].(string); uid != "" {
			set[uid] = struct{}{}
		}
	}
	return set
}

// RetractDeadCloudResourceNodes runs one generation-diff retract: it resolves
// the scope's predecessor generation, loads that generation's source facts,
// extracts their node uids, diffs against currentUIDs, and hands the
// predecessor-only uids to retracter in sorted order.
//
// A nil retracter or nil priorGeneration skips the retract. A scope with no
// predecessor or an empty diff issues no retract call. Errors from retract
// are mapped with reducercontract.ClassifyCloudRetractError so undrained
// cloud admission defers without eroding retry budgets.
func RetractDeadCloudResourceNodes(
	ctx context.Context,
	loader FactLoader,
	priorGeneration reducercontract.PriorGenerationID,
	retracter reducercontract.CloudResourceNodeRetracter,
	scopeID string,
	generationID string,
	factKinds []string,
	extractUIDs func([]facts.Envelope) (map[string]struct{}, error),
	currentUIDs map[string]struct{},
	evidenceSource string,
) (int, error) {
	if retracter == nil || priorGeneration == nil {
		return 0, nil
	}
	prior, found, err := priorGeneration(ctx, scopeID, generationID)
	if err != nil {
		return 0, fmt.Errorf("resolve prior generation for cloud resource retract: %w", err)
	}
	if !found {
		return 0, nil
	}
	priorEnvelopes, err := LoadFactsForKinds(ctx, loader, scopeID, prior, factKinds)
	if err != nil {
		return 0, fmt.Errorf("load prior generation facts for cloud resource retract: %w", err)
	}
	priorUIDs, err := extractUIDs(priorEnvelopes)
	if err != nil {
		return 0, fmt.Errorf("extract prior generation uids for cloud resource retract: %w", err)
	}
	candidates := make([]string, 0, len(priorUIDs))
	for uid := range priorUIDs {
		if _, current := currentUIDs[uid]; !current {
			candidates = append(candidates, uid)
		}
	}
	if len(candidates) == 0 {
		return 0, nil
	}
	sort.Strings(candidates)
	var retracted int
	if scoped, ok := retracter.(reducercontract.ScopedCloudResourceNodeRetracter); ok {
		retracted, err = scoped.RetractDeadCloudResourceNodesForScope(ctx, scopeID, candidates, evidenceSource)
	} else {
		retracted, err = retracter.RetractDeadCloudResourceNodes(ctx, candidates, evidenceSource)
	}
	if err != nil {
		return 0, reducercontract.ClassifyCloudRetractError(fmt.Errorf("retract dead cloud resource nodes: %w", err))
	}
	return retracted, nil
}
