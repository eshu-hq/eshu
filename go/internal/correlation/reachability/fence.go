// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reachability

import scannercontract "github.com/eshu-hq/eshu/go/internal/contract/scanner"

// FenceReasonStaleEvidence labels a generation retracted because the repository
// moved off the commit it measured and no successor landed in time.
const FenceReasonStaleEvidence = scannercontract.FenceReasonStaleEvidence

// FenceDecision aliases the Layer 0 stale-evidence fence decision.
type FenceDecision = scannercontract.FenceDecision

// StaleEvidence aliases the Layer 0 commit-skew stale-evidence evaluator.
var StaleEvidence = scannercontract.StaleEvidence
