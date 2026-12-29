// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"

	collectorcontract "github.com/eshu-hq/eshu/go/internal/contract/collector"
)

// CommitDispositionKind aliases the Layer 0 commit disposition enum.
type CommitDispositionKind = collectorcontract.CommitDispositionKind

const (
	// CommitDispositionCommitted aliases the Layer 0 committed disposition.
	CommitDispositionCommitted = collectorcontract.CommitDispositionCommitted
	// CommitDispositionRefused aliases the Layer 0 refused disposition.
	CommitDispositionRefused = collectorcontract.CommitDispositionRefused
	// CommitDispositionUnchangedSkip aliases the Layer 0 unchanged-skip disposition.
	CommitDispositionUnchangedSkip = collectorcontract.CommitDispositionUnchangedSkip
)

// CommitRefusal aliases the Layer 0 commit refusal record.
type CommitRefusal = collectorcontract.CommitRefusal

// CommitDisposition aliases the Layer 0 per-commit disposition box.
type CommitDisposition = collectorcontract.CommitDisposition

// WithCommitDisposition aliases the Layer 0 disposition context constructor.
var WithCommitDisposition = collectorcontract.WithCommitDisposition

// MarkCommitRefused aliases the Layer 0 refusal marker.
var MarkCommitRefused = collectorcontract.MarkCommitRefused

// MarkCommitUnchangedSkip aliases the Layer 0 unchanged-skip marker.
var MarkCommitUnchangedSkip = collectorcontract.MarkCommitUnchangedSkip

// MarkCommitFreshnessSkip aliases the Layer 0 freshness-skip marker.
var MarkCommitFreshnessSkip = collectorcontract.MarkCommitFreshnessSkip

// MarkCommitFinalizedReplay aliases the Layer 0 finalized-replay marker.
var MarkCommitFinalizedReplay = collectorcontract.MarkCommitFinalizedReplay

// commitRefused reports whether ctx carries a box marked refused.
func commitRefused(ctx context.Context) bool {
	return collectorcontract.CommitRefused(ctx)
}
