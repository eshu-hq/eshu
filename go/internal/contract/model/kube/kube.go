// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kube

// WorkloadInstanceVia marks how an instance is reachable from a GitOps repo.
type WorkloadInstanceVia string

const (
	WorkloadInstanceViaRepoID           WorkloadInstanceVia = "repo_id"
	WorkloadInstanceViaDeploymentSource WorkloadInstanceVia = "deployment_source"
)

// WorkloadInstanceCandidate is one declared WorkloadInstance reachable from a GitOps source.
type WorkloadInstanceCandidate struct {
	RepoID, InstanceID, Name, Environment string
	Via                                   WorkloadInstanceVia
}
