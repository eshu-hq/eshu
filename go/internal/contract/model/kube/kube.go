// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kube

// WorkloadInstanceVia marks how an instance is reachable from a GitOps repo.
type WorkloadInstanceVia string

const (
	// WorkloadInstanceViaRepoID resolves a workload instance through its GitOps repo ID.
	WorkloadInstanceViaRepoID WorkloadInstanceVia = "repo_id"
	// WorkloadInstanceViaDeploymentSource resolves a workload instance through its deployment source.
	WorkloadInstanceViaDeploymentSource WorkloadInstanceVia = "deployment_source"
	// WorkloadInstanceViaEnvironmentName resolves a workload instance through its environment index and exact name.
	WorkloadInstanceViaEnvironmentName WorkloadInstanceVia = "environment_name"
)

// WorkloadInstanceCandidate is one declared WorkloadInstance reachable from a GitOps source.
type WorkloadInstanceCandidate struct {
	RepoID, InstanceID, Name, Environment string
	Via                                   WorkloadInstanceVia
}
