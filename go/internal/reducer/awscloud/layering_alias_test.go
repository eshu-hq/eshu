// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package awscloud

import (
	"testing"

	awsdrift "github.com/eshu-hq/eshu/go/internal/contract/aws/drift"
)

func TestAWSCloudDriftContractAliases(t *testing.T) {
	t.Parallel()

	if AWSCloudRuntimeDriftStatePendingFailureClass != awsdrift.AWSCloudRuntimeDriftStatePendingFailureClass {
		t.Fatal("AWSCloudRuntimeDriftStatePendingFailureClass diverged from contract")
	}
	if AWSCloudRuntimeDriftWriteSupersededFailureClass != awsdrift.AWSCloudRuntimeDriftWriteSupersededFailureClass {
		t.Fatal("AWSCloudRuntimeDriftWriteSupersededFailureClass diverged from contract")
	}
	if AWSCloudImageNodesNotReadyFailureClass != awsdrift.AWSCloudImageNodesNotReadyFailureClass {
		t.Fatal("AWSCloudImageNodesNotReadyFailureClass diverged from contract")
	}
}
