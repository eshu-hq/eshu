// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package topology

import (
	"testing"

	contractkube "github.com/eshu-hq/eshu/go/internal/contract/model/kube"
)

func TestLayer0TopologyWiring(t *testing.T) {
	if WorkloadInstanceViaRepoID != contractkube.WorkloadInstanceViaRepoID {
		t.Fatalf("alias mismatch for WorkloadInstanceViaRepoID")
	}
	if WorkloadInstanceViaDeploymentSource != contractkube.WorkloadInstanceViaDeploymentSource {
		t.Fatalf("alias mismatch for WorkloadInstanceViaDeploymentSource")
	}
	if WorkloadInstanceViaEnvironmentName != contractkube.WorkloadInstanceViaEnvironmentName {
		t.Fatalf("alias mismatch for WorkloadInstanceViaEnvironmentName")
	}
	c := WorkloadInstanceCandidate{RepoID: "r"}
	if c.RepoID == "" {
		t.Fatalf("candidate must carry RepoID")
	}
}
