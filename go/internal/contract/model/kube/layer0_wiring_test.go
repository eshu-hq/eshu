// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kube

import (
	"testing"
)

func TestLayer0KubeContract(t *testing.T) {
	if WorkloadInstanceViaRepoID != "repo_id" {
		t.Fatalf("WorkloadInstanceViaRepoID = %q, want %q", WorkloadInstanceViaRepoID, "repo_id")
	}
	if WorkloadInstanceViaDeploymentSource != "deployment_source" {
		t.Fatalf("WorkloadInstanceViaDeploymentSource = %q, want %q", WorkloadInstanceViaDeploymentSource, "deployment_source")
	}
	if WorkloadInstanceViaEnvironmentName != "environment_name" {
		t.Fatalf("WorkloadInstanceViaEnvironmentName = %q, want %q", WorkloadInstanceViaEnvironmentName, "environment_name")
	}
	if WorkloadInstanceViaRepoID == WorkloadInstanceViaDeploymentSource ||
		WorkloadInstanceViaRepoID == WorkloadInstanceViaEnvironmentName ||
		WorkloadInstanceViaDeploymentSource == WorkloadInstanceViaEnvironmentName {
		t.Fatalf("via values must differ")
	}
	c := WorkloadInstanceCandidate{RepoID: "r", InstanceID: "i", Via: WorkloadInstanceViaRepoID}
	if c.RepoID != "r" || c.Via != WorkloadInstanceViaRepoID {
		t.Fatalf("candidate must carry fields")
	}
}
