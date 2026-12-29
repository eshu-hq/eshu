// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package scanner

import "time"

// DefaultScanInterval is the plan bucket when the Go-modules section sets no
// scan_interval.
const DefaultScanInterval = 24 * time.Hour

// FenceReasonStaleEvidence labels a generation retracted because the repository
// moved off the commit it measured and no successor landed in time.
const FenceReasonStaleEvidence = "stale_evidence"

const staleEvidenceRotations = 2

// FenceDecision is what one page's commit-skew check found.
type FenceDecision struct {
	Fences          []StaleEvidenceFence
	SkippedNoCommit int
	HistoryPruned   int
}

// StaleEvidence applies the commit-skew rule to one page, using the slot count
// read with that page.
func StaleEvidence(
	repositories []GoModuleRepository,
	observedAt time.Time,
	interval time.Duration,
	slotCount int,
) FenceDecision {
	bound := staleEvidenceRotations * time.Duration(max(slotCount, 1)) * interval
	var decision FenceDecision
	for _, repository := range repositories {
		if !repository.HasGoEvidence || repository.EvidenceGenerationID == "" {
			continue
		}
		if repository.EvidenceCommitSHA == "" {
			decision.SkippedNoCommit++
			continue
		}
		if repository.SourceCommitSHA == "" || repository.SourceCommitSHA == repository.EvidenceCommitSHA {
			continue
		}
		pruned := repository.EvidenceLeftAt.IsZero()
		if !pruned && observedAt.Sub(repository.EvidenceLeftAt) <= bound {
			continue
		}
		scopeID, err := GoReachabilityScopeID(repository.RepositoryID)
		if err != nil {
			continue
		}
		decision.Fences = append(decision.Fences, StaleEvidenceFence{
			ScopeID:      scopeID,
			GenerationID: repository.EvidenceGenerationID,
		})
		if pruned {
			decision.HistoryPruned++
		}
	}
	return decision
}
