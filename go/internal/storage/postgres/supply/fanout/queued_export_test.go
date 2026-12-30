// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package fanout

// FindQueuedSupplyChainImpactHoldersQueryForTest exposes the shipped holder
// prefilter to the external test package, so the live differential and the plan
// proof run the production text instead of a copy (#10972).
func FindQueuedSupplyChainImpactHoldersQueryForTest() string {
	return FindQueuedSupplyChainImpactHoldersQuery()
}

// ReopenSupplyChainImpactHolderQueryForTest exposes the shipped per-holder
// reopen statement, so the differential derives its read-only classification
// from the statement the prefilter must agree with.
func ReopenSupplyChainImpactHolderQueryForTest() string { return ReopenSupplyChainImpactHolderQuery() }

// ReopenSupplyChainImpactMatchedStatusesForTest exposes the status set the
// reopen and the prefilter share.
const ReopenSupplyChainImpactMatchedStatusesForTest = ReopenSupplyChainImpactMatchedStatuses
