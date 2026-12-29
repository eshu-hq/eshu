// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kubernetes

// Ownership sources for kubernetes_live_object_ownership_current. The value
// names the graph evidence the owning repository was derived from, so a
// reader can reproduce every row from the canonical graph (#13488).
const (
	// OwnershipSourceBindsLiveWorkload marks a workload whose declared
	// WorkloadInstance binding (BINDS_LIVE_WORKLOAD) uniquely resolved to
	// one repository of its syncing GitOps application.
	OwnershipSourceBindsLiveWorkload = "binds_live_workload"
	// OwnershipSourceGitOpsDeploysFrom marks a workload synced
	// (SYNCS_RESOURCE) by a GitOps application that resolves
	// (DEPLOYS_FROM) to exactly one repository with no ambiguous key.
	OwnershipSourceGitOpsDeploysFrom = "gitops_deploys_from"
	// OwnershipSourceDeploysFrom marks a GitOps application node itself
	// resolving (DEPLOYS_FROM) to exactly one repository.
	OwnershipSourceDeploysFrom = "deploys_from"
)

// OwnershipRow is one row of kubernetes_live_object_ownership_current: the
// reducer-derived owning repository of one live object.
type OwnershipRow struct {
	ClusterID            string
	ObjectID             string
	OwningRepoID         string
	OwnershipSource      string
	GitOpsApplicationUID string
}

// OwnershipGenerationWrite is one cluster generation's ownership projection.
type OwnershipGenerationWrite struct {
	ScopeID      string
	GenerationID string
	ClusterID    string
	// Rows are the desired ownership rows for the cluster.
	Rows []OwnershipRow
	// ObservedObjectIDs are the workload and GitOps application object ids
	// observed this generation. A non-complete write retracts only these.
	ObservedObjectIDs []string
	// Complete reports a complete cluster snapshot: every row of this
	// scope and cluster outside Rows is retracted.
	Complete bool
}

// OwnershipWriteResult reports what one OwnershipGenerationWrite changed.
type OwnershipWriteResult struct {
	Written    int64
	Pruned     int64
	Superseded bool
}
