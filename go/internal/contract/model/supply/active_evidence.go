// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package supply

import (
	"time"
)

// SupplyChainImpactActiveEvidenceFileFold labels one parser file payload
// page folded into a FileReachabilityFold instead of returned (#9781).
const SupplyChainImpactActiveEvidenceFileFold = "file_fold"

// SupplyChainImpactActiveEvidenceIdentity labels one canonical identity
// stream page.
const SupplyChainImpactActiveEvidenceIdentity = "identity"

// SupplyChainImpactActiveEvidencePayloadPage labels one primary-key
// payload page.
const SupplyChainImpactActiveEvidencePayloadPage = "payload_page"

// SupplyChainImpactActiveEvidenceScopeResolution labels the statement
// that resolves repository IDs to active scope IDs.
const SupplyChainImpactActiveEvidenceScopeResolution = "scope_resolution"

// SupplyChainImpactActiveEvidenceLoadStats accounts for one
// ListActiveSupplyChainImpactFacts call: every statement it issued, how many
// fact IDs it resolved, how many payload pages it fetched, how many rows the
// foreign-key guard returned, and whether the suppression tail was truncated.
type SupplyChainImpactActiveEvidenceLoadStats struct {
	Branches        []SupplyChainImpactActiveEvidenceBranchStat
	ResolvedFactIDs int
	PayloadPages    int
	GuardRows       int
	// GuardKinds lists, sorted and distinct, the kinds of the guard rows.
	GuardKinds           []string
	SuppressionTruncated bool
	// FoldedFiles is how many parser file envelopes the load folded into the
	// filter's FileFold instead of returning (#9781).
	FoldedFiles int
	// FoldedPayloadBytes is the raw JSON bytes of those files. They are decoded
	// one row at a time and dropped, so they are never charged to the budget.
	FoldedPayloadBytes int64
	// RetainedPayloadBytes is the raw JSON bytes of the envelopes the load
	// returned. The pass keeps them decoded, so the byte budget charges them.
	RetainedPayloadBytes int64
}

// SupplyChainImpactActiveEvidenceBranchStat is one statement of one
// active-evidence load: its label, the rows it returned, and its wall time.
type SupplyChainImpactActiveEvidenceBranchStat struct {
	Branch   string
	Rows     int
	Duration time.Duration
	// PayloadBytes is the raw payload bytes the statement read (payload_page,
	// identity, file_fold); zero for statements that return only IDs (#9781).
	PayloadBytes int64
}
