// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

// Exported for the live EXPLAIN proofs in package kubernetes_test, so the
// plans are taken over the shipped statements, not hand-copied ones.
var (
	PruneAbsentObjectsSQL        = pruneAbsentObjectsSQL
	PruneAbsentObjectsByKindsSQL = pruneAbsentObjectsByKindsSQL
)

const (
	PruneAbsentObjectsByWatermarkSQL        = pruneAbsentObjectsByWatermarkSQL
	PruneAbsentObjectsByKindsByWatermarkSQL = pruneAbsentObjectsByKindsByWatermarkSQL
	PruneOwnershipCompleteSQL               = pruneOwnershipCompleteSQL
	PruneOwnershipObservedSQL               = pruneOwnershipObservedSQL
	SyncLiveObjectsOwnershipSQL             = syncLiveObjectsOwnershipSQL
	ClearLiveObjectsOwnershipCompleteSQL    = clearLiveObjectsOwnershipCompleteSQL
	ClearLiveObjectsOwnershipObservedSQL    = clearLiveObjectsOwnershipObservedSQL

	ActiveAWSResourcesByTargetKeySQLForTest               = activeAWSResourcesByTargetKeySQL
	ActiveAWSResourcesByARNSQLForTest                     = activeAWSResourcesByARNSQL
	ActiveDNSRecordsByNameOrAliasSQLForTest               = activeDNSRecordsByNameOrAliasSQL
	ActiveAWSLoadBalancersByHostSQLForTest                = activeAWSLoadBalancersByHostSQL
	ActiveGitOpsApplicationsByNameSQLForTest              = activeGitOpsApplicationsByNameSQL
	ActiveGitOpsApplicationsByDestinationServerSQLForTest = activeGitOpsApplicationsByDestinationServerSQL
)
