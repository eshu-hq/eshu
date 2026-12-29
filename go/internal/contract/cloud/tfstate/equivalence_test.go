// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import "testing"

func TestFailureClassConstant(t *testing.T) {
	t.Parallel()

	if TerraformStateCloudNodesNotReadyFailureClass != "terraform_state_cloud_nodes_not_ready" {
		t.Fatalf("unexpected failure class %q", TerraformStateCloudNodesNotReadyFailureClass)
	}
}
