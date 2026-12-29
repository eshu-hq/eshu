// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kube

import (
	"testing"
)

func TestLayer0KubeContract(t *testing.T) {
	if WorkloadInstanceViaRepoID == "" {
		t.Fatalf("WorkloadInstanceViaRepoID must not be empty")
	}
	if WorkloadInstanceViaDeploymentSource == "" {
		t.Fatalf("WorkloadInstanceViaDeploymentSource must not be empty")
	}
	if WorkloadInstanceViaRepoID == WorkloadInstanceViaDeploymentSource {
		t.Fatalf("via values must differ")
	}
	c := WorkloadInstanceCandidate{RepoID: "r", InstanceID: "i", Via: WorkloadInstanceViaRepoID}
	if c.RepoID != "r" || c.Via != WorkloadInstanceViaRepoID {
		t.Fatalf("candidate must carry fields")
	}
}
