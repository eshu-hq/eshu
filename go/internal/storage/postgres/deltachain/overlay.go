// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package deltachain

import "github.com/eshu-hq/eshu/go/internal/facts"

// FoldOverlayCandidates folds candidate base rows across a multi-link
// incremental delta chain [F, D1, ..., Dk] in chronological order, retaining
// only surviving prior candidate rows (never leaking repository facts,
// tombstones, or active Dk rows that the caller already holds). Returns
// scopeMismatch=true if any delta link D1..Dk lacks a delta_generation
// repository fact.
func FoldOverlayCandidates(
	chainGenIDs []string,
	candidates []facts.Envelope,
	inputsForGen func(genID string) []facts.Envelope,
) (kept []facts.Envelope, scopeMismatch bool) {
	if len(chainGenIDs) < 2 {
		return nil, false
	}
	candidateByGen := make(map[string][]facts.Envelope, len(chainGenIDs)-1)
	candidateIDs := make(map[string]struct{}, len(candidates))
	for _, env := range candidates {
		candidateByGen[env.GenerationID] = append(candidateByGen[env.GenerationID], env)
		candidateIDs[env.FactID] = struct{}{}
	}
	acc := candidateByGen[chainGenIDs[0]]
	for i := 1; i < len(chainGenIDs); i++ {
		genID := chainGenIDs[i]
		deltaInputs := inputsForGen(genID)
		deltaScope := facts.ParseDeltaScope(deltaInputs)
		if !deltaScope.IsDelta {
			return nil, true
		}
		if i < len(chainGenIDs)-1 {
			layer := make([]facts.Envelope, 0, len(deltaInputs)+len(candidateByGen[genID]))
			layerSeen := make(map[string]struct{}, len(deltaInputs))
			for _, env := range deltaInputs {
				layer = append(layer, env)
				layerSeen[env.FactID] = struct{}{}
			}
			for _, env := range candidateByGen[genID] {
				if _, dup := layerSeen[env.FactID]; !dup {
					layer = append(layer, env)
				}
			}
			folded := facts.OverlayDeltaBase(acc, layer, deltaScope)
			nextAcc := make([]facts.Envelope, 0, len(folded))
			for _, env := range folded {
				if _, isCand := candidateIDs[env.FactID]; isCand {
					nextAcc = append(nextAcc, env)
				}
			}
			acc = nextAcc
		} else {
			folded := facts.OverlayDeltaBase(acc, deltaInputs, deltaScope)
			nextAcc := make([]facts.Envelope, 0, len(folded))
			for _, env := range folded {
				if env.GenerationID == genID {
					continue
				}
				if _, isCand := candidateIDs[env.FactID]; isCand {
					nextAcc = append(nextAcc, env)
				}
			}
			acc = nextAcc
		}
	}
	return acc, false
}
