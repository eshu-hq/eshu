// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package instance

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSHandleBinding declares this package's verified reducer consumption of
// aws kinds (issue #6629). Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID: "instance/ec2instance_handle_aws", FamilyID: "aws",
	ReducerDir: "go/internal/reducer/aws/ec2/instance", Symbol: "Handle",
	Kinds: []string{"aws_resource"},
})

// EC2InstancePostureHandleBinding declares this package's verified reducer consumption of
// ec2_instance_posture kinds (issue #6629). Build-time metadata only.
var EC2InstancePostureHandleBinding = contract.Bind(contract.Binding{
	ID: "instance/ec2instance_handle_ec2_posture", FamilyID: "ec2_instance_posture",
	ReducerDir: "go/internal/reducer/aws/ec2/instance", Symbol: "Handle",
	Kinds: []string{"ec2_instance_posture"},
})
