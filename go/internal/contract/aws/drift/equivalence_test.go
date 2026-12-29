// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package drift

import "testing"

func TestFailureClassConstants(t *testing.T) {
	t.Parallel()

	if AWSCloudRuntimeDriftWriteSupersededFailureClass != "aws_cloud_runtime_drift_write_superseded" {
		t.Fatalf("unexpected write superseded class %q", AWSCloudRuntimeDriftWriteSupersededFailureClass)
	}
	if AWSCloudRuntimeDriftStatePendingFailureClass != "aws_cloud_runtime_drift_state_pending" {
		t.Fatalf("unexpected state pending class %q", AWSCloudRuntimeDriftStatePendingFailureClass)
	}
	if AWSCloudImageNodesNotReadyFailureClass != "aws_cloud_image_nodes_not_ready" {
		t.Fatalf("unexpected image nodes not ready class %q", AWSCloudImageNodesNotReadyFailureClass)
	}
}
