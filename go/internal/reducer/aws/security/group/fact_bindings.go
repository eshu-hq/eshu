// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package group

import "github.com/eshu-hq/eshu/go/internal/facts/contract"

// AWSHandleBinding declares this package's verified reducer consumption of
// aws kinds (issue #6629). Build-time metadata only.
var AWSHandleBinding = contract.Bind(contract.Binding{
	ID: "group/secgroup_handle", FamilyID: "aws",
	ReducerDir: "go/internal/reducer/aws/security/group", Symbol: "Handle",
	Kinds: []string{"aws_relationship", "aws_resource", "aws_security_group_rule"},
})

// EC2InstancePostureHandleBinding declares this package's verified reducer
// consumption of ec2_instance_posture kinds (issue #6629). Build-time metadata only.
var EC2InstancePostureHandleBinding = contract.Bind(contract.Binding{
	ID: "group/secgroup_handle_ec2_instance_posture", FamilyID: "ec2_instance_posture",
	ReducerDir: "go/internal/reducer/aws/security/group", Symbol: "Handle",
	Kinds: []string{"ec2_instance_posture"},
})
