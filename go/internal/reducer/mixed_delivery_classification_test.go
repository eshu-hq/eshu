// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package reducer

import (
	"testing"

	"github.com/eshu-hq/eshu/go/internal/reducer/workload"
)

func TestInferWorkloadClassificationMixedServiceAndCloudFormationPrefersService(t *testing.T) {
	t.Parallel()

	candidate := workload.WorkloadCandidate{
		RepoName:      "service-edge-api",
		ResourceKinds: []string{"deployment", "service"},
		Provenance: []string{
			"k8s_resource",
			"dockerfile_runtime",
			"jenkins_pipeline",
			"github_actions_workflow",
			"cloudformation_template",
		},
	}

	if got := workload.InferWorkloadClassification(candidate); got != "service" {
		t.Fatalf("InferWorkloadClassification() = %q, want service for mixed-delivery service repo", got)
	}
}

func TestInferWorkloadClassificationCloudFormationWithControllerSignalsStaysInfrastructure(t *testing.T) {
	t.Parallel()

	candidate := workload.WorkloadCandidate{
		RepoName: "legacy-automation-stack",
		Provenance: []string{
			"cloudformation_template",
			"jenkins_pipeline",
			"github_actions_workflow",
		},
	}

	if got := workload.InferWorkloadClassification(candidate); got != "infrastructure" {
		t.Fatalf("InferWorkloadClassification() = %q, want infrastructure for CloudFormation/controller-only repo", got)
	}
}
