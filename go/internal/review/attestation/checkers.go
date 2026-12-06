// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package attestation

import "context"

// LaneRequest is what a receipt-less lane checker gets after an agent push
// carried no matching receipt.
type LaneRequest struct {
	RepoRoot string
	Branch   string
	// Head is HEAD^{commit}, which the ref rules already proved equals the
	// pushed sha.
	Head  string
	Paths Paths
	// Stored is the receipt at Paths.Receipt, nil when it is missing or
	// unreadable (see StoredErr).
	Stored    *Receipt
	StoredErr error
	// Failure is why the receipt did not verify: a *MissingReceiptError, a
	// *MismatchError, or another error such as a dirty worktree.
	Failure        error
	Classification Classification
	Chain          []Ancestor
}

// LaneFailure is one lane's first failing criterion.
type LaneFailure struct {
	Lane   string
	Reason string
}

// LaneVerdict is the result of the receipt-less lane check.
type LaneVerdict struct {
	Passed bool
	// Lane names the lane that passed, for the push log.
	Lane string
	// AnchorHead and Counts are measured evidence logged with a pass.
	AnchorHead string
	Counts     map[string]int
	// Unenforced lists criteria the lane does not check, logged with a pass.
	Unenforced []string
	// Failures lists each lane's first failing criterion; the refusal prints them.
	Failures []LaneFailure
}

// LaneChecker proves, from git objects alone, that a receipt-less agent push
// belongs to an exempt lane.
type LaneChecker interface {
	CheckLanes(ctx context.Context, req LaneRequest) LaneVerdict
}

// OwnerOrderRequest is what an owner-order checker gets after the lanes failed.
type OwnerOrderRequest struct {
	RepoRoot string
	Branch   string
	Head     string
	// WorktreeSHA256 is the worktree identity a terminal-minted token binds.
	WorktreeSHA256 string
	Classification Classification
	// Chain is the push's own ancestry; a token minted under one harness
	// process only matches a push whose chain holds that pid and start time.
	Chain []Ancestor
}

// OwnerOrderVerdict is the result of the owner-order check.
type OwnerOrderVerdict struct {
	Passed bool
	// Order is the owner's order line, logged verbatim on a pass.
	Order string
	// TokenID and Kind identify the spent token, for the push log.
	TokenID string
	Kind    string
	// Reason says why no order applied.
	Reason string
}

// OwnerOrderChecker consumes a one-use owner push order, when one exists.
type OwnerOrderChecker interface {
	CheckOwnerOrder(ctx context.Context, req OwnerOrderRequest) OwnerOrderVerdict
}

// NoLanes is the default LaneChecker: it proves no lane.
type NoLanes struct{}

// CheckLanes reports that no lane applies.
func (NoLanes) CheckLanes(context.Context, LaneRequest) LaneVerdict {
	return LaneVerdict{Failures: []LaneFailure{{
		Lane:   "mechanical-lanes",
		Reason: "not applicable: no receipt-less lane check is installed, so only a receipt can carry this push",
	}}}
}

// NoOwnerOrders is the default OwnerOrderChecker: it honors no order.
type NoOwnerOrders struct{}

// CheckOwnerOrder reports that no owner order applies.
func (NoOwnerOrders) CheckOwnerOrder(context.Context, OwnerOrderRequest) OwnerOrderVerdict {
	return OwnerOrderVerdict{Reason: "not applicable: no owner-order check is installed"}
}
