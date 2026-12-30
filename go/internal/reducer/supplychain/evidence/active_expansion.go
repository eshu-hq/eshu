// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package evidence

import (
	"github.com/eshu-hq/eshu/go/internal/reducer/facts/payload"
	"github.com/eshu-hq/eshu/go/internal/reducer/supplychain/finding"
)

// SupplyChainMissingActiveEvidenceExpansionLimit defines a supply-chain domain constant in the evidence package.
const SupplyChainMissingActiveEvidenceExpansionLimit = "active supply-chain evidence expansion limit reached"

// MarkSupplyChainImpactFindingsActiveExpansionTruncated executes supply-chain reducer logic in the evidence package.
func MarkSupplyChainImpactFindingsActiveExpansionTruncated(
	findings []finding.SupplyChainImpactFinding,
) []finding.SupplyChainImpactFinding {
	for i := range findings {
		findings[i].MissingEvidence = payload.UniqueSortedStrings(append(
			findings[i].MissingEvidence,
			SupplyChainMissingActiveEvidenceExpansionLimit,
		))
		findings[i] = finding.WithSupplyChainImpactPriority(findings[i])
	}
	return findings
}
