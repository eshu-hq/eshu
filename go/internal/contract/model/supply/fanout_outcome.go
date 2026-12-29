// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

// FanOutState is the one lease-fenced update a pass makes to its own queue
// item: rewrite (or clear) the list of holders it did not reach, and consume the
// origin stamp it saw. The list is touched only when ReplaceRemaining is set, so
// an empty Remaining never means "clear" by accident; with ReplaceRemaining set
// an empty Remaining clears the list, and a non-empty one also marks the item so
// its acknowledgement returns it to pending and the next claim drains the list.
// The stamp is consumed only while the stored stamp still equals ExpectedOrigin,
// so a newer stamp written since the claim survives.
type FanOutState struct {
	Remaining        []string
	SBOMRemaining    []string
	ReplaceRemaining bool
	ConsumeOrigin    bool
	ExpectedOrigin   map[string]any
	// ExpectedOriginIgnoresToken compares the stored stamp with
	// ExpectedOrigin without the origin's fencing token. The handler sets it
	// only from the decision that also fed its replay-flag clear, and only
	// when that pass proved itself disjoint from the stamped set (#11757); a
	// scoped pass, an overlap, continuation debt and the manifest marker
	// leave it false, so the consume compares exactly.
	ExpectedOriginIgnoresToken bool
	// ClearOwed removes the owed marker: every holder this commit owes has been
	// reopened, or the owed work moved to the continuation list.
	ClearOwed bool
	// FullPassMarker, when non-nil, replaces the item's full-pass marker
	// (PayloadKeyFullPassMarker, #10972 D2) under the same lease fence.
	FullPassMarker map[string]any
}

// FanOutShadowWouldSkip means the holder met every PR1 freshness
// condition for a future skip (succeeded at its active generation, a
// generation-bound watermark strictly newer than the origin pass, no
// owed debt, a token-bearing bounded-or-sentinel origin) but PR1 still
// reopened it: the outcome counts the would-skip, it does not take it
// (#11613). PR2 enables the skip only if this share predicts
// arrival/service under 0.5.
const FanOutShadowWouldSkip FanOutOutcome = "shadow_would_skip"

// FanOutStampWidened means a queued item, or an in-flight one already
// flagged, had a stamp that did not name this change, and the reopen merged
// the change into it without touching anything else (#10972).
const FanOutStampWidened FanOutOutcome = "stamp_widened"

// FanOutEnqueued means the holder's active generation had no queue item and
// one was created.
const FanOutEnqueued FanOutOutcome = "enqueued"

// FanOutPendingNoop means the item was already queued or already flagged.
const FanOutPendingNoop FanOutOutcome = "pending_noop"

// FanOutReplayFlagged means a claimed or running item was marked so its
// success acknowledgement returns it to pending once.
const FanOutReplayFlagged FanOutOutcome = "replay_flagged"

// FanOutReopened means a succeeded item went back to pending.
const FanOutReopened FanOutOutcome = "reopened"

// FanOutOutcome is what reopening one holder did.
type FanOutOutcome string
