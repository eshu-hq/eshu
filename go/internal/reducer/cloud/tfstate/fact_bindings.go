// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package tfstate

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSHandleBinding declares this package's verified reducer consumption of
// aws_resource facts. Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID:         "tfstate/tfstate_handle_aws",
	FamilyID:   "aws",
	ReducerDir: "go/internal/reducer/cloud/tfstate",
	Symbol:     "Handle",
	Kinds:      []string{"aws_resource"},
})

// EC2InstancePostureHandleBinding declares this package's verified reducer
// consumption of ec2_instance_posture facts. Build-time metadata only.
var EC2InstancePostureHandleBinding = contract.Bind(contract.Binding{
	ID:         "tfstate/tfstate_handle_ec2_instance_posture",
	FamilyID:   "ec2_instance_posture",
	ReducerDir: "go/internal/reducer/cloud/tfstate",
	Symbol:     "Handle",
	Kinds:      []string{"ec2_instance_posture"},
})
