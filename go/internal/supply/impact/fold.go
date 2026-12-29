// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package impact

import (
	"fmt"

	contractsupply "github.com/eshu-hq/eshu/go/internal/contract/model/supply"
	"github.com/eshu-hq/eshu/go/internal/facts"
)

// FileFoldAdder is the mutation seam of the parser-file reachability fold.
// The fold's retryable snapshot travels as contractsupply.FileFoldSnapshot
// (which Layer 0 can name) while folded files append through this interface
// (which names facts.Envelope). The reach package's fold is the only
// implementation; a snapshot from any other implementation fails the load
// closed instead of silently skipping files.
type FileFoldAdder interface {
	Add(facts.Envelope) bool
}

// FoldAdd folds one file envelope, failing closed when the snapshot does
// not implement the adder seam.
func FoldAdd(fold contractsupply.FileFoldSnapshot, envelope facts.Envelope) (bool, error) {
	adder, ok := fold.(FileFoldAdder)
	if !ok || adder == nil {
		return false, fmt.Errorf("list active supply chain impact facts: file fold snapshot does not implement the adder seam")
	}
	return adder.Add(envelope), nil
}

// PayloadBudgetSpent reports whether the raw payload bytes the call has kept
// so far exceed limit (zero is unlimited). It is checked before each payload
// page and identity page, so the page that crosses the limit is kept and no
// later page is fetched (#9781).
func PayloadBudgetSpent(stats *contractsupply.SupplyChainImpactActiveEvidenceLoadStats, limit int64) bool {
	return limit > 0 && stats.RetainedPayloadBytes > limit
}
